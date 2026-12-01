package clock

import (
	"strings"
	"testing"
)

func TestLoadZone(t *testing.T) {
	for _, bad := range []string{"", "Local", "Nowhere/Town", "America/Boise\n", strings.Repeat("A", 65)} {
		if _, err := LoadZone(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
