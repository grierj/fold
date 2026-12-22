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
	logoStyleLogo       = "logo"
	logoStyleBanner     = "banner"
	missingLogoFile     = "Choose a PNG, JPEG, or GIF image to upload."
	tooLargeLogo        = "That image is larger than 2 MB. Check how you want it shown and choose a smaller PNG, JPEG, or GIF file."
	tooComplexLogo      = "That image is too detailed to save cleanly. Try a smaller or simpler PNG, JPEG, or GIF image."
	badLogoFormat       = "Choose a PNG, JPEG, or GIF image (up to 4,096 pixels on a side and 2 MB)."
	badLogoStyle        = "Choose whether to show the image beside your church name or as a banner, then choose your file again."
)

type brandSettings struct {
	Palettes     []Choice
	PaletteError string
	LogoURL      string
	LogoBanner   bool
	LogoStyles   []Choice
	StyleError   string
	LogoFile     FileInput
	Errors       []FieldError
	Status       string
}

type brandOpts struct {
	palette    string
	paletteErr string
	style      string
	styleErr   string
	logoErr    string
	status     string
}

func parseLogoStyle(vals []string, present bool) (string, bool) {
	if !present {
		return logoStyleLogo, true
	}
	if len(vals) != 1 {
		return "", false
	}
	switch vals[0] {
	case logoStyleLogo, logoStyleBanner:
		return vals[0], true
	default:
		return "", false
	}
}

