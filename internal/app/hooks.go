package app

import (
	"cmp"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"fold/internal/accounts"
	"fold/internal/httpx"
	"fold/internal/mail"
	"fold/internal/notices"
	"fold/internal/settings"
	"fold/internal/write"
)

// Postmark's webhook (R60): bounces, spam complaints and unsubscribes at
// Postmark, proved by the secret an admin made on the settings page.

const (
	hookPath = "/hooks/postmark"
	// hookBody caps a webhook record; Postmark's are a few kilobytes, a
	// bounce's copy of the message included.
	hookBody = 64 << 10
)

// isHook is the route postPostmarkHook answers, exactly.
func isHook(r *http.Request) bool { return r.Method == http.MethodPost && r.URL.Path == hookPath }

// postPostmarkHook takes one webhook record. The body's declared size is
// refused first (httpx.LimitBody), then one client's rate, then the
// credential; nothing is read before it is proved, and the credential, the
// body and its address never reach the log. A record Fold does not act on
// is answered 200, so Postmark stops sending it; one that could not be
// saved is answered 500, so Postmark sends it again.
func (a *App) postPostmarkHook(w http.ResponseWriter, r *http.Request) {
	if !a.limits.hookClient.Allow(httpx.ClientKey(a.cfg.Proxies.ClientIP(r))) {
		http.Error(w, "Too many requests.", http.StatusTooManyRequests)
		return
	}
	user, password, ok := r.BasicAuth()
	var allowed bool
	var broadcast string
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		s, err := settings.Load(r.Context(), q)
		allowed = ok && s.Webhook() && s.HookAllows(user, password)
		broadcast = cmp.Or(s[settings.PostmarkBroadcast], mail.DefaultBroadcast)
		return err
	})
	if err != nil {
		a.log.Error("postmark webhook: read", "err", err)
		http.Error(w, "Something went wrong on our side.", http.StatusInternalServerError)
		return
	}
	if !allowed {
		a.log.Warn("postmark webhook: refused a request without the secret")
		w.Header().Set("WWW-Authenticate", `Basic realm="webhook"`)
		http.Error(w, "Unauthorized.", http.StatusUnauthorized)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "That was too large to send.", http.StatusRequestEntityTooLarge)
		return
	}
	if report, ok := mail.ParsePostmark(body, broadcast); ok {
		if err := a.exec.Run(r.Context(), write.System(), notices.Report{Report: report}); err != nil {
			a.log.Error("postmark webhook: save", "err", err)
			http.Error(w, "Something went wrong on our side.", http.StatusInternalServerError)
			return
		}
	}
	w.WriteHeader(http.StatusOK)
}

// hookView is the settings page's webhook section. URL, User and Password
// are set only on the page that made the secret: the server keeps its hash
// alone and cannot show it again.
type hookView struct {
	Webhook, Set, Shown bool
	From                string // where an SMTP church's bounces come back to
	URL, User, Password Field
	Replace             Dialog
	Status, Error       string
}

func (a *App) hookSection(r *http.Request, s settings.Settings) hookView {
	return hookView{Webhook: s.Webhook(), Set: s.HookPrint() != "", From: s[settings.MailFrom],
		Replace: Dialog{ID: "hook-new", OpenLabel: "Make a new secret", OpenKind: "secondary", Title: "Make a new secret?",
			Text:        "The secret Postmark has now stops working at once. Until you paste the new one into Postmark's webhooks on both streams, bounces and spam complaints aren't recorded.",
			CancelLabel: "Keep this secret", ConfirmLabel: "Make a new secret", ConfirmKind: "primary",
			Action: "/admin/settings/webhook?replaces=" + s.HookPrint(), CSRF: a.csrfToken(r)}}
}

// postWebhookSecret makes the webhook's secret, or a new one, and shows it
// on the page it answers with, never in an address or a redirect.
func (a *App) postWebhookSecret(w http.ResponseWriter, r *http.Request) {
	f, ok := a.adminPage(w, r, nil)
	if !ok {
		return
	}
	s := f.setup
	v := emailSettingsForm(s[settings.MailingAddress], s[settings.ReplyTo], s[settings.PostmarkBroadcast], s[settings.MailProvider] == "postmark", nil, "")
	v.Hook = a.hookSection(r, s)
	v.Church = churchSaved(s, "")
	v.Brand = brandSection(s, "", "", "", "")
	status := http.StatusOK
	c := &settings.NewHook{Replaces: r.URL.Query().Get("replaces")}
	var err error
	if a.limits.webhook.Allow(f.session.Person.UID) {
		err = a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), c)
	} else {
		v.Hook.Error, status = tooMany, http.StatusUnprocessableEntity
	}
	switch {
	case v.Hook.Error != "":
	case errors.Is(err, settings.ErrHookUnchanged):
		// Sent again, or from an older page: the newest secret stands.
		v.Hook.Status = "Postmark's webhook has its secret, and the newest one still works."
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
		return
	case errors.Is(err, write.ErrNotAllowed):
		a.notFound(w, r)
		return
	case err != nil:
		a.serverError(w, r, err)
		return
	default:
		v.Hook.Set, v.Hook.Shown = true, true
		v.Hook.Status = "Made. Copy these into Postmark now."
		if c.Replaced {
			v.Hook.Status = "Made a new secret. The one before it no longer works."
		}
		v.Hook.URL = Field{ID: "hook-url", Name: "hook_url", Label: "Webhook URL", Value: a.origin + hookPath, ReadOnly: true}
		v.Hook.User = Field{ID: "hook-user", Name: "hook_user", Label: "Username", Value: c.User, ReadOnly: true, Autocomplete: "off"}
		v.Hook.Password = Field{ID: "hook-password", Name: "hook_password", Label: "Password", Value: c.Password, ReadOnly: true, Autocomplete: "off"}
	}
	f.Data = v
	a.render(w, r, status, "admin_settings", "", f.page)
}

