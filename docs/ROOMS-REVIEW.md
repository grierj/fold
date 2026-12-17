# Room management review

The [pilot brief](ROOMS.md) records the decisions. The Christmas party example illustrates the agreed sharing rules. Other recommendations below remain separate from the brief.

## Where the decisions fit together

- **One confirmed room per date.** A request to move can hold another room while the original stays booked. Only the confirmed room appears on the invitation. Approval swaps the two in one transaction. A decline releases only the requested room.
- **The organizer sees what was saved.** If a single booking loses a race, keep the form filled in. If 11 of 12 weekly dates succeed, open the saved series with “11 dates booked. March 9 still needs a room.” Link directly to that date. The difference is whether any dates were actually booked.
- **One published date stays one date.** A new conflict keeps the date unpublished. A published date that loses its room keeps its link, calendar identity and RSVPs. Only the latter has a cancellation deadline. A voluntary move with a confirmed room, an off-site meeting, an online event and a deliberately undecided location are all outside that deadline.
- **Two views serve different people.** The grid answers when a space is busy in church time, including setup and cleanup. The invitation tells attendees when to arrive in their own time zone. Label the grid clearly and keep the [existing event clock](../internal/events/clock.go).
- **Room access and event access are separate.** Use “Only admins can find and book this room” with a reminder that the name is visible on the event. Keep the other event’s identity out of a shared booking’s grid entry. Share organizer public names only in the approved coordination notice.

## Two groups, one Christmas party

If everyone invited can already see and answer one invitation, the leaders can use it. Fold’s [visibility rules](../internal/policy/events.go) do not offer a two-group audience. Instead of widening a private invitation to the whole church, the leaders can keep two invitations and [request sharing](ROOMS.md#approval-sharing-and-closures-3-8-11-13).

The admin talks to the leaders directly. If the original booking has moved by the time the admin reviews the request, check availability again. A free room can be booked under its usual rules. A different conflict requires a fresh decision.

For a 50-person hall, the leaders might agree on 30 seats and 20 seats. To move five unused seats to the second group, an admin lowers the first date to 25 and raises the second to 25. If 27 people are already Going in the first group, only three seats are available to move. A new RSVP between review and save must never displace someone.

Each event keeps its own [waitlist order](../internal/answers/answers.go), [two-hour cutoff](../internal/policy/answers.go) and [remaining-seat display](../internal/app/dates.go). A private group’s RSVPs cannot change the other event’s public count. Someone invited to both should answer on just one invitation. Leaders can resolve duplicate signups themselves.

## Other recommendations

### Preview late closures before cancelling anything

Suppose the church sets a two-hour deadline and closes a room 45 minutes before an event. A normal reminder to find a room would arrive too late. Follow Fold’s [existing confirmation for dropped dates](../internal/app/events_test.go). Show exactly which dates will lose a room, which will be cancelled immediately and how many people will be notified. Allow reassignment before confirmation. Recheck the impact when saving so a new booking cannot be cancelled unseen.

For earlier closures, show the actual deadline in the organizer alert. At the deadline, check that this date still needs a room before cancelling it. A pending replacement alone does not give attendees a confirmed place to meet. Pause routine attendee reminders while the location is unresolved and stop organizer reminders once resolved. Keep a deadline cancellation in place through [later series edits](../internal/events/series.go) until someone deliberately restores the date.

### Keep archived groups from holding rooms indefinitely

[Archiving a group](../internal/groups/commands.go) hides its events from ordinary attendees but keeps its dates. [Nightly extension](../internal/events/commands.go) still adds dates for archived groups. Copying room approvals blindly could reserve a classroom every week for a group nobody can join.

**Recommendation.** Show future bookings and holds before archiving. On confirmation, release those reservations and stop extending them. Recheck availability on reactivation before showing a room again. Preserve past attendance and prevent later bookings by other groups from being overwritten.

Retire a room only after admins have moved or released its future bookings and holds. Keep the name on past dates. For an urgent shutdown, use the closure flow.

### Keep the location and notification rules people know

- Preserve existing free-text locations when adding the room picker. No text match should reserve a room. Keep the [private video link](../internal/policy/answers.go) available for hybrid events. Use [map links](../internal/events/events.go) for addresses and directions. A room label alone can point people to the wrong place.
- If every date of a new event awaits approval, hide the [event page and link preview](../internal/app/events.go) from non-managers as well. Return the usual 404. Give managers a place to resolve unpublished dates without putting them into [personal calendar feeds](../internal/app/feed.go), announcements, attendance or RSVP lists.
- A leader can fix a title without disturbing a hidden room assigned by an admin. A change to its reserved time needs an admin or a different room. Never disclose a hidden room’s availability through editing.
- Use the date’s current location on invitations, guest links, [reminders](../internal/accounts/reminders.go) and [calendar feeds](../internal/events/calendar.go). Clear an obsolete room immediately on those surfaces. A previously downloaded calendar file or sent email cannot be recalled.
- Use [the usual recipients](../internal/policy/answers.go) and [mail preferences](../internal/notices/mail.go). Fold currently directs recipients to check the date for a [location change](../internal/notices/dates.go). Include the new room for a single move. For several moves, avoid implying one room applies to every date. Recheck visibility before delivery.
- While RSVPs are paused, allow withdrawals and suspend automatic promotions. Skip unpublished dates in series replies. Fold already [limits a series reply to dates the person can answer](../internal/events/answer.go). A newly published date should never acquire an RSVP the person did not give.
- Send organizer alerts to current group leaders or church-wide hosts, with admins as the fallback when there are no hosts. Group outstanding items into one daily message per recipient. Keep a single outstanding task visible until resolved.

## Keep the implementation small

1. Use the existing event date for attendance, reminders and publication. Use a single availability check for holds, bookings and closures. Recheck it inside the [existing writer](../internal/write/executor.go) on create, edit, restore, approval and [nightly extension](../internal/events/commands.go). A free result on the grid is never a guarantee.
2. Check actual time intervals including setup and cleanup. Two reservations can touch at the same minute. Reuse the event clock for recurring closures. Keep approval for an unchanged reservation separate from permission to overlap a specific booking.
3. Add Rooms to the [existing admin navigation](../web/templates/partials/groups.html). Use the same day grid for admins and organizers, with details filtered by policy before rendering. Use a table with exact busy times and a readable list on phones. Extend [visibility parity tests](../internal/events/parity_test.go) to direct links, next meetings, feeds and guest requests. Never represent an unpublished date as cancelled. Calendar subscribers can receive cancellations.
4. Reuse the familiar [CSV preview](../internal/app/import_test.go) and commit all rooms together. Offer simple fields for missing values and let admins correct invalid rows in the file and retry. Explain the permanent end of import before the first manual save. Recheck eligibility on confirmation so a second admin cannot bypass the one-time limit.
5. Plan the ChurchTrac handoff with staff. Fold cannot detect bookings held only in ChurchTrac. Before relying on the grid, enter remaining reservations manually or mark those intervals unavailable. Pick a date after which new bookings go into Fold alone.
