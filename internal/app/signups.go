package app

import (
	"cmp"
	"net/http"
	"strconv"
	"time"

	"fold/internal/policy"
	"fold/internal/signups"
)

type signupBlock struct {
	UID, Title, Note string
	LiveVer          uint64
	Manage           *LinkButton
	Status, Warning  string
	Reminder         bool
	Slots            []signupSlot
}

type signupSlot struct {
	Title, Note, Summary string
	Entries              []signupEntry
	Claim                *claimForm
	GuestHref            string
}

// Only the fields this viewer may see reach the template. Anonymous notes
// carry neither the person's identity nor a link to the underlying claim.
type signupEntry struct {
	Name, Note  string
	Teen, Guest bool
	Quantity    int
	Edit        *claimForm
	Remove      *Dialog
}

type claimForm struct {
	Action, CSRF   string
	Note, Quantity Field
	AlsoGoing      *Choice
}

func claimFields(f eventFacts, uid, note string, quantity int) (Field, Field) {
	n := Field{ID: "dish-" + uid, Name: "note", Label: "What are you bringing?", Value: note, MaxLength: policy.MaxClaimNote}
	if policy.CanSeeDate(nil, f.event.Policy(false), f.date.Visibility, f.group.Policy(), policy.NoMembership) {
		n.Hint = "Visible to anyone viewing this date, without your name — leave personal details out."
	}
	q := Field{ID: "quantity-" + uid, Name: "quantity", Label: "Quantity", Type: "number", Inputmode: "numeric", Required: true, Value: strconv.Itoa(quantity)}
	return n, q
}

func newClaimForm(f eventFacts, slot signups.Slot, offerGoing bool) claimForm {
	var c claimForm
	c.Note, c.Quantity = claimFields(f, slot.UID, "", 1)
	if slot.Needed-slot.Claimed == 1 {
		c.Quantity = Field{}
	}
	if offerGoing {
		c.AlsoGoing = &Choice{ID: "going-" + slot.UID, Name: "also_going", Type: "checkbox", Value: "yes", Label: "Also mark me as Going", Checked: true}
	}
	return c
}

func slotSummary(s signups.Slot) string {
	if s.Needed == 0 {
		return strconv.Itoa(s.Claimed) + " signed up"
	}
	of := " of " + strconv.Itoa(s.Needed)
	if s.Claimed >= s.Needed {
		return "Full (" + strconv.Itoa(s.Claimed) + of + ")"
	}
	return strconv.Itoa(s.Needed-s.Claimed) + of + " left"
}

func (a *App) signupView(r *http.Request, f eventFacts, af answerFacts, now time.Time) signupBlock {
	d, list := f.date, af.signup
	b := signupBlock{UID: d.UID, LiveVer: af.liveVer, Note: list.Note}
	base := "/dates/" + d.UID
	if policy.CanManageSignups(f.canManage(), d.State(now)) {
		label := "Add sign-up list"
		if len(list.Slots) > 0 {
			label = "Manage sign-up list"
		}
		b.Manage = &LinkButton{Kind: "secondary", Label: label, Href: base + "/signup"}
	}
	done := r.URL.Query().Get("signup")
	if done == "full" {
		b.Warning = signupWarnings[done]
	}
	if len(list.Slots) == 0 && list.Title == "" && list.Note == "" && b.Warning == "" {
		return b
	}
	b.Title = cmp.Or(list.Title, "Sign-up list")
	p, ev, g := f.viewer(), f.ev(), f.group.Policy()
	ended := !d.EndsAt.After(now)
	canClaim := policy.CanClaimSignup(p, ev, d.Visibility, g, f.rel, d.Cancelled(), ended)
	canAnswer := policy.CanAnswer(p, ev, d.Visibility, g, f.rel, d.Cancelled(), ended)
	if f.guest != nil {
		canClaim = policy.GuestCanClaimSignup(ev, d.Visibility, g, d.Cancelled(), ended)
		canAnswer = af.mine != policy.AnswerWaiting && policy.GuestCanAnswer(ev, d.Visibility, g, d.Cancelled(), ended)
	}
	csrf := a.csrfToken(r)
	mine := false
	for _, slot := range list.Slots {
		entries, owns := signupEntries(f, slot, now, csrf, false)
		mine = mine || owns
		row := signupSlot{Title: slot.Title, Note: slot.Note, Summary: slotSummary(slot), Entries: entries}
		if !d.NeedsRoom && policy.SlotHasRoom(slot.Needed, slot.Claimed, 1) {
			switch {
			case canClaim:
				c := newClaimForm(f, slot, canAnswer && af.mine != policy.AnswerGoing && af.mine != policy.AnswerWaiting)
				c.Action, c.CSRF = base+"/signup/slots/"+slot.UID+"/claim", csrf
				row.Claim = &c
			case a.guestOpen(f):
				row.GuestHref = base + "/guest?slot=" + slot.UID
			}
		}
		b.Slots = append(b.Slots, row)
	}
	b.Reminder = mine && af.mine == policy.AnswerCant && !d.Cancelled() && !ended
	if f.someone() != nil {
		b.Warning = signupWarnings[done]
		switch {
		case done == "signed" && mine:
			b.Status = "Signed up."
		case done == "going" && mine && af.mine == policy.AnswerGoing:
			b.Status = "Signed up, and you're going."
		case done == "waiting" && mine && af.mine == policy.AnswerWaiting:
			b.Status = "Signed up. All seats are taken, so you're on the waitlist."
		case done == "updated" && mine:
			b.Status = "Updated."
		case done == "removed":
			b.Status = "Removed from the sign-up list."
		}
	}
	return b
}

