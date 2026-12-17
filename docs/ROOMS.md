# Room management for the pilot

These are the pilot decisions for [issue 77](https://github.com/grierj/fold/issues/77). The numbers refer to the [discussion points](https://github.com/grierj/fold/issues/77#issuecomment-7790096574). These decisions guide the implementation. The [consistency review](ROOMS-REVIEW.md) keeps proposed changes separate.

## What you can try now

Open **Admin → Rooms** to add, edit or retire rooms. If you have a spreadsheet, choose **Import rooms** before saving the first room. Use the [CSV template](../web/static/rooms-template.csv) and check the preview before confirming. You can correct the room settings there. Adding a room by hand or finishing the import permanently closes this option.

For a fellowship hall, try a capacity of 80, a 15-minute setup minimum and a 10-minute teardown minimum. Select Kitchen and add Stage as a custom feature. On the next room, Stage will be available to select.

When scheduling a group or church-wide event, choose a room under **Location**. Add any extra minutes beyond the room minimums. Typing a location in the off-site field never reserves a room. For a noon–1 p.m. lunch in the hall above, enter 15 extra minutes of setup and 5 extra minutes of teardown. The organizer can check the 11:30 a.m.–1:15 p.m. reservation on the date page. Attendees see noon–1 p.m.

Try scheduling a second event for the same time. For one date, Fold keeps the draft and suggests available alternatives. For a repeating event with some dates free, Fold publishes those dates. Managers can open **Dates that need a room** on the event page to book and publish each exception. The usual waitlist applies when a room fills. Cancelling a date releases the space, and restoring it checks availability again.

Open **Room availability** from a group you lead, an event you manage or **Admin → Rooms**. Search by day, time, capacity and features. The list of events with requests or missing rooms brings you back to a pending request even when it has no published dates. On the event form, choose preferred features and **Suggest rooms** to check the next occurrence. Fold checks every date again when you save.

To try approval, mark the sanctuary as requiring approval and schedule it as a leader. Check **Admin → Rooms → Room requests** as an admin. You can select dates together for a decision. Approval keeps the reservation window the leader requested, even if an admin has since changed the room minimums. Admin bookings in free rooms confirm immediately.

To share a room for a joint party, submit a second invitation at the same time and choose **Request sharing**. The admin talks with both organizers, sets a separate limit for each invitation and records the reason. Each event keeps its own waitlist.

Use **Admin → Rooms → Room closures** for a one-time, weekly or every-other-week closure. Choose specific rooms or the whole church. Preview the affected dates and choose replacements before confirming. To remove just one booking, choose **Remove room** on the date page. The closure page also sets the church’s cancellation deadline. The initial deadline is 24 hours before the event.

If the preview lists a meeting already underway or a room still in use for cleanup, check the box to acknowledge you’ll coordinate directly with the organizers. The closure blocks new bookings. Fold keeps those meetings and their RSVPs intact and sends no cancellation.

Retirement is blocked while a room has future bookings or holds. Archiving a group warns that its future reservations will be released. Before reactivating a group, open **More** on the group page to review dates that need a room. For each date inside the cancellation deadline, choose a replacement or explicitly cancel that date and notify attendees. Fold checks availability again when you reactivate. If any choice fails, the group stays archived and no notices go out. Organizers can find rooms for later dates after reactivation.

If a meeting started while the group was archived, Fold won’t cancel it or change its RSVPs. The preview flags any conflict so you can coordinate with the organizer. Reactivating the group won’t displace another booking or revive a request whose start time has passed.

## Choosing a location

Organizers choose a church room, an off-site location, an online meeting or a location to be decided. Only choosing a church room starts a reservation. An event deliberately left undecided is different from a published event that lost its booked room.

## What attendees see (2, 3, 8, 14)

The key distinction is whether the date has already been published. An organizer can resolve a room problem on one date without disrupting the rest of a series.

| Situation | What Fold does | What attendees see |
| --- | --- | --- |
| A new date has a confirmed room | Book the room and publish the date under the event’s visibility rules. | The advertised time and assigned room. |
| A new date needs approval | Hold the room and keep the date unpublished. | No date until approval. |
| One date in a new series conflicts | Book and publish the available dates. Flag the exception for the leader. | Only the published dates. |
| Fold extends an unchanged approved series beyond the original 18 months | Carry the approval forward and book each free date after checking availability. | Each newly confirmed date is published. |
| Fold adds a conflicting date as it extends a series | Keep the existing booking and alert the series leader. | The new date stays unpublished until resolved. |
| The organizer requests a move or a longer reservation that needs approval | Hold the requested space and keep the original booking. If declined, keep the original booking in place. | The original room and time until the change is approved. |
| An admin removes a published date’s room, including through a closure | Preserve existing RSVPs and pause new ones. Flag the date on the admin dashboard and alert organizers immediately. Remind both daily until resolved. | The date stays visible with “Room to be confirmed.” No separate notice about losing the room. |
| A replacement is confirmed, immediately or later | Switch rooms in one step and send one location-change notice with the new room. | The replacement room. |
| A published date still lacks a replacement at the church’s deadline, initially 24 hours before the advertised start | Automatically cancel that date and send one cancellation notice. | The cancellation. |
| An organizer or admin cancels the date before a replacement is found | Send the cancellation notice once. | The cancellation. |

For example, if week 7 of 12 Tuesdays conflicts, the other 11 dates go live immediately when their bookings are confirmed. Week 7 must stay out of attendee lists of upcoming dates, calendar feeds, reminders and RSVP flows until resolved.

## Reserving space (1, 4–6)

- Each event date can have one confirmed room. A pending request to move does not give the event use of both rooms. A series can use a different room on an individual date. Each independently bookable space counts as a room, including an office, foyer, classroom, hall, sanctuary or picnic area.
- Each room has separate minimum setup and teardown times in minutes. Both default to zero. A reservation starts with both minimums. Organizers can increase either one and cannot go below the corresponding minimum.
- Changing a minimum leaves confirmed bookings and pending holds unchanged. Apply the current minimum to new reservations, including newly added series dates, and when reserved times change. Preserve the reserved window on unrelated edits and when approving an unchanged hold.
- For a noon–1 p.m. lunch with 30 minutes of setup and 15 minutes of cleanup, the room is busy from 11:30 a.m. to 1:15 p.m. Attendees see noon–1 p.m. The full reservation counts for conflicts and sharing approval.
- Keep each reservation tied to the event’s local time across daylight saving changes. Always label and use the church’s time zone for browsing and booking rooms, including when the organizer is traveling.
- Check conflicts and save in the same transaction through Fold’s single writer. Two simultaneous requests cannot both claim the same space without approved sharing. If another organizer wins a race for a one-time event, keep the second form filled in, offer available alternatives and a sharing request, and save nothing for the second organizer until they choose.

## Finding a room and protecting privacy (7, 9)

Admins, active group leaders and church-wide event hosts can browse a day grid with rooms down the side and time across the top. Filter by date, time, minimum capacity and features. The admin dashboard shows all rooms, their bookings and the events using them.

| Where | Who can see what |
| --- | --- |
| Room grid | Admins and people who can manage the specific event see its details. Other authorized browsers see one busy block with no title, group, organizer or reason, even for a public event. |
| Browsing and booking a hidden room | Admins only. Exclude it from non-admin searches, suggestions and booking choices. |
| An event assigned to a hidden room | Anyone who can see the event date can see its assigned room name, including in authorized notices and calendar entries. This does not grant access to the room schedule. |

Use Fold’s [visibility and delivery checks](BEHAVIOR.md) across every read and write. A busy block must not send private event details to the browser. Hidden resources and missing resources give the same 404.

## Suggestions and attendance (12)

- Each room has a maximum occupancy. Use the event’s existing RSVP limit for room suggestions. When it is blank, allow a search without a size. There is no separate expected attendance field.
- Start with common features such as a kitchen, built-in AV or a projector. Admins can add more and reuse them across rooms. Prefer rooms with all selected features. Clearly label missing features on the remaining choices. Among otherwise matching rooms, prioritize instant booking over a closer fit that needs approval.
- Block a booking above occupancy and suggest larger rooms. For a room used by one event, a blank RSVP limit uses the room’s capacity for that date. Apply Fold’s usual full-event and waitlist behavior.
- Changing capacity updates future confirmed bookings. If the proposed capacity is below the number Going or an explicit RSVP limit, list those dates for the admin and save nothing. Once all dates fit, apply the new capacity without changing reservation times. Extra seats follow Fold’s usual waitlist rules.
- A leader can confirm a lower limit for just one date to use a smaller room, preserving everyone already marked Going. For example, a series limited to 40 with 20 Going on Tuesday can use a 30-person room that Tuesday after confirmation.
- When two events share a room, each keeps its own RSVP limit, Going list and waitlist. The admin sets the limits for those dates and can adjust them manually. The limits together must fit the room and each must cover everyone already marked Going. A seat freed by one group never moves to the other automatically.

## Approval, sharing and closures (3, 8, 11, 13)

**Approval.** Some rooms require an admin’s approval. The first request holds the slot. A second organizer can only request a sharing override. Send admins an initial notice and one daily summary of outstanding room and sharing requests. A hold does not expire before the requested time.

An admin booking a free room confirms it immediately, even when it normally needs approval. Record who booked it. For an organizer, require fresh approval for a different approval-required room or for time outside the room’s approved window, including setup and cleanup. Shortening or moving within that window is fine. Always recheck conflicts and capacity.

**Decisions.** Admins can approve the available dates in a series together and decline individual dates. Declining a room or sharing request requires a written reason for the requester. Show available rooms at the same time and offer to search for another time.

**Sharing.** For a joint Christmas party, use one invitation when its existing audience fits. If the groups need separate invitations, at most two bookings can share a room at once.

- Put the sharing request in the usual admin queue. The first booking or hold stays in place. Resolve any pending first request before approving a share. Closures cannot be shared.
- The admin consults both organizers directly and makes the final decision. Approval covers only those bookings for that occasion. Recheck conflicts on changes to rooms, times, setup or cleanup. Sharing never carries forward to another date.
- Record the approving admin, time, affected bookings and required reason in the audit trail. Mark each booking as shared on the admin grid. Tell both organizers the room, overlap time and the other organizer’s public name. Sharing grants no access to the other event or its attendees.
- If one group cancels or moves, the remaining booking keeps its room and limit. Its organizer can adjust the limit within the room’s capacity.

**Closures.** Admins can close one room, selected rooms or the whole church for a single interval or on a repeating schedule without creating an event. On confirmation, release affected future bookings and holds and alert organizers to find new rooms. If a meeting or its cleanup is in progress, require the admin to acknowledge the overlap and coordinate directly. Keep the meeting and its RSVPs intact. Apply the publication and notification rules above to each affected date.

The church can change the 24-hour cancellation deadline. If a closure falls inside that deadline, preview affected dates before saving. Let the admin reassign them or explicitly confirm cancellation of those left without a room.

## Getting started (10)

Offer admins a one-time Fold CSV template for rooms. The church prepares it from its ChurchTrac export. Let admins review the file and fill in missing occupancy, features, visibility, approval settings and setup or teardown minutes before confirmation. Duplicate rooms or invalid rows leave the entire import unsaved. Allow retries until the whole file passes review.

The first manually added room or a successful import permanently closes the import option, even if all rooms are later removed. Existing ChurchTrac bookings stay in ChurchTrac during the overlap period. Fold imports no bookings or events.

## Outside the pilot (4, 15–17)

- Multiple rooms for one date. For future consideration, a conflict would prevent booking either room, and rooms awaiting a joint decision would be held and released together if declined.
- Linked whole-room and section bookings for divisible spaces.
- Separate reservations for movable equipment. Built-in features remain searchable.
- Outside rentals, including public requests and staff-managed rental workflows.
