package settings_test

import (
	"bytes"
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"

	"fold/internal/images"
	"fold/internal/settings"
	"fold/internal/testenv"
	"fold/internal/write"
)

func hexLuminance(t *testing.T, h string) float64 {
	t.Helper()
	h = strings.TrimPrefix(h, "#")
	if len(h) != 6 {
		t.Fatalf("bad hex color %q", h)
	}
	parse := func(s string) float64 {
		v, err := strconv.ParseUint(s, 16, 8)
		if err != nil {
			t.Fatalf("bad hex %q: %v", h, err)
		}
		c := float64(v) / 255.0
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*parse(h[0:2]) + 0.7152*parse(h[2:4]) + 0.0722*parse(h[4:6])
}

func contrastRatio(t *testing.T, a, b string) float64 {
	la, lb := hexLuminance(t, a), hexLuminance(t, b)
	if la < lb {
		la, lb = lb, la
	}
	return (la + 0.05) / (lb + 0.05)
}

func TestCuratedPalettesMeetWCAGAA(t *testing.T) {
	if len(settings.Palettes) != 6 {
		t.Fatalf("palettes = %d, want 6", len(settings.Palettes))
	}
	for _, p := range settings.Palettes {
		if r := contrastRatio(t, p.Primary, "#ffffff"); r < 4.5 {
			t.Errorf("palette %s: white on primary (%s) contrast = %.2f, want >= 4.5", p.Name, p.Primary, r)
		}
		if r := contrastRatio(t, p.Hover, "#ffffff"); r < 4.5 {
			t.Errorf("palette %s: white on hover (%s) contrast = %.2f, want >= 4.5", p.Name, p.Hover, r)
		}
		if r := contrastRatio(t, p.OnSubtle, p.Subtle); r < 4.5 {
			t.Errorf("palette %s: on-subtle (%s) on subtle (%s) contrast = %.2f, want >= 4.5", p.Name, p.OnSubtle, p.Subtle, r)
		}
		// Links sit on warm stone page background (#faf8f5) and white surface (#ffffff).
		if r := contrastRatio(t, p.Primary, "#faf8f5"); r < 4.5 {
			t.Errorf("palette %s: primary (%s) on page (#faf8f5) contrast = %.2f, want >= 4.5", p.Name, p.Primary, r)
		}
	}
}

func TestLoadLogoPropagatesQueryError(t *testing.T) {
	env := testenv.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := settings.LoadLogo(ctx, env.Writer)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("LoadLogo with canceled context err = %v, want context.Canceled", err)
	}
}

func TestSaveLogoBannerStorageLimitsAndClear(t *testing.T) {
	env := testenv.New(t)
	ctx := context.Background()
	now := env.Clock.Now().Unix()
	adminHash := bytes.Repeat([]byte{1}, 32)
	memberHash := bytes.Repeat([]byte{2}, 32)
	if _, err := env.Writer.Exec(`INSERT INTO people (id, uid, name, email, status, is_admin, admin_since, created_at, updated_at) VALUES
		(1, 'admin1', 'Pat', 'pat@example.org', 'active', 1, ?, ?, ?),
		(2, 'member1', 'Mia', 'mia@example.org', 'active', 0, NULL, ?, ?)`, now, now, now, now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Writer.Exec(`INSERT INTO sessions (token_hash, person_id, created_at, renewed_at, expires_at, code_at) VALUES
		(?, 1, ?, ?, ?, ?),
		(?, 2, ?, ?, ?, NULL)`, adminHash, now, now, now+3600, now, memberHash, now, now, now+3600); err != nil {
		t.Fatal(err)
	}
	if _, err := env.Writer.Exec(`INSERT INTO second_factors (person_id, sealed, session_id, live_at, recovery, created_at) VALUES
		(1, X'01', 1, ?, ?, ?)`, now, make([]byte, 320), now); err != nil {
		t.Fatal(err)
	}
	adminActor := write.Session(adminHash)
	memberActor := write.Session(memberHash)

	pngPrefix := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	midSized := append(bytes.Clone(pngPrefix), make([]byte, images.MaxStoredLogoBytes+1024)...)
	tooBigBanner := append(bytes.Clone(pngPrefix), make([]byte, images.MaxStoredBannerBytes+1)...)

	// Non-admin cannot save a banner.
	if err := env.Exec.Run(ctx, memberActor, settings.SaveLogo{PNG: midSized, Banner: true}); !errors.Is(err, write.ErrNotAllowed) {
		t.Fatalf("non-admin banner save err = %v, want ErrNotAllowed", err)
	}

	// A payload between 256 KiB and 512 KiB is rejected in logo mode...
	if err := env.Exec.Run(ctx, adminActor, settings.SaveLogo{PNG: midSized, Banner: false}); !errors.Is(err, write.ErrNotAllowed) {
		t.Fatalf("mid-sized logo err = %v, want ErrNotAllowed", err)
	}
	// ...and accepted in banner mode.
	if err := env.Exec.Run(ctx, adminActor, settings.SaveLogo{PNG: midSized, Banner: true}); err != nil {
		t.Fatalf("mid-sized banner err = %v, want nil", err)
	}
	s, err := settings.Load(ctx, env.Writer)
	if err != nil {
		t.Fatal(err)
	}
	if !settings.LogoBanner(s) || settings.LogoURL(s) == "" {
		t.Fatalf("expected LogoBanner=true and non-empty LogoURL, got banner=%v url=%q", settings.LogoBanner(s), settings.LogoURL(s))
	}

	// Above 512 KiB is rejected even in banner mode.
	if err := env.Exec.Run(ctx, adminActor, settings.SaveLogo{PNG: tooBigBanner, Banner: true}); !errors.Is(err, write.ErrNotAllowed) {
		t.Fatalf("oversized banner err = %v, want ErrNotAllowed", err)
	}

	// Removing clears logo, hash, and banner style.
	if err := env.Exec.Run(ctx, adminActor, settings.SaveLogo{}); err != nil {
		t.Fatalf("remove banner err = %v", err)
	}
	s, err = settings.Load(ctx, env.Writer)
	if err != nil {
		t.Fatal(err)
	}
	if settings.LogoBanner(s) || settings.LogoURL(s) != "" || s[settings.ChurchLogoStyle] != "" {
		t.Fatalf("remove did not clear banner state: banner=%v url=%q style=%q", settings.LogoBanner(s), settings.LogoURL(s), s[settings.ChurchLogoStyle])
	}
}
