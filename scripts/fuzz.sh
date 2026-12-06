#!/bin/sh
# Runs every Go fuzz test in the server and desktop modules for FUZZTIME
# each (default 30s). Their seed inputs also run in `make test`.
# Usage: scripts/fuzz.sh [name-filter]   e.g. scripts/fuzz.sh Name
set -eu
time=${FUZZTIME:-30s}
filter=${1:-}
cd "$(dirname "$0")/.."
status=0
for module in server desktop; do
	tags=""
	[ "$module" = desktop ] && tags="-tags purego"
	# Each "func FuzzX(" in a _test.go file, as "dir target".
	grep -rEo '^func Fuzz[A-Za-z0-9_]+' --include='*_test.go' "$module" | sed -E 's#^([^:]*)/[^/]*:func #\1 #' | sort -u |
		while read -r dir target; do
			case "$target" in *"$filter"*) ;; *) continue ;; esac
			pkg="./${dir#"$module"/}"
			echo "== $module $pkg $target"
			(cd "$module" && go test $tags -run '^$' -fuzz "^$target\$" -fuzztime="$time" "$pkg") || exit 1
		done || status=1
done
exit $status
