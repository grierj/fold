# AGENTS.md

The product is **Fold** (`docs/SPEC.md`, R5, R25). The name lives in one constant,
`internal/brand`, and nowhere else. Pages and emails lead with the church's own name (and optional
logo, R113) and say "Powered by Fold" at the foot.

This page is the mission and the way of working. Keep it under 200 lines. Companions:

| File | What it holds |
|---|---|
| `docs/SPEC.md` | Current live product rules, by domain (read this first for any feature area) |
| `docs/PLAN.md` | Status table, active milestone, and post-pilot build order |
| `docs/HAZARDS.md` | Mistakes the predecessor project made or caught, so this one does not repeat them |
| `docs/DECISION-LOG.md` | Append-only chronological record of Grier's ruled decisions (R1–R116+) |
| `docs/CARRYOVER.md` | Remaining reference items from the predecessor repository |

When this page and a ruled decision in `docs/DECISION-LOG.md` disagree, the latest ruled decision wins.

## What this is

One place for a church's small groups, events, RSVPs and group announcements. A member finds a
group, sees what is coming up and says whether they will be there. A leader schedules, sees who is
coming, takes attendance and writes to their people. A volunteer admin approves new accounts and
new groups and keeps the site running.

- Free, MIT-licensed, given away. One installation serves one church on a small VPS (app + Caddy).
- Familiar on purpose (Meetup clarity + church-admin care). Careful with children, teens and contact details.
- Not a church management system: no giving, accounting, check-in kiosks, worship planning, website builder, or translations.

## Who it is for, and how big

Grier: *"A church with 500 people and 6 staff members would be considered VERY LARGE for this software."*
Use that to refuse multi-writer, multi-server, or proof-management machinery. **It never excuses a security finding.**

## The four structural choices

1. **One writer.** Single SQLite file. One process writes, one write at a time. No lock orders or writer races.
2. **One program that renders pages.** Server-rendered `html/template` (R114) + htmx fragment swaps. No JSON API or SPA. Progressive-enhancement vanilla JS is welcome as small (<50-line), zero-build, strict-CSP files when it fixes browser compatibility, prevents data loss, or removes awkward UI friction (R110).
3. **Personal data in one place.** Names, emails, phones and birth dates live in `people` and explicitly tagged columns. Everything else stores an ID.
4. **A church before more depth.** Cloverdale Church of God goes live before post-pilot slices start.

## How the code is shaped

- **Go, one static binary**, `CGO_ENABLED=0`. Stdlib router, hand-written SQL, embedded templates.
- **One door for writes.** Every change is a named `write.Command` run by `write.Executor`: begin write, load actor fresh, ask policy, apply, append sealed audit row + notices + jobs in the same transaction, commit.
- **One read per page.** One read-only (`query_only`) transaction loads facts, asks policy, builds the view, renders.
- **Pure permissions in `internal/policy`**, with table tests. SQL list filters are verified against `internal/policy` by automated parity tests.
- **Wall-clock truth for events.** Store local start time + IANA zone; expand ahead.
- **Notices store kind + IDs**, worded on read through visibility policy.
- **Background work is rows in `jobs`**, priority-ordered (`auth > notices > bulk`) with no network calls inside a write transaction. Handlers must be idempotent.
- **Package & file hygiene.** Keep packages focused (<3,000 LOC) and files readable (<500 LOC). Never compress lines or sacrifice readability to game a line counter (R110).

## Security comes first

Grier: *"security is of primary concern."* Every change is judged against these rules:

- **Escape everything.** All output through `html/template`; user text is never marked safe HTML.
- **Strict CSP.** No inline script or style, no `eval`, nothing loaded from another site.
- **Only POST changes state** (except same-device one-click email links, R26), with CSRF token. The only CSRF-exempt POSTs are RFC 8058 one-click unsubscribe and the Postmark webhook, each authenticated by its own secret.
- **Links and codes are secrets.** Random, stored hashed, never logged. Sign-in links/codes are single-use (24h link, 15m 6-digit code, R8, R111). Standing links are narrow and revocable.
- **Every read and write asks policy.** Hidden resources answer identically to missing ones (signed-out 404s may offer a generic Sign in link, R111).
- **Public forms give one answer.** Never reveal whether an address has an account; rate limits answer with the usual success message.
- **Limit every input** (length, count, body size, rate) before expensive work.
- **Uploads are images only** (sniffed, decode-bounded, EXIF-stripped, re-encoded, server-named), except in-memory CSV import (R91).
- **Never fetch user-supplied URLs**, except the mail server named at setup (R22).
- **Sealed audit log** written by the executor for user actions (upkeep skipped, R19), chained, never edited or browsed; opened only by the announced request (R6).
- **Secrets encrypted at rest**, never sent back to the browser.

## Budgets

Hard ceilings fail `make budgets` / `make check`. LOC is tracked and reported per PR as an advisory metric, never a reason to golf code (R110).

| Budget | Limit | Enforcement | How to measure |
|---|---|---|---|
| Tables | ≤ 35 (R13) | Hard ceiling | `make budgets` |
| Routes | ≤ 200 (R13) | Hard ceiling | `make budgets` (`internal/app/routes.go`) |
| Direct Go dependencies | ≤ 8 (R110) | Hard ceiling | `make budgets` (`go.mod`) |
| Whole test suite | ≤ 3 min, no containers | Hard ceiling | `time go test ./...` |
| Containers a church runs | 2 (`app` + `caddy`) | Hard ceiling | `docker-compose.yml` |
| Go & template code lines | Tracked (R110) | Reported, no hard fail | `make budgets` (`scripts/budgets.sh`) |

## Build order

`docs/PLAN.md` holds the status table and wins on order. Summary:

- **Done:** Slices 0–4 + Slice 5a (Teen accounts, `v0.7.0`).
- **Active:** Pilot Hardening (compatibility, sign-in code, single-date overrides, job priority, church branding, modularization) → **Cloverdale Pilot Launch**.
- **Post-pilot:** Event Sign-Up Slots → Households & Childcare (Slice 5b) → Lightweight Rooms (only if requested) → Pilot-driven features (R116).

## How to work

- **Read first:** this page, the relevant section of `docs/SPEC.md`, and `docs/HAZARDS.md`.
- **Small slices, one PR / commit each:** migration first, then command + policy + tests, then page + browser checks. Every behavior change has a test that fails without it.
- **Security-first cross-model review (R4, R110):** Non-trivial behavioral, security, and architectural changes get one review pass from a different model (pure copy, doc, or minor CSS tweaks may skip it). Follow every new input from request to storage to every rendered surface.
- **3-tier security triage (R110):**
  1. **Fix before merge:** Any real exploit, visibility/privacy leak, auth bypass, or minor-safety gap.
  2. **Accepted product tradeoff:** Genuine product-vs-security tensions decided by Grier and recorded in `docs/ignored-security-issues.md`.
  3. **Don't clutter the ledger** with theoretical microsecond side-channels on 256-bit tokens or root-compromise scenarios.
- **Browser gates:** Run accessibility, layout, and contrast gates at 390/1280 px (Chromium + WebKit smoke pass).
- **Decisions are Grier's.** Stop and ask before changing product rules, security policy, or church ops; record answers in `docs/DECISION-LOG.md` and update `docs/SPEC.md`.
- **Comments say only what the code cannot:** the constraint, the decision, or the hazard.

## Wording

Plain, warm, second person. Say "Saved" and "Updated". When something fails, say so gently ("could not be saved") and explain what happened. Never tell a person to close and reopen something. Render people by public name, never email.
