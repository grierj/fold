# Developer commands. Nothing here is needed to run a church's site.
TAILWIND_VERSION := 4.3.5
STATICCHECK := honnef.co/go/tools/cmd/staticcheck@v0.8.2
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.10.0
SQLC := github.com/sqlc-dev/sqlc/cmd/sqlc@v1.31.1
TW_OS := $(shell uname -s | sed 's/Linux/linux/;s/Darwin/macos/')
TW_ARCH := $(shell uname -m | sed 's/x86_64/x64/;s/aarch64/arm64/')
TW_FILE := tailwindcss-$(TW_OS)-$(TW_ARCH)

.PHONY: build test check css css-check sqlc sqlc-check dev demo demo-reset e2e image budgets

build:
	CGO_ENABLED=0 go build -trimpath -o bin/fold ./cmd/fold

test:
	go test ./...

# What CI runs before the browser gates.
check: css-check sqlc-check
	sh scripts/budgets.sh
	go vet ./...
	go run $(STATICCHECK) ./...
	go run $(GOVULNCHECK) ./...
	go test ./...

# The stylesheet, built by the Tailwind standalone binary: no Node. The
# download is checked against the release's published checksums.
bin/tailwindcss:
	mkdir -p bin
	curl -fsSL -o bin/$(TW_FILE) https://github.com/tailwindlabs/tailwindcss/releases/download/v$(TAILWIND_VERSION)/$(TW_FILE)
	curl -fsSL -o bin/tailwind-sums.txt https://github.com/tailwindlabs/tailwindcss/releases/download/v$(TAILWIND_VERSION)/sha256sums.txt
	cd bin && grep " ./$(TW_FILE)$$" tailwind-sums.txt | sed 's# ./# #' | sha256sum -c -
	mv bin/$(TW_FILE) bin/tailwindcss
	chmod +x bin/tailwindcss

css: bin/tailwindcss
	bin/tailwindcss -i web/css/app.css -o web/static/app.css --minify

# The committed stylesheet matches its source and the templates.
css-check: bin/tailwindcss
	bin/tailwindcss -i web/css/app.css -o bin/app.css --minify
	@cmp -s bin/app.css web/static/app.css || { echo "web/static/app.css is stale: run make css"; exit 1; }

# Regenerate the canonical SQLite schema snapshot and sqlc Go query packages.
sqlc:
	go run ./scripts/schemadump -out internal/db/schema.sql
	go run $(SQLC) generate

# The committed schema snapshot and generated queries match migrations/ and queries.sql.
sqlc-check:
	mkdir -p bin
	go run ./scripts/schemadump -out bin/schema.sql
	@cmp -s bin/schema.sql internal/db/schema.sql || { echo "internal/db/schema.sql is stale: run make sqlc"; exit 1; }
	go run $(SQLC) vet
	go run $(SQLC) diff

# A local site at http://localhost:8080 with mail kept at /dev/outbox.
dev: css
	DEV=1 DATA_DIR=data go run ./cmd/fold serve

# The same, filled with a made-up church on first run (cmd/demo).
demo: css
	test -f data-demo/app.db || go run ./cmd/demo -data data-demo
	DEV=1 DATA_DIR=data-demo go run ./cmd/fold serve

demo-reset:
	rm -rf data-demo

# The browser gates: accessibility, layout and contrast at 390 and 1280 px.
e2e: build
	cd e2e && npm ci && npx playwright test

image:
	docker build -t fold:dev .

# The budgets in AGENTS.md, counted by one script (R98).
budgets:
	@sh scripts/budgets.sh
