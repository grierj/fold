package app

import (
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"

	"fold/internal/accounts"
	"fold/internal/httpx"
	"fold/internal/keys"
	"fold/internal/mail"
	"fold/internal/notices"
	"fold/internal/policy"
	"fold/internal/settings"
	"fold/internal/write"
)

// Email choices: the settings page, the unsubscribe link's page and the inbox's
// one-click POST, and the church's own email settings.

// switchHints say what each switch covers, under its name.
var switchHints = map[policy.Switch]string{
	policy.GroupUpdates:   "A group you started approved or not, being added to a group, invited or made a leader, and a group you're in deleted.",
	policy.EventUpdates:   "A new time or a date back on for something you answered, being made a host, and an event of your group opened wider.",
	policy.LeaderMessages: "Announcements from leaders, hosts and administrators, plus individual messages from group leaders and administrators. This includes copies of messages to a teen in your care.",
	policy.AdminNotices:   "Account requests and new groups waiting for an admin. If you turn this off, they still wait in your notices, without an email.",
}

type switchItem struct {
	Chip Chip
	Hint string
}

// choicesView is the email settings page. Each switch is a chip whose
// press posts the state it changes to.
type choicesView struct {
	Switches []switchItem
	All      Chip
	AllOff   bool
	Status   string
	Error    string
	Stopped  string // why their email is stopped, if it is
	// Broadcast is why the broadcast stream holds their announcements and reminders,
	// if it does; TurnOn offers to lift it, when it is their own unsubscribe.
	Broadcast string
	TurnOn    bool
	MyData    string // a guest's own data's download, from here
}

// stoppedLines say to a person why their email is stopped, and what to do.
var stoppedLines = map[policy.NoMail]string{
	policy.Bouncing:   "We can't reach your email address right now (it bounced). Ask an admin to check it.",
	policy.Complained: "Optional email to you is paused, because one of our emails was marked as spam. Sign-in links and news about dates you're going to still come. To get the rest again, ask an admin.",
}

// broadcastLines say why announcements and reminders don't reach them.
var broadcastLines = map[policy.NoMail]string{
	policy.Bouncing:         "Announcements and reminders can't reach your address right now (they bounced). Ask an admin to check it.",
	policy.BroadcastBlocked: "Announcements and reminders are stopped for your address. Ask an admin if you'd like them again.",
	policy.BroadcastStopped: "Announcements and reminders are stopped, because you unsubscribed from one in your email app.",
	policy.Complained:       "Announcements and reminders to you are paused, because one was marked as spam. To get them again, ask an admin.",
}

func choicesOf(m policy.Mailee, status, problem string) choicesView {
	v := choicesView{AllOff: m.Off[policy.AllOptional], Status: status, Error: problem,
		Stopped:   stoppedLines[policy.WhyNoMail(policy.EventUpdates, policy.Transactional, m)],
		Broadcast: broadcastLines[policy.BroadcastHeld(m)], TurnOn: policy.MayTurnBroadcastOn(m)}
	for _, s := range m.Switches() {
		on := !m.Off[s]
		name := policy.SwitchName[s]
		v.Switches = append(v.Switches, switchItem{Hint: switchHints[s], Chip: Chip{ID: "switch-" + string(s), Label: strings.ToUpper(name[:1]) + name[1:],
			Name: "set", Value: string(s) + map[bool]string{true: ".off", false: ".on"}[on], Type: "submit", Pressed: on, Disabled: v.AllOff}})
	}
	v.All = Chip{ID: "switch-all", Label: "Turn off all optional email", Name: "set", Value: "all" + map[bool]string{true: ".on", false: ".off"}[v.AllOff], Type: "submit", Pressed: v.AllOff}
	return v
}

// loadChoices loads the page for whoever is signed in, a member or a guest, with
// their choices.
func (a *App) loadChoices(w http.ResponseWriter, r *http.Request) (pageFacts, policy.Mailee, bool) {
	var m policy.Mailee
	f, ok := a.anyone(w, r, func(q *sql.Tx, f *pageFacts) error {
		var err error
		m, err = notices.MaileeOf(r.Context(), q, f.someone().Person.ID)
		return err
	})
	return f, m, ok
}

