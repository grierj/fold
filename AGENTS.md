# AGENTS.md

Fold is a free, MITNC-1.0-licensed single-church app for small groups, events, RSVPs, and announcements. A church with 500 people and 6 staff is very large here. Keep a single writer, avoid distributed systems, and never relax security.

- **Privacy & security** Every read and write asks `internal/policy`. Hidden resources answer identically to missing ones (404). Public forms give one answer without revealing whether an address has an account. Never leak teen contact details to leaders.
- **Behavior** Follow the principle of least surprise. Keep actions, feedback, and recovery consistent across the site so people can predict how a new screen works from one they already know.
- **Wording** Plain, warm, second person ("Saved", "Updated"). Explain failures gently. Never tell users to close and reopen something. Display public names, never emails.
- **Decisions** Stop and ask before changing product rules, security policy, or church operations.
- **Checks** `make check` enforces architecture, CSP, partials, structural limits, and tests (`go test ./...`). Every behavior change needs a test that fails without it. Prefer testing what a person can do and see. Run `make e2e` for browser changes.
