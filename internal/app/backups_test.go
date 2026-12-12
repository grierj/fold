package app_test

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"fold/internal/backup"
	"fold/internal/policy"
	"fold/internal/write"
)

func TestRestoreReviewAndAuthorization(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	member := s.member("Sam Member", "sam@example.org")
	const list = "/admin/backups"
	if r := admin.get(list); r.status != 200 || !strings.Contains(r.body, "No backups yet") {
		t.Fatalf("empty list: %d", r.status)
	}
	m, err := backup.Take(t.Context(), s.Exec, s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	path := list + "/" + m.Name
	if r := admin.get(list); !strings.Contains(r.body, path) {
		t.Fatal("missing backup")
	}
	if r := admin.get(path); r.status != 200 || !strings.Contains(r.body, "Everyone will be signed out") {
		t.Fatal("missing restore warning")
	}
	for _, b := range []*browser{member, s.browser()} {
		for _, p := range []string{list, path, list + "/result"} {
			if r := b.get(p); r.status != 404 || strings.Contains(r.body, m.Name) {
				t.Errorf("exposed %s: %d", p, r.status)
			}
		}
		if r := b.post("/signin", path, url.Values{"confirm": {m.Name}}); r.status != 404 {
			t.Errorf("unauthorized restore: %d", r.status)
		}
	}
	if r := admin.get(list + "/20250101-000000"); r.status != 404 {
		t.Fatalf("unknown backup: %d", r.status)
	}
	if r := admin.post(path, path, nil); r.status != http.StatusUnprocessableEntity {
		t.Fatalf("missing confirmation: %d", r.status)
	}
	if r := admin.postRaw(path, url.Values{"confirm": {m.Name}}, nil); r.status != http.StatusForbidden {
		t.Fatal("accepted without CSRF")
	}
	s.Clock.Advance(policy.FreshCodeFor)
	if r := admin.post(path, path, url.Values{"confirm": {m.Name}}); r.status != 303 || r.header.Get("Location") != "/second-factor?next="+url.QueryEscape(path) {
		t.Fatalf("stale code: %d %s", r.status, r.header.Get("Location"))
	}
}

func TestRestoreRechecksAdministratorAfterDrain(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	member := s.member("Sam Member", "sam@example.org")
	m, err := backup.Take(t.Context(), s.Exec, s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	restore := func(b *browser) error {
		_, err := backup.RestoreAsAdmin(t.Context(), s.Exec, s.Dir, m.Name, sessionOf(b))
		return err
	}
	if err := restore(member); !errors.Is(err, write.ErrNotAllowed) {
		t.Fatalf("member: %v", err)
	}
	s.Clock.Advance(policy.FreshCodeFor)
	if err := restore(admin); !errors.Is(err, write.ErrStaleCode) {
		t.Fatalf("expired second factor: %v", err)
	}
	admin.giveCode("pat@cloverdale.example")
	if _, err := s.Writer.Exec("UPDATE people SET is_admin=0 WHERE is_admin=1"); err != nil {
		t.Fatal(err)
	}
	if err := restore(admin); !errors.Is(err, write.ErrNotAllowed) {
		t.Fatalf("demoted: %v", err)
	}
	if list, err := backup.List(s.Dir); err != nil || len(list) != 1 {
		t.Fatalf("unexpected safety copy: %v %v", list, err)
	}
}

func TestAdminRestoreRecordsRequester(t *testing.T) {
	s := newSite(t)
	admin := s.finishSetup()
	uid := personUID(s, "pat@cloverdale.example")
	m, err := backup.Take(t.Context(), s.Exec, s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backup.RestoreAsAdmin(t.Context(), s.Exec, s.Dir, m.Name, sessionOf(admin)); err != nil {
		t.Fatal(err)
	}
	if s.Count(t, "SELECT count(*) FROM audit_log WHERE action='backup.restored' AND json_extract(details,'$.requested_by')=?", uid) != 1 {
		t.Fatal("restore did not identify the administrator who requested it")
	}
}