func (a *App) getEmail(w http.ResponseWriter, r *http.Request) {
	f, m, ok := a.loadChoices(w, r)
	if !ok {
		return
	}
	v := choicesOf(m, map[string]string{"saved": "Saved.",
		"broadcast-on":        "Turned back on. Announcements and reminders come to you again.",
		"broadcast-choices":   "Turned back on. Your email choices below still decide what comes.",
		"broadcast-unchanged": "Nothing changed: announcements and reminders weren't stopped.",
	}[r.URL.Query().Get("done")], "")
	v.MyData = myDataProblem(r)
	f.Data = v
	a.render(w, r, http.StatusOK, "email", "", f.page)
}

// postEmail saves one switch. With htmx it answers with the switches and
// "Saved"; without, it goes back to the page.
func (a *App) postEmail(w http.ResponseWriter, r *http.Request) {
	f, m, ok := a.loadChoices(w, r)
	if !ok {
		return
	}
	htmx := r.Header.Get("HX-Request") == "true"
	answer := func(status int, v choicesView) {
		f.Data = v
		block := ""
		if htmx {
			block, status = "choices", http.StatusOK // htmx swaps only a 200
		}
		a.render(w, r, status, "email", block, f.page)
	}
	name, state, _ := strings.Cut(r.PostFormValue("set"), ".")
	c := notices.SetMail{Switch: policy.Switch(name), Off: state == "off"}
	if state != "on" && state != "off" {
		answer(http.StatusUnprocessableEntity, choicesOf(m, "", "That could not be saved. Choose one of the switches on this page."))
		return
	}
	if !a.limits.profile.Allow(f.someone().Person.UID) {
		answer(http.StatusUnprocessableEntity, choicesOf(m, "", tooMany))
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
	switch {
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return
	case errors.Is(err, write.ErrNotAllowed):
		answer(http.StatusUnprocessableEntity, choicesOf(m, "", "That could not be saved. Choose one of the switches on this page."))
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	}
	if !htmx {
		http.Redirect(w, r, "/email?done=saved", http.StatusSeeOther)
		return
	}
	m.Off[c.Switch] = c.Off
	answer(http.StatusOK, choicesOf(m, "Saved.", ""))
}

// postBroadcastOn is "Turn them back on", for whoever is signed in, a member or
// a guest: their own choice, which nobody makes for them. The page after it
// promises announcements and reminders only when their switches, read again
// after the write, let both come.
func (a *App) postBroadcastOn(w http.ResponseWriter, r *http.Request) {
	f, m, ok := a.loadChoices(w, r)
	if !ok {
		return
	}
	if !a.limits.profile.Allow(f.someone().Person.UID) {
		f.Data = choicesOf(m, "", tooMany)
		a.render(w, r, http.StatusUnprocessableEntity, "email", "", f.page)
		return
	}
	c := &notices.TurnBroadcastOn{}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
	if err == nil && c.On {
		err = a.reader.Read(r.Context(), func(q *sql.Tx) error {
			m, err = notices.MaileeOf(r.Context(), q, f.someone().Person.ID)
			return err
		})
	}
	done := "broadcast-unchanged"
	switch {
	case !c.On:
	case policy.MailOn(policy.LeaderMessages, policy.Broadcast, m) && policy.MailOn(policy.EventUpdates, policy.Broadcast, m):
		done = "broadcast-on"
	default:
		done = "broadcast-choices"
	}
	switch {
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
	case errors.Is(err, write.ErrNotAllowed):
		// Held by more than their own unsubscribe since the page was
		// opened: the page says what holds it now.
		http.Redirect(w, r, "/email", http.StatusSeeOther)
	case err != nil:
		a.serverError(w, r, err)
	default:
		http.Redirect(w, r, "/email?done="+done, http.StatusSeeOther)
	}
}

// unsubscribeBody caps the one-click POST, which is never read: RFC 8058's
// body is "List-Unsubscribe=One-Click", and the token is the only proof.
const unsubscribeBody = 4 << 10

// unsubscribeAllowed spends the limits on an unsubscribe link before any
// lookup: one client, by method so a mail scanner's opens never use up an
// inbox's one-click, and then one token, counted by its hash.
func (a *App) unsubscribeAllowed(r *http.Request, token string) bool {
	if !a.limits.unsubClient.Allow(r.Method + " " + httpx.ClientKey(a.cfg.Proxies.ClientIP(r))) {
		return false
	}
	return !keys.TokenShape(token) || a.limits.unsubToken.Allow(hex.EncodeToString(keys.TokenHash(token)))
}

// unsubscribePage is the unsubscribe link's page: the one kind it turns off
// and its button; the answer after the button, the same for every link;
// or, for a link that does not work, the one page every such link gets.
type unsubscribePage struct {
	Works, Done bool
	Name        string
	Action      string
}

// getUnsubscribe shows the link's page. Opening it changes nothing, since mail
// scanners open links.
func (a *App) getUnsubscribe(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if !a.unsubscribeAllowed(r, token) {
		a.renderPlain(w, r, http.StatusTooManyRequests, "problem", problem{Title: "Please try again in a while",
			Text: "This link was opened many times in a short time, so it is resting.", Next: "Go to the home page", NextHref: "/"})
		return
	}
	var f pageFacts
	var o notices.OptOut
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		var err error
		if f, err = a.load(r.Context(), r, q); err != nil {
			return err
		}
		o, err = notices.LookUpOptOut(r.Context(), q, token, a.clock.Now())
		return err
	})
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	status := http.StatusOK
	if !o.Works {
		status = http.StatusNotFound
	}
	f.Data = unsubscribePage{Works: o.Works, Name: policy.SwitchName[o.Switch], Action: "/u/" + token}
	a.render(w, r, status, "unsubscribe", "", f.page)
}

