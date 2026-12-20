# Fold

[![License: MITNC-1.0](https://img.shields.io/badge/License-MITNC--1.0-red.svg)](https://github.com/the-shop/mitnc/blob/main/LICENSE)

**One warm, uncluttered home for your church's small groups, events, RSVPs, and announcements** — self-hosted on a tiny server you own, completely free, and licensed under [MITNC-1.0](LICENSE).

No per-member pricing. No "please make a Facebook account to see when Bible study meets." No giant church-management battleship when all you wanted was a reliable sailboat.

> **Quick links:**
> **[Install for your church (15 min)](docs/INSTALL.md)** ·
> **[Operations, backups & upgrades](docs/OPERATIONS.md)** ·
> **[Developing & local demo](#developing)** ·
> **[Spec & project docs](#project-docs)**

---

![Evening groups at Grace Community Church in Fold](docs/screenshots/group-search.png)

*Find a group that fits your week. Filter by day and time, then follow the same illustration from the directory to the group page.*

---

## What is Fold?

Fold is built for small-to-medium churches (think 30 to 500 people, run by real volunteers and a small staff) who want Meetup-style clarity with genuine church-admin care:

- **Members** find groups, browse the calendar, RSVP for one date or a whole series, subscribe on their phone, and actually hear when a meeting moves.
- **Group leaders & hosts** schedule recurring events, tweak a single night's room or time without wiping RSVPs, manage waitlists, take tap-to-save attendance, and email their people.
- **Volunteer admins** approve new accounts and groups, import a starter roster from CSV, handle bouncing emails, and sleep soundly knowing nightly backups and HTTPS run themselves.

And just as importantly, what Fold is **not**: it is not an all-in-one ChMS. There is no giving, accounting, check-in kiosk software, worship planning, or drag-and-drop website builder. By keeping the scope focused, everything Fold *does* stays fast, readable, and easy for a volunteer to run on a Sunday afternoon.

---

![Game night invitation with a saved Maybe, waitlist and live headcount in Fold](docs/screenshots/invitation.png)

*One invitation brings together what to expect, when and where to meet, your RSVP and what happens if a seat opens.*

---

## Why Fold stands out

Lots of tools can slap dates on a calendar. Fold sweats the details that usually trip churches up:

- **Free, MITNC-1.0-licensed, and 100% yours.** Zero per-seat fees, zero feature paywalls, zero ads or third-party trackers. Run one private installation for your church on a $5/month, 1 GB VPS — your congregation's data never sits in a vendor's shared database.
- **No passwords to forget (or reuse).** Everyone signs in with a single-use emailed magic link — one click if opened in the same browser, *plus* a 6-digit code in the same email for switching devices or finicky in-app mail browsers. Admin pages add TOTP authenticator 2FA with recovery codes.
- **Real care for teens, privacy, and trust.** Teens (13–17) have dedicated onboarding with admin-verified adult guardian consent, and leaders never see a teen's contact details. Only administrators can see other people’s email addresses. Leaders can message individual members through Fold, with a copy to a teen’s guardian and the message saved in the sealed audit log. Invite-only groups vanish like 404s to outsiders, and deleting an account truly erases personal data (even across backup restores).
- **A sealed, tamper-evident audit log — with accountability built in.** Every user action is hash-chained in SQLite with monthly checkpoints. Nobody can casually snoop through it: opening an audit export requires fresh 2FA, immediately notifies every admin and the church office, and requires a second admin to approve (or notifies all active group leaders if there is only one admin).
- **Wall-clock scheduling that survives Daylight Saving Time.** Recurring events store local wall-clock time plus your church's IANA time zone — so Tuesday 6:30 am Bible study stays at 6:30 am after "spring forward," and overriding one date's room, note, or time preserves every RSVP and notifies everyone who said Going or Maybe.
- **Built like a Swiss watch, not a Rube Goldberg machine.** One static Go binary (`CGO_ENABLED=0`), embedded SQLite (single writer, no separate database server to manage), just **2 direct Go dependencies**, and **2 Docker containers** total (`app` + `caddy` for automatic HTTPS). Server-rendered HTML + htmx, strict Content Security Policy, and automated accessibility and contrast checks on desktop and mobile.
- **Your church's brand, front and center.** Upload your church logo (automatically re-encoded and EXIF-stripped) and pick from 6 curated WCAG-AA color palettes across pages and emails. Fold quietly signs its name in the footer.

---

## Key features at a glance

| Area | What's in the box |
|---|---|
| **Groups** | `Public`, `Church only`, and `Invite only` visibility · admin approval workflow · co-leaders · day/time search filters · safe visibility-narrowing review |
| **Events & Calendar** | One-off, weekly, biweekly, and monthly repeats · single-date place/time/note overrides · church-wide events · Agenda, Week, and Month views · personal revocable `webcal://`, Google Calendar, and QR ICS feeds |
| **RSVPs & Attendance** | Going / Maybe / Can't go (single date, this & following, or all future) · seat caps with automatic waitlist promotion · email-confirmed guest RSVPs · tap-to-save attendance with anonymous visitor counts |
| **Announcements & Email** | Plain-text group & event announcements with preview, test-to-me, and scheduling up to a year ahead · per-event reminders · per-category email controls · Postmark transactional/broadcast streams + bounce webhooks (with TLS SMTP fallback) |
| **People & Admin** | Admin-approved signups & direct invites · CSV roster import with preview · teen accounts with guardian consent · self-service & admin data exports (formula-safe CSV zips) · editable Privacy & Terms pages · nightly 3 am backups |

---

## Installing & running for your church

Ready to spin Fold up for your congregation? You only need a small Linux VPS with Docker (1 GB RAM is plenty), a domain or subdomain (like `groups.yourchurch.org`), and a Postmark or TLS SMTP mail account.

- **[Installation guide (`docs/INSTALL.md`)](docs/INSTALL.md)** — step-by-step setup in ~15 minutes with Docker Compose and automatic HTTPS via Caddy.
- **[Operations guide (`docs/OPERATIONS.md`)](docs/OPERATIONS.md)** — nightly backups, restoring onto a new server, upgrades, bounce recovery, and day-to-day maintenance.

---

## Developing

Want to poke around the code, try Fold locally, or contribute? You only need **Go 1.27** (plus Node 22.13 or later for the Playwright tests).

```sh
# Run a local site filled with a made-up church ("Grace Community Church")
# at http://localhost:8080, with all emails captured at /dev/outbox:
make demo
```

Handy commands:

- `make dev` — run a blank local site at `http://localhost:8080` with mail captured at `/dev/outbox`.
- `make demo` — run the local site pre-populated with a realistic demo church (built on first run); `make demo-reset` wipes it clean.
- `go run ./cmd/demo -code` — print the current TOTP authenticator code for the demo admins' pages.
- `make check` — run the stylesheet check, project budgets, `go vet`, `staticcheck`, `govulncheck`, and the full Go test suite.
- `make e2e` — run the Playwright browser gates (accessibility, layout, and contrast at 390 px and 1280 px; needs Node, developer tooling only).
- `make budgets` — check tables, routes, direct Go dependencies and containers. Line changes are advisory. The comparison includes uncommitted and new files since the branch split from `origin/master` (or `HEAD` without that remote). Use `BUDGET_BASE=<commit> make budgets` to choose a base.

---

## Project docs

- **[Design guide](DESIGN.md)** — typography, spacing, color, feedback and examples for new screens.
- **[Behavior and testing](docs/BEHAVIOR.md)** — how to verify changes across pages, mail, and background jobs.
- **[UI review and interactive design study](docs/UI-REVIEW.md)** — design direction, findings and priorities for invitations, discovery and member and leader workflows.
- **[`AGENTS.md`](AGENTS.md)** — minimal contributor & agent judgment guidelines (architecture, CSP, partials, and budget invariants are enforced directly in tests and `make check`).
- **[`docs/INSTALL.md`](docs/INSTALL.md)** — church server installation guide.
- **[`docs/OPERATIONS.md`](docs/OPERATIONS.md)** — backups, restores, upgrades, and day-to-day maintenance.
- **[`docs/FIRST-CHURCH-CHECKS.md`](docs/FIRST-CHURCH-CHECKS.md)** — manual real-device and real-inbox pilot checks.

## License

MIT + NO CLAUDE License (`MITNC-1.0`) — see [`LICENSE`](LICENSE). Give it away, host it yourself, and bless your church with it.
