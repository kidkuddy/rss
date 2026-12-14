package main

import (
	"bufio"
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// The server speaks just enough HTTP for ui.html, on raw sockets. On macOS, importing "net"
// alone adds about 2 MB to a 2.3 MB process, so neither it nor net/http may be imported here.

//go:embed ui.html
var page []byte

// conn is a connected socket.
type conn int

func (c conn) Read(b []byte) (int, error) {
	for {
		n, err := syscall.Read(int(c), b)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return 0, err
		}
		if n == 0 && len(b) > 0 {
			return 0, io.EOF
		}
		return n, nil
	}
}

func (c conn) Write(b []byte) (int, error) {
	done := 0
	for done < len(b) {
		n, err := syscall.Write(int(c), b[done:])
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return done, err
		}
		done += n
	}
	return done, nil
}

// setTimeout keeps a silent peer from holding a thread; browsers open sockets they never use.
func (c conn) setTimeout(seconds int64) {
	tv := syscall.NsecToTimeval(seconds * int64(time.Second))
	syscall.SetsockoptTimeval(int(c), syscall.SOL_SOCKET, syscall.SO_RCVTIMEO, &tv)
	syscall.SetsockoptTimeval(int(c), syscall.SOL_SOCKET, syscall.SO_SNDTIMEO, &tv)
}

func address() *syscall.SockaddrInet4 {
	return &syscall.SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 1}}
}

func listen() (int, error) {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		return 0, err
	}
	syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_REUSEADDR, 1)
	if err = syscall.Bind(fd, address()); err == nil {
		err = syscall.Listen(fd, 64)
	}
	if err != nil {
		syscall.Close(fd)
		return 0, fmt.Errorf("port %d: %w", port, err)
	}
	return fd, nil
}

func serve(fd int) {
	debug.SetGCPercent(10) // collect at about 400 KB of heap instead of 4 MB, for long histories
	for {
		c, _, err := syscall.Accept(fd)
		if err != nil {
			if err != syscall.EINTR && err != syscall.ECONNABORTED {
				fmt.Fprintln(os.Stderr, "rss: accept:", err)
				time.Sleep(100 * time.Millisecond)
			}
			continue
		}
		go func() {
			conn(c).setTimeout(5)
			handle(conn(c))
			syscall.Close(c)
			debug.FreeOSMemory() // about 1 MB less while a page is polling, for 0.5 ms of CPU
		}()
	}
}

// handle answers one request; the caller then closes the connection.
func handle(c io.ReadWriter) {
	r := bufio.NewReaderSize(io.LimitReader(c, 64<<10), 4096)
	line, long, err := r.ReadLine()
	if err != nil || long {
		return
	}
	request := strings.Fields(string(line))
	host, fromUI := "", false
	for rest := false; ; {
		line, more, err := r.ReadLine()
		if err != nil {
			return
		}
		if !rest && len(line) == 0 {
			break
		}
		if !rest { // otherwise this is the tail of a long header, such as a cookie
			name, value, _ := bytes.Cut(line, []byte(":"))
			switch strings.ToLower(string(name)) {
			case "host":
				host = string(bytes.TrimSpace(value))
			case "x-rss":
				fromUI = true
			}
		}
		rest = more
	}

	w := bufio.NewWriterSize(c, 4096)
	defer w.Flush()
	head := func(status, ctype string) {
		fmt.Fprintf(w, "HTTP/1.1 %s\r\nContent-Type: %s; charset=utf-8\r\nCache-Control: no-store\r\n"+
			"X-Frame-Options: DENY\r\nConnection: close\r\n\r\n", status, ctype)
	}
	fail := func(status string, why any) {
		head(status, "application/json")
		js, _ := json.Marshal(fmt.Sprint(why))
		fmt.Fprintf(w, `{"error":%s}`, js)
	}

	// Other websites can reach localhost through DNS rebinding; their Host gives them away.
	if p := strconv.Itoa(port); host != "localhost:"+p && host != "127.0.0.1:"+p {
		fail("403 Forbidden", "forbidden host")
		return
	}
	if len(request) != 3 {
		fail("400 Bad Request", "bad request")
		return
	}
	target, query, _ := strings.Cut(request[1], "?")
	q, err := url.ParseQuery(query)
	if err != nil {
		fail("400 Bad Request", err)
		return
	}
	ns := ""
	if q.Has("ns") {
		if ns, err = checkNS(q.Get("ns")); err != nil {
			fail("400 Bad Request", err)
			return
		}
	}

	switch request[0] + " " + target {
	case "GET /":
		head("200 OK", "text/html")
		w.Write(page)
	case "GET /api":
		items, err := open(ns)
		if err != nil {
			fail("500 Internal Server Error", err)
			return
		}
		defer items.Close()
		var all bytes.Buffer
		err = namespaces(func(ns string, unread, total int) {
			if all.Len() > 0 {
				all.WriteByte(',')
			}
			fmt.Fprintf(&all, `{"ns":"%s","unread":%d,"total":%d}`, ns, unread, total)
		})
		if err != nil {
			fail("500 Internal Server Error", err)
			return
		}
		head("200 OK", "application/json")
		fmt.Fprintf(w, `{"app":"rss","namespaces":[%s],"items":`, all.Bytes())
		if writeItems(w, items, q.Has("history")) == nil {
			w.WriteByte('}')
		}
	case "POST /api/read":
		// Another site cannot send this header without a preflight, which is never granted.
		if !fromUI {
			fail("403 Forbidden", "missing X-Rss header")
			return
		}
		id, err := strconv.Atoi(q.Get("id"))
		if err != nil || id < 1 {
			fail("400 Bad Request", "bad id")
			return
		}
		n, err := markRead(ns, id)
		if err != nil {
			fail("400 Bad Request", err)
			return
		}
		head("200 OK", "application/json")
		fmt.Fprintf(w, `{"marked":%d}`, n)
	default:
		fail("404 Not Found", "not found")
	}
}

// serverUp reports whether an rss server answers on the port.
func serverUp() bool {
	fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0)
	if err != nil {
		return false
	}
	defer syscall.Close(fd)
	c := conn(fd)
	c.setTimeout(2)
	if syscall.Connect(fd, address()) != nil {
		return false
	}
	fmt.Fprintf(c, "GET /api HTTP/1.1\r\nHost: localhost:%d\r\n\r\n", port)
	b, _ := io.ReadAll(io.LimitReader(c, 1024))
	return bytes.Contains(b, []byte(`{"app":"rss"`))
}