// postUnsubscribe is the page's button and the inbox's one-click (RFC 8058):
// the one POST without a CSRF token besides the delivery webhook, proved by
// its link alone. Its body is never read, so it can do nothing but turn the
// link's own kind off. Every link, and a limit reached, gets the same
// answer.
func (a *App) postUnsubscribe(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	if a.unsubscribeAllowed(r, token) {
		if err := a.exec.Run(r.Context(), write.Anonymous(), notices.Unsubscribe{Token: token}); err != nil {
			a.serverError(w, r, err)
			return
		}
	} else {
		a.log.Warn("unsubscribe: limit reached; answered as usual")
	}
	a.renderPlain(w, r, http.StatusOK, "unsubscribe", unsubscribePage{Done: true})
}

// isOneClick is the route postUnsubscribe answers: POST /u/{token}, one
// segment and no more.
func isOneClick(r *http.Request) bool {
	rest, ok := strings.CutPrefix(r.URL.Path, "/u/")
	return ok && r.Method == http.MethodPost && rest != "" && !strings.Contains(rest, "/")
}

// emailSettings is the admin's form for the church's mailing address and
// where replies go.
type emailSettings struct {
	Church                      churchSettings
	Brand                       brandSettings
	Address, ReplyTo, Broadcast Field
	Postmark                    bool
	Errors                      []FieldError
	Status                      string
	Hook                        hookView
}

