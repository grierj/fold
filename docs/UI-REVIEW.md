# How Fold can welcome people

December 12, 2026 · Review of 86d33d0

An invitation should help someone picture themselves there. A returning member should know where to go tonight, what changed and whether anyone needs an answer. A volunteer should be able to help people while holding a phone in one hand.

Open the [interactive design study](design-study.html) locally in a browser. Try the full event, the last two hours and an open seat. Change your answer, then visit My week. In Find a group, switch to Evenings and watch the date for Young Adults change. The examples are fictional and stay in the page. This is a design reference, separate from the running app.

The review used the [original directory](screenshots/groups.png), [original RSVP page](screenshots/event-rsvp.png), templates, styles, handlers, browser tests and reconstructed mobile layouts. These findings are design judgments to test with people. The initial review did not include a live walkthrough or user interviews.

## Patterns worth borrowing

| Reference | How to apply it in Fold |
| --- | --- |
| [Meetup discovery](https://help.meetup.com/hc/en-us/articles/39235072484109-Finding-an-event) | Let people explore around their availability. Show the meeting that matched. |
| [Heylo events](https://www.heylo.com/help/events) | Keep the next gathering, recent news and people connected to the group. |
| [Partiful invitations](https://help.partiful.com/en-us/articles/15525299-creating-your-first-partiful-event) | Give invitations personality with recognizable artwork that takes little work to choose. |
| [Luma registration](https://help.luma.com/p/event-registration-process) | Bring the occasion, decision and confirmation together. Offer the calendar at the point of commitment. |
| [My Church Center](https://www.planningcenter.com/changelog/church-center/9480632599451-improved-my-church-center-experience) | Welcome a newcomer with ways to get involved. Give a regular quick access to their schedule and groups. |
| [ChurchTrac Church Connect](https://www.churchtrac.com/support/connect/sign-in) | Make common tasks easy to reach on a phone, including attendance for leaders. |

## Findings and priorities

1. **Bring the invitation and RSVP together.** The share link opens a date with an answer control, but the description lives on the parent event. Put a distinctive cover, host group, date, time, room, description and availability together. Keep changes and cancellations obvious. Default to this occurrence and disclose the other scopes on request. Keep the chosen scope visible. Show the saved answer, waitlist position and what happens next. Keep directions, calendar, sharing and other dates close. Never show private series details to someone who can see only one opened date.
2. **Remove guest dead ends.** The phone header hides the only guest sign-out action. Switching from the guest form to sign-in loses the event destination. Public Home leads with account actions even though visitors can already explore and RSVP. Help people get to an event, confirm by email and return to it. Keep public form responses independent of account status.
3. **Make Home useful at a glance.** Lead with tonight’s commitment and any room or time change, then the rest of the week, relevant announcements and group shortcuts. Give newcomers an obvious first step. Keep declined invitations out of personal plans. Offer a calendar subscription alongside the one-date download for members.
4. **Help people find a group that fits.** A Friday filter can show Tuesday on a matching card. Use the next visible matching date. Show the time horizon, clearable filters, a count and a large tap target. Give the group a human introduction. Prospective members need expectations and a way to join. Members need the next gathering, news and people. Keep the existing visibility rules throughout.
5. **Make navigation predictable.** Surface Home and the current destination on desktop, keep labelled tabs on phones and consider Updates for Notices. Reduce the prominence of sign-out while keeping it reachable. Keep Agenda easy to scan and Week and Month one tap away. Distinguish Maybe, waiting and unanswered in words. A room name alone makes a poor map query. Separate room directions from a usable destination.
6. **Give gatherings a visual identity.** Aim for a modern church bulletin with warm paper, restrained plum accents, confident headings and original illustrations. Keep ordinary interface text easy to read. Try shared meals, music, games, books, service and outdoor themes, with geometric fallbacks. Provide artwork in public link previews without exposing restricted data.
7. **Help leaders on busy mornings.** Group scheduling, announcements and attendance should be easy to find. Summarize audience, recurrence, capacity and reminders before scheduling. At the gathering, surface attendance, a running total, visitor counts and roster search. Retain tap-to-save and recovery when a write fails.
8. **Explore discovery attributes with church staff.** Childcare, accessibility, online meetings and beginner-friendly activities may help people decide. Agree on who maintains that information before adding fields or filters.

## What to protect and test

Keep the church’s name and colors, passwordless access, generous touch targets, server-rendered forms and quiet feedback. Avoid popularity contests and extra communication channels that require ongoing moderation. Role-specific suggestions and new data fields need separate product decisions.

- Ask a newcomer to find a group that meets after work and explain why it appeared.
- Open a shared invitation on a phone. Can a visitor tell what to bring, find the entrance, respond, change their mind and sign out?
- Ask a member to answer for one rehearsal, then the remaining rehearsals. Check whether they can predict which dates will change and explain what happens when a seat opens.
- Ask a leader to find tonight’s room change and take attendance for 30 people in under a minute. See the [pilot checklist](FIRST-CHURCH-CHECKS.md).
- Exercise the same paths with a keyboard, narrow screens, large text and JavaScript disabled. Verify separately opened dates, hidden groups, teen privacy and public metadata against [Fold’s behavior checks](BEHAVIOR.md).

## First implementation

Compare the [original date page](screenshots/event-rsvp.png) with the [game night invitation](screenshots/invitation.png) from the demo church. A shared date now includes the description when the reader can see the event. Longer descriptions expand in place. Headcount updates keep the selected dates and keyboard focus. Submitting an answer returns the selector to just this date. The event overview still lists dates and houses event management.

Guests can sign out on a phone and return to an invitation after signing in. Visitors see public events before account actions. A day or time filter shows the next matching meeting. Invitations and reminder emails keep the full location text and offer a map for a numbered address or a venue separated from directions by a dash. The map destination is inferred from that text. Fold never assumes the church’s mailing address is the meeting place.

The [cover sources](covers/) are original SVGs. The app picks one from the visible group name or event title. See [Invitation artwork](#invitation-artwork) for the current themes. Public previews use the same 1200 × 630 PNGs. Keep the subject in the central horizontal band for the shorter in-app crop. After editing a cover, regenerate the PNGs from the repository root with librsvg.

```sh
for source in docs/covers/*.svg; do
  rsvg-convert -w 1200 "$source" -o "web/static/covers/$(basename "$source" .svg).png"
done
```

The final proposal on discovery attributes needs input from church staff.

## Guest navigation and sign-in

Guests can find **My RSVPs** from the desktop header and phone tabs, then browse the public calendar. The guest form and email instructions repeat the invitation’s current time and place. Requesting a link leaves the RSVP unconfirmed. For a limited event, the instructions explain when a guest might join the waitlist.

The header and form sign-in links lead back to the same invitation. The sign-in screen lets people go back, correct an address or retry a code without losing that destination. A sign-in link uses the destination stored in the requesting browser. When reading email on another device, enter the six-digit code on the original page to continue there.

To check this flow, start at a public invitation on a phone. Try signing in from the guest form, correcting the address and following the link. Then try confirming a guest RSVP on a different device and finding it in My RSVPs. Repeat with a full event and with a public date from a private series. The [guest browser tests](../e2e/guests.spec.ts) and [sign-in tests](../internal/app/signin_code_test.go) cover these paths alongside the [date visibility checks](../internal/app/dates_test.go).

## A member’s week on Home

In the [sample week](screenshots/home.png), Hannah sees tonight’s rehearsal, her RSVP and a change of room together. The example uses fictional plans and an announcement in a local copy of the demo church.

Home shows up to four dates from **Just mine**. On the nearest day with plans, the first date marked **Going** leads. If nothing is confirmed that day, the earliest date leads. Events in progress still count. The other dates stay in time order. **Next 7 days** includes today and the following six days in the member’s time zone, so a Sunday service stays close on Saturday. A declined invitation leaves these plans. Open **See calendar** for the full list.

Members also see up to three announcements addressed to them in the past 30 days. Fold checks access again on every visit. People who turn off email can still see their news here. The shortcuts below lead directly to groups. Newcomers can start with **Find a group** or **Browse events**.

On an invitation, **Add to calendar** downloads one date. **Subscribe to my calendar** opens the private feed controls in Profile. Home and invitations never include the secret feed address.

The [Home tests](../internal/app/home_test.go) cover busy days, local week boundaries, changes of plan, announcements and subscription access. The [calendar browser test](../e2e/calendar.spec.ts) follows a member from Home to their invitation and calendar settings.

## Finding a group that fits

In the demo church, [search for evening meetings](screenshots/group-search.png) and [open Choir on a phone](screenshots/group-intro.png). The whole card opens the group. Its introduction names the leaders, explains what to expect and shows how to join. Members can reach the roster and announcements from the same page.

**Clear search** keeps the schedule. **Clear filters** keeps the words you searched for. The directory counts only groups you can see and flags the 200-group display limit when needed. A day or time filter looks ahead eight weeks in your time zone.

Only the day and time choices follow you to the group, through sign-in and after joining. The group checks the schedule again before showing up to five matching meetings. A changed time, a different personal time zone or a change in access can change the matches. Clear the filters on the group page to see the next meetings across all days and times.

The [browser test](../e2e/groups.spec.ts) follows that path from a Friday evening search through joining. The [finder tests](../internal/app/finder_test.go) cover hidden meetings, changed rooms and a match beyond the first five dates.

## Finding your way around the calendar

In the [desktop agenda](screenshots/calendar-agenda.png), scan down the time column or look across a row for the room and your answer. Each day has one heading, even when several groups meet. Choose **Just mine** to narrow the list. You can switch between Agenda, Week and Month without losing the selected date, group or scope. Signing in from a public calendar brings you back to its date, view and group.

The [phone month](screenshots/calendar-phone.png) shows up to three markers per day. A plus means there are more. Tap a day to read all its meetings and your replies. The key explains the markers in view. A screen reader gets the day, total, times, titles and your own answers for those first three meetings. An event outside your personal schedule has no RSVP label.

**Home** leads to your plans. Guests see **My RSVPs** there. The highlighted destination stays with you when you open an invitation or group. **Notices** keeps the same wording as account and email settings. On a phone, members can sign out at the top of **You**. Guests can sign out in the header.

The [calendar tests](../internal/app/calendar_test.go) cover a full day, privacy and time changes. The [browser tests](../e2e/calendar.spec.ts) exercise the navigation at 320 pixels and follow a member from Home to an invitation.

## Invitation artwork

See [all nine designs](screenshots/invitation-artwork.png) and [a member’s Home on a phone](screenshots/home-artwork.png). Admins can see the examples in **Components** under **Group and event artwork**. Only the first plan on Home gets a cover so the rest of the week stays compact. The same image appears on the event, each date and the guest RSVP steps. Public link previews use the full illustration.

A group keeps the same illustration on its directory card, group page, Home shortcuts and public link preview. The name **Choir** picks the music illustration. If Choir hosts a **Potluck**, the invitation gets the shared table while the group keeps its music. Changing the next meeting or filtering the directory has no effect on the group’s artwork.

The first recognized word in the name or title picks the theme. For example, **Game night and chili supper** gets the games illustration, while **Wednesday family supper** gets the shared table. Other themes include music, books, volunteering and the outdoors. **Pantry** and **volunteer** suggest the donation box. The word **service** alone could mean worship, so it carries no special meaning here.

When no theme matches, the words select the quilt, arches or sunset. Capitalization, punctuation and a trailing “Group” leave that choice unchanged. Renaming a group or event can change its illustration. Leaders have no additional fields to fill in. Event artwork uses only the event title, so a public date’s cover reveals nothing about a private group or description.

The [cover tests](../internal/app/banner_test.go) check title matching and the [preview tests](../internal/app/ux_safety_test.go) compare the invitation with its public preview. The [gallery tests](../internal/app/templates_test.go) check every embedded image against the advertised dimensions.

## Leading a gathering

Leaders can schedule an event or write to the group from the top of the group page. **Check the details** on the [scheduling form](screenshots/check-schedule.png) shows who can see the event, when it repeats, the seat limit and the reminder. Try widening the audience, then closing **More options**. The summary still shows who will hear about that change.

On the date page, look just below the time and place. **Take attendance** appears when you can record it. **Write to the people signed up** on a date reaches that date’s sign-ups. On the event page it covers the series.

The [phone attendance list](screenshots/attendance.png) adds the people marked here and the visitor count. Tap a name again to undo. Filtering searches names already on the page, keeps the full total and stays in place as a co-leader checks people in. Use **Add someone** to look up someone missing from the list. Count people without an account as visitors.

If a save loses its connection, **Reload attendance** to check what went through before tapping again. Without JavaScript, use the full list and the **Save** button for the visitor count. The page shows the total after each submission.

The [scheduling tests](../e2e/scheduling.spec.ts) cover monthly repeats, end dates and changes to the audience. The [attendance tests](../e2e/attendance.spec.ts) include a 30-person roster and a lost response after saving. The [timed trial with a leader](FIRST-CHURCH-CHECKS.md) still needs a real phone.

## A first visit

Try [three Fridays at Game night](first-visit.html). The welcome stays the same while the room, childcare and online options change. Use the [staff exercise and decision table](DISCOVERY.md) to see which details people rely on and who could keep them accurate. This is a fictional study. Staff input and a product decision are still needed before adding fields or filters.
