# Carry-over from Predecessor Fold

Slices 0–4 and teen accounts are built. Only two unported references from the predecessor
repository (`github.com/grierj/fold`, commit `f69b436da63d962ac0802ecf6fe9ada09ec0f2d4`, MIT
licence, copyright Grier Johnson) remain relevant:

## 1. Copy / Adapt When Needed

| Path | What it is | When |
|---|---|---|
| `internal/images/` (`normalize.go`, `upload.go`, `imagetest/`) | Sniffs JPEG/PNG/GIF, bounds decode memory, strips EXIF/GPS metadata, re-encodes, limits concurrency | Pilot Hardening (optional church logo, R113) and optional cover photos later |
| `internal/rooms/` (`busy.go`, `suggest.go`) & `internal/policy/rooms.go` | Room busy checks and booking policy (SQLite rewrite needed; skip heavy suggestion ranker unless requested, R116) | Slice 6, only if requested by a church |

## 2. Read Only (Reference)

- `docs/plan/decisions.md` — full text of any carried `DEC-#` cited in `docs/SPEC.md` or `docs/DECISION-LOG.md`.
- `internal/push/` & `docs/plan/research/web-push.md` — reference if a church asks for web push (R2).
- `docs/plan/design/12-providers.md` — SMS registration rules if a church asks for SMS (R2).
