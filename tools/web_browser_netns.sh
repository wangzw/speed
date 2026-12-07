#!/usr/bin/env bash
# Run a command in a loopback-only network namespace through bubblewrap.
#
#   tools/web_browser_netns.sh <command> [arguments...]
#
# It never runs the command outside the namespace: when bwrap is missing or
# the namespace cannot be created, it reports why on stderr and exits non-zero.
set -euo pipefail

if ! command -v bwrap >/dev/null 2>&1; then
  echo "web_browser_netns: bwrap is not on PATH; cannot create the loopback-only network namespace" >&2
  exit 127
fi

exec bwrap --unshare-net --die-with-parent --dev-bind / / "$@"
