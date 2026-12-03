# Plan

What is built, what is active now, and what comes next. Current product rules live in
`docs/SPEC.md` and historical decisions in `docs/DECISION-LOG.md`. Completed Slice 0–4 checklists
and the Slice 2 budget measurement are archived in `docs/archive/PLAN-SLICES-0-4.md`.

## Status

The only place status is kept. Update the row in the pull request that changes it.

| Slice | What | Status |
|---|---|---|
| 0 | Foundation, SQLite, write executor, audit log, setup, backups, gates | Done (`v0.2.0`) |
| 1 | People, groups, approvals, notices | Done (`v0.3.0`) |
| 2 | Events, dates, RSVP, waitlist, guests, calendar, ICS feeds | Done (`v0.4.0`) |
| 3 | Announcements, reminders, email choices, Postmark webhooks | Done (`v0.5.0`) |
| 4 | Import, attendance, 2FA, erasure, exports, audit requests, legal pages | Built (`v0.6.x`); live-church human checks in `docs/FIRST-CHURCH-CHECKS.md` |
| 5a | Teen accounts & guardian consent (R106–R109) | Done (`v0.7.0`) |
| **Pilot Hardening** | **Compatibility, sign-in ergonomics, single-date overrides, job priority, church branding, template hardening (R110–R116)** | **Done** |
| **Pilot Launch** | **Cloverdale Church of God goes live** (`docs/FIRST-CHURCH-CHECKS.md`) | **Next gate** |
| 5b | Event sign-up slots (potlucks, volunteers, setup) (R116) | Waits for pilot |
| 5c | Households, children as RSVP subjects, childcare counts | Waits for pilot |
| 6 | Lightweight rooms (room picker, conflict warning, by-room view) (R116) | Only if requested by a church |
| 7 on | Chosen by the pilot church | |

## Completed Milestone: Pilot Hardening (Before Cloverdale Launch)

1. **Docs & agent rules (R110):** Split `docs/SPEC.md` + `docs/DECISION-LOG.md`, slim `docs/PLAN.md`, advisory LOC tracking with hard ceilings on tables/routes/deps/test-time, 3-tier security triage, progressive-enhancement JS rule.
2. **Reliability, test speed & visibility parity:** Fixed `control.sock` 108-byte Unix socket path bug, drained `accounts.Queue` on graceful shutdown, cached templates & pre-migrated SQLite DB in `testenv` (~3× faster `go test ./...`), added SQL-vs-Policy visibility parity test.
3. **Browser compatibility & UX safety:** Added `dialog.js` fallback for `commandfor` (iOS 17/18 Safari) + `.menu-panel` CSS fallback + Playwright WebKit smoke job, `dirty.js` unsaved-edit warning (DEC-98), attendance visitor delta fix, auto-derived monthly repeat week, Open Graph meta tags on Public pages only.
4. **Seamless sign-in & mobile admin (R111):** Added 6-digit email sign-in code alongside magic link (keeping R26 one-click same-device sign-in untouched) with atomic 5-try lockout and approval-email codes, `?next=` preservation across sign-in, warm signed-out 404, mobile Admin header link + Admin pending-counts badges.
5. **Single-date overrides (R112):** Added `/dates/{uid}/edit` for one date's place, note, or same-day start/end time, keeping RSVPs, updating calendar/ICS/reminders, and notifying Going/Maybe.
6. **Job runner priority lanes:** Added priority ordering (`auth > notices > bulk`) + bounded 4-worker pool with reserved auth lane so bulk announcements never stall interactive sign-in links.
7. **Church branding (R113):** Built pure-stdlib `internal/images/` pipeline for optional church logo in header (re-encoded PNG, EXIF-stripped, dimension-bomb bounded, stored in SQLite so backups include it) + 6 curated WCAG-AA palettes across HTML and emails, keeping sharp defaults when unconfigured.
8. **Template hardening & rate-limit consolidation (R114):** Removed untyped `dict` template helper in favor of typed helpers, added static AST template integrity verification test, and consolidated rate limiters into `internal/app/limits.go`.

## Post-Pilot Gate

**No new feature slice starts until Cloverdale Church of God is live** and real-world checks in
`docs/FIRST-CHURCH-CHECKS.md` are recorded. After launch, record what the church asked for, what
confused them, and what they never used below—that list drives everything after Slice 5b/5c.

## What We Learn (Pilot Notes)

*(To be filled in after Cloverdale goes live.)*
