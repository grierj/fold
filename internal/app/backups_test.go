package app_test

import (
	"errors"
	"net/http"
	"net/url"
	"regexp"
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
	if _, err := backup.Take(t.Context(), s.Exec, s.Dir); err != nil {
		t.Fatal(err)
	}
	path := list + "/" + m.Name
	body := admin.get(list).body
	if !strings.Contains(body, path) {
		t.Fatal("missing backup")
	}
	labels := regexp.MustCompile(`aria-label="(Review backup from [^"]+)"`).FindAllStringSubmatch(body, -1)
	if len(labels) != 2 || labels[0][1] == labels[1][1] {
		t.Fatalf("backups from the same second need distinct labels: %v", labels)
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

func TestAdminRestoreAppearsInPersonalAuditRelease(t *testing.T) {
	s, admin, _ := twoAdmins(t)
	uid := personUID(s, "pat@cloverdale.example")
	m, err := backup.Take(t.Context(), s.Exec, s.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backup.RestoreAsAdmin(t.Context(), s.Exec, s.Dir, m.Name, sessionOf(admin)); err != nil {
		t.Fatal(err)
	}
	pat, ann := s.sessionFor("pat@cloverdale.example"), s.sessionFor("ann@example.org")
	pat.giveCode("pat@cloverdale.example")
	ann.giveCode("ann@example.org")
	form := url.Values{"purpose": {policy.AuditSecurity}, "scope": {policy.AuditPerson}, "person": {uid}}
	if r := ann.post(auditPage, auditPage, form); r.status != http.StatusSeeOther {
		t.Fatalf("ask: %d", r.status)
	}
	s.work()
	request, _ := s.newestRequest()
	page := auditPage + "/" + request
	if r := pat.post(page, page+"/approve", nil); r.status != http.StatusSeeOther {
		t.Fatalf("approve: %d", r.status)
	}
	s.work()
	_, rows, bad := parseRelease(t, ann.post(page, page+"/download", nil))
	if len(bad) > 0 {
		t.Fatalf("invalid hashes: %v", bad)
	}
	for _, row := range rows {
		if row.Action == "backup.restored" && row.Actor == "system" && strings.Contains(row.Details, `"requested_by":"`+uid+`"`) {
			return
		}
	}
	t.Fatal("the administrator's audit release omitted their restore")
}
