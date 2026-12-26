# Designing Fold

An invitation should help you picture yourself there. On the way out the door you need the time, the room, anything that changed and whether you have a seat. A leader taking attendance should be able to look up from the phone between taps.

Fold's design system integrates six established layout and spacing standards into one calm, church-first system:

1. **Apple Human Interface Guidelines (Layout)** — primary fallback and tie-breaker whenever guidelines conflict: clarity, reading order, grouping by proximity over nested boxes, readable widths, safe areas, 200% text-zoom reflow, and generous `≥ 44 px` touch targets.
2. **Google Material Design 3 (Responsive Page Layouts)** — width breakpoints, outer margins (`16 px` Compact → `24 px` Medium+), canonical page archetypes, and adaptive navigation across phones and desktop screens.
3. **Microsoft Fluent 2 (4px Spacing System)** — strict `4 px` base unit, two-layer tokens (scale primitives + semantic layout roles), four concentric spacing scopes (Component, Pattern, Layout, Responsive), optical nudges (`2 / 6 / 10 px`), and visual-lane alignment.
4. **IBM Carbon (2px–64px Component Spacing Standards)** — unified 10-step scale (`2 px` to `64 px`) anchored to the `8 px` mini-unit with concrete internal spacing specs for forms, buttons, cards, lists, and dialogs.
5. **Atlassian Design (Project-Wide Spacing Governance)** — tokens over magic numbers, inner-vs.-outer spacing ownership (leaf partials never carry surprising outer margins; parent containers manage gaps and rhythm), composable layout primitives, and automated CI checks in `make check`.
6. **Ant Design (24-Column Grid Layout System)** — fluid 24-column CSS Grid (`.grid-24`) with fixed `8 px`-multiple gutters (`16 px` / `24 px`), 1–4 horizontal blocks per row, and aligned symmetric/asymmetric splits inside an `1152 px` canvas.

**Tie-breaker rule:** When any two standards are ambiguous or pull in opposite directions (for example, enterprise density vs. breathing room, multi-pane dashboards vs. focused reading, or `48 dp` vs. `44 pt` targets), **fall back to Apple HIG**: favor clarity, generous whitespace, calm single-column reading widths, invariant functionality across viewports, and `≥ 44 px` tap targets.

## Decide what comes first

- **Home** leads with the next gathering. Keep the greeting small. Give a change of time or place its own line beside the new details.
- **Invitations** keep the host, date, place, description and RSVP together. Put seat availability beside the question and your waitlist position above the explanation. Keep the scope of a repeating RSVP visible.
- **Groups and Calendar** help you compare dates. Align times and titles. Show the day once in a tile or day heading and include it in each link’s accessible name. Show the year when it differs from this year, and the end date for an overnight meeting.
- **Leader tools** keep the action and its result together. Keep the count visible during attendance and leave room for long names and a saved message.

## Responsive layouts and page archetypes

Design for available viewport width, not device identity. Every feature stays available across every width; only density and navigation structure adapt (Apple HIG size-class invariance + Material Design 3 breakpoints).

### Breakpoints and outer measures

| Tier | Width (`px` / `rem`) | Tailwind prefix | Outer & grid gutter | Page vertical pad | Navigation & layout behavior |
| --- | --- | --- | --- | --- | --- |
| **Compact** | `< 640 px` (`< 40rem`) | *(base)* | `16 px` (`1rem`) | `24 px` (`1.5rem`) | Single column; fixed bottom `.tabbar` (4–5 destinations) with safe-area padding + minimal header |
| **Medium** | `640–767 px` (`40rem+`) | `sm:` | `24 px` (`1.5rem`) | `32 px` (`2rem`) | Top `64 px` header `.site-nav` replaces `.tabbar`; 2-column card & filter grids |
| **Expanded** | `768–1023 px` (`48rem+`) | `md:` | `24 px` (`1.5rem`) | `32 px` (`2rem`) | Tablet spacing; reading pages reach full `--reading-width` (`768 px`) |
| **Large** | `1024–1279 px` (`64rem+`) | `lg:` | `24 px` (`1.5rem`) | `32 px` (`2rem`) | 3-column feeds, 4-column filters, 7-day calendar week, asymmetric 24-col splits (`6+18`, `5+19`) |
| **Extra-large** | `≥ 1280 px` (`80rem+`) | `xl:` | `24 px` (`1.5rem`) | `32 px` (`2rem`) | Outer canvas caps at `--page-width` (`1152 px` / `72rem`) so lines and grids stay comfortable |

