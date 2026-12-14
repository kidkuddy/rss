// rss: short updates from agents, one FIFO queue per namespace.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var (
	home = os.Getenv("RSS_HOME")
	port = 7338
)

const usage = `rss: short updates from agents, one FIFO queue per namespace

  rss post <ns> [text] [--from name]   add an update, 500 characters at most; stdin if no text
  rss next <ns>                        show the oldest unread update
  rss list <ns> [--history] [--json]   show unread updates, oldest first; --history adds read ones
  rss read <ns> <id>|--all             mark updates as read
  rss ns                               list namespaces
  rss ui [ns]                          open the UI in the browser
  rss serve                            run the UI server in the foreground
  rss bar                              print the SwiftBar menu (see rss.10s.sh)
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "rss:", err)
		os.Exit(1)
	}
}

// Flags each command takes. All are switches except --from.
var flags = map[string]string{
	"post": "--from", "next": "", "list": "--history --json", "read": "--all", "ns": "", "ui": "", "serve": "", "bar": "",
}

func run(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Print(usage)
		return nil
	}
	cmd, args := args[0], args[1:]
	allowed, ok := flags[cmd]
	if !ok {
		return fmt.Errorf("unknown command %q; see rss help", cmd)
	}
	var pos []string
	opt := map[string]string{}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			pos = append(pos, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "--") {
			pos = append(pos, a)
			continue
		}
		name, value, inline := strings.Cut(a, "=")
		if !contains(strings.Fields(allowed), name) {
			return fmt.Errorf("unknown option %q; put -- before text that starts with --", name)
		}
		if name == "--from" && !inline {
			if i++; i == len(args) {
				return errors.New("--from needs a name")
			}
			value = args[i]
		}
		opt[name] = value
	}
	_, all := opt["--all"]
	_, history := opt["--history"]
	_, asJSON := opt["--json"]

	lo, hi := 1, 1
	switch cmd {
	case "post":
		hi = 2
	case "read":
		if !all {
			lo, hi = 2, 2
		}
	case "ui":
		lo = 0
	case "ns", "serve", "bar":
		lo, hi = 0, 0
	}
	if len(pos) < lo || len(pos) > hi {
		return fmt.Errorf("wrong number of arguments for %q (is the text quoted?)\n\n%s", cmd, usage)
	}
	ns := ""
	if len(pos) > 0 {
		var err error
		if ns, err = checkNS(pos[0]); err != nil {
			return err
		}
	}

	if p := os.Getenv("RSS_PORT"); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("bad RSS_PORT %q", p)
		}
		port = n
	}
	if home == "" {
		dir, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		home = filepath.Join(dir, ".rss")
	}

	switch cmd {
	case "post":
		text := ""
		if len(pos) == 2 {
			text = pos[1]
		} else {
			b, err := io.ReadAll(os.Stdin)
			if err != nil {
				return err
			}
			text = string(b)
		}
		id, err := post(ns, text, opt["--from"])
		if err == nil {
			fmt.Printf("#%d\n", id)
		}
		return err
	case "next", "list":
		return list(ns, cmd == "next", history, asJSON)
	case "read":
		id := 0
		if !all {
			var err error
			if id, err = strconv.Atoi(pos[1]); err != nil || id < 1 {
				return fmt.Errorf("bad id %q", pos[1])
			}
		}
		n, err := markRead(ns, id)
		if err == nil {
			fmt.Printf("%d marked as read\n", n)
		}
		return err
	case "ns":
		return namespaces(func(ns string, unread, total int) {
			fmt.Printf("%s  %d unread  %d total\n", ns, unread, total)
		})
	case "ui":
		return openUI(ns)
	case "bar":
		return printBar()
	default:
		fd, err := listen()
		if err != nil {
			return err
		}
		fmt.Printf("http://localhost:%d/\n", port)
		serve(fd)
		return nil
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func list(ns string, one, history, asJSON bool) error {
	out := bufio.NewWriter(os.Stdout)
	if asJSON {
		f, err := open(ns)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := writeItems(out, f, history); err != nil {
			return err
		}
		out.WriteByte('\n')
		return out.Flush()
	}
	shown := 0
	err := scan(ns, func(id int, read bool, js []byte) error {
		if read && !history {
			return nil
		}
		var it item
		if err := json.Unmarshal(js, &it); err != nil {
			return fmt.Errorf("%s #%d: %w", ns, id, err)
		}
		state := "unread"
		if read {
			state = "read"
		}
		fmt.Fprintf(out, "#%d  %s  %s  %s\n  %s\n", id, time.Unix(it.Created, 0).Format("2006-01-02 15:04"),
			state, it.Sender, strings.ReplaceAll(it.Text, "\n", "\n  "))
		if shown++; one {
			return io.EOF
		}
		return nil
	})
	if err != nil && err != io.EOF {
		return err
	}
	if shown == 0 {
		fmt.Fprintln(out, "nothing to show")
	}
	return out.Flush()
}

// startServer runs the server in the background, unless it is already up.
func startServer() error {
	if serverUp() {
		return nil
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	c := exec.Command(self, "serve")
	c.Env = append(os.Environ(), "GOMAXPROCS=1") // fewer threads, less memory
	c.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := c.Start(); err != nil {
		return err
	}
	for i := 0; !serverUp(); i++ {
		if i == 50 {
			return fmt.Errorf("the UI did not start on port %d; run `rss serve` to see why", port)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil
}

func openUI(ns string) error {
	if err := startServer(); err != nil {
		return err
	}
	u := fmt.Sprintf("http://localhost:%d/", port)
	if ns != "" {
		u += "#" + url.Values{"ns": {ns}}.Encode()
	}
	fmt.Println(u)
	opener := "xdg-open"
	if runtime.GOOS == "darwin" {
		opener = "open"
	}
	return exec.Command(opener, u).Run()
}

// Storage: ~/.rss/<ns>.jsonl, one line per update. The first byte of a line is 0 (unread) or
// 1 (read) and is changed in place; JSON follows. An update's id is its line number.
// ponytail: every read scans the whole file; split off read updates if a queue passes ~100k lines.

const (
	maxText = 500
	maxFrom = 40
	maxLine = 4096 // a full update is at most about 3.4 KB, with every character escaped
)

type item struct {
	Sender  string `json:"sender"`
	Text    string `json:"text"`
	Created int64  `json:"created"`
}

func checkNS(ns string) (string, error) {
	ns = strings.ToLower(strings.TrimSpace(ns))
	ok := len(ns) > 0 && len(ns) <= 64 && !strings.Contains("._-", ns[:1])
	for _, c := range []byte(ns) {
		ok = ok && (c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.IndexByte("._-", c) >= 0)
	}
	if !ok {
		return "", errors.New("bad namespace: use letters, digits, '.', '_' or '-', start with a letter or digit, 64 characters at most")
	}
	return ns, nil
}

func path(ns string) string { return filepath.Join(home, ns+".jsonl") }

// open returns a reader of the namespace, empty if it does not exist yet.
func open(ns string) (io.ReadCloser, error) {
	f, err := os.Open(path(ns))
	if errors.Is(err, fs.ErrNotExist) {
		return io.NopCloser(strings.NewReader("")), nil
	}
	return f, err
}

// openLocked opens the namespace for writing and waits for other writers. Close unlocks it.
func openLocked(ns string, flag int) (*os.File, error) {
	f, err := os.OpenFile(path(ns), os.O_RDWR|flag, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != syscall.EINTR {
			break
		}
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// eachLine calls fn for every complete line and returns where the last one ends.
// A partial last line (a write in progress, or one cut by a crash) is left out.
func eachLine(r io.Reader, fn func(id int, off int64, read bool, js []byte) error) (int64, error) {
	br, off := bufio.NewReaderSize(r, maxLine), int64(0)
	for id := 1; ; id++ {
		line, err := br.ReadSlice('\n')
		if err == io.EOF {
			return off, nil
		}
		if err == nil && (len(line) < 4 || line[1] != '{') {
			err = errors.New("not an update")
		}
		if err != nil {
			return off, fmt.Errorf("line %d: %w", id, err)
		}
		if err := fn(id, off, line[0] == '1', line[1:len(line)-1]); err != nil {
			return off, err
		}
		off += int64(len(line))
	}
}

func scan(ns string, fn func(id int, read bool, js []byte) error) error {
	f, err := open(ns)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = eachLine(f, func(id int, _ int64, read bool, js []byte) error { return fn(id, read, js) })
	return err
}

// clean drops control characters, which could drive the reader's terminal. Newline and tab stay.
func clean(s string) string {
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && (r < 0x20 || r >= 0x7f && r < 0xa0) {
			return -1
		}
		return r
	}, s))
}

func post(ns, text, sender string) (int, error) {
	text, sender = clean(text), strings.Join(strings.Fields(clean(sender)), " ")
	if text == "" {
		return 0, errors.New("empty update")
	}
	if n := len([]rune(text)); n > maxText {
		return 0, fmt.Errorf("update is %d characters, the maximum is %d: shorten it", n, maxText)
	}
	if n := len([]rune(sender)); n > maxFrom {
		return 0, fmt.Errorf("--from is %d characters, the maximum is %d", n, maxFrom)
	}
	js, err := json.Marshal(item{sender, text, time.Now().Unix()})
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return 0, err
	}
	f, err := openLocked(ns, os.O_CREATE)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	count := 0
	end, err := eachLine(f, func(int, int64, bool, []byte) error { count++; return nil })
	if err != nil {
		return 0, err
	}
	if err := f.Truncate(end); err != nil { // drop a line cut by a crash
		return 0, err
	}
	_, err = f.WriteAt([]byte("0"+string(js)+"\n"), end)
	return count + 1, err
}

// markRead marks one update, or every one when id is 0. It returns how many were unread.
func markRead(ns string, id int) (int, error) {
	f, err := openLocked(ns, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, fmt.Errorf("no namespace %s", ns)
	}
	if err != nil {
		return 0, err
	}
	defer f.Close()
	found, marked := id == 0, 0
	_, err = eachLine(f, func(i int, off int64, read bool, _ []byte) error {
		if id != 0 && i != id {
			return nil
		}
		found = true
		if read {
			return nil
		}
		marked++
		_, err := f.WriteAt([]byte("1"), off)
		return err
	})
	if err == nil && !found {
		err = fmt.Errorf("no update #%d in %s", id, ns)
	}
	return marked, err
}

func namespaces(fn func(ns string, unread, total int)) error {
	entries, err := os.ReadDir(home)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, e := range entries {
		ns, ok := strings.CutSuffix(e.Name(), ".jsonl")
		if clean, err := checkNS(ns); !ok || err != nil || clean != ns {
			continue
		}
		unread, total := 0, 0
		err := scan(ns, func(_ int, read bool, _ []byte) error {
			if total++; !read {
				unread++
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("%s: %w", ns, err)
		}
		if total > 0 {
			fn(ns, unread, total)
		}
	}
	return nil
}

// writeItems streams updates as a JSON array, without holding them in memory. It decodes only
// those with a link in them.
func writeItems(w io.Writer, r io.Reader, history bool) error {
	sep := []byte("[")
	_, err := eachLine(r, func(id int, _ int64, read bool, js []byte) error {
		if read && !history {
			return nil
		}
		found := []byte("[]")
		if bytes.Contains(js, []byte("://")) {
			var it item
			if err := json.Unmarshal(js, &it); err != nil {
				return fmt.Errorf("#%d: %w", id, err)
			}
			if l := links(it.Text); l != nil {
				found, _ = json.Marshal(l)
			}
		}
		_, err := fmt.Fprintf(w, `%s{"id":%d,"read":%t,"links":%s,%s`, sep, id, read, found, bytes.TrimPrefix(js, []byte("{")))
		sep = []byte(",\n")
		return err
	})
	if err != nil {
		return err
	}
	if sep[0] == '[' {
		io.WriteString(w, "[")
	}
	_, err = io.WriteString(w, "]")
	return err
}
