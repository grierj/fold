# Fold Product Specification

Current live product rules, organized by domain. Every clause here reflects the active rule after all amendments. For chronological history and Grier's exact words, see `docs/DECISION-LOG.md` (cited as `R#`, `P#`, or `DEC-#`). When this page and a ruled entry in `docs/DECISION-LOG.md` disagree, the latest ruled decision wins and this page is fixed.

---

## 1. Mission, Scale & Deployment

- **Product & brand:** **Fold** (`internal/brand`, R5, R25). MIT-licensed, one installation per church, no shared database, no billing, English only (DEC-10, DEC-13, DEC-139). Pages and emails lead with the church's name (and optional logo, R113) and say "Powered by Fold" at the foot.
- **Scale:** Built for small-to-medium churches ("500 people and 6 staff would be VERY LARGE"). Refuse multi-writer or multi-server machinery; never relax security.
- **Runtime:** Single static Go binary (`CGO_ENABLED=0`), SQLite single writer + read-only pool (R1), stdlib `html/template` (R114) + htmx + Tailwind standalone + Caddy reverse proxy for HTTPS (R9). Two containers total: `app` and `caddy`.
- **Pilot church:** Cloverdale Church of God, Boise, Idaho (`America/Boise`, R12, R18).

## 2. Accounts, Sign-In & Admins

- **Unique email login:** Normalized to lowercase; shared email = one account (DEC-23). No open signup (DEC-4): self-requests wait for admin approval; leader/admin invitations skip review; declined requests are deleted (R27).
- **Passwordless sign-in (R8, R26, R111):**
  - Emailed sign-in links are single-use, last 24 hours, and requesting a new one cancels the old.
  - Same-device one-click sign-in: opening the link in the browser that requested it signs in immediately (R26); any other browser/scanner sees a confirmation button.
  - The sign-in email also carries a **6-digit one-time code** (15-minute lifetime, 5-attempt lockout, tied to the same link row) for cross-device and in-app-browser sign-in (R111).
  - Sessions last 7 days, renew on visit (no audit row, R19), and signing out ends every session of the account.
  - Sign-in preserves a validated local `?next=` path; signed-out 404 pages offer a Sign in link without revealing whether a hidden page exists (R111).
- **Guests (R15, R35, R46–R50):** Sign in by link like anyone else, but may only see and manage their own RSVPs. Guest RSVPs count only after confirming the emailed link; until then name/email stay sealed on the link row. Guests are badged "Guest" on lists, appear on Admin People, and can be disabled.
- **Email changes (R81, R85, R86):** Members prove their current address, confirm the new address, and the old address receives a 7-day cancel/undo link; other sessions end. Admins can start an email change for a non-admin who lost their inbox (emails all admins, audited); admins recover lost inboxes via `fold change-email <old> <new>` on the server.
- **Administrators & 2FA (R73, R77, R84, R87–R90):** Admins make/remove other active adult admins (never the last). Admin pages require a TOTP authenticator app code once per browser every 30 days (with 10 printed recovery codes; 5 failures/15m lock for 15m, 20 failures/day lock for a day and email all admins). Another admin or `fold reset-second-factor` can reset it.
- **Disabling & erasure (R76, R82, R94–R97, P10):**
  - Sole leaders of active groups must name a successor before being disabled or erased. Disabled accounts hide memberships/answers and restore where seats allow on re-enable.
  - Members may delete their own account from their profile (confirmed by typing their name, fresh sign-in); admins may delete non-admins (one last email sent, R95). Self-erasure notifies nobody (R96, R116).
  - Erasure blanks the `people` row to a tombstone, clears every personal/child table, writes the UID to `erased.list` outside backups (re-erased on restore), and keeps announcements as "a former member" (R82). Nightly backups age out after 14 days (R97).
- **CSV Import (R74, R91–R93):** Admin uploads CSV (≤ 1 MB, ≤ 2,000 rows, read in memory, preview sealed for 1 hour), confirms adults, approves waiting requests and upgrades guests keeping RSVPs, directly adds listed groups, and sends one welcome email naming the groups.

## 3. Teens & Minor Safety (R106–R109)

- **Under 13:** No accounts (DEC-8); households and children arrive in Slice 5b.
- **Teens (13–17):** Apply via the account-request form verifying their inbox; an admin verifies the relationship to an active adult guardian (another admin must verify if the guardian is an admin, unless sole admin, DEC-79); the guardian gives or withdraws consent (R106).
- **Boundaries:** Teens cannot lead groups, host events, or be admins (DEC-18). Email invites and CSV imports are adult-only (R106). Group invitations to teens require both teen and admin agreement (R107).
- **Visibility:** Teen names follow normal roster/attendee visibility; managers see a "Teen" badge; leaders never see a teen's contact details (R108). Adults may hide their own contact details from group leaders on their profile (P5).
- **Restores:** Restoring a backup restores teen consent as recorded in that backup (R109).

