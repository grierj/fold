package app

import (
	"database/sql"
	"encoding/hex"
	"net/http"

	"fold/internal/auditreq"
	"fold/internal/httpx"
	"fold/internal/keys"
	"fold/internal/people"
	"fold/internal/policy"
)

// Helpers every page shares: who may load it, the church's clock, and the
// public forms' mail allowance.

// signedIn loads a page for a signed-in person, or sends them to sign in.
func (a *App) signedIn(w http.ResponseWriter, r *http.Request, extra func(q *sql.Tx, f *pageFacts) error) (pageFacts, bool) {
	var f pageFacts
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		var err error
		if f, err = a.load(r.Context(), r, q); err != nil || f.session == nil || extra == nil {
			return err
		}
		return extra(q, &f)
	})
	if err != nil {
		a.serverError(w, r, err)
		return f, false
	}
	if f.session == nil {
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return f, false
	}
	return f, true
}

// anyone loads a page for whoever is signed in, a member or a guest (their
// notices), or sends them to sign in.
func (a *App) anyone(w http.ResponseWriter, r *http.Request, extra func(q *sql.Tx, f *pageFacts) error) (pageFacts, bool) {
	var f pageFacts
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		var err error
		if f, err = a.load(r.Context(), r, q); err != nil || f.someone() == nil || extra == nil {
			return err
		}
		return extra(q, &f)
	})
	if err != nil {
		a.serverError(w, r, err)
		return f, false
	}
	if f.someone() == nil {
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return f, false
	}
	return f, true
}

// adminPage loads a page only an admin may see, once their second factor's
// code is given in this session (people.BySession). An admin who has not
// given it is sent to give it, or to set it up, and back here; anyone else
// gets the not-found page.
func (a *App) adminPage(w http.ResponseWriter, r *http.Request, extra func(q *sql.Tx, f *pageFacts) error) (pageFacts, bool) {
	var f pageFacts
	var admin bool
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		var err error
		if f, err = a.load(r.Context(), r, q); err != nil {
			return err
		}
		admin = f.session != nil && policy.IsAdmin(f.session.Person.Policy())
		if !admin {
			return nil
		}
		// P17: every admin page says the log was asked for, for 30 days.
		now := a.clock.Now()
		asked, err := auditreq.Recent(r.Context(), q, now)
		for _, x := range asked {
			f.Asked = append(f.Asked, Notice{Tone: "warning", Text: x.Asker + " asked for the audit log on " + dayWords(x.At.In(viewerZone(f)), now) + " (" + x.Purpose + ").",
				Links: []LinkButton{{Label: "See the request", Href: auditPath + "/" + x.UID}}})
		}
		if err != nil || extra == nil {
			return err
		}
		return extra(q, &f)
	})
	if err != nil {
		a.serverError(w, r, err)
		return f, false
	}
	if !admin {
		if r.Header.Get("HX-Request") == "true" {
			w.Header().Set("HX-Refresh", "true")
		}
		if f.session == nil || !a.askSecondFactor(w, r, *f.session) {
			a.notFound(w, r)
		}
		return f, false
	}
	return f, true
}

// allowStrangerMail spends one unit of the allowance for mailing an address
// from a public form. Limits are spent in order and stop at the first
// refusal: a client, then an address from that client, then the address
// from anywhere, so one stranger cannot use up someone else's allowance.
func (a *App) allowStrangerMail(r *http.Request, email string) bool {
	client := httpx.ClientKey(a.cfg.Proxies.ClientIP(r))
	switch {
	case !a.limits.signinClient.Allow(client):
		a.log.Warn("public form: client limit reached; answered as usual")
	case !a.limits.signinPair.Allow(client + " " + a.inboxKey(email)):
		a.log.Warn("public form: address limit for this client reached; answered as usual")
	case !a.limits.signinAddress.Allow(a.inboxKey(email)):
		a.log.Warn("public form: address limit reached; answered as usual")
	default:
		return true
	}
	return false
}

// inboxKey is the inbox an address reaches, for counting mail to it, as a
// MAC: name+anything@example.org reaches name@example.org.
func (a *App) inboxKey(email string) string {
	return hex.EncodeToString(a.keys.MAC(keys.Inbox, []byte(people.InboxAddress(email)))[:16])
}