### Three canonical page widths

- **Reading and detail (`.page-narrow`, `48rem` / `768 px`):** Home, Invitation (`date`), Group, Event, Notices, Attendance, Fees, Roster, and Admin operational pages. Keeping these pages as a calm, centered single-column bulletin protects readable line lengths (Apple HIG readable content guide).
- **Focused forms and auth (`.page-form`, `36rem` / `576 px`):** Forms, sign-in, guest RSVP, setup, profile, and confirmation screens. One vertical `.form-stack` keeps decisions unambiguous.
- **Feeds and schedules (`.page`, `72rem` / `1152 px`):** Groups directory (Feed), Calendar (Agenda / Week / Month), Room availability (Schedule timeline), and Components gallery. Matches Ant Design's `1152 px` canvas with `64 px` header (`min-h-16`) and aligned `.site-footer`.

### Navigation structure

- **Primary navigation:** Phones (`< 640 px`) use the bottom `.tabbar` (`min-h-16` + `env(safe-area-inset-bottom)`); `sm:` and wider use the single-row top `.site-nav` inside the `64 px` header. Keep top-level destinations to 4–5 items.
- **Admin navigation (`.admin-nav`):** A wrapping pill bar with a bottom rule visually matching `.site-nav`. The active section (`aria-current="page"`) always gets the light accent fill (`bg-primary-subtle` + `text-primary-on-subtle`). Page-specific secondary links (such as Room availability / requests / closures) sit below in `.sub-nav` as underlined `.text-link`s so primary and secondary navigation never blend together.

## 24-column grid system

Wide canvases and multi-column sections use `.grid-24` (`repeat(24, minmax(0, 1fr))`, `gap: var(--grid-gutter)`), adapting Ant Design's 24-column raster to native CSS Grid:

- **Fixed gutters, fluid tracks:** `--grid-gutter` is `16 px` on Compact and `24 px` on Medium+ (`16 + 8n` formula). Children get `min-width: 0` automatically so long names never blow out tracks.
- **1 to 4 horizontal blocks max per row:** Never pack more than four content blocks across desktop width.
- **Parent-owned spans:** Reusable card partials (like `grouprow`) never declare column widths; the parent container chooses the split:
  - `.card-grid-3` (`24` → `12+12` → `8+8+8`): Groups directory, Gallery artwork covers.
  - `.card-grid-2` (`24` → `12+12`): Home group cards, Admin person groups.
  - `.filter-grid-4` (`24` → `12+12` → `6+6+6+6`): Room availability filter fields.
  - **Asymmetric schedules:** Room availability timeline uses `6 + 18` (`lg:col-span-6` room label + `lg:col-span-18` timeline, with header ticks aligned via `lg:col-start-7 lg:col-span-18` instead of hardcoded margin offsets). Calendar Agenda uses `5 + 19` (`lg:col-span-5` day heading + `lg:col-span-19` event list).

## Typography

Use Inter for navigation, lists, forms and administration. Reserve Georgia for the Home greeting and the names of groups and gatherings on their introductions and invitations. Keep the church’s name, logo and accent visible. Let the original illustrations identify gatherings.

| Role | Size at default zoom | Line height |
| --- | --- | --- |
| Compact dates, counters and narrow phone tabs | `12 px` (`text-xs`) | `16 px` (`1rem`) |
| Labels, supporting details and status | `14 px` (`text-sm`) | `20 px` (`1.25rem`) |
| Body, inputs and ordinary actions | `16 px` (`text-base`) | `24 px` (`1.5rem`) |
| Section headings | `20 px` (`text-xl`) | `28 px` (`1.75rem`) |
| Home greeting and compact page titles | `24 px` (`text-2xl`) | `32 px` (`2rem`) |
| Invitation titles and wide page titles | `30 px` (`text-3xl`) | `36 px` (`2.25rem`) |

