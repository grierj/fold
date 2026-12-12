# Behavior across the site

Follow the principle of least surprise. When adding an action, find the same action on another page. Check who can use it, what the user sees after saving, and how they can recover if it fails. A form submitted without JavaScript and a live update should leave the same saved state.

## Where mistakes cross boundaries

- **Visibility.** Filter before counting, sorting into pages or choosing the next meeting. A private meeting can leak through a public group's next date. Check the directory, calendar, feeds, notices and email alongside the detail page. [Calendar tests](../internal/events/calendar_test.go) compare the SQL results with policy.
- **Accounts.** A public form can reveal membership through a different error, redirect or delay. Compare the responses for known and unknown addresses. [Sign-in tests](../internal/app/setup_signin_test.go) also cover mail scanners opening a link in a different browser.
- **Teen privacy.** Test the same person as seen by a leader, a guardian and an administrator. Check invitations, search, exports and notices as well as the roster. [Invitation tests](../internal/app/teen_invitations_test.go) cover a change of authority while consent is pending.
- **Time.** Repeat a meeting by its local date and time in the event's zone. Adding 168 hours can move next week's meeting by an hour. Display it in the viewer's zone. Check both a missing and a repeated hour in the [clock tests](../internal/events/clock_test.go).
- **Writes.** Load the actor inside the transaction. Finish reading the whole set of affected rows before making changes. Keep the audit entry and queued work in the same transaction. The [executor tests](../internal/write/executor_test.go) cover failed writes and stale authority.
- **Delayed work.** Someone can leave a group between scheduling an announcement and delivery. Check access again when sending. If a provider accepted a message, report a subsequent bookkeeping failure without resending the message. See the [announcement](../internal/app/announce_test.go) and [reminder](../internal/app/remind_test.go) tests.
- **Recovery.** The [maintenance tests](../internal/server/maintenance_test.go) check that requests, queued work and background jobs finish before a restore. The [browser tests](../e2e/backups.spec.ts) cover both a damaged backup and a successful restore. Keep a usable source backup, check the audit chain and replay the external erasure list before replacing the database. Review [operations](OPERATIONS.md) for the effects of restoring older account and consent data.

## Running one workflow

Run `make check` for the Go suite and repository checks. Use the fake clock and disposable database in `internal/testenv` for time boundaries and transaction failures.

For browser work, install the browsers once with `cd e2e && npm ci && npx playwright install chromium webkit`. From the repository root, `make e2e` builds the real binary and runs the Chromium suite. To run one workflow after building, use `cd e2e && npx playwright test attendance.spec.ts`. The WebKit smoke test is `npx playwright test compat.spec.ts backups.spec.ts --browser=webkit` from the same directory.

Each browser test has its own temporary site and development outbox. Setup starts empty. Other workflows seed a stopped database and sign in through the site. Wait for a visible result or a completed request before asserting what changed.
