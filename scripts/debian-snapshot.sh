#!/bin/sh
# Print the Debian snapshot that the agent and agent-docker images are published with: the
# one of this week's Monday, 00:00 UTC, such as 20261228T000000Z. It is the value of the
# build argument DEBIAN_SNAPSHOT.
set -eu

# 1970-01-01 was a Thursday, 3 days after a Monday.
today=$(($(date -u +%s) / 86400))
monday=$(((today - (today + 3) % 7) * 86400))
# GNU's date reads the seconds with -d, macOS's with -r.
date -u -d "@$monday" +%Y%m%dT%H%M%SZ 2>/dev/null || date -u -r "$monday" +%Y%m%dT%H%M%SZ
