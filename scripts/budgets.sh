#!/bin/sh
# The budgets in AGENTS.md, counted the one way (R98). Run from the repo root,
# or through `make budgets`.
set -eu
cd "$(dirname "$0")/.."

# The counter must give the known answer for its samples (5 code lines of Go,
# 3 of template), or every number below is wrong.
sample=$(awk -f scripts/loc.awk scripts/testdata/sample.go scripts/testdata/sample.html)
if [ "$sample" != 8 ]; then
	echo "scripts/loc.awk counts $sample code lines in its samples, not 8" >&2
	exit 1
fi

# Code lines of Go and templates: not blank, not comments, not tests, not the
# browser tests (e2e) and not the demo builder (cmd/demo).
lines=$(find . \( -path ./e2e -o -path ./cmd/demo -o -path ./scripts -o -path ./.git \) -prune -o \
	\( -name '*.go' -o -name '*.html' \) ! -name '*_test.go' -print |
	LC_ALL=C sort | xargs awk -f scripts/loc.awk)

# Distinct table names; the copy made to rebuild a table ("people_new") is
# not a table of its own.
tables=$(grep -hioE 'create table [a-z_]+' migrations/*.sql |
	awk '{print tolower($3)}' | grep -v '_new$' | sort -u | wc -l | tr -d ' ')

routes=$(grep -c 'mux.Handle' internal/app/routes.go)

echo "Go and templates, code lines: $lines of 35000"
echo "Tables: $tables of 35"
echo "Routes: $routes of 200"
