# Running the site

Every command here runs on the server, in the folder with `docker-compose.yml`.

## Email to work and school accounts

Personal Gmail and Outlook.com addresses get the site's email in the inbox. A work or school
address can be different: its organization may hold or discard mail from a sender it does not
know, without telling the person, even after Postmark reports the message as delivered. If
someone with such an address never gets a sign-in link, ask them to try a personal address, or
ask their organization's IT to allow mail from your church's sending domain.

## The church's mailing address and where replies go

An administrator sets both under Admin, Settings. The mailing address goes at the foot of every
email a person can turn off (group updates, event updates, messages from leaders, admin
notices), as the law in many places asks of such mail; until it is set, that mail goes out
without it and the settings page says so. "Where replies go" is the address replies to
announcements reach, such as the church office; left empty, replies go nowhere. The privacy
and terms pages give it as the address for questions, so anyone can read it there; left empty,
they say "the church office". Each is one line.

Every email a person can turn off carries a link that turns off just that kind, and the
one-click unsubscribe headers (RFC 8058). Whether an inbox shows its own Unsubscribe button
is the inbox's choice; Gmail and Outlook look for those headers on mail sent over https from
a domain that signs it. On announcements and reminders sent through Postmark, the inbox's
button is Postmark's instead; see "Announcements". Turning a
kind back on needs signing in, on the Email settings page. Sign-in links, account email and
news that changes whether someone should show up are always sent.

## Teen accounts

A teen aged 13 to 17 starts at **Ask for an account**. Their guardian needs an active adult account
and a separate inbox. The teen opens the link sent to their own inbox, gives their birth date and
enters the address their guardian uses to sign in. If the guardian joins later or the teen mistypes
the address, the teen can submit a fresh request.

In **Admin → Account requests → Review teen accounts and guardian consent**, check the birth date
and the named guardian with the family. Confirming the relationship sends the guardian a request
to review. A guardian who is an administrator needs another administrator to confirm their own
relationship, unless they are the only administrator. Once the guardian signs in and gives consent,
the teen gets their sign-in link.

The guardian can withdraw consent from **Your profile → Guardian consent for teen accounts**.
Withdrawal signs the teen out and releases their places on upcoming dates. Turning off or deleting
the guardian's account also ends their consent. At 18, the account follows the adult rules.

## Administrators

An administrator makes another from that person's page under Admin, People: Make an admin, for
an active adult member. It isn't offered for a guest, a teen, or an account that is waiting or
turned off. Remove as admin is on every administrator's page, your own included, but never for
the last one, so a site always has an administrator. Each asks first, and every administrator,
the person it is about included, is told at the bell and by email. A removed administrator
keeps their account, the groups they lead and the events they host; from their next click, no
admin page opens for them, and their authenticator app's secret and remembered browsers are
deleted, so made an administrator again they set it up again.

## Importing people

To bring the church's people in from a spreadsheet, an administrator opens Admin, People,
Import people. The file is a CSV file of at most 1 MB and 2,000 people. From Excel,
choose File, Save As, then "CSV UTF-8"; from Google Sheets, File, Download, then
"Comma-separated values". The page offers an example to download.

- **The columns.** The first row names them, in any order and any case: `name` (or
  `first name` and `last name`), `email`, and `groups` if you like, with several group names
  separated by semicolons. Other columns are skipped and the preview names them. Commas or
  semicolons between columns both work, and a cell may hold a line break if it is in quotes.
  A group name must match one active group's name, in any case; a waiting, archived or
  deleted group, or two groups with the same name, refuse the row.
- **The preview writes nothing.** It lists, counts first, who will get an account, who
  already has one, which groups each joins, and every row that can't be used and why: a
  missing or malformed name or address, an address in the file more than once (every row
  with it is refused, since only you know which is right), or a group name that matches no
  active group or more than one. Nobody's name or address is changed. Someone whose account
  request is waiting is approved, and a guest becomes a member, keeping their RSVPs;
  an active member only joins the groups listed for them; someone turned off, or an active
  member whose email bounces, is left as they are. The preview says when someone it changes
  can't be emailed because their email bounces. The file itself is never stored: what
  was read is kept sealed for an hour, for you alone, and a newer file replaces it.
- **Importing.** Tick "Everyone here is 18 or older" and press Import. It needs your
  authenticator app's code from the last ten minutes, so it may ask for it first. Every row is
  checked again against the site as it is then: someone who took an address since the
  preview is skipped, never joined to groups instead. The people are written about fifty at
  a time in the background, so a large file takes a few seconds to finish; the page that
  follows says what is under way.
- **What people get.** Everyone the import makes a member (new, approved, or a guest until
  now) gets one welcome email from the site, naming the church and the groups it put them in,
  and no other email. Its button signs them in once, within 24 hours; after that they
  ask for a new link at `/signin`, as anyone does. A former guest's links to manage their
  RSVPs stop working; they manage them signed in now. Joining a group is an administrator's
  direct add: each person is told at the bell, not by email, and can leave.
