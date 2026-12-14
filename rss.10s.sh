#!/bin/bash
# SwiftBar plugin for rss; the ".10s." in the name makes SwiftBar re-run it every 10 seconds.
# Install: copy into the SwiftBar plugin folder and chmod +x.
# <swiftbar.title>rss</swiftbar.title>
# <swiftbar.desc>Unread updates from agents</swiftbar.desc>
# <swiftbar.hideRunInTerminal>true</swiftbar.hideRunInTerminal>
# <swiftbar.hideAbout>true</swiftbar.hideAbout>
exec "$HOME/.local/bin/rss" bar
