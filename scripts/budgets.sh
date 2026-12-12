#!/bin/sh
set -eu
cd "$(dirname "$0")/.."

# A private index lets the diff include new files without staging anyone's work.
report_lines() (
    base=${BUDGET_BASE:-$(git merge-base HEAD origin/master 2>/dev/null || echo HEAD)}
    git rev-parse --verify --quiet "$base^{commit}" >/dev/null || return 1
    dir=$(mktemp -d) || return 1
    trap 'rm -rf "$dir"' EXIT
    export GIT_INDEX_FILE="$dir/index"
    git read-tree HEAD || return 1
    git add --intent-to-add -- . || return 1
    git diff --numstat --find-renames "$base" -- > "$dir/changes" || return 1
    awk -v base="$base" '
        $1 != "-" { added += $1; removed += $2 }
        END {
            printf "Lines since %s: +%d added, -%d removed (net %+d)\n", base, added, removed, added - removed
            if (added > removed)
                print "Please justify why the extra lines are necessary for this specific change."
        }
    ' "$dir/changes"
)

if git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    report_lines || echo "Line comparison unavailable. Check BUDGET_BASE and local history." >&2
else
    echo "Line comparison unavailable outside a Git checkout."
fi

# Distinct table names; the copy made to rebuild a table ("people_new") is
# not a table of its own.
tables=$(grep -hioE 'create table [a-z_]+' migrations/*.sql |
	awk '{print tolower($3)}' | grep -v '_new$' | sort -u | wc -l | tr -d ' ')

routes=$(grep -c 'mux.Handle' internal/app/routes.go)

# Direct third-party Go module dependencies in go.mod (non-indirect require lines).
deps=$(awk '
	/^require \(/ { inreq = 1; next }
	inreq && /^\)/ { inreq = 0; next }
	inreq && NF >= 2 && $0 !~ /\/\/ indirect/ { n++ }
	/^require [^(\s]/ && $0 !~ /\/\/ indirect/ { n++ }
	END { print n + 0 }
' go.mod)

# Containers a church runs (docker-compose.yml top-level services).
containers=$(awk '
	/^services:/ { insvc = 1; next }
	insvc && /^[^[:space:]]/ { insvc = 0 }
	insvc && /^  [a-zA-Z0-9_-]+:/ { n++ }
	END { print n + 0 }
' docker-compose.yml)

echo "Tables: $tables of 35"
echo "Routes: $routes of 200"
echo "Direct Go dependencies: $deps of 8"
echo "Containers: $containers of 2"

fail=0
if [ "$tables" -gt 35 ]; then
	echo "budget exceeded: tables ($tables > 35)" >&2
	fail=1
fi
if [ "$routes" -gt 200 ]; then
	echo "budget exceeded: routes ($routes > 200)" >&2
	fail=1
fi
if [ "$deps" -gt 8 ]; then
	echo "budget exceeded: direct Go dependencies ($deps > 8)" >&2
	fail=1
fi
if [ "$containers" -gt 2 ]; then
	echo "budget exceeded: containers ($containers > 2)" >&2
	fail=1
fi
exit "$fail"
