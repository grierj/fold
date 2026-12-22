package settings

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"

	"fold/internal/brand"
	"fold/internal/db"
	"fold/internal/images"
	"fold/internal/policy"
	"fold/internal/settings/internal/sqlc"
	"fold/internal/write"
)

const (
	// ChurchPalette names the church's accent palette; "" is the default Fold Plum
	// palette.
	ChurchPalette = "church.palette"
	// ChurchLogo stores the church's re-encoded PNG logo in base64, excluded from
	// Load() and read only by LoadLogo().
	ChurchLogo = "church.logo"
	// ChurchLogoHash is the 12-hex-char SHA-256 fingerprint of ChurchLogo for
	// cache-busting /brand/logo?v=<hash>; "" when no logo is set.
	ChurchLogoHash = "church.logo_hash"
	// ChurchLogoStyle controls how the uploaded image appears in the header:
	// "" shows a small logo beside the church name; LogoStyleBanner replaces
	// the church name text with a wide banner image.
	ChurchLogoStyle = "church.logo_style"
	LogoStyleBanner = "banner"
)

type Palette struct {
	ID       string // stored value ("" for default plum)
	Name     string // CSS data-palette value and swatch suffix
	Label    string // shown to admins in Settings
	Hint     string
	Primary  string // button/link hex (also used in email layout)
	Hover    string
	Active   string
	Subtle   string
	OnSubtle string
}

// Palettes are the six curated WCAG-AA accent palettes in display order.
// Every pair (white on Primary, OnSubtle on Subtle) exceeds 6.5:1 contrast.
var Palettes = []Palette{
	{ID: "", Name: "plum", Label: "Plum (default)", Hint: "Warm plum, " + brand.Name + "'s default.", Primary: "#8a3d6b", Hover: "#713257", Active: "#572745", Subtle: "#f7e8f2", OnSubtle: "#713257"},
	{ID: "forest", Name: "forest", Label: "Forest green", Hint: "Deep evergreen.", Primary: "#2e5e44", Hover: "#234a35", Active: "#193727", Subtle: "#e8f3ec", OnSubtle: "#234a35"},
	{ID: "slate", Name: "slate", Label: "Slate blue", Hint: "Calm coastal blue.", Primary: "#2f5378", Hover: "#244160", Active: "#1a3149", Subtle: "#e8eff6", OnSubtle: "#244160"},
	{ID: "clay", Name: "clay", Label: "Warm clay", Hint: "Terracotta brown-red.", Primary: "#934824", Hover: "#78391c", Active: "#5c2b15", Subtle: "#faede6", OnSubtle: "#78391c"},
	{ID: "teal", Name: "teal", Label: "Deep teal", Hint: "Quiet blue-green.", Primary: "#1f6066", Hover: "#174c51", Active: "#10393d", Subtle: "#e6f3f4", OnSubtle: "#174c51"},
	{ID: "charcoal", Name: "charcoal", Label: "Charcoal", Hint: "Neutral dark stone.", Primary: "#44403c", Hover: "#292524", Active: "#1c1917", Subtle: "#f0efed", OnSubtle: "#292524"},
}

// PaletteByID looks up a palette by its stored or form value ("plum" and ""
// both map to the default Plum palette).
func PaletteByID(id string) (Palette, bool) {
	if id == "plum" {
		id = ""
	}
	for _, p := range Palettes {
		if p.ID == id {
			return p, true
		}
	}
	return Palette{}, false
}

func PaletteFor(s Settings) Palette {
	if p, ok := PaletteByID(s[ChurchPalette]); ok {
		return p
	}
	return Palettes[0]
}

// LogoURL returns the cache-busted path to the church's uploaded logo, or ""
// when none is uploaded.
func LogoURL(s Settings) string {
	if h := s[ChurchLogoHash]; h != "" {
		return "/brand/logo?v=" + h
	}
	return ""
}

// LogoBanner reports whether the uploaded church image is a full header banner
// that replaces the church name text.
func LogoBanner(s Settings) bool {
	return LogoURL(s) != "" && s[ChurchLogoStyle] == LogoStyleBanner
}

// LoadLogo reads the church's re-encoded PNG logo and its fingerprint.
// Returns (nil, "", nil) when no logo is set.
func LoadLogo(ctx context.Context, q db.Querier) ([]byte, string, error) {
	row, err := sqlc.New(db.ReadDBTX(q)).GetLogo(ctx, sqlc.GetLogoParams{
		LogoKey: ChurchLogo,
		HashKey: ChurchLogoHash,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	if row.Encoded == "" || row.Hash == "" {
		return nil, "", nil
	}
	raw, err := base64.StdEncoding.DecodeString(row.Encoded)
	if err != nil {
		return nil, "", err
	}
	return raw, row.Hash, nil
}

type SavePalette struct {
	Palette string
}

func (SavePalette) Action() string { return "settings.palette" }

func (c SavePalette) Apply(tx *write.Tx) error {
	if p := tx.Actor.Person; p == nil || !policy.IsAdmin(p.Policy()) {
		return write.ErrNotAllowed
	}
	pal, ok := PaletteByID(c.Palette)
	if !ok {
		return write.ErrNotAllowed
	}
	return saveChanged(tx, [][2]string{{ChurchPalette, pal.ID}})
}

var pngMagic = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}

// SaveLogo is an admin uploading a re-encoded PNG church logo or banner, or
// removing the current header image when PNG is empty.
type SaveLogo struct {
	PNG    []byte
	Banner bool
}

func (SaveLogo) Action() string { return "settings.logo" }

func (c SaveLogo) Apply(tx *write.Tx) error {
	if p := tx.Actor.Person; p == nil || !policy.IsAdmin(p.Policy()) {
		return write.ErrNotAllowed
	}
	if len(c.PNG) == 0 {
		s, err := Load(tx.Context(), tx)
		if err != nil {
			return err
		}
		if s[ChurchLogoHash] == "" {
			return write.ErrNothing
		}
		if err := Save(tx, ChurchLogo, ""); err != nil {
			return err
		}
		if err := Save(tx, ChurchLogoHash, ""); err != nil {
			return err
		}
		if err := Save(tx, ChurchLogoStyle, ""); err != nil {
			return err
		}
		tx.Detail("removed", "yes")
		return nil
	}
	maxBytes := images.MaxStoredLogoBytes
	style := ""
	auditStyle := "logo"
	if c.Banner {
		maxBytes = images.MaxStoredBannerBytes
		style = LogoStyleBanner
		auditStyle = "banner"
	}
	if len(c.PNG) > maxBytes || !bytes.HasPrefix(c.PNG, pngMagic) {
		return write.ErrNotAllowed
	}
	sum := sha256.Sum256(c.PNG)
	hash := hex.EncodeToString(sum[:6])
	if err := Save(tx, ChurchLogo, base64.StdEncoding.EncodeToString(c.PNG)); err != nil {
		return err
	}
	if err := Save(tx, ChurchLogoHash, hash); err != nil {
		return err
	}
	if err := Save(tx, ChurchLogoStyle, style); err != nil {
		return err
	}
	tx.Detail("hash", hash)
	tx.Detail("style", auditStyle)
	return nil
}
