package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	barShown = 8  // updates listed per namespace
	barWidth = 60 // characters per menu line
)

// barText makes agent text safe in a SwiftBar line. '|' starts parameters, which can run
// commands, and leading dashes make submenus and separators.
func barText(s string) string {
	s = strings.Join(strings.Fields(strings.ReplaceAll(s, "|", "¦")), " ")
	if strings.HasPrefix(s, "-") {
		s = "\u200b" + s // zero-width space
	}
	return s
}

// wrap breaks text into lines of at most width characters, at spaces where it can.
func wrap(text string, width int) (out []string) {
	for _, line := range strings.Split(text, "\n") {
		var cur []rune
		for _, word := range strings.Fields(line) {
			w := []rune(word)
			if len(cur) > 0 && len(cur)+1+len(w) > width {
				out, cur = append(out, string(cur)), nil
			}
			if len(cur) > 0 {
				cur = append(cur, ' ')
			}
			for cur = append(cur, w...); len(cur) > width; cur = cur[width:] {
				out = append(out, string(cur[:width]))
			}
		}
		if len(cur) > 0 {
			out = append(out, string(cur))
		}
	}
	return out
}

// bar returns the SwiftBar menu: unread updates per namespace, oldest first.
// Clicking one runs the card program, or opens the browser when card is empty.
func bar(self, card string) (string, error) {
	const plain = "emojize=false symbolize=false"
	action := func(program string, args ...string) string {
		s := fmt.Sprintf("bash=%q terminal=false refresh=true", program)
		for i, a := range args {
			s += fmt.Sprintf(" param%d=%q", i+1, a)
		}
		return s
	}
	var menu strings.Builder
	total := 0
	var failed error
	err := namespaces(func(ns string, unread, _ int) {
		if unread == 0 || failed != nil {
			return
		}
		total += unread
		fmt.Fprintf(&menu, "---\n%s (%d) | %s %s\n", ns, unread, action(self, "ui", ns), plain)
		shown := 0
		failed = scan(ns, func(id int, read bool, js []byte) error {
			if read || shown == barShown {
				return nil
			}
			shown++
			var it item
			if err := json.Unmarshal(js, &it); err != nil {
				return fmt.Errorf("%s #%d: %w", ns, id, err)
			}
			lines := wrap(it.Text, barWidth)
			title := barText(lines[0])
			if len(lines) > 1 {
				title += " …"
			}
			open := action(self, "ui", ns)
			if card != "" {
				open = action(card, ns, fmt.Sprint(id))
			}
			fmt.Fprintf(&menu, "%s | %s %s\n", title, open, plain)
			return nil
		})
		if unread > shown {
			fmt.Fprintf(&menu, "%d more | %s\n", unread-shown, action(self, "ui", ns))
		}
	})
	if err == nil {
		err = failed
	}
	if err != nil {
		return "", err
	}
	count := ""
	if total > 0 {
		count = fmt.Sprint(total)
	} else {
		menu.WriteString("---\nNothing unread\n")
	}
	return fmt.Sprintf("%s | sfimage=dot.radiowaves.up.forward\n%s---\nOpen rss | %s\nRefresh | refresh=true\n", count, menu.String(), action(self, "ui")), nil
}

func printBar() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	card := "" // rss-card is built next to the real rss, which self may only link to
	if real, err := filepath.EvalSymlinks(self); err == nil {
		card = filepath.Join(filepath.Dir(real), "rss-card")
		if _, err := os.Stat(card); err != nil {
			card = ""
		}
	}
	out, err := bar(self, card)
	if err != nil { // show it in the menu bar, where the user is looking
		out = fmt.Sprintf("| sfimage=exclamationmark.triangle\n---\n%s | color=red\nRefresh | refresh=true\n", barText("rss: "+err.Error()))
	}
	fmt.Print(out)
	return nil
}
