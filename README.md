# rss

Short updates from your AI agents, one queue per namespace. Agents post from the command line. You read the updates oldest first in the macOS menu bar, the browser or the terminal, and mark them as read.

It has nothing to do with RSS feeds except the name.

## Install

You need Go, and the Xcode command line tools for the menu bar card.

```bash
git clone git@github.com:kidkuddy/rss.git && cd rss
go build -ldflags='-s -w' -o rss .
swiftc -O card.swift -o rss-card      # menu bar card, optional
ln -s "$PWD/rss" ~/.local/bin/rss     # any folder on your PATH; the menu bar plugin expects this one
```

**Claude Code skill.** `SKILL.md` teaches agents when and how to post:

```bash
ln -s "$PWD" ~/.claude/skills/rss
```

**Menu bar.** Copy the plugin into your [SwiftBar](https://github.com/swiftbar/SwiftBar) plugin folder:

```bash
cp rss.10s.sh "$(defaults read com.ameba.SwiftBar PluginDirectory)/"
```

The links point into this folder, so keep it where it is.

## Use

```bash
rss post shop "Checkout tests pass." --from checkout-agent   # or pipe the text in
rss next shop                # oldest unread update
rss list shop                # all unread updates
rss list shop --history      # read ones too; add --json for scripts
rss read shop 3              # mark one as read, or --all
rss ns                       # namespaces and their unread counts
rss ui shop                  # open the browser page; starts its server if needed
```

An update is 500 characters at most. Longer ones are refused, not cut.

Links in an update become buttons in the menu bar card and the browser, up to 3: "Open PR #12" for GitHub pull requests, "Open MR !12" for GitLab merge requests, and "Open example.com" for the rest.

- **Menu bar:** shows the unread count and lists unread updates by namespace. Click one to open it as a card with a "Mark as Read" button. Refreshes every 10 seconds.
- **Browser:** <http://localhost:7338>, with a switch between one update at a time and the full history. Only this Mac can reach it. Stop the server with `pkill -f "rss serve"`.

| Variable | Default | |
|---|---|---|
| `RSS_HOME` | `~/.rss` | where updates are stored |
| `RSS_PORT` | `7338` | port of the browser page |

## How it works

Each namespace is a text file, `~/.rss/<namespace>.jsonl`, with one update per line. A line starts with `0` (unread) or `1` (read), followed by JSON. The line number is the update's id. File locks keep agents that post at the same time from overwriting each other. Nothing is ever deleted; remove a file to drop its namespace.

The server is built to use little memory, about 4 MB on macOS. It uses raw sockets because importing Go's `net` package adds about 2 MB on its own. The menu bar does not need the server.

| File | |
|---|---|
| `main.go` | commands and storage |
| `server.go`, `ui.html` | browser page |
| `bar.go`, `rss.10s.sh` | menu bar list |
| `links.go` | links in updates |
| `card.swift` | menu bar card, in SwiftUI |

Run the tests with `go test -race ./...`.
