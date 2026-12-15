#!/bin/sh
# The hosted demo: the made-up church from `make demo`, with mail kept in the
# outbox. Nothing here is used by a church's own server (docker compose).
# The database is a SQLite file the process owns. It is created on first start
# when app.db is missing, and left in place after that.
set -eu
cd "$(dirname "$0")/.."

PORT="${PORT:-8080}"
DATA_DIR="${DATA_DIR:-/tmp/fold-demo}"
export DATA_DIR
mkdir -p "$DATA_DIR"

# The host may name the public origin. A missing one means this computer,
# the same shape as `make demo`. Never take the origin from a request.
if [ -z "${SITE_URL:-}" ] && [ -n "${CURSOR_APP_URL:-}" ]; then
	SITE_URL=$CURSOR_APP_URL
fi

if [ -n "${SITE_URL:-}" ]; then
	export SITE_URL
	export FOLD_HOSTED_DEMO=1
	export LISTEN="0.0.0.0:${PORT}"
else
	export DEV=1
	export LISTEN="127.0.0.1:${PORT}"
	export SITE_URL="http://127.0.0.1:${PORT}"
fi

if [ ! -f "$DATA_DIR/app.db" ]; then
	if [ -x bin/demo ]; then
		bin/demo -data "$DATA_DIR"
	else
		go run ./cmd/demo -data "$DATA_DIR"
	fi
fi

if [ -x bin/fold ]; then
	exec bin/fold serve
fi
exec go run ./cmd/fold serve