func emailSettingsForm(address, replyTo, broadcast string, postmark bool, errs map[string]string, status string) emailSettings {
	v := emailSettings{Status: status, Postmark: postmark, Broadcast: broadcastField(broadcast, errs["broadcast"]),
		Address: Field{ID: "address", Name: "address", Label: "Church mailing address",
			Hint:  "One line, such as 1234 W Main St, Boise, ID 83702. It goes at the foot of email people can turn off, as the law in many places asks.",
			Value: address, MaxLength: settings.MaxMailingAddress, Autocomplete: "street-address", Error: errs["address"]},
		ReplyTo: Field{ID: "reply_to", Name: "reply_to", Label: "Where replies go", Type: "email",
			Hint:  "Replies to announcements go here, such as the church office, and the privacy and terms pages give it for questions, so anyone can read it there. Leave it empty and replies go nowhere.",
			Value: replyTo, MaxLength: maxEmail, Autocomplete: "email", Error: errs["reply_to"]}}
	focusFirstError(&v.Address, &v.ReplyTo, &v.Broadcast)
	v.Errors = errorSummary(v.Address, v.ReplyTo, v.Broadcast)
	return v
}

func (a *App) getAdminSettings(w http.ResponseWriter, r *http.Request) {
	f, ok := a.adminPage(w, r, nil)
	if !ok {
		return
	}
	s := f.setup
	done := r.URL.Query().Get("done")
	v := emailSettingsForm(s[settings.MailingAddress], s[settings.ReplyTo], s[settings.PostmarkBroadcast], s[settings.MailProvider] == "postmark",
		nil, map[string]string{"saved": "Saved."}[done])
	v.Hook = a.hookSection(r, s)
	v.Church = churchSaved(s, map[string]string{"church-saved": "Saved."}[done])
	logoErr := ""
	if r.URL.Query().Get("too") == "logo-large" {
		logoErr = tooLargeLogo
	}
	v.Brand = brandSection(s, brandOpts{
		logoErr: logoErr,
		status: map[string]string{
			"brand-saved":  "Accent colour updated.",
			"logo-saved":   "Logo updated.",
			"banner-saved": "Banner updated.",
			"logo-removed": "Header image removed.",
		}[done],
	})
	f.Data = v
	a.render(w, r, http.StatusOK, "admin_settings", "", f.page)
}

// postAdminSettings checks both values before anything is saved: one line
// each, so neither can add a header, and the reply-to one plain address.
func (a *App) postAdminSettings(w http.ResponseWriter, r *http.Request) {
	f, ok := a.adminPage(w, r, nil)
	if !ok {
		return
	}
	address := strings.TrimSpace(r.PostFormValue("address"))
	rawReply := strings.TrimSpace(r.PostFormValue("reply_to"))
	replyTo := strings.ToLower(rawReply)
	rawStream := strings.TrimSpace(r.PostFormValue("broadcast"))
	stream := strings.ToLower(rawStream)
	errs := map[string]string{}
	if !settings.ValidStream(stream) {
		errs["broadcast"] = broadcastProblem
	}
	if !settings.ValidMailingAddress(address) {
		errs["address"] = "Write the address on one line, in 200 characters or fewer."
	}
	if replyTo != "" && !mail.ValidAddress(replyTo) {
		errs["reply_to"] = "Enter an email address like office@example.org, or leave it empty."
	}
	if len(errs) == 0 && !a.limits.profile.Allow(f.session.Person.UID) {
		errs["address"] = tooMany
	}
	if len(errs) == 0 {
		err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), settings.SaveEmail{Address: address, ReplyTo: replyTo, Broadcast: stream})
		switch {
		case errors.Is(err, write.ErrSignedOut):
			http.Redirect(w, r, "/signin", http.StatusSeeOther)
			return
		case errors.Is(err, write.ErrNotAllowed):
			a.notFound(w, r)
			return
		case err != nil:
			a.serverError(w, r, err)
			return
		}
		http.Redirect(w, r, "/admin/settings?done=saved", http.StatusSeeOther)
		return
	}
	v := emailSettingsForm(address, rawReply, rawStream, f.setup[settings.MailProvider] == "postmark", errs, "")
	v.Hook = a.hookSection(r, f.setup)
	v.Church = churchSaved(f.setup, "")
	v.Brand = brandSection(f.setup, brandOpts{})
	f.Data = v
	a.render(w, r, http.StatusUnprocessableEntity, "admin_settings", "", f.page)
}
