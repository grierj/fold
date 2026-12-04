package app

import (
	"database/sql"
	"errors"
	"io"
	"net/http"

	"fold/internal/accounts"
	"fold/internal/brand"
	"fold/internal/images"
	"fold/internal/settings"
	"fold/internal/write"
)

const (
	brandLogoPath       = "/brand/logo"
	brandLogoUploadPath = "/admin/settings/logo"
	tooLargeLogo        = "That image is larger than 2 MB. Choose a smaller PNG, JPEG, or GIF file."
	badLogoFormat       = "Choose a PNG, JPEG, or GIF image (up to 4,096 pixels on a side and 2 MB)."
)

type brandSettings struct {
	Palettes     []Choice
	PaletteError string
	LogoURL      string
	LogoFile     FileInput
	Errors       []FieldError
	Status       string
}

func brandSection(s settings.Settings, selectedPalette, paletteErr, logoErr, status string) brandSettings {
	cur := selectedPalette
	if cur == "" {
		cur = settings.PaletteFor(s).Name
	}
	choices := make([]Choice, 0, len(settings.Palettes))
	for _, p := range settings.Palettes {
		choices = append(choices, Choice{
			ID:      "palette-" + p.Name,
			Name:    "palette",
			Type:    "radio",
			Value:   p.Name,
			Label:   p.Label,
			Hint:    p.Hint,
			Swatch:  p.Name,
			Checked: p.Name == cur,
		})
	}
	v := brandSettings{
		Palettes:     choices,
		PaletteError: paletteErr,
		LogoURL:      settings.LogoURL(s),
		LogoFile: FileInput{
			ID:     "church-logo",
			Name:   "logo",
			Label:  "Church logo",
			Accept: "image/png,image/jpeg,image/gif",
			Hint:   "Optional PNG, JPEG, or GIF (up to 2 MB). Re-encoded cleanly with metadata removed; without one, " + brand.Name + " shows its default mark.",
			Error:  logoErr,
		},
		Status: status,
	}
	if paletteErr != "" {
		v.Errors = append(v.Errors, FieldError{ID: "palette-plum", Message: paletteErr})
	}
	if logoErr != "" {
		v.Errors = append(v.Errors, FieldError{ID: v.LogoFile.ID, Message: logoErr})
	}
	return v
}

func (a *App) renderSettingsWithBrand(w http.ResponseWriter, r *http.Request, f pageFacts, status int, b brandSettings) {
	s := f.setup
	v := emailSettingsForm(s[settings.MailingAddress], s[settings.ReplyTo], s[settings.PostmarkBroadcast], s[settings.MailProvider] == "postmark", nil, "")
	v.Hook = a.hookSection(r, s)
	v.Church = churchSaved(s, "")
	v.Brand = b
	f.Data = v
	a.render(w, r, status, "admin_settings", "", f.page)
}

// getBrandLogo serves the church's re-encoded PNG logo (R113).
func (a *App) getBrandLogo(w http.ResponseWriter, r *http.Request) {
	var raw []byte
	var hash string
	err := a.reader.Read(r.Context(), func(q *sql.Tx) error {
		var err error
		raw, hash, err = settings.LoadLogo(r.Context(), q)
		return err
	})
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	if len(raw) == 0 {
		a.notFound(w, r)
		return
	}
	if r.URL.Query().Get("v") == hash {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "public, max-age=300")
	}
	w.Header().Set("Content-Type", "image/png")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	_, _ = w.Write(raw)
}

func (a *App) postBrandPalette(w http.ResponseWriter, r *http.Request) {
	f, ok := a.adminPage(w, r, nil)
	if !ok {
		return
	}
	pal := r.PostFormValue("palette")
	if _, valid := settings.PaletteByID(pal); !valid {
		a.renderSettingsWithBrand(w, r, f, http.StatusUnprocessableEntity,
			brandSection(f.setup, "", "Choose one of the accent colours from the list.", "", ""))
		return
	}
	if !a.limits.profile.Allow(f.session.Person.UID) {
		a.renderSettingsWithBrand(w, r, f, http.StatusTooManyRequests,
			brandSection(f.setup, pal, tooMany, "", ""))
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), settings.SavePalette{Palette: pal})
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
	http.Redirect(w, r, "/admin/settings?done=brand-saved", http.StatusSeeOther)
}

func (a *App) postBrandLogo(w http.ResponseWriter, r *http.Request) {
	f, ok := a.adminPage(w, r, nil)
	if !ok {
		return
	}
	if !a.limits.profile.Allow(f.session.Person.UID) {
		a.renderSettingsWithBrand(w, r, f, http.StatusTooManyRequests,
			brandSection(f.setup, "", "", tooMany, ""))
		return
	}
	file, _, err := r.FormFile("logo")
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			a.renderSettingsWithBrand(w, r, f, http.StatusRequestEntityTooLarge,
				brandSection(f.setup, "", "", tooLargeLogo, ""))
			return
		}
		a.renderSettingsWithBrand(w, r, f, http.StatusUnprocessableEntity,
			brandSection(f.setup, "", "", "Choose a PNG, JPEG, or GIF image to upload.", ""))
		return
	}
	raw, err := io.ReadAll(io.LimitReader(file, images.MaxUploadBytes+1))
	file.Close()
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			a.renderSettingsWithBrand(w, r, f, http.StatusRequestEntityTooLarge,
				brandSection(f.setup, "", "", tooLargeLogo, ""))
			return
		}
		a.serverError(w, r, err)
		return
	}
	if len(raw) > images.MaxUploadBytes {
		a.renderSettingsWithBrand(w, r, f, http.StatusRequestEntityTooLarge,
			brandSection(f.setup, "", "", tooLargeLogo, ""))
		return
	}
	clean, err := images.ProcessLogo(raw)
	if errors.Is(err, images.ErrTooLarge) {
		a.renderSettingsWithBrand(w, r, f, http.StatusUnprocessableEntity,
			brandSection(f.setup, "", "", badLogoFormat, ""))
		return
	}
	if errors.Is(err, images.ErrInvalid) {
		a.renderSettingsWithBrand(w, r, f, http.StatusUnprocessableEntity,
			brandSection(f.setup, "", "", badLogoFormat, ""))
		return
	}
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	err = a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), settings.SaveLogo{PNG: clean})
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
	http.Redirect(w, r, "/admin/settings?done=logo-saved", http.StatusSeeOther)
}

func (a *App) postRemoveLogo(w http.ResponseWriter, r *http.Request) {
	f, ok := a.adminPage(w, r, nil)
	if !ok {
		return
	}
	if !a.limits.profile.Allow(f.session.Person.UID) {
		a.renderSettingsWithBrand(w, r, f, http.StatusTooManyRequests,
			brandSection(f.setup, "", "", tooMany, ""))
		return
	}
	err := a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), settings.SaveLogo{})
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
	http.Redirect(w, r, "/admin/settings?done=logo-removed", http.StatusSeeOther)
}
