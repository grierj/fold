# AGENTS.md

Fold is a free, MIT-licensed single-church app for small groups, events, RSVPs, and announcements (500 people / 6 staff is very large; refuse distributed/multi-writer complexity, never relax security).

- **Privacy & security:** Every read and write asks `internal/policy`. Hidden resources answer identically to missing ones (404). Public forms give one answer without revealing whether an address has an account. Never leak teen contact details to leaders.
- **Wording:** Plain, warm, second person ("Saved", "Updated"). Explain failures gently. Never tell users to close and reopen something. Display public names, never emails.
- **Decisions:** Stop and ask before changing product rules, security policy, or church operations.
- **Checks:** `make check` enforces architecture, CSP, partials, budgets, and tests (`go test ./...`). Every behavior change needs a test that fails without it.