`text-lg` (`18 px`) is intentionally omitted so body copy and section headings stay clearly distinct. Support at least **200% text zoom** (`@container` reflow on Calendar and RSVP `.answer-bar`, wrapping buttons, `overflow-wrap: break-word` on headings, and `max(1rem, 16px)` on inputs to prevent iOS auto-zoom).

## Spacing system (4px base, 2px–64px scale)

All spacing derives from a **`4 px` (`0.25rem`) base unit** (Fluent 2 + Tailwind v4) organized into IBM Carbon's unified **`2 px`–`64 px`** 10-step scale in [the stylesheet](web/css/app.css).

### Unified spacing scale

| CSS Token | `rem` | `px` | Tailwind step | Scope & typical use |
| --- | --- | --- | --- | --- |
| `--space-1` | `0.125rem` | `2 px` | `0.5` | Micro hairline — calendar dot gaps (`.cal-dots`), tight optical nudges |
| `--space-2` | `0.25rem` | `4 px` | `1` | Component micro — label→input (`mb-1`), input→error (`mt-1`), avatar & badge tight gaps |
| `--space-3` | `0.5rem` | `8 px` | `2` | Component default — icon→label (`gap-2`), button vertical padding (`py-2`), field hint (`mb-2`), tight stacks |
| `--space-4` | `0.75rem` | `12 px` | `3` | Control groups & rows — gap between adjacent buttons/controls (Apple `~12 pt`), list row padding (`py-3 px-3`), choice gap (`gap-3`) |
| `--space-5` | `1rem` | `16 px` | `4` | Baseline inset — input horizontal padding (`px-4`), card/panel/notice compact padding (`p-4`), Compact page & grid gutter |
| `--space-6` | `1.5rem` | `24 px` | `6` | Pattern & container — desktop panel/hero/dialog padding (`p-6`), Medium+ page & grid gutter, header-to-content (`mb-6`), Compact page vertical pad |
| `--space-7` | `2rem` | `32 px` | `8` | Standard layout break — standard `.section` separation (`mt-8`), Medium+ page vertical pad, footer vertical pad (`py-8`) |
| `--space-8` | `2.5rem` | `40 px` | `10` | Major layout break — major operational/settings `.section` (`mt-10`), empty-state vertical pad (`py-10`) |
| `--space-9` | `3rem` | `48 px` | `12` | Large vertical rhythm — generous breathing room on full-page breaks |
| `--space-10` | `4rem` | `64 px` | `16` | Macro structural — top header height (`min-h-16`), bottom `.tabbar` height, date medallion width (`w-16`) |

### Optical nudges, visual lanes and component specs

- **Optical nudges (`2 / 6 / 10 px`):** Reserve `0.5` (`2 px`), `1.5` (`6 px`, e.g., chip icon gap / `.admin-nav` gap), and `2.5` (`10 px`, e.g., `.input` / `.choice-row` vertical padding) strictly for aligning bounding boxes inside controls. Never use them for page-level section gaps.
- **Visual-lane alignment (Fluent 2):** Keep text edges flush along one vertical axis even when leading icons, medallions, or unread dots vary in width. Give leading lanes a fixed track (`w-16` medallion, `size-5` icon, `w-4` chip indicator).
- **Touch targets and control breathing room (Apple HIG):** Every interactive control is at least **`44 px` tall** (`--target-min: 2.75rem` / `min-h-11`), with `py-2` vertical padding on buttons so wrapped multi-line text never crowds borders, `cursor: pointer` on buttons and `<summary>` disclosures, and at least `12 px` (`gap-3`) between adjacent bezeled buttons.
- **Component internal rhythm (Carbon):**
  - **Buttons:** `px-5 py-2` (`20 × 8 px`), `gap-2` (`8 px`) icon-to-label, `min-h-11` (`44 px`).
  - **Fields:** `.label` `mb-1` (`4 px`), `.field-hint` `mb-2` (`8 px`), `.input` `px-4 py-2.5` (`16 × 10 px`), `.field-error` `mt-1` (`4 px`), `.form-stack` `space-y-5` (`20 px` between stacked fields).
  - **Cards, panels and dialogs:** `.card-body` `p-4`, `.panel` / `.hero-body` `p-4 sm:p-6`, `.dialog` `p-6`, `.notice` `p-4`.
  - **Lists and grouping (Apple HIG):** Use a card for a distinct destination (such as a group in a grid) or for the invitation itself. For repeated meetings, group rows in a `.meeting-list` or divided list (`py-3`) and make the whole row a link. **Never nest `.card` boxes inside a `divide-y` list**—use padding, alignment, or a grid instead of double borders.