// stopView is one stop on the admin person page: a bounce or complaint,
// with Clear; their own unsubscribe, which only they turn back on; or the
// church's block in Postmark, lifted there.
type stopView struct {
	Title, Text string
	Clear       *Dialog
}

func (a *App) stopViews(r *http.Request, f pageFacts, uid string, s notices.Stops) []stopView {
	day := func(t time.Time) string { return t.In(viewerZone(f)).Format("Mon, Jan 2, 2006") }
	clear := func(kind, title, text string) *Dialog {
		return &Dialog{ID: "clear-" + kind, OpenLabel: "Clear", OpenKind: "secondary", OpenName: strings.TrimSuffix(title, "?"), Title: title, Text: text,
			CancelLabel: "Keep it", ConfirmLabel: "Clear", ConfirmKind: "primary", Action: "/admin/people/" + uid + "/email/clear?kind=" + kind, CSRF: a.csrfToken(r)}
	}
	var out []stopView
	switch b := s.Bouncing; {
	case b.Since.IsZero():
	case b.BroadcastOnly:
		out = append(out, stopView{Title: "Announcements and reminders bouncing since " + day(b.Since),
			Text: "Their address bounced on Postmark's broadcast stream, so the site has stopped sending them announcements and reminders. Sign-in links and notices still go. Once their mailbox works again, clear this.",
			Clear: clear(notices.StopBounce, "Clear the bounce?",
				"The site sends them announcements and reminders again. If Postmark stopped sending to this address too, reactivate it there as well.")})
	default:
		out = append(out, stopView{Title: "Email bouncing since " + day(b.Since),
			Text: "Their address bounced, or Postmark stopped sending to it, so the site has stopped emailing them, sign-in links included. Once their mailbox works again, clear this.",
			Clear: clear(notices.StopBounce, "Clear the bounce?",
				"The site starts emailing them again, sign-in links included. If Postmark stopped sending to this address too, reactivate it there as well.")})
	}
	switch c := s.Complained; {
	case c.Since.IsZero():
	case c.BroadcastOnly:
		out = append(out, stopView{Title: "Marked an announcement or reminder as spam on " + day(c.Since),
			Text: "So the site sends them no more announcements or reminders. Sign-in links and notices still go. If they ask for them back, clear this.",
			Clear: clear(notices.StopComplaint, "Clear the spam mark?",
				"They get announcements and reminders again, as their email settings allow.")})
	default:
		out = append(out, stopView{Title: "Marked our email as spam on " + day(c.Since),
			Text: "So the site sends them only the email they need, such as sign-in links and news about dates they're going to. If they ask for the rest back, clear this.",
			Clear: clear(notices.StopComplaint, "Clear the spam mark?",
				"They get notices, announcements and reminders again, as their email settings allow.")})
	}
	if !s.Blocked.Since.IsZero() {
		out = append(out, stopView{Title: "Blocked from announcements and reminders in Postmark since " + day(s.Blocked.Since),
			Text: "Their address is blocked on Postmark's broadcast stream, so the site sends them no announcements or reminders. Sign-in links and notices still go. To lift it, reactivate the address there, under the broadcast stream's Suppressions."})
	}
	if !s.Unsubscribed.Since.IsZero() {
		out = append(out, stopView{Title: "Unsubscribed from announcements and reminders through their email app since " + day(s.Unsubscribed.Since),
			Text: "It's their choice, so only they can turn them back on, from their own Email settings page."})
	}
	return out
}

// postClearStop is an admin's Clear on a bounce or a spam complaint.
func (a *App) postClearStop(w http.ResponseWriter, r *http.Request) {
	f, ok := a.adminPage(w, r, nil)
	if !ok {
		return
	}
	uid, kind := r.PathValue("uid"), r.URL.Query().Get("kind")
	if !a.limits.clearStop.Allow(f.session.Person.UID) {
		a.showAdminPerson(w, r, http.StatusUnprocessableEntity, tooMany, nil)
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), notices.ClearStop{PersonUID: uid, Kind: kind})
	switch {
	case errors.Is(err, write.ErrSignedOut):
		http.Redirect(w, r, "/signin", http.StatusSeeOther)
	case errors.Is(err, write.ErrNotAllowed):
		a.notFound(w, r)
	case err != nil:
		a.serverError(w, r, err)
	default:
		http.Redirect(w, r, "/admin/people/"+uid+"?done=cleared-"+kind, http.StatusSeeOther)
	}
}
