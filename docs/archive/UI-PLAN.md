# UI beautification plan — warm parish hall

**Status: implemented in the working tree, 2026-11-29** (steps 1–6, uncommitted for
review). One deviation learned from screenshots: the date page answer is a prominent
in-flow card, not a sticky bar — sticky covered its own heading while scrolling.
Record the settled choices as ruled decisions when this lands.

Saved 2026-11-29 from the planning session, so work can resume if the session is lost.
Implementation order is the Steps section. Product rules still live in `docs/DECISIONS.md`;
if this file and a ruled decision disagree, the decision wins. Colour, scope and imagery
choices below were settled with Grier in the session and should be recorded as ruled
decisions when the first implementation PR lands.

## Goal

Make Fold feel like a warm parish hall: calm and trustworthy for mixed ages and volunteer
leaders, with Meetup-clear structure, recomposed pages, and made banners instead of photos.
Keep the architecture that already works — server-rendered Go, Tailwind standalone, htmx,
one partial per control — and spend the effort on hierarchy, warmth, and the three journeys
that matter: find a group, answer a date, see what is coming up.

Settled with Grier in the session: (1) warm parish hall over quiet minimal or playful
expressive, (2) recompose pages over polish-only or structural rethink, (3) made banners
with no photos over curated covers or uploads, (4) violet family retained and warmed
toward plum, exact shades proved in the gallery — the current hex values are not a
requirement.

Colour recommendation (UI owner): keep the violet family, do not keep the exact current
shades frozen. Evolve Fold Violet (`#7f47c7`) warmer and deeper toward plum in step 1,
proved in the gallery against the contrast gates, with the app icon updated to match.
Rationale: violet is ownable against blue church software and the reference set; current
violet reads bright/cold/generic-SaaS against warm stone; blue imitates Church Center,
green collides with success, terracotta fails AA as text and sits near danger, black is
Luma minimalism already rejected. Liturgical associations stay quiet: no seasonal or
per-church recolouring. Reverting is token-only because templates use semantic roles.

## What Fold looks like today

- Tokens live in `web/css/app.css`: Fold Violet (`#7f47c7`, hover `#6938a7`, active
  `#522c83`) on warm stone, semantic roles only (`primary`, `surface`, `danger`…),
  Inter self-hosted, page 72rem / reading 48rem / form 36rem. The role system stays;
  the violet shades evolve.
- Shell lives in `web/templates/base.html`: white header, text-link nav, phone bottom
  tab bar (DEC-62), "Powered by Fold" footer with the church name leading (R25,
  `internal/brand/brand.go`).
- Every control is one partial in `web/templates/partials/controls.html` built from Go
  values in `internal/app/ui.go`, shown in `web/templates/pages/gallery.html` (P18, R10).
  A test refuses raw controls elsewhere.
- 60 page templates, 57 on the narrow measure. Home, Groups, Group, Event, Date and
  Calendar are plain text rows (`grouprow`, `daterow`, `calrow`).
- No cover, image or avatar field exists: `groups` and `events` hold `name`/`title`,
  `about`, `visibility` only. Five empty-state illustrations ship.
- Hard limits: strict CSP with no inline script or style (`internal/httpx/httpx.go`);
  htmx with evaluation off; budgets 27,290 of 35,000 code lines, 26 of 35 tables,
  150 of 200 routes at planning time; browser gates in `e2e/gates.ts` at 390/1280 px
  (axe WCAG AA, no sideways scroll, 44 px targets, zero CSP violations); status never
  by colour alone (DEC-60); labels above fields (DEC-65); one primary action (DEC-63).

Diagnosis: accessible and honest, but flat. Borrow jobs from references, not looks:
Meetup dated cards for scanning; Heylo "belonging before the event" via who is coming;
Luma single-event effortlessness for answering; Church Center church-first trust;
Partiful "one link" RSVP as hero. Do not borrow photos, feeds, chat, payments or
discovery marketplaces.

## Success Criteria

- A first-time visitor can tell within five seconds whose site this is (the church),
  what meets soon, and how to join or sign in — without reading a paragraph.
- A member on a phone can answer Going / Maybe / Can't go from the date page in one
  thumb reach, see who else is coming in friendly words, and undo by answering again
  (behaviour unchanged, presentation only).
- Every group and event is recognisable at a glance in lists, calendar, email and Home
  by its made banner and date medallion, with zero uploads, zero new personal data,
  and zero leader homework.
