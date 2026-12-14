package main

import (
	"net/url"
	"regexp"
	"strings"
)

// link is a button next to an update.
type link struct {
	Label string `json:"label"`
	URL   string `json:"url"`
}

const maxLinks = 3

var (
	linkURL     = regexp.MustCompile("(?i)\\bhttps?://[^\\s<>\"'`|]+")
	pullRequest = regexp.MustCompile(`/pull/(\d+)`)
	mergeReq    = regexp.MustCompile(`/merge_requests/(\d+)`)
)

// links finds the web links in an update. Only http and https, so a click never runs anything else.
func links(text string) (out []link) {
	seen := map[string]bool{}
	for _, raw := range linkURL.FindAllString(text, -1) {
		raw = strings.TrimRight(raw, ".,;:!?)]}*_") // punctuation of the sentence around it
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" || seen[raw] {
			continue
		}
		seen[raw] = true
		label := "Open " + u.Hostname()
		if m := pullRequest.FindStringSubmatch(u.Path); m != nil {
			label = "Open PR #" + m[1]
		} else if m := mergeReq.FindStringSubmatch(u.Path); m != nil {
			label = "Open MR !" + m[1]
		}
		if out = append(out, link{label, raw}); len(out) == maxLinks {
			break
		}
	}
	return out
}