- **Limits.** An administrator can make at most 2,000 people members by import a day, counted
  when they press Import, and check 20 files an hour; a restart of the server forgets both
  counts. A restore drops any import that was
  waiting or under way in the backup: import the file again, and the people already in show
  as having an account.

## The administrators' authenticator app

Administrators open the admin pages with a 6-digit code from an authenticator app on their
phone (Google Authenticator, Microsoft Authenticator, 1Password, the iPhone's Passwords app) as
well as the emailed link. Everything else on the site needs only the link.

- **Setting it up.** The first admin page an administrator opens without one, the first
  administrator of a site that was running before this came in included, asks them to set it
  up: they scan a QR code with the app, or type the key shown under it, and enter the app's
  first code. Only then does it count. The page then shows ten recovery codes, once; they print
  them or save them away from the phone. Every administrator, them included, is emailed that
  they set it up, whatever their settings: if it wasn't them, reset it at once.
- **Someone made an administrator** is signed out everywhere, and any sign-in link they had
  stops working, so they set it up after a fresh sign-in by email: no session from before can
  set it up first.
- **Giving the code.** After signing in, the first admin page asks for the code and then opens.
  The browser is then remembered for 30 days, so each browser asks once a month. A code
  works once. Five codes that don't work in fifteen minutes pause code entry for that account
  for fifteen minutes, and twenty in a day pause it for a day; the page says until when,
  and a day's pause is emailed to every administrator, since someone may have that person's
  email. A reset lifts the pause, and so does a restart of the server, which forgets the count.
- **Forgetting a browser.** Signing out (which signs out everywhere), a reset, removing the
  administrator, turning their account off and a restore each forget every browser remembered
  for them.
- **Asked again.** Making new recovery codes and resetting another administrator's
  authenticator app need a code given in the last ten minutes, even in a remembered browser; the
  page asks for one first.
- **A lost phone.** On the code's page, "Use a recovery code instead". Each works once, and the
  administrator is emailed whenever one is used. "Your authenticator app" on their profile shows
  how many are left and makes ten new ones, which stops the old ones.
- **A lost phone and lost codes.** Another administrator opens their page under Admin, People
  and chooses "Reset their authenticator app". Check who is asking first: whoever then signs in
  with their email sets it up anew. The reset deletes the secret and the recovery codes, forgets
  their remembered browsers and signs them out everywhere; they and every administrator are
  emailed, whatever their settings, and the audit log records who did it. They set it up again
  on their next admin page.
- **No other administrator.** The person at the server runs:

  ```sh
  docker compose exec app /fold reset-second-factor pat@example.org
  ```

  It does the same as the reset above, from the server: the audit log records it as done from
  the server, and it prints the same answer whether or not that address had one, never prints
  the address, and writes it nowhere.

## The church's name, time zone and office email

Under Admin, Settings, "Your church". The name leads every page and email; it is one line of
at most 100 characters. The time zone is the one new events start in: every event already
scheduled keeps its own zone and its times, so changing it moves nothing. "Office email" is
the church office's address. Asking to open the audit log needs it set, and tells the office
at once (see "Asking for the audit log"). It stays private: no page shows it.

## The privacy and terms pages

Every page and every email links the church's privacy page (`/privacy`) and terms page
(`/terms`) at its foot, and anyone can read them, signed in or not. Nobody ticks a box to
agree to them.

Until an administrator edits them, each shows a built-in template filled in with the church's
name, "Where replies go" as the address for questions, and how long backups are kept. The templates are honest about what the
site keeps and where, but they are a starting point written for every church, not legal
advice. **Before the church goes live, someone who knows it should read both pages, change
anything that isn't true for it, and add what its own laws ask for**, such as a state's privacy
rules, a minimum age, or the name of the person responsible for its data.

Under Admin, Settings, "Privacy and terms", "Edit the privacy page" and "Edit the terms page"
each open a form with the page's words. Write in plain text: a blank line starts a new paragraph,
and web addresses beginning `http://` or `https://` become links; nothing else is formatting.
A page holds at most 20,000 characters. Save shows the words at once, with "Last updated" and
that day's date at the top. "Use the template again" puts the template back, after asking: copy
anything worth keeping first, because the church's own words are not kept anywhere else.

Once a page is saved it keeps the church's words, even when a newer release of Fold improves
the template; to see the newer template, copy your words aside and use the template again. A
page still showing the template follows the church's name and "Where replies go" when they
change, and its date moves with them. Saving words the page already has, or using the template
again while it shows, says nothing changed.

Email sent through Postmark asks Postmark not to track opens or links, whatever the account's
own settings say, since the privacy template says the site does no tracking. Each save is in the audit log as the page that changed, never its
words.

## Changing an email address

People change their own address from their profile. It takes three emailed links:
one to the address they have now, proving it is them; one to the new address, confirming it;
and then the old address is told, with a link that puts it back for seven days. Once the
change is made, every other device signed in to the account is signed out, every sign-in link
still out stops working, and their calendar feed is turned off, since its link may have been
seen; the page and the email to the old address say so, and they can turn it on again from
their profile. Putting it back does the same. Unsubscribe links in email already sent keep
working, since each can only turn one kind of email off.

- If the new address already belongs to someone at the church, nothing changes. The person
  sees what they would for any address, and the email to that address says someone tried to
  use it, so the site never tells a member whose address is whose.
- A bounce or spam mark belongs to the address it was about: a new address starts clean, and
  putting the old one back brings its mark back with it.
- **When someone's old mailbox no longer works**, the first link cannot reach them, so
  an administrator starts the change for them: on the person's page under Admin, People,
  "Change their email". Check who they are in person first, because whoever opens the link
  signs in as them from then on. Type the new address; the site emails a link to it alone, and
  nothing changes until the person opens it there. Then it works as their own change does: the
  old address is still sent its link to put things back. Every administrator is told by email,
  whatever their email settings, and the audit log records which administrator started it. The
  administrator never sees the link and is never signed in as the person. An administrator can
  start five of these an hour. Making someone an administrator cancels a change waiting for
  them; they can start their own again.
- **Not for an administrator**. No administrator can start a change for another
  administrator, or for themselves, since that would let one take over another's account. For
  an administrator whose old mailbox is gone, the person at the server runs:

  ```sh
  docker compose exec app /fold change-email old@example.org new@example.org
  ```

  It works for any active account, administrators included, and runs the same way: a link goes
  to the new address alone, nothing changes until the person opens it there, and every
  administrator is told by email. It prints the same answer whether or not an account has the
  old address, never prints either address, and writes them nowhere; the audit log records it as
  done from the server. An address that already belongs to someone gets no link, as above.

## Individual messages

Only administrators can see other people's email addresses. On an active group's Members
page, leaders and administrators can choose **Message** beside a member's name. The message
goes by email with replies routed to the church. It never appears in group announcements.
The sealed audit log keeps the subject, body, time and identifiers for the sender, group,
recipient and any guardian copied.

For a teen, Fold sends a separate copy to the verified, consenting guardian first. The
mail service must accept that copy before Fold sends the teen's email. Acceptance does
not guarantee inbox delivery. Both people must have **Messages from leaders** turned on
and be able to receive broadcast mail. Fold checks again before sending. The guardian
doesn't need to be in the group. These copies apply to individual messages.

Individual messages share the group's five-per-day allowance and use the same broadcast
stream as announcements. A guardian copy counts as part of the same message. If your
church has customized its privacy page, review its wording about email visibility and
guardian copies. Upgrading Fold preserves your edits.

## Announcements

Group leaders, the hosts of church-wide events and admins write announcements from a group's,
an event's or a date's page; admins can also write to everyone in the church from Admin,
Announcements. Each goes out from "*the author* via *the church*" on the church's sending
address, with replies going to "Where replies go" (or the sending address when that is empty).
A leader or host can send five a day to one group's or one event's people; admins have no
limit. Admins see every announcement under Admin, Announcements, and can try one again for the
people it failed for.

With Postmark, announcements go on the server's broadcast stream, which Postmark keeps apart
from sign-in links so a complaint about one cannot slow the other. In Postmark, open the
server, choose Message Streams, and create a Broadcasts stream if there is none; its id is
usually `broadcast`. If you gave it another id, enter it under Admin, Settings, "Postmark
broadcast stream". A church on SMTP sends announcements like every other email.

**Postmark's own unsubscribe**. On the broadcast stream, Postmark
adds its own "Unsubscribe" line at the foot of every announcement and reminder, and puts its
own address in place of the site's for the inbox's Unsubscribe button; a broadcast stream
cannot use the site's instead. Pressing either one stops both announcements and reminders to
that person at once.

The site mirrors it. Postmark tells the site through the webhook on the broadcast stream (see
"Bounces and spam complaints"; without that webhook the site never hears of it). From then on:

- No announcement or reminder is sent to them. Notices, sign-in links and other account email
  still come, since they go on the transactional stream.
- In the announcement composer they count among those who "won't get this email"; an
  administrator also sees why: "unsubscribed from announcements and reminders through their
  email app".
- Their page under Admin, People says "Unsubscribed from announcements and reminders through
  their email app since" and the day. There is no Clear: it is their choice.

The site's own link at the foot of each email ("Turn off messages from leaders", "Turn off event
updates") still turns off just that one kind.

To get them back, the person opens Email settings, which says "Announcements and reminders are
stopped, because you unsubscribed from one in your email app", and presses **Turn them back
on**. The site stops holding them back at once, and asks Postmark to lift its own stop too. If
Postmark will not, their notices say so, and the page offers the button again; an
administrator can also reactivate the address in Postmark, under the broadcast stream's
Suppressions, which the site hears of and follows. Nobody can turn them back on for them on the
site.

A scheduled announcement still goes after a restore. One that was going out at the moment the
backup was taken shows as failed for the people it had not reached; its author or an admin can
try again for them.

## Reminders

Each event has a reminder email, chosen in its form under More options: off, 2 hours, 1 day
(the default), 2 days or 1 week before each date. The site checks every 5 minutes. When a
date's time comes, the people going or maybe get a reminder and anyone on the waitlist a note
with their place, unless they turned event updates off. They go on the broadcast stream, like
announcements, with replies going to "Where replies go". Each date is reminded once, to the
people signed up when its time comes: changing its time afterwards sends the usual "time
changed" email instead. A date made, or its reminders turned on, less than half an hour before
it starts gets none, and turning reminders off stops any not yet sent.

After an upgrade that brings reminders, the first check reminds every date already inside its
reminder time, all at once. A restore from a backup taken before a date was reminded reminds it
again.

## Attendance

From a date's page, its group's leaders, a church-wide event's hosts and the administrators
open "Take attendance" once the date has begun. The list starts with everyone who said
Going or Maybe or is on the waitlist, marked "Guest" and "On the waitlist" where so; each tap
on a name saves at once. "Add someone who
came" finds any active member by name, and "Visitors without an account" is a number from 0
to 500, with nothing else kept about them. Leaders and hosts can take it until a week after
the date ends; after that they see only the count, and an administrator can still correct it.
Nobody takes it on a cancelled date. The date page shows the count ("12 came · 2 visitors")
to those running the event and to administrators, and to nobody else; names show only on the
attendance page. Once a date has ended it drops off the lists of what's coming up; the event's
page lists the dates that ended in the last 8 weeks under "Recent dates", for those running it
and for administrators, and its leaders and hosts also find it in the calendar's Week or Month
view. Each tap is written to the audit log by the date's
and the person's ids.

## Downloading data

**Your own.** Anyone signed in downloads their own data from their profile ("Download my
data"); a guest does it from their Email settings page. It is a zip of spreadsheets, built at
once: their profile, the groups they belong to or left, their RSVPs, their attendance, their
notices (as a kind and a time, since a notice's words name other people) and the kinds of email
they turned off, with times on their own clock (the church's if they have not set one). It
holds nobody else's name or address. A group or event they can no longer see, having left or
been removed, is named "A group you can no longer see" or "An event you can no longer see";
groups and events an administrator deleted are left out. Three a day.

**The church's.** Under Admin, Settings, "Download the church's data". The administrator
gives their authenticator app's code again if it was more than a few minutes ago, and the site
puts the zip together in the background: people (with their status and whether each is an
administrator), groups, memberships, events, dates (with visitor counts), RSVPs and attendance.
Deleted groups and events are left out, and so are video links, which can hold a meeting's
passcode. Deleted people are not in `people.csv`, nor anywhere else in it. It never holds sign-in links, sessions, authenticator secrets, mail settings or the
audit log. Once an hour for the whole church; a second press while it is being put together, or
once it is ready, just shows the page. It is put together only while the administrator who
asked is still signed in, in that browser, with their code given within 15 minutes; otherwise
nothing is made, and the bell says it could not be put together and to ask again.

When it is ready the page shows a Download button, and a notice arrives at the bell. Only the
administrator who asked can download it, and only within 24 hours; downloading it deletes it
from the server, and every administrator is emailed who downloaded it, whatever their
email choices (within the usual five always-sent emails a day to one person). Nothing about it
is ever a link in an email. A download cut off part way has still used it up: ask for it again,
after the hour if need be. Removing an administrator deletes any waiting for them.

While it waits, the zip is kept encrypted with the secret key in `exports/` in the data volume,
beside `backups/` and never inside it, so no backup holds it; the hourly cleanup deletes one
whose 24 hours are up. Copying the whole data volume elsewhere copies a waiting one too, still
encrypted. Each spreadsheet is UTF-8 with Excel's byte-order mark, times read like
`2026-11-29 19:00` (the church's clock for the church's data), and a cell that starts like a
formula (`=`, `+`, `-`, `@`, a tab or a carriage return) gets a leading `'` so the spreadsheet
shows it as text. The audit log records each ask that is accepted, each zip made or not made,
and each download, with counts and never what is in it; a press that is refused (too soon, or
nothing waiting) writes no row.

## Deleting a person

**Your own account.** "Delete my account" on the profile opens a page that says what goes and
what stays; the person types their name to confirm. It needs a sign-in made in the last
ten minutes: an older one gets a button that emails a fresh link, which brings them back to the
page in that browser. An administrator gives their authenticator app's code again instead. No
email follows: the page they see is enough. Guests have no profile, so a guest who wants to be
deleted asks an administrator, who deletes them.

**Someone else's.** An administrator deletes a member or a guest, turned off or not, from their
page under Admin, People: "Delete this person", behind a dialog, after giving their code again
if it was more than a few minutes ago. Another administrator is removed as one first,
which tells them. The person gets one last email, "Your account at *church* was deleted
by an admin", unless their address is stopped by a bounce; the address waits encrypted in
that email's job and is gone once it is sent. Every administrator is told at the bell and by
email, whatever their email choices; so they are when an administrator deletes their own
account. A member deleting their own account tells nobody.

**First.** Nobody is deleted while they are the only leader of an active group: make another
member a leader from the group's members page, or archive the group, or (for an administrator
doing it) choose who leads it next while turning their account off, then delete. The last
administrator cannot be deleted; make another first. A waiting or archived group they lead is
not counted, so it can lose its only leader; administrators still manage it from Admin, Groups.

**What goes.** The person is erased at once. Their row stays, blank, because the audit log and
other records point at it: no name, a placeholder address that can never receive mail, no
administrator role, and it can never be changed or signed in to again. Everything else of
theirs is deleted: memberships, RSVPs (seats they held go to the next people waiting),
attendance, hosting, their notices, sign-in links and sessions, their authenticator app and
remembered browsers, calendar feed, email choices, unsubscribe links, bounce records,
reminders, invitations to them, a change of email waiting, and mail waiting to go to them.
Open invitations they sent are cancelled, and so are announcements they scheduled. Every
import preview not yet confirmed, and every download of the church's data waiting, is deleted
too, since any of them may hold the person. If that fails, the file can't be downloaded, the
hourly cleanup tries again, the server's log names the `exports` folder (let the server's user
delete files there), and every administrator is told once at the bell. One being put together
at that moment is put together again afterwards. If the office email or where replies go (Admin,
Settings) was their address, it is cleared, and every administrator is told at the bell to give
it a new one.

**What stays.** Announcements they sent, on their group's or event's page, from "a former
member"; groups and events they started; notices to other people about them, which name
"a former member"; and the sealed audit log, which keeps what they sent through the site
and is opened only by the announced request. The audit log records each deletion with
counts of what went, never a name or an address. Their address is free afterwards: a new
account, an invitation or a later import with it is a new person. Importing an old spreadsheet
that still lists them makes them a new account and sends its welcome, so take them out of it
first.

**Backups and the audit log.** The nightly backups, kept for up to 14 days, still hold their
details until they age out, and the delete page and dialog say so; restoring one never
brings them back (below). Once those 14 days pass, the sealed audit log still holds the erased
person's random identifier and any messages they sent through the site, but the live
database no longer maps that identifier back to a name or email address.

## When no administrator is left

A restore erases again everyone deleted since the backup was taken. If the only administrator
in that backup has deleted their own account since, the restored site has none, and its log
says so at the restore and at every start. Make an active member one from the server:

```sh
docker compose exec app /fold make-admin mia@example.org
```

It answers the same whether or not an active member has that address, and never prints or
logs it. The person is signed out everywhere, signs in again by email, and sets up their
authenticator app before any admin page opens. It is in the audit log as done from the server,
and every administrator, them included, is emailed.

## Bounces and spam complaints

With Postmark, the site hears about bounces and spam complaints from Postmark's webhook. Set it up once:

1. Under Admin, Settings, "Bounces and spam complaints", choose Make a webhook secret. The page
   shows the webhook URL (`https://your-site/hooks/postmark`), a username and a password. It
   shows them this once; the site keeps only a fingerprint to check them against.
2. In Postmark, open the server, then the transactional stream, then Webhooks, and choose Add
   webhook. Paste the webhook URL, add basic auth with the username and password, and tick
   Bounce, Spam Complaint and Subscription Change. Postmark also takes the two inside the
   address, as `https://username:password@your-site/hooks/postmark`, if its form has no boxes
   for them.
3. Add the same webhook to the broadcast stream, which announcements and reminders go on.
   Postmark keeps webhooks per stream: without this one, their bounces never reach the site.
4. Use Postmark's Send test on each. It should succeed; its address is nobody's, so nothing
   changes.

Then:

- **A hard bounce** (the address does not exist, or its server refuses it for good) stops all
  email to that address, sign-in links included, until it is cleared. So do Postmark's other
  stops on the transactional stream: an address it found badly formed, or one deactivated or
  suppressed by hand in Postmark's own pages. The person's page under Admin, People says "Email bouncing since"
  and the day, and so does the person's own Email settings page, in its own words; a
  waiting account request says so beside it, since the approval email won't reach them. A soft
  bounce, such as a full mailbox, changes nothing. The sign-in form still answers as it does for
  every address; the link just isn't sent.
- **A spam complaint** about an email on the transactional stream stops the email a person can
  turn off: notices under a switch, announcements and reminders. Sign-in links, account email and news that changes whether
  someone should show up still go. The person's page says "Marked our email as spam on" and the
  day, and the person's own Email settings page says their optional email is paused.
- **An unsubscribe through Postmark's own link**, or the inbox's button on an announcement or
  a reminder, stops both for that person until they turn them back on (see "Announcements").
  It is not a bounce, and turns no switch off.
- **On the broadcast stream**, which announcements and reminders go on, every stop holds only
  those; sign-in links and notices still go. A hard bounce there shows on the person's
  page as "Announcements and reminders bouncing since", and a spam complaint as "Marked an
  announcement or reminder as spam on", each with Clear. A block the church makes there by
  hand, in Postmark's pages or its API, shows as "Blocked from announcements and reminders in
  Postmark since", with no Clear: reactivate the address on the broadcast stream to lift it.
  The person's own Email settings page says announcements and reminders are stopped for their
  address and to ask an admin, with no button to turn them back on.
- In the announcement composer, a person whose email bounces, who marked it as spam, who
  unsubscribed through their email app, or whom the church blocked in Postmark counts among
  those who "won't get this email", and the send and Try again leave them out. Leaders see only the count; administrators also see why.

**Clearing.** Postmark keeps its own list of addresses it will not send to (under each stream,
Suppressions), and an address that bounced or complained is on it too. Reactivating an address
there tells the site, which clears its own stop at once, so that is the one place to do
it. Postmark keeps one list per stream, and so does the site: reactivating an address on one
stream clears only the stops that came from that stream, so an address that bounced on both
is reactivated on both. Clear on the person's page, beside each one, clears only the site's; if Postmark still lists
the address, reactivate it there as well, or Postmark goes on refusing it. A person's own
unsubscribe from announcements and reminders is lifted only by reactivating the address on the
broadcast stream, or by the person.

If no administrator can sign in, because the only one's address is the one bouncing, clear it
from the server:

```sh
docker compose exec app /fold clear-bounce pat@example.org
```

It clears the bounce and any spam complaint on that address, but not the person's own
unsubscribe, says whether there was one, and writes the address nowhere. The audit log records it as done from the server.

**A new secret.** If the secret was lost, or seen by someone it should not have been, choose
Make a new secret and paste it into both of Postmark's webhooks. The old one stops working at
once. A restore brings back the secret the backup had; if you made a new one since, make
another and paste it into Postmark again.

**On SMTP**, nothing reports bounces to the site. A bounce comes back as an email to the
address the site sends from (the "Send email from" address at setup), and spam complaints are
not reported at all. The site keeps emailing such an address. Whoever reads that mailbox can
let the person know, or ask them for an address that works.

## Backups

A backup is taken every night at 3 am, church time, and the newest 14 are kept in the app's
data volume. Each has a checkpoint file beside it naming the audit log's last row and hash
at that moment. A backup's name is the time it was taken in UTC, not church time: in Boise
(UTC−7), the backup of 3 am on 25 November is `20261125-100000`. `fold backups` gives each
one's time in UTC too.

```sh
docker compose exec app /fold backups     # list them
docker compose exec app /fold backup      # take one now
```

The backups live on the same server as the site. A failed disk or a lost server takes them
too, so copy them somewhere else now and then, or turn on your VPS provider's own backups.
The files are in the `data` volume, under `backups/`:

```sh
docker compose cp app:/data/backups ./backups-copy
docker compose cp app:/data/erased.list ./backups-copy/erased.list   # once anyone has been deleted
```

A copy of the backups does not carry the secret key (it is in `.env`), so the saved mail
settings in it cannot be read without that key.

## Restoring a backup

Go to **Admin → Settings → View backups**. Choose **Review backup** beside the date and
time you want. Check the time zone and make sure an administrator can still use the email
address and authenticator they had then. Review what will change, check the confirmation
box and choose **Restore this backup**. If you’re asked for a fresh code, you’ll return to
the review page to confirm again.

Visitors will see “We’ll be right back” while the site pauses. Wait for the page to refresh
automatically, or use **Try again** if JavaScript is off. Forms submitted during the pause
aren’t saved or sent again. If the backup fails its checks, the site resumes with its
current data. You can review a different backup.

If you’re working from the server, this command uses the same maintenance window.

```sh
docker compose exec app /fold restore 20261125-100000
```

During the pause, Fold finishes requests and jobs already in progress, drains queued
account requests and blocks other server commands that could change the data. It saves
a copy of the current database, then checks the selected backup and its audit checkpoint
in a separate file. Before replacing the database in one step, it prepares that file.

- Everyone is signed out. Sign-in links and calendar feeds stop working. Members can turn
  their feed back on from their profile and add the new link to their calendar. Unsubscribe
  links in email already sent keep working because each can only turn email off.
- The audit log records the restore and, for a restore from the site, who requested it.
  An open or approved request to read the audit log is stopped. Every administrator and
  the office are told about the stopped request.
- Anyone deleted since the backup was taken is erased again before the site resumes.

Anything changed since the backup was taken is gone. That includes email choices: email
choices made since this backup are lost; people may need to turn them off again. It includes
authenticator apps: one reset since the backup, perhaps for a lost phone, comes back, so reset
it again; and administrators set up since the backup set theirs up again. Everyone signs in
afresh and every remembered browser is forgotten, so every administrator gives a code again; no
session from the backup counts as having given one. A restore also
brings back bounces and spam complaints that were cleared after the backup was taken; clear them
again. An unsubscribe from announcements and reminders made since is lost on the site, but Postmark
keeps its own stop, so those emails still don't reach them; one turned back on since comes back,
and they press Turn them back on again. Nothing
keeps them outside the backup, and the restore command says so
when it finishes. If you know who turned email off in that time, let them know.

**Teen consent also returns to the backup date.** If a guardian withdrew consent after that date,
the restored account can receive a new sign-in link. The guardian can withdraw consent again
from their profile, or an administrator can turn off the teen’s account.

**Deleted people stay deleted.** Each deleted person's random id is added to `erased.list` in the
data volume, beside the database and outside `backups/`, before the deletion is saved. On every
start, and in every restored backup before it goes live, the site erases anyone on that list
again, and the audit log says so ("erased again"); `fold restore` never brings a deleted person
back, nor does a backup put back by hand. Never edit or delete `erased.list`; it holds random
ids, nothing personal. A copy of the whole disk or the whole data volume, such as a VPS
provider's snapshot, carries the list as it was then: putting one back that was made before
someone was deleted brings that person back. Delete them again afterwards. When you copy the
backups somewhere else, copy `erased.list` with them, and put it back in the data volume
before restoring them on a new server.

If the site will not start, stop the app and restore the backup:

```sh
docker compose stop app
docker compose run --rm app restore 20261125-100000
docker compose up -d
```

With the app stopped, the restore moves the old database files to a private
`before-restore-<time>` folder in the data volume. This keeps the files available even if
the old database is damaged or came from a newer release. These folders do not appear in
`fold backups`. Fold removes them once they are 14 days old, during hourly cleanup or when
the app starts.

## Upgrading, and going back

Paste step 2 of `docs/INSTALL.md` again with the new release's number on the `VERSION` line,
then run `docker compose up -d`. Everyone stays signed in. Step 2 replaces `docker-compose.yml`
and the `Caddyfile` with the release's own, so changes made to them by hand are lost, and leaves
a new `.env.example` beside `.env`, which it keeps, changing only its `VERSION`.

Only a release that changes the database takes a copy first, as an ordinary backup, listed by
`fold backups` as "before upgrading from schema N".

Use 0.6.0 or later for a rollback. Earlier versions can bring deleted accounts back because
they do not reapply the erased list.

Paste step 2 again with the older release's number on the `VERSION` line. That puts back the
older release's `docker-compose.yml` and `Caddyfile` too.

If the upgrade did not change the database schema, run `docker compose up -d --wait`.

If the upgrade changed the database schema, restore its "before upgrading" backup before
starting the older release. This loses everything done on the site since that backup.
Replace `20261125-100000` below with the name of that backup.

```sh
# after pasting step 2 with the older VERSION:
docker compose stop app &&
docker compose run --rm app restore 20261125-100000 &&
docker compose up -d --wait
```

If you went back to 0.6.0 through 0.6.3, open the site and check that your data is there.
Then run the command below. It uses 0.6.4 to check the running database's audit log and
delete every offline restore copy from the data volume. Regular backups stay available.
These older releases have no automatic cleanup for offline restore copies. Run the same
command after any further offline restore while you are on one of those releases.

```sh
VERSION=0.6.4 docker compose run --rm --no-deps app discard-restore-copies
```

## Checking the audit log

The audit log is checked every morning. If the check finds a problem, every administrator
is emailed. Once a month every administrator is also emailed the current checkpoint, so a
later rewrite of the log would show. To check it by hand:

```sh
docker compose exec app /fold verify
```

## Asking for the audit log

The site keeps a sealed log of every change people make: who did what and when, by
random ids and never names or addresses, with the words of announcements and messages.
No page shows it. An administrator can ask to open it, under Admin, Settings, "Ask for the
audit log", and asking sets off something serious on purpose.

**Asking.** The administrator gives their authenticator app's code again if it was more than
ten minutes ago, then chooses why (a safeguarding concern, a legal request or a security
incident) and what (everything about one person, chosen by name; a range of dates, on the
church's clock, which the request keeps, so its days stay the same if the time zone is
changed later; or everything). It is refused while the office email is unset, while
another request is unfinished (the church has one at a time), and within a day of that
administrator's last request. The request is written to the audit log.

**Who is told, at once.** Every administrator and the office address are emailed who asked,
when, why and for what (the person's name, if one was chosen), whatever their email choices.
These are security notices that must not be suppressible, so they also go outside the usual
five always-sent emails a day: nobody can be kept from
hearing by being sent other mail first. Every administrator also gets it at the bell, and for
30 days every admin page says who asked, on which day and why, with a link to the request.
Each later step (approved, refused, withdrawn, lapsed, downloaded, stopped) is written to the
log and emailed the same way to every administrator and the office. A leader who is also an
administrator gets one email, as an administrator. Leaders are told only of the asking. Each email to the office goes to
the address set when it was queued, so changing the setting afterwards doesn't redirect it.

**Who can approve.** Another administrator who has been one for 30 days or more, with
their code given in the last ten minutes, approves or refuses on the request's page;
approving is confirmed in a dialog. An administrator made in the last 30 days can't approve,
and doesn't count as another administrator, so a second account made to approve one's own
request is no help. An administrator a request about one person is about may still approve
or refuse it, as ruled; every other administrator and the office hear what they chose. The
asker can withdraw it until it is decided; removing the asker as an administrator withdraws
it too, in the same step, and every administrator, the office and the asker are told. A
request nobody decides lapses after 7 days, and nothing is released. Once approved, the file is
put together only after every email telling of the request, the asking's and the approval's,
has gone: one still being retried is waited for, and one that could not be sent holds it, so
it fails closed, and it lapses 7 days after the approval. The date someone became an administrator is kept on their account; for
administrators from before this release it was taken from their latest promotion in the
audit log.

**With nobody to approve it.** When no administrator but the asker has been
one for 30 days or more, every leader of an approved, active group other than the asker is
emailed too, and the request's page and the emails say why. A leader whose address has
bounced isn't counted as another leader, since the site can't reach them. There is
no approval and no hold: the file is put together once every one of those emails has gone.
If one of them still can't be sent after its retries, nothing is released (it fails closed,
and the request's page says so), and the request lapses after 7 days unless the asker
withdraws it first. If nobody but the asker leads an active group, the request is refused,
office email or not, and the page says what is needed first.

**The release.** One file, `fold-audit-log.jsonl`, of JSON lines. The first line is a report:
the request, when the file was made, whether the whole chain was intact at that moment (the
same check as `fold verify`), where it broke if not, and the checkpoint, the last row's
number and hash, to compare with the checkpoints in backups and the monthly emails. Then one
line per row asked for (for one person, every row where they are the actor or a subject; for
dates, every row in those days), with its number, time, action, actor and subjects (random
ids: `/admin/people/<id>` is that person's page), details, text, and its own hash and the one
before it, exactly as the chain holds them, so anyone can check each row; the report says how.
While it waits, the file is kept encrypted with the secret key in `audit-releases/` in the
data volume, beside `backups/` and never inside it, so no backup holds it. Only the
administrator who asked can download it, once, within 24 hours, with a Download button behind
their code; it is never a link in an email. Downloading deletes it from the server, is written
to the log, and tells every administrator and the office. A download cut off part way has
still used it up: ask again, the next day. One nobody downloads is deleted after 24 hours. One
that no longer opens, because the secret key was changed and `SECRET_KEY_PREVIOUS` removed
since it was made, is deleted when the asker tries to download it, and the page says to ask
again. Deleting a person's account leaves it: it is a copy of the sealed log, which keeps what
people sent.

**After a restore.** A restore cancels the email waiting in the backup, so a request open or
approved in it may never have been announced. It is stopped instead, before the restored
database goes live: nothing is released, the audit log says so, and every administrator and
the office are emailed afresh that it was stopped and can be asked for again. An email the
site cancelled never counts as sent.

**What it can't do.** Someone with access to the server itself can read the file while it
waits, or destroy it, and could change the database. The log makes tampering evident, through
the checkpoints that leave the server in backups and emails; it can't make it impossible.

There is no server command that opens the log, and no way around asking. `fold verify` checks
the chain without showing it.

## Rotating the secret key

Do this if `.env` may have been seen by someone it should not have been.

1. Put the current value of `SECRET_KEY` in `SECRET_KEY_PREVIOUS`.
2. Set `SECRET_KEY` to a new `openssl rand -hex 32`.
3. Run `docker compose up -d`. On start the site re-encrypts the saved mail settings and the
   administrators' authenticator app secrets with the new key and says so in its log. Recovery
   codes need nothing: each is checked with its administrator's own secret. Postmark's webhook secret is kept as a hash, not
   encrypted, so it keeps working.
4. Remove `SECRET_KEY_PREVIOUS` and run `docker compose up -d` again.

Keep the old key with the church's records for as long as you keep backups taken before
the change (14 nights on the server, longer for copies kept elsewhere). Restoring one of
those backups needs it: set it as `SECRET_KEY_PREVIOUS` first. A restore refuses a backup
whose mail settings or authenticator app secrets open with neither key, rather than leave the site
unable to send sign-in links or open its admin pages.

A download of the church's data still waiting when `SECRET_KEY_PREVIOUS` is removed no longer
opens; its page says it has gone, and the administrator asks for it again. So does a released
audit log waiting for its download: its page says it could not be opened, and the asker asks
again. To keep one, wait until it is downloaded, or 24 hours, before removing the old key.

Anyone in the middle of filling in a form sees "That page was out of date" once. Nobody is
signed out. Each use of the key (form tokens, saved settings, emails waiting to go, the
setup code, authenticator app secrets) has its own key derived from the secret.

## Where the setup code is

Until setup is finished, `docker compose exec app /fold setup-code` prints it. It is also in
the log (`docker compose logs app`). It changes each time the app starts.
