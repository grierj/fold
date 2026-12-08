package settings_test

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"testing"

	"fold/internal/settings"
	"fold/internal/testenv"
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