- No regression: same routes, same commands, same policy, same wording rules;
  `make check`, `go test ./...`, `make budgets` and the e2e gates pass; gallery
  screenshots reviewed at both widths.
- One system: one banner component, one card, one date medallion, one avatar — each a
  single partial, each in the gallery in every state.

## Approach

Evolve tokens, recompose pages, add four components. Nothing else.

1. **Violet warmed to plum, roles unchanged.** Change only violet scale values and icon
   fills; warm the page ground slightly; add banner hues as decoration, never status.
   Keep Inter; hierarchy via size/weight/spacing. Light only stays. No seasonal or
   per-church recolouring.
2. **Made banners, derived not stored.** Banner derived deterministically from the
   existing UID in Go: quiet geometric patterns (quilt, arch, rays) in one warm hue,
   rendered as CSS classes plus shipped SVG pattern files for CSP compatibility.
   No migration, table, route or user text. Church-wide events use plum treatment.
3. **Four new partials, gallery-first.** `banner`, `datemedal`, `people` (initial
   avatars + counts-first, DEC-63/64), and card compositions (`groupcard`, `datecard`)
   replacing `grouprow`/`daterow`/`calrow` presentations. Existing controls keep
   contracts; only dress changes.
4. **Page recompositions, same data.** Home as hallway noticeboard; Groups as "find a
   group that fits your week"; Group/Event banner heroes; Date answer-first (sticky
   bar on phones inside the existing `#answer` htmx swap); Calendar Agenda grouped by
   Today / Tomorrow / This Sunday / Next week in words.
5. **Email and print follow.** Mail layout adopts plum/banners as table-safe HTML;
   attendance/roster get a clean print sheet.

Rejected: hue change away from violet; component framework/theme (R10); uploaded or
curated photos; discovery feed/marketplace; new routes/nav names for modernity.

Assumptions: plum-violet for every church (per-church accent/logo designed for, not
built); church name leads (R25); Sunday-start weeks; no new JavaScript files.

## Steps

One pull request each. None need the database. Gallery before pages.

1. **Foundations and gallery.** Plum scale (current vs plum decision screenshot),
   banner hues, card/medallion/avatar/hero tokens in `web/css/app.css`; pattern SVGs;
   icon fills; four partials + Go values in `internal/app/ui.go`; gallery shows every
   pattern × hue, medallion states, people stacks, card variants. No page changes.
2. **Shell and Home.** Header/tab bar/footer in `web/templates/base.html`; Home
   recomposed to greeting + Coming up date cards + Your groups group cards.
3. **Find and join a group.** Groups finder (chips over existing GET filters, group
   cards) and Group page (banner hero, people summary, date cards, Join primary).
4. **Event and date, answer first.** Event hero; Date sticky answer bar on phones,
   people component, unmistakable cancelled/past/waitlist words. Flows unchanged.
5. **Calendar.** Agenda/Week/Month with cards/medallions; tint/dash plus words
   (DEC-67/71); text key at all widths. Feeds/ICS unchanged.
6. **Forms, admin, email, print.** Same dress everywhere; mail layout + illustrations;
   print styles. Final gallery + demo review and budget count.

Estimate: 1,500–2,500 code lines over six PRs, zero tables, zero routes. If step 1
measures over, shed card variants before touching budgets (R13/R53).

## Validation Plan

- Per PR: `make css && make css-check`, `make budgets`, `go test ./...`, `make e2e`
  for touched pages. Highest risk: plum/banner contrast and sticky-bar overlap.
- Visual evidence: gallery screenshots at 390/1280 every PR (step 1 includes violet
  vs plum with measured contrast), plus demo screenshots of Home, Groups, Group,
  Date, Calendar across viewer kinds and states.
- Behaviour evidence: answer each scope, join/leave, guest RSVP, one htmx swap per
  changed page; focus returns after swaps/dialogs.
- Manual: real-phone pass and roster/attendance printout before the pilot sees it.

## Risks / Open Questions

- Banner taste: mitigated by gallery-first approval; restyle touches one partial.
- Plum looking bruised/muddy: side-by-side proof; revert is token-only.
- Security/privacy: no new inputs; banner input is server-made UID only; R4 review
  follows changed output including email.
- Slices 5–6 want faces later: components extend, nothing built until pilot asks.
- Open: serif display face beside Inter — decide from gallery screenshots.
  Per-church accent/logo remains a later ruled decision.

## Sources

- https://www.meetup.com/
- https://www.heylo.com/
- https://luma.com/
- https://www.planningcenter.com/church-center
- https://partiful.com/
