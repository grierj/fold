# Security findings written down and not fixed

AGENTS.md: each security finding is scored for likelihood and severity, 1 to 10 each. A
product of 4 or less is recorded here instead of fixed. Re-score an entry when the code
around it changes. Setup connecting to the mail server the installer types is ruled
behaviour (`docs/DECISIONS.md` R22), not a finding.

| Date | Finding | Likelihood | Severity | Product | Why it stays |
|---|---|---|---|---|---|
| 2026-11-26 | One person can cancel another's sign-in link by asking for a new link to their address (asking for a new link cancels the old one, R8). | 2 | 2 | 4 | Each client may ask for a given address 3 times an hour. The address's own cap (6 an hour, 20 a day) can only be used up by someone sending from several networks. Sessions last a week, so the owner is rarely waiting on a link. |
| 2026-11-26 | Rate-limit counters live in memory, so restarting the server resets them. | 1 | 2 | 2 | Only someone who can restart the server can reset them, and that person needs no limit. Decided in `internal/ratelimit` (docs/HAZARDS.md section 9). |
| 2026-11-27 | A full rate limiter (100,000 keys) drops a random key to admit a new one, so someone churning through that many networks could reset an address's counter early and send it a few more sign-in emails. | 1 | 3 | 3 | Refusing new keys instead would let the same person shut every member out of sign-in for a day, which is worse. Each reset costs about 100,000 fresh networks and buys only a handful of emails. |
| 2026-11-27 | A request-received email that fails, then is retried after its request was declined and a new request took the same row number, goes to the new person. | 2 | 1 | 2 | It is a duplicate generic email ("we got your request") to someone who did just ask; nothing of the declined person is in it. |
| 2026-11-27 | The event form expands the series for its daylight-saving warning before the per-person event limits are spent, so a leader past their limit still costs the server one expansion per submit. | 1 | 2 | 2 | The field and start-date checks bound one expansion to about 130 dates, microseconds of work; only a signed-in leader of an active group reaches the form. |
| 2026-11-27 | Someone who already holds a calendar feed link can use up its 60 reads an hour, so the owner's calendar app is refused for up to an hour. | 1 | 2 | 2 | Holding the link already lets them read the calendar, which is worse; the owner makes a new link from their profile, which ends the old one and its counter. |
| 2026-11-28 | Someone who holds an unsubscribe link can use up its 20 uses an hour, so its owner's one-click in that hour is answered as usual and changes nothing. | 1 | 1 | 1 | Holding the link already lets them turn that kind of email off, which is all the owner was doing; the owner can also turn it off on the Email settings page. |
| 2026-11-28 | A one-click POST with a working link writes, and one with a dead link does not, so the time it takes hints whether a link works. | 1 | 1 | 1 | Links are 256 random bits, so nobody can guess one to test; only someone already holding a link learns anything, about that link. |
| 2026-11-28 | More than 300 unsubscribe one-clicks an hour from one mail provider's address are answered as usual and change nothing. | 1 | 2 | 2 | It needs hundreds of members of one church on one provider unsubscribing in the same hour. Opens of the page are counted apart, so mail scanners never use it up. |