### Project-wide spacing governance (Atlassian)

- **Tokens over magic numbers:** Never write arbitrary bracket spacing or grid classes (`mt-[...]`, `p-[...]`, `gap-[...]`, `grid-cols-[...]`) or raw `bg-white` / `text-white` / `bg-black` / `text-black` utilities in templates. Keep specialized grids (`.kv-list`, `.signup-entry`, `.cal-row`) named in [web/css/app.css](web/css/app.css).
- **Outer vs. inner spacing ownership:** Leaf partials (buttons, inputs, notices, status lines, `grouprow`) own their *internal* padding only. Parent layout containers (`.stack-sm`, `.stack`, `.stack-lg`, `.cluster`, `.form-stack`, `.grid-24`, `.card-grid-2`, `.card-grid-3`, `.page-header`, `.section`) own inter-child gaps and vertical rhythm.
- **Consistent section breaks:** `.section` carries only `border-t border-border pt-6` so it works cleanly inside parent stacks (`.form-stack`, `space-y-10`) with zero margin. When placed directly in a page flow, pair `.section` strictly with **`mt-8` (`32 px`)** for standard sections or **`mt-10` (`40 px`)** for major operational/settings sections.
- **Automated enforcement:** `internal/app/design_test.go` runs in `make check` to guard against arbitrary spacing/grid brackets, raw black/white color bypasses, nested card-in-divided-list markup, off-rhythm `.section` margins, unused spacing/layout tokens, missing `.admin-nav` active styling, and missing `.grid-24` rules.

## Color and feedback

Use the shared semantic color roles so the church can change palettes (`plum`, `forest`, `slate`, `clay`, `teal`, `charcoal`). Pair color with words, shapes or a checkmark.

- A solid accent draws attention to the main action. In an RSVP choice, only the saved answer gets the solid fill and checkmark. Leave every choice neutral until the person answers.
- A light accent marks the current destination (`.site-header`, `.tabbar`, `.admin-nav`), calendar view or filter. Keep keyboard focus visible independently of selection (`2 px` solid focus ring, `3 px` offset).
- Use the same reply label on Home and Calendar. Going is green, Maybe is blue, waiting is amber, and unanswered or declined dates are neutral. Leave the label off dates outside the viewer’s own schedule.
- Show confirmation after the server saves. In-place confirmations get a brief `160 ms` tint that fades while the words stay. Respect `prefers-reduced-motion`. Keep failures visible with a way to recover.

## Words and verification

Write to the person using Fold. Cut a sentence when the heading and action already say it. Keep anything that changes a decision, including who can see a response, what happens to later dates, when a seat can be claimed and how to retry safely. Show only details the viewer may see.

Reuse [the shared controls](web/templates/partials/controls.html). In **Admin → Components**, compare a busy evening, a full event, a room change, a long name and an empty calendar. Use fictional examples. Check the actual workflow on a narrow phone and desktop, with large text, a keyboard, reduced motion and JavaScript off. Run `make css`, `make check`, and `make e2e`. See [behavior checks](docs/BEHAVIOR.md) and [real-device checks](docs/FIRST-CHURCH-CHECKS.md).