func signupEntries(f eventFacts, slot signups.Slot, now time.Time, csrf string, manage bool) ([]signupEntry, bool) {
	p, ev, g, d := f.viewer(), f.ev(), f.group.Policy(), f.date
	names := policy.CanSeeClaimNames(p, ev, d.Visibility, g, f.rel)
	notes := policy.CanSeeAnonymousClaimNotes(p, ev, d.Visibility, g, f.rel)
	teen := policy.RunsAttendance(p, ev, g, f.rel)
	remove := !d.Cancelled() && policy.CanRemoveSignupClaim(f.canManage(), d.State(now).Started)
	who := f.someone()
	mine := false
	var rows []signupEntry
	for _, entry := range slot.Claims {
		owns := who != nil && who.Person.ID == entry.PersonID
		mine = mine || owns
		row := signupEntry{Quantity: entry.Quantity}
		if names || owns || notes {
			row.Note = entry.Note
		}
		switch {
		case names:
			row.Name, row.Teen, row.Guest = entry.Name, entry.Teen && teen, entry.Guest
		case owns:
			row.Name = "You"
		case row.Note == "":
			continue
		}
		base := "/dates/" + d.UID + "/signup/claims/" + entry.UID
		if !manage && policy.CanEditOwnClaim(p, f.guest != nil, owns, ev, d.Visibility, g, f.rel, d.Cancelled(), !d.EndsAt.After(now)) {
			n, q := claimFields(f, entry.UID, entry.Note, entry.Quantity)
			row.Edit = &claimForm{Action: base + "/edit", CSRF: csrf, Note: n, Quantity: q}
			row.Remove = removeEntry(entry.UID, "your entry", slot.Title, base+"/cancel", csrf)
		} else if names && remove && (manage || !owns) {
			row.Remove = removeEntry(entry.UID, row.Name, slot.Title, base+"/remove", csrf)
			if manage {
				row.Remove.Hidden = []Hidden{{"back", "manage"}}
			}
		}
		rows = append(rows, row)
	}
	return rows, mine
}

func removeEntry(uid, name, title, action, csrf string) *Dialog {
	return &Dialog{ID: "remove-claim-" + uid, OpenKind: "ghost", OpenLabel: "Remove", OpenName: "Remove " + name + " from " + title,
		Title: "Remove " + name + " from " + title + "?", Text: "This removes just this entry. RSVPs stay the same.",
		CancelLabel: "Keep it", ConfirmLabel: "Remove", ConfirmKind: "danger", Action: action, CSRF: csrf}
}