func brandSection(s settings.Settings, opts brandOpts) brandSettings {
	cur := opts.palette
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
	savedBanner := settings.LogoBanner(s)
	curStyle := opts.style
	if curStyle == "" {
		if savedBanner {
			curStyle = logoStyleBanner
		} else {
			curStyle = logoStyleLogo
		}
	}
	styles := []Choice{
		{
			ID:      "logo-style-logo",
			Name:    "style",
			Type:    "radio",
			Value:   logoStyleLogo,
			Label:   "Logo beside your church name",
			Hint:    "A small square mark shown next to your church's name.",
			Checked: curStyle == logoStyleLogo,
		},
		{
			ID:      "logo-style-banner",
			Name:    "style",
			Type:    "radio",
			Value:   logoStyleBanner,
			Label:   "Banner with your church name",
			Hint:    "Choose a wide image that includes your church name. Replaces the church name text in the header; about 960 × 200 pixels works well.",
			Checked: curStyle == logoStyleBanner,
		},
	}
	v := brandSettings{
		Palettes:     choices,
		PaletteError: opts.paletteErr,
		LogoURL:      settings.LogoURL(s),
		LogoBanner:   savedBanner,
		LogoStyles:   styles,
		StyleError:   opts.styleErr,
		LogoFile: FileInput{
			ID:     "church-logo",
			Name:   "logo",
			Label:  "Image file",
			Accept: "image/png,image/jpeg,image/gif",
			Hint:   "PNG, JPEG, or GIF (up to 2 MB). Re-encoded cleanly with metadata removed. Uploading a new image replaces the current one; without one, " + brand.Name + " shows its default mark.",
			Error:  opts.logoErr,
		},
		Status: opts.status,
	}
	if opts.paletteErr != "" {
		v.Errors = append(v.Errors, FieldError{ID: "palette-plum", Message: opts.paletteErr})
	}
	if opts.styleErr != "" {
		v.Errors = append(v.Errors, FieldError{ID: "logo-style-logo", Message: opts.styleErr})
	}
	if opts.logoErr != "" {
		v.Errors = append(v.Errors, FieldError{ID: v.LogoFile.ID, Message: opts.logoErr})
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

// getBrandLogo serves the church's re-encoded PNG logo or banner.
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
			brandSection(f.setup, brandOpts{paletteErr: "Choose one of the accent colours from the list."}))
		return
	}
	if !a.limits.profile.Allow(f.session.Person.UID) {
		a.renderSettingsWithBrand(w, r, f, http.StatusTooManyRequests,
			brandSection(f.setup, brandOpts{palette: pal, paletteErr: tooMany}))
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
			brandSection(f.setup, brandOpts{logoErr: tooMany}))
		return
	}
	if err := r.ParseMultipartForm(images.MaxUploadBytes + (32 << 10)); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			a.renderSettingsWithBrand(w, r, f, http.StatusRequestEntityTooLarge,
				brandSection(f.setup, brandOpts{logoErr: tooLargeLogo}))
			return
		}
		if errors.Is(err, http.ErrNotMultipart) {
			_ = r.ParseForm()
			vals, present := r.PostForm["style"]
			style, valid := parseLogoStyle(vals, present)
			if !valid {
				a.renderSettingsWithBrand(w, r, f, http.StatusUnprocessableEntity,
					brandSection(f.setup, brandOpts{styleErr: badLogoStyle}))
				return
			}
			a.renderSettingsWithBrand(w, r, f, http.StatusUnprocessableEntity,
				brandSection(f.setup, brandOpts{style: style, logoErr: missingLogoFile}))
			return
		}
		a.renderSettingsWithBrand(w, r, f, http.StatusUnprocessableEntity,
			brandSection(f.setup, brandOpts{logoErr: missingLogoFile}))
		return
	}
	defer r.MultipartForm.RemoveAll()

	vals, present := r.MultipartForm.Value["style"]
	style, valid := parseLogoStyle(vals, present)
	if !valid {
		a.renderSettingsWithBrand(w, r, f, http.StatusUnprocessableEntity,
			brandSection(f.setup, brandOpts{styleErr: badLogoStyle}))
		return
	}

	file, _, err := r.FormFile("logo")
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			a.renderSettingsWithBrand(w, r, f, http.StatusRequestEntityTooLarge,
				brandSection(f.setup, brandOpts{style: style, logoErr: tooLargeLogo}))
			return
		}
		a.renderSettingsWithBrand(w, r, f, http.StatusUnprocessableEntity,
			brandSection(f.setup, brandOpts{style: style, logoErr: missingLogoFile}))
		return
	}
	raw, err := io.ReadAll(io.LimitReader(file, images.MaxUploadBytes+1))
	file.Close()
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			a.renderSettingsWithBrand(w, r, f, http.StatusRequestEntityTooLarge,
				brandSection(f.setup, brandOpts{style: style, logoErr: tooLargeLogo}))
			return
		}
		a.serverError(w, r, err)
		return
	}
	if len(raw) == 0 {
		a.renderSettingsWithBrand(w, r, f, http.StatusUnprocessableEntity,
			brandSection(f.setup, brandOpts{style: style, logoErr: missingLogoFile}))
		return
	}
	if len(raw) > images.MaxUploadBytes {
		a.renderSettingsWithBrand(w, r, f, http.StatusRequestEntityTooLarge,
			brandSection(f.setup, brandOpts{style: style, logoErr: tooLargeLogo}))
		return
	}
	banner := style == logoStyleBanner
	var clean []byte
	if banner {
		clean, err = images.ProcessBanner(raw)
	} else {
		clean, err = images.ProcessLogo(raw)
	}
	if errors.Is(err, images.ErrStoredTooLarge) {
		a.renderSettingsWithBrand(w, r, f, http.StatusUnprocessableEntity,
			brandSection(f.setup, brandOpts{style: style, logoErr: tooComplexLogo}))
		return
	}
	if errors.Is(err, images.ErrTooLarge) || errors.Is(err, images.ErrInvalid) {
		a.renderSettingsWithBrand(w, r, f, http.StatusUnprocessableEntity,
			brandSection(f.setup, brandOpts{style: style, logoErr: badLogoFormat}))
		return
	}
	if err != nil {
		a.serverError(w, r, err)
		return
	}
	err = a.exec.Run(r.Context(), write.Session(accounts.Hash(a.sessionToken(r))), settings.SaveLogo{PNG: clean, Banner: banner})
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
	if banner {
		http.Redirect(w, r, "/admin/settings?done=banner-saved", http.StatusSeeOther)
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
			brandSection(f.setup, brandOpts{logoErr: tooMany}))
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