## 4. Groups

- **Visibilities (R28):** `Public` (anyone), `Church only` (signed-in members), `Invite only` (members, invitees, admins — hidden like 404 everywhere else).
- **Lifecycle:** New groups wait for admin approval (fixed reason or "Other" note, R31), then move between `active` and `archived`. Admins may delete a group, notifying members (R29, R66).
- **Membership & leadership:** Adding a member by name is an invitation the person accepts; admins may directly add adults (R32, R107). Leaders find people by name only (no hiding from name search, R28). Leaving removes upcoming answers without rewriting history and allows rejoining; removal blocks rejoining and answering the group's events per account (R42, R50).
- **Narrowing visibility (R3):** Making a group or event more private removes nobody; confirmation lists newly affected people with a Remove button beside each.

## 5. Events, Dates, RSVPs & Calendar

- **Wall-clock truth (R33, R34, R37):** Events store local start time + IANA zone. Repeats: once, weekly, biweekly, or monthly (1st–4th or last weekday), generated 18 months ahead, capped at 2,000 dates. Skipped DST times shift forward and say so; doubled DST times use the first.
- **Single-date actions & overrides (P7, R40, R112):**
  - Managers may cancel or restore a date, or open one date wider than its series (never narrower; opening wider is audited and never leaks an invite-only group's identity).
  - Managers may edit a single date's **place, note, or same-day start/end time** on `/dates/{uid}/edit` (R112), preserving RSVPs and notifying Going/Maybe. Moving a series to another weekday still cancels old dates and creates new ones without carrying RSVPs (R40).
- **Church-wide events:** Admin-created with named adult hosts (DEC-7).
- **RSVPs, capacity & waitlist (R41, R43–R45, R49):** Going, Maybe, Can't go, Cancelled. Scope offered inline on series dates (Just this date, This and following, All future dates). Counts first; Can't go visible only to managers. Video links are plain links out, shown only to Going/Maybe and managers. Any freed seat promotes the next waiting person (except in the final 2 hours, R45).
- **Attendance (R75):** Managers take attendance from start to 1 week after (admins anytime): tap-to-save from Going/Maybe, add any member by name, count visitors with `−`/`+` (no visitor PII).
- **Calendar & feeds (R38, R39, R52):** Agenda (default), Week, Month; American dates ("Tue, Dec 8"); Google Maps search link for places; one-tap `webcal://`, Google Calendar, and QR personal ICS feed (revocable, Going=confirmed, Maybe=tentative, Can't go omitted).

## 6. Notices, Announcements, Reminders & Email

- **Bell + Email (R56, R59, R62, R64, R66):** Notices store kind + IDs and render on read through visibility policy (never containing emails/phones). Every bell notice emails under its switch (`group updates`, `event updates`, `admin notices`, plus `always sent` for safety/show-up-critical events, capped at 5 urgent/day).
- **Announcements (R54, R55, R61, R63):** Plain text with auto-linked http/https URLs; shown on group/event pages to current members/sign-ups and emailed (never to bell); preview + test-to-me + optional schedule up to 1 year ahead; leader/host cap of 5/day per audience; From `*author* via *church*`, Reply-To church address.
- **Reminders (R57, R58, R68):** Per-event (off, 2h, 1d default, 2d, 1w), once per date, to Going/Maybe (+ "still waiting" to waitlist), guests included, never to bell.
- **Postmark & SMTP (R60, R67, R69–R72, R103–R104):** Postmark default (transactional + broadcast streams, webhook for bounces/complaints/broadcast unsubscribes, mirrored in Fold); SMTP with mandatory TLS fallback. `fold clear-bounce <email>` on server prevents lockout.

## 7. Audit Log, Data Exports, Legal & Branding

- **Sealed audit log (R6, R7, R16, R17, R19, R20, R30, R79, R99, R100):** Hash-chained, append-only, written by the executor in the same transaction; keeps communication text (R30); skips upkeep (R19); monthly checkpoints emailed to admins and stored beside backups. No page views it. Opening requires fresh 2FA + office email, alerts all admins + office immediately, requires a second 30-day admin (or emails all active group leaders if sole admin; refused if no other active leader), and produces a single-download 24h export.
- **Exports (R80, R83):** Formula-safe CSV zips for own data (3/day) and church data (1/hour, emails all admins).
- **Legal pages (R78, R101):** Editable plain-text Privacy and Terms templates linked in every page and email footer.
- **Branding & Sharing (R105, R113):** Made geometric banners by default; admins may upload an optional church logo (re-encoded, EXIF-stripped) and select from 6 curated WCAG-AA accent palettes. Public Group and Date pages emit Open Graph tags (never emitted on non-public pages).
