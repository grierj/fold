package app

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"fold/internal/accounts"
	"fold/internal/policy"
	"fold/internal/signups"
	"fold/internal/write"
)

var signupWarnings = map[string]string{
	"many":     tooMany,
	"full":     "That spot filled up before your change was saved. The list shows what's still open.",
	"limit":    "This list already has " + strconv.Itoa(policy.MaxSlotsPerDate) + " items.",
	"invalid":  "Check the name, title or note and try again.",
	"quantity": "Enter a quantity from 1 to " + strconv.Itoa(policy.MaxClaimQuantity) + ".",
	"needed":   "Enter a whole number up to " + strconv.Itoa(policy.MaxSlotNeeded) + " or leave it blank for no limit.",
}

// Keep the destination and rate limit tied to the action. Only a leader's
// Remove button appears on both pages. The command rechecks access and
// ownership inside the write, including the date of the slot or entry.
func (a *App) runSignup(w http.ResponseWriter, r *http.Request, c write.Command, done string) {
	f, ok := a.loadEvent(w, r, true, nil)
	if !ok {
		return
	}
	who := f.someone()
	manage := true
	switch c.(type) {
	case *signups.Claim, signups.UpdateClaim, signups.CancelClaim:
		manage = false
	}
	if who == nil || (manage && !policy.CanManageSignups(f.canManage(), f.date.State(a.clock.Now()))) {
		a.notFound(w, r)
		return
	}
	limit := a.limits.answers
	back, anchor := "/dates/"+f.date.UID+"?signup=", "#signup"
	if manage {
		limit = a.limits.eventChanges
		if _, remove := c.(*signups.RemoveClaim); !remove || r.PostFormValue("back") == "manage" {
			back, anchor = "/dates/"+f.date.UID+"/signup?done=", ""
		}
	}
	if !limit.Allow(who.Person.UID) {
		http.Redirect(w, r, back+"many"+anchor, http.StatusSeeOther)
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
	switch {
	case errors.Is(err, write.ErrNotAllowed), errors.Is(err, write.ErrSignedOut), errors.Is(err, signups.ErrNotFound):
		a.notFound(w, r)
		return
	case errors.Is(err, signups.ErrSlotFull):
		done = "full"
	case errors.Is(err, signups.ErrLimit):
		done = "limit"
	case errors.Is(err, signups.ErrUnchanged):
		done = "same"
	case errors.Is(err, signups.ErrInvalid):
		done = "invalid"
		if r.PostForm.Has("needed") && !policy.ValidSlotNeeded(signupNumber(r, "needed")) {
			done = "needed"
		} else if r.PostForm.Has("quantity") && !policy.ValidClaimQuantity(signupNumber(r, "quantity")) {
			done = "quantity"
		}
	case err != nil:
		a.serverError(w, r, err)
		return
	default:
		if claim, ok := c.(*signups.Claim); ok && claim.RSVPWritten {
			done = "going"
			if claim.RSVPWaiting {
				done = "waiting"
			}
		}
	}
	http.Redirect(w, r, back+done+anchor, http.StatusSeeOther)
}

// Only a blank limit means unlimited. Malformed input must fail validation.
func signupNumber(r *http.Request, key string) int {
	raw := strings.TrimSpace(r.PostFormValue(key))
	if key == "needed" && raw == "" {
		return 0
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return -1
	}
	return n
}

func (a *App) postSignupHeader(w http.ResponseWriter, r *http.Request) {
	a.runSignup(w, r, signups.UpdateHeader{DateUID: r.PathValue("uid"), Title: r.PostFormValue("title"), Note: trimLines(r.PostFormValue("note"))}, "saved")
}

func (a *App) postSignupTemplate(w http.ResponseWriter, r *http.Request) {
	a.runSignup(w, r, signups.AddPotluckTemplate{DateUID: r.PathValue("uid")}, "potluck")
}

func (a *App) postSignupAddSlot(w http.ResponseWriter, r *http.Request) {
	a.runSignup(w, r, &signups.AddSlot{DateUID: r.PathValue("uid"), Title: r.PostFormValue("title"), Needed: signupNumber(r, "needed"), Note: r.PostFormValue("note")}, "added")
}

func (a *App) postSignupEditSlot(w http.ResponseWriter, r *http.Request) {
	a.runSignup(w, r, signups.EditSlot{DateUID: r.PathValue("uid"), SlotUID: r.PathValue("slot"), Title: r.PostFormValue("title"),
		Needed: signupNumber(r, "needed"), Note: r.PostFormValue("note")}, "updated")
}

func (a *App) postSignupMoveSlot(w http.ResponseWriter, r *http.Request) {
	direction := r.PostFormValue("direction")
	if direction != "up" && direction != "down" {
		a.notFound(w, r)
		return
	}
	a.runSignup(w, r, signups.MoveSlot{DateUID: r.PathValue("uid"), SlotUID: r.PathValue("slot"), Up: direction == "up"}, "moved")
}

func (a *App) postSignupDeleteSlot(w http.ResponseWriter, r *http.Request) {
	a.runSignup(w, r, &signups.DeleteSlot{DateUID: r.PathValue("uid"), SlotUID: r.PathValue("slot")}, "deleted")
}

func (a *App) postSignupClaim(w http.ResponseWriter, r *http.Request) {
	a.runSignup(w, r, &signups.Claim{DateUID: r.PathValue("uid"), SlotUID: r.PathValue("slot"), Quantity: signupNumber(r, "quantity"),
		Note: r.PostFormValue("note"), AlsoGoing: r.PostFormValue("also_going") == "yes"}, "signed")
}

func (a *App) postSignupLeaderAdd(w http.ResponseWriter, r *http.Request) {
	a.runSignup(w, r, &signups.LeaderAddClaim{DateUID: r.PathValue("uid"), SlotUID: r.PostFormValue("slot"), PersonUID: r.PostFormValue("person"),
		OfflineName: r.PostFormValue("offline_name"), Quantity: signupNumber(r, "quantity"), Note: r.PostFormValue("note")}, "entry")
}

func (a *App) postSignupEditClaim(w http.ResponseWriter, r *http.Request) {
	a.runSignup(w, r, signups.UpdateClaim{DateUID: r.PathValue("uid"), ClaimUID: r.PathValue("claim"),
		Quantity: signupNumber(r, "quantity"), Note: r.PostFormValue("note")}, "updated")
}

func (a *App) postSignupCancelClaim(w http.ResponseWriter, r *http.Request) {
	a.runSignup(w, r, signups.CancelClaim{DateUID: r.PathValue("uid"), ClaimUID: r.PathValue("claim")}, "removed")
}

func (a *App) postSignupRemoveClaim(w http.ResponseWriter, r *http.Request) {
	a.runSignup(w, r, &signups.RemoveClaim{DateUID: r.PathValue("uid"), ClaimUID: r.PathValue("claim")}, "removed")
}
