package policy

import (
	"testing"
	"time"
)

func TestCanExportOwn(t *testing.T) {
	for _, c := range []struct {
		name  string
		p     *Person
		guest bool
		want  bool
	}{
		{"a member", &Person{ID: 1}, false, true},
		{"an admin", &Person{ID: 1, Admin: true}, false, true},
		{"a guest", nil, true, true},
		{"signed out", nil, false, false},
		{"turned off", &Person{ID: 1, Inactive: true}, false, false},
	} {
		if got := CanExportOwn(c.p, c.guest); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestCanExportChurch(t *testing.T) {
	for _, c := range []struct {
		name string
		p    *Person
		want bool
	}{
		{"an admin", &Person{ID: 1, Admin: true}, true},
		{"a member", &Person{ID: 1}, false},
		{"an admin turned off", &Person{ID: 1, Admin: true, Inactive: true}, false},
		{"signed out", nil, false},
	} {
		if got := CanExportChurch(c.p); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestCanDownloadExport(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	admin := &Person{ID: 1, Admin: true}
	for _, c := range []struct {
		name  string
		p     *Person
		mine  bool
		ready time.Time
		want  bool
	}{
		{"the admin who asked, just ready", admin, true, now, true},
		{"the admin who asked, a minute before its day is up", admin, true, now.Add(-ExportKept + time.Minute), true},
		{"its day is up", admin, true, now.Add(-ExportKept), false},
		{"another admin's", admin, false, now, false},
		{"no longer an admin", &Person{ID: 1}, true, now, false},
		{"turned off", &Person{ID: 1, Admin: true, Inactive: true}, true, now, false},
		{"signed out", nil, true, now, false},
		{"ready in the future, a clock set back", admin, true, now.Add(time.Hour), false},
	} {
		if got := CanDownloadExport(c.p, c.mine, c.ready, now); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestCanBuildChurchExport(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	admin := &Person{ID: 1, Admin: true}
	for _, c := range []struct {
		name string
		p    *Person
		code time.Time
		want bool
	}{
		{"code just given", admin, now, true},
		{"code given a minute inside the window", admin, now.Add(-ExportBuildWithin + time.Minute), true},
		{"code too old", admin, now.Add(-ExportBuildWithin), false},
		{"no code given in the session", admin, time.Time{}, false},
		{"signed out: no admin read from the session", nil, now, false},
		{"no longer an admin", &Person{ID: 1}, now, false},
		{"code in the future, a clock set back", admin, now.Add(time.Minute), false},
	} {
		if got := CanBuildChurchExport(c.p, c.code, now); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
