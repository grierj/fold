# Fold: groups and events for a church

One place for a church's small groups, events, RSVPs
and announcements, run by the church on its own small server. Free, MIT-licensed.

- Installing: `docs/INSTALL.md`
- Running it (backups, restore, upgrades): `docs/OPERATIONS.md`
- How the project works: `AGENTS.md`, then `docs/PLAN.md` and `docs/DECISIONS.md`

## Developing

Go 1.27. `make dev` runs a local site at http://localhost:8080 with mail kept at
`/dev/outbox`. `make demo` runs the same site filled with a made-up church, built on first run;
`make demo-reset` deletes it. Its admins' pages ask for an authenticator code:
`go run ./cmd/demo -code` prints the current one. `make check` runs vet, staticcheck, govulncheck, the tests and
the stylesheet check; `make e2e` runs the browser gates (needs Node, for developer tooling only).
