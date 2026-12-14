package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
)

func texts(t *testing.T, ns string, history bool) (out []string) {
	t.Helper()
	err := scan(ns, func(_ int, read bool, js []byte) error {
		var it item
		if read && !history {
			return nil
		}
		err := json.Unmarshal(js, &it)
		out = append(out, it.Text)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func mustPost(t *testing.T, ns, text string) {
	t.Helper()
	if _, err := post(ns, text, "x"); err != nil {
		t.Fatal(err)
	}
}

func equal(t *testing.T, got, want any) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestQueue(t *testing.T) {
	home = t.TempDir()
	mustPost(t, "a", "one\x1b[31m")
	mustPost(t, "a", "two\nlines")
	mustPost(t, "b", "other")
	longest := strings.Repeat("<", maxText) // the escaped form is 6 bytes per character
	mustPost(t, "a", longest)
	for _, bad := range []string{strings.Repeat("y", maxText+1), "  "} {
		if _, err := post("a", bad, ""); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	for _, bad := range []string{"", "../a", ".a", "a/b", "é"} {
		if _, err := checkNS(bad); err == nil {
			t.Fatalf("accepted namespace %q", bad)
		}
	}
	equal(t, texts(t, "a", false), []string{"one[31m", "two\nlines", longest})
	equal(t, texts(t, "b", false), []string{"other"})

	if _, err := markRead("b", 2); err == nil {
		t.Fatal("marked an update that does not exist")
	}
	for _, want := range []int{1, 0} { // the second time it is already read
		n, err := markRead("a", 1)
		equal(t, []any{n, err}, []any{want, nil})
	}
	equal(t, texts(t, "a", false), []string{"two\nlines", longest})
	equal(t, len(texts(t, "a", true)), 3)
	n, err := markRead("a", 0)
	equal(t, []any{n, err}, []any{2, nil})
}

func TestCutLineIsDropped(t *testing.T) {
	home = t.TempDir()
	mustPost(t, "a", "one")
	f, _ := os.OpenFile(path("a"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`0{"sender":"x","te`)
	f.Close()
	equal(t, texts(t, "a", false), []string{"one"})
	mustPost(t, "a", "two")
	equal(t, texts(t, "a", false), []string{"one", "two"})
}

func TestManyWriters(t *testing.T) {
	home = t.TempDir()
	var wg sync.WaitGroup
	ids := make([]int, 50)
	for i := range ids {
		wg.Go(func() {
			id, err := post("a", fmt.Sprint(i), "")
			if err != nil {
				t.Error(err)
				return
			}
			ids[i] = id
			if _, err := markRead("a", id); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	slices.Sort(ids)
	for i, id := range ids {
		equal(t, id, i+1)
	}
	equal(t, len(texts(t, "a", true)), 50)
	equal(t, len(texts(t, "a", false)), 0)
}

func TestHTTP(t *testing.T) {
	home = t.TempDir()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port = l.Addr().(*net.TCPAddr).Port
	l.Close()
	if serverUp() {
		t.Fatal("up before it started")
	}
	fd, err := listen()
	if err != nil {
		t.Fatal(err)
	}
	go serve(fd)
	if !serverUp() {
		t.Fatal("not up")
	}

	do := func(method, target, host string, headers ...string) (int, string) {
		t.Helper()
		req, _ := http.NewRequest(method, fmt.Sprintf("http://127.0.0.1:%d%s", port, target), nil)
		req.Host = host
		req.Header.Set("Cookie", strings.Repeat("c", 10000))
		for _, h := range headers {
			req.Header.Set(h, "1")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil {
			t.Fatal(err)
		}
		return res.StatusCode, string(b)
	}
	code := func(n int, _ string) int { return n }
	get := func(target string) (out struct {
		Namespaces []struct{ Unread, Total int }
		Items      []struct {
			ID   int
			Read bool
			Text string
		}
	}) {
		t.Helper()
		_, body := do("GET", target, "")
		if err := json.Unmarshal([]byte(body), &out); err != nil {
			t.Fatal(err, body)
		}
		return out
	}

	equal(t, len(get("/api?ns=a").Items), 0)
	mustPost(t, "a", `one "quoted" </script>`)
	mustPost(t, "a", "two")
	_, html := do("GET", "/", "")
	equal(t, html, string(page))
	equal(t, code(do("GET", "/api", "evil.example")), 403)
	equal(t, code(do("GET", "/api?ns=../a", "")), 400)
	equal(t, code(do("GET", "/nope", "")), 404)
	equal(t, code(do("POST", "/api/read?ns=a&id=1", "")), 403)
	equal(t, code(do("POST", "/api/read?ns=a&id=0", "", "X-Rss")), 400)
	equal(t, code(do("POST", "/api/read?ns=a&id=9", "", "X-Rss")), 400)
	equal(t, get("/api?ns=a").Namespaces, "[{2 2}]")
	equal(t, code(do("POST", "/api/read?ns=a&id=1", "", "X-Rss")), 200)
	equal(t, get("/api?ns=a").Items, "[{2 false two}]")
	equal(t, get("/api?ns=a&history=1").Items, `[{1 true one "quoted" </script>} {2 false two}]`)
}

func TestBar(t *testing.T) {
	home = t.TempDir()
	out, err := bar("/x/rss", "/x/rss-card")
	if err != nil || !strings.Contains(out, "Nothing unread") {
		t.Fatal(out, err)
	}
	mustPost(t, "a", "read already")
	mustPost(t, "a", "evil | bash=/bin/rm param1=x\n--- | href=http://evil\n"+strings.Repeat("long ", 30)+strings.Repeat("z", 150))
	if _, err := markRead("a", 1); err != nil {
		t.Fatal(err)
	}
	mustPost(t, "a", "--- | href=http://evil")
	for range barShown - 1 {
		mustPost(t, "a", "more")
	}
	if out, err = bar("/x/rss", "/x/rss-card"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "9 | sfimage=") || !strings.Contains(out, "\n1 more | ") || strings.Contains(out, "read already") {
		t.Fatal(out)
	}
	for _, line := range strings.Split(out, "\n") {
		text, params, _ := strings.Cut(line, "|")
		if strings.Contains(params, "|") || strings.Contains(params, "/bin/rm") || strings.Contains(params, "evil") {
			t.Fatalf("agent text reached the parameters: %q", line)
		}
		if len([]rune(text)) > barWidth+6 {
			t.Fatalf("line too long: %q", line)
		}
	}
	if !strings.Contains(out, `bash="/x/rss-card" terminal=false refresh=true param1="a" param2="2"`) || !strings.Contains(out, "\n\u200b--- ¦ href") {
		t.Fatal(out)
	}
}

func TestLinks(t *testing.T) {
	for text, want := range map[string]string{
		"MR is up: https://gitlab.com/a/b/-/merge_requests/294":     "[{Open MR !294 https://gitlab.com/a/b/-/merge_requests/294}]",
		"See (https://github.com/a/b/pull/12/files?x=1&y=2).":       "[{Open PR #12 https://github.com/a/b/pull/12/files?x=1&y=2}]",
		"http://localhost:3000/x and http://localhost:3000/x":       "[{Open localhost http://localhost:3000/x}]",
		"edit README.md, javascript:alert(1), file:///etc, http://": "[]",
		"https://a.io https://b.io https://c.io https://d.io":       "[{Open a.io https://a.io} {Open b.io https://b.io} {Open c.io https://c.io}]",
	} {
		equal(t, links(text), want)
	}

	home = t.TempDir()
	mustPost(t, "a", "no link")
	mustPost(t, "a", "https://x.io/?a=1&b=2")
	f, _ := open("a")
	defer f.Close()
	var out strings.Builder
	if err := writeItems(&out, f, false); err != nil {
		t.Fatal(err)
	}
	var got []struct{ Links []link }
	if err := json.Unmarshal([]byte(out.String()), &got); err != nil {
		t.Fatal(err, out.String())
	}
	equal(t, got, "[{[]} {[{Open x.io https://x.io/?a=1&b=2}]}]")
}
