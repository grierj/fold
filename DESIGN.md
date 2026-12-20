# Designing Fold

An invitation should help you picture yourself there. On the way out the door you need the time, the room, anything that changed and whether you have a seat. A leader taking attendance should be able to look up from the phone between taps.

## Decide what comes first

- **Home** leads with the next gathering. Keep the greeting small. Give a change of time or place its own line beside the new details.
- **Invitations** keep the host, date, place, description and RSVP together. Put seat availability beside the question and your waitlist position above the explanation. Keep the scope of a repeating RSVP visible.
- **Groups and Calendar** help you compare dates. Align times and titles. Show the day once in a tile or day heading and include it in each link’s accessible name. Show the year when it differs from this year, and the end date for an overnight meeting.
- **Leader tools** keep the action and its result together. Keep the count visible during attendance and leave room for long names and a saved message.

## Type and space

Use Inter for navigation, lists, forms and administration. Reserve Georgia for the Home greeting and the names of groups and gatherings on their introductions and invitations. Keep the church’s name, logo and accent visible. Let the original illustrations identify gatherings.

| Role | Size at default zoom |
| --- | --- |
| Body, inputs and ordinary actions | 16 px |
| Labels, supporting details and status | 14 px |
| Section headings | 20 px |
| Home greeting and compact page titles | 24 px |
| Invitation titles and wide page titles | 30 px |
| Compact dates, counters and narrow phone tabs | 12 px |

Use the rem scale in [the stylesheet](web/css/app.css). Keep a label close to its field. Start with 4–8 px between related lines, 12–16 px between controls or around a row, and 24–32 px between sections. Allow wrapping and keep primary tap targets at least 44 px tall.

Use a card for a distinct destination, such as a group in the directory, or for the invitation itself. For repeated meetings, group rows in a list and separate them with fine rules. Make the whole row a link when it leads to one place. Use spacing or a single rule to separate parts of a card.

## Color and feedback

Use the shared color roles so the church can change palettes. Pair color with words, shapes or a checkmark.

- A solid accent draws attention to the main action. In an RSVP choice, only the saved answer gets the solid fill and checkmark. Leave every choice neutral until the person answers.
- A light accent marks the current destination, calendar view or filter. Keep keyboard focus visible independently of selection.
- Use the same reply label on Home and Calendar. Going is green, Maybe is blue, waiting is amber, and unanswered or declined dates are neutral. Leave the label off dates outside the viewer’s own schedule.
- Show confirmation after the server saves. In-place confirmations get a brief 160 ms tint that fades while the words stay. Respect reduced motion. Keep failures visible with a way to recover.

## Words and verification

Write to the person using Fold. Cut a sentence when the heading and action already say it. Keep anything that changes a decision, including who can see a response, what happens to later dates, when a seat can be claimed and how to retry safely. Show only details the viewer may see.

Reuse [the shared controls](web/templates/partials/controls.html). In **Admin → Components**, compare a busy evening, a full event, a room change, a long name and an empty calendar. Use fictional examples. Check the actual workflow on a narrow phone and desktop, with large text, a keyboard, reduced motion and JavaScript off. See [behavior checks](docs/BEHAVIOR.md) and [real-device checks](docs/FIRST-CHURCH-CHECKS.md).
