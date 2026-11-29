package app

import (
	"errors"
	"net/http"
	"slices"
	"strings"

	"fold/internal/accounts"
	"fold/internal/settings"
	"fold/internal/write"
)

// The settings page's church section (R77, R79): its name, its time zone,
// and the office's address.

type churchSettings struct {
	Name, Office Field
	Zone         Select
	Errors       []FieldError
	Status       string
}

func churchForm(name, zone, office string, errs map[string]string, status string) churchSettings {
	v := churchSettings{Status: status,
		Name: Field{ID: "church-name", Name: "church_name", Label: "Church name", Value: name, Error: errs["church_name"],
			Hint: "It leads every page and every email.", MaxLength: settings.MaxChurchName, Required: true, Autocomplete: "organization"},
		Zone: Select{ID: "church-zone", Name: "zone", Label: "Time zone", Error: errs["zone"],
			Hint: "New events start in it. Events already scheduled keep their own time zone, so none of them moves."},
		Office: Field{ID: "office", Name: "office", Label: "Office email", Type: "email", Value: office, Error: errs["office"],
			Hint: "The church office's address. It's told at once about serious things, such as a request to open the audit log, and the privacy and terms pages name it for questions.", MaxLength: maxEmail, Autocomplete: "email"}}
	if !slices.Contains(zoneNames, zone) {
		v.Zone.Options = append(v.Zone.Options, Option{Value: zone, Label: zone, Selected: true})
	}
	for _, z := range zoneNames {
		v.Zone.Options = append(v.Zone.Options, Option{Value: z, Label: z, Selected: z == zone})
	}
	focusFirstError(&v.Name, &v.Office)
	v.Errors = errorSummary(v.Name, Field{ID: v.Zone.ID, Error: v.Zone.Error}, v.Office)
	return v
}

// churchSaved is the church section as saved.
func churchSaved(s settings.Settings, status string) churchSettings {
	return churchForm(s[settings.ChurchName], s[settings.ChurchZone], s[settings.OfficeEmail], nil, status)
}

// postChurchSettings checks every value before anything is saved: the name
// is one line, since it reaches email headers (docs/HAZARDS.md section 6),
// the zone one setup offers, and the office one plain address or none.
func (a *App) postChurchSettings(w http.ResponseWriter, r *http.Request) {
	f, ok := a.adminPage(w, r, nil)
	if !ok {
		return
	}
	name := strings.TrimSpace(r.PostFormValue("church_name"))
	zone := r.PostFormValue("zone")
	rawOffice := strings.TrimSpace(r.PostFormValue("office"))
	office := strings.ToLower(rawOffice)
	errs := map[string]string{}
	switch {
	case name == "":
		errs["church_name"] = "Enter your church's name."
	case !settings.ValidChurchName(name):
		errs["church_name"] = "Write the name on one line, in 100 characters or fewer."
	}
	if !slices.Contains(zoneNames, zone) {
		errs["zone"] = "Choose a time zone from the list."
	}
	if office != "" && !settings.ValidOffice(office) {
		errs["office"] = "Enter an email address like office@example.org, or leave it empty."
	}
	if len(errs) == 0 && !a.limits.profile.Allow(f.session.Person.UID) {
		errs["church_name"] = tooMany
	}
	if len(errs) == 0 {
		err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), settings.SaveChurch{Name: name, Zone: zone, Office: office})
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
		http.Redirect(w, r, "/admin/settings?done=church-saved", http.StatusSeeOther)
		return
	}
	s := f.setup
	v := emailSettingsForm(s[settings.MailingAddress], s[settings.ReplyTo], s[settings.PostmarkBroadcast], s[settings.MailProvider] == "postmark", nil, "")
	v.Hook = a.hookSection(r, s)
	v.Church = churchForm(name, zone, rawOffice, errs, "")
	f.Data = v
	a.render(w, r, http.StatusUnprocessableEntity, "admin_settings", "", f.page)
}
