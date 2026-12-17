package app_test

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"fold/internal/accounts"
	"fold/internal/notices"
	"fold/internal/write"
)

func TestIndividualMessage(t *testing.T) {
	s := newSite(t)
	admin, mel, ann, group := studyGroup(t, s)
	roster := "/groups/" + group + "/members"
	uid := personUID(s, "ann@example.org")
	path := roster + "/" + uid + "/message"
	for _, b := range []*browser{admin, mel} {
		if r := b.get(roster); !strings.Contains(r.body, path) {
			t.Fatal("missing message action")
		}
		if r := b.get(path); r.status != 200 || !strings.Contains(r.body, "Message Ann Member") || strings.Contains(r.body, "ann@example.org") {
			t.Fatal("composer should identify the member by name")
		}
	}
	other := s.member("Other", "other@example.org")
	for _, tc := range []struct {
		b   *browser
		url string
	}{
		{ann, path}, {ann, roster + "/" + personUID(s, "mel@example.org") + "/message"}, {other, path},
		{mel, roster + "/" + personUID(s, "other@example.org") + "/message"}, {mel, roster + "/missing/message"},
	} {
		if r := tc.b.get(tc.url); r.status != 404 {
			t.Errorf("opened forbidden message: %d", r.status)
		}
		if r := tc.b.post("/", tc.url, announceForm("send", "Subject", "Body")); r.status != 404 {
			t.Errorf("sent forbidden message: %d", r.status)
		}
	}
	if r := mel.post(path, path, url.Values{"subject": {"Keep my subject"}}); r.status != 422 || !strings.Contains(r.body, "Keep my subject") || !strings.Contains(r.body, "Write your message.") {
		t.Fatal("invalid draft wasn't preserved")
	}
	s.work()
	before := len(s.outbox.All())
	const subject, body = "Tuesday ride", "Meet at the side door.\nBring a coat."
	if r := mel.post(path, path, announceForm("send", subject, body)); r.header.Get("Location") != roster+"?done=messaged" {
		t.Fatalf("send: %d %s", r.status, between(r.body, "<main", "</main>"))
	}
	s.work()
	all := s.outbox.All()
	if len(all) != before+1 {
		t.Fatalf("sent %d emails", len(all)-before)
	}
	m := all[0]
	if m.To != "ann@example.org" || m.Subject != subject || !strings.Contains(m.Text, body) || !m.Broadcast || m.Unsubscribe == "" || m.ReplyTo != "office@cloverdale.example" || strings.Contains(m.Text+m.HTML, "mel@example.org") {
		t.Fatalf("wrong delivery: %+v", m)
	}
	if s.Count(t, "SELECT count(*) FROM messages") != 0 || strings.Contains(mel.get("/groups/"+group).body, subject) {
		t.Fatal("individual message became group news")
	}
	var actor, text, subjects string
	if err := s.Writer.QueryRow(`SELECT actor,text,subjects FROM audit_log WHERE action='message.send'`).Scan(&actor, &text, &subjects); err != nil {
		t.Fatal(err)
	}
	if actor != personUID(s, "mel@example.org") || text != subject+"\n\n"+body || !strings.Contains(subjects, uid) || !strings.Contains(subjects, group) || strings.Contains(subjects, "@") {
		t.Fatal("incomplete sealed record")
	}
}

func teenMessage(t *testing.T, s *site) (*browser, string) {
	t.Helper()
	_, mel, _, group := studyGroup(t, s)
	s.member("Gail Guardian", "gail@example.org")
	if _, err := s.Writer.Exec(`UPDATE people SET teen_birth_date='2011-04-05' WHERE email='ann@example.org';
		INSERT INTO teen_guardians(teen_id,guardian_id,admin_id,guardian_at,approved_at)
		SELECT t.id,g.id,a.id,1,1 FROM people t,people g,people a WHERE t.email='ann@example.org' AND g.email='gail@example.org' AND a.is_admin`); err != nil {
		t.Fatal(err)
	}
	s.work()
	return mel, "/groups/" + group + "/members/" + personUID(s, "ann@example.org") + "/message"
}

func TestTeenMessageCopiesGuardianFirst(t *testing.T) {
	s := newSite(t)
	mel, path := teenMessage(t, s)
	if r := mel.get(path); !strings.Contains(r.body, "Their guardian gets a copy") || strings.Contains(r.body, "Gail Guardian") || strings.Contains(r.body, "@example.org") {
		t.Fatal("explain the copy without identifying the guardian")
	}
	before := len(s.outbox.All())
	if r := mel.post(path, path, announceForm("send", "Study", "Bring a book")); r.status != 303 {
		t.Fatal(r.status)
	}
	s.outbox.Fail = errors.New("temporary mail failure")
	s.work()
	if len(s.outbox.All()) != before || s.Count(t, `SELECT count(*) FROM member_messages WHERE guardian_sent=1`) != 0 {
		t.Fatal("a failed copy must block the teen's mail")
	}
	s.outbox.Fail = nil
	s.Clock.Advance(time.Minute)
	s.work()
	all := s.outbox.All()
	if len(all) != before+2 {
		t.Fatalf("sent %d emails", len(all)-before)
	}
	teen, guardian := all[0], all[1] // newest first
	if guardian.To != "gail@example.org" || teen.To != "ann@example.org" || guardian.Unsubscribe == teen.Unsubscribe || !strings.Contains(guardian.Text, "Ann Member") || !strings.Contains(teen.Text, "guardian was sent a copy") {
		t.Fatal("missing separate guardian-first delivery")
	}
	if s.Count(t, `SELECT count(*) FROM member_messages WHERE guardian_sent=1`) != 1 {
		t.Fatal("guardian delivery was not recorded for retries")
	}
	for _, m := range all[:2] {
		if !strings.Contains(m.Text, "Bring a book") || strings.Contains(m.Text+m.HTML, "@example.org") {
			t.Fatal("wrong content or disclosed an address")
		}
	}
	if s.Count(t, `SELECT count(*) FROM audit_log WHERE action='message.send' AND json_extract(details,'$.guardian')=? AND instr(subjects,?)>0 AND text=?`, personUID(s, "gail@example.org"), personUID(s, "ann@example.org"), "Study\n\nBring a book") != 1 {
		t.Fatal("guardian, teen or words missing from audit log")
	}
}

func TestMemberMessageAfterTurningEighteen(t *testing.T) {
	s := newSite(t)
	mel, path := teenMessage(t, s)
	if _, err := s.Writer.Exec(`UPDATE people SET teen_birth_date='2008-04-05' WHERE email='ann@example.org'`); err != nil {
		t.Fatal(err)
	}
	if err := s.Exec.Run(t.Context(), write.System(), accounts.Birthdays{}); err != nil {
		t.Fatal(err)
	}
	if r := mel.get(path); r.status != http.StatusOK || strings.Contains(r.body, "Their guardian gets a copy") {
		t.Fatal("the composer still treats an adult as a teen")
	}
	before := len(s.outbox.All())
	if r := mel.post(path, path, announceForm("send", "Study", "Bring a book")); r.status != http.StatusSeeOther {
		t.Fatal(r.status)
	}
	s.work()
	if all := s.outbox.All(); len(all) != before+1 || all[0].To != "ann@example.org" || strings.Contains(all[0].Text, "guardian") {
		t.Fatal("only the adult should receive their message")
	}
	if s.Count(t, `SELECT count(*) FROM audit_log WHERE action='message.send' AND json_extract(details,'$.guardian') IS NULL AND instr(subjects,?)=0`, personUID(s, "gail@example.org")) != 1 {
		t.Fatal("the former guardian appeared in the message's audit record")
	}
}

func TestTeenMessageRetryAfterGuardianCopy(t *testing.T) {
	s := newSite(t)
	mel, path := teenMessage(t, s)
	before := len(s.outbox.All())
	if r := mel.post(path, path, announceForm("send", "Study", "Bring a book")); r.status != 303 {
		t.Fatal(r.status)
	}
	// Resume from the checkpoint after the provider accepted the guardian's copy.
	if _, err := s.Writer.Exec(`UPDATE member_messages SET guardian_sent=1`); err != nil {
		t.Fatal(err)
	}
	s.work()
	if all := s.outbox.All(); len(all) != before+1 || all[0].To != "ann@example.org" {
		t.Fatal("a retry should send only the outstanding teen email")
	}
}

func TestGuardianUnsubscribeAfterTeenOptsOut(t *testing.T) {
	s := newSite(t)
	mel, path := teenMessage(t, s)
	// Have the teen opt out between the two deliveries.
	if _, err := s.Writer.Exec(`CREATE TRIGGER teen_opts_out AFTER UPDATE OF guardian_sent ON member_messages
		WHEN NEW.guardian_sent=1 BEGIN INSERT INTO mail_off VALUES (NEW.person_id,'leaders'); END`); err != nil {
		t.Fatal(err)
	}
	before := len(s.outbox.All())
	if r := mel.post(path, path, announceForm("send", "Study", "Bring a book")); r.status != http.StatusSeeOther {
		t.Fatal(r.status)
	}
	s.work()
	if all := s.outbox.All(); len(all) != before+1 || all[0].To != "gail@example.org" {
		t.Fatal("only the guardian's copy should have gone out")
	}
	if s.Count(t, `SELECT count(*) FROM unsubscribes WHERE kind='leaders' AND person_id=(SELECT id FROM people WHERE email='ann@example.org')`) != 0 {
		t.Fatal("the teen's unused link was kept")
	}
	s.oneClick(s.unsubscribeIn("gail@example.org"), nil)
	if got := s.off("gail@example.org"); strings.Join(got, " ") != "leaders" {
		t.Fatalf("the guardian's unsubscribe link didn't work: %v", got)
	}
}

func TestMemberMessageRechecksBeforeDelivery(t *testing.T) {
	for name, change := range map[string]string{
		"demoted author":     `UPDATE memberships SET role='member' WHERE role='leader'`,
		"left group":         `UPDATE memberships SET state='left' WHERE role='member'`,
		"archived group":     `UPDATE groups SET status='archived'`,
		"guardian withdrew":  `UPDATE teen_guardians SET guardian_at=NULL`,
		"different guardian": `UPDATE teen_guardians SET guardian_id=(SELECT id FROM people WHERE is_admin)`,
		"guardian opted out": `INSERT INTO mail_off SELECT guardian_id,'leaders' FROM teen_guardians`,
		"teen opted out":     `INSERT INTO mail_off SELECT teen_id,'all' FROM teen_guardians`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newSite(t)
			mel, path := teenMessage(t, s)
			before := len(s.outbox.All())
			links := s.Count(t, "SELECT count(*) FROM unsubscribes")
			if r := mel.post(path, path, announceForm("send", "Study", "Bring a book")); r.status != 303 {
				t.Fatal(r.status)
			}
			if _, err := s.Writer.Exec(change); err != nil {
				t.Fatal(err)
			}
			s.work()
			if len(s.outbox.All()) != before || s.Count(t, "SELECT count(*) FROM unsubscribes") != links {
				t.Fatal("mail went or unused unsubscribe links remained after authority or consent changed")
			}
		})
	}
}

func TestMemberMessageLimitAndPreferences(t *testing.T) {
	s := newSite(t)
	_, mel, ann, group := studyGroup(t, s)
	path := "/groups/" + group + "/members/" + personUID(s, "ann@example.org") + "/message"
	send := func() resp { return mel.post(path, path, announceForm("send", "Study", "Bring a book")) }
	ann.post("/email", "/email", url.Values{"set": {"leaders.off"}})
	if r := send(); r.status != http.StatusUnprocessableEntity || !strings.Contains(r.body, "Bring a book") {
		t.Fatal("sending after opt-out should preserve the draft")
	}
	ann.post("/email", "/email", url.Values{"set": {"leaders.on"}})
	sentUID(t, mel.write("group="+group, announceForm("send", "Group news", "All welcome.")))
	for range 4 {
		if r := send(); r.status != 303 {
			t.Fatal(r.status)
		}
	}
	if r := send(); r.status != 422 || !strings.Contains(r.body, "five messages") {
		t.Fatal("daily group limit bypassed")
	}
	if r := mel.write("group="+group, announceForm("send", "One more", "Hello")); r.status != 422 {
		t.Fatal("an announcement bypassed the shared limit")
	}
	if s.Count(t, `SELECT count(*) FROM audit_log WHERE action='message.send'`) != 4 {
		t.Fatal("a refused message was recorded as sent")
	}
}

func TestMemberMessageErasure(t *testing.T) {
	s := newSite(t)
	admin, mel, _, group := studyGroup(t, s)
	uid := personUID(s, "ann@example.org")
	path := "/groups/" + group + "/members/" + uid + "/message"
	if r := mel.post(path, path, announceForm("send", "Ride", "Meet by the door")); r.status != 303 {
		t.Fatal(r.status)
	}
	person := "/admin/people/" + uid
	admin.post(person, person+"/delete", nil)
	if !s.erased(uid) || s.Count(t, "SELECT count(*) FROM member_messages") != 0 || s.Count(t, `SELECT count(*) FROM jobs WHERE kind='mail.member' AND state='cancelled' AND secret IS NULL`) != 1 {
		t.Fatal("erasure should cancel the pending message and clear its routing and words")
	}
	if s.Count(t, `SELECT count(*) FROM audit_log WHERE action='message.send' AND text=?`, "Ride\n\nMeet by the door") != 1 {
		t.Fatal("erasure removed sealed message text")
	}
}

func TestTeenMessageNeedsVerifiedGuardian(t *testing.T) {
	s := newSite(t)
	mel, path := teenMessage(t, s)
	if _, err := s.Writer.Exec("UPDATE teen_guardians SET approved_at=NULL, admin_id=NULL"); err != nil {
		t.Fatal(err)
	}
	roster := strings.Split(path, "/members/")[0] + "/members"
	if strings.Contains(mel.get(roster).body, path) || mel.get(path).status != 404 || mel.post(roster, path, announceForm("send", "Study", "Bring a book")).status != 404 {
		t.Fatal("a teen message was available without an approved guardian")
	}
}

func TestMemberMessageCleanup(t *testing.T) {
	s := newSite(t)
	_, mel, _, group := studyGroup(t, s)
	path := "/groups/" + group + "/members/" + personUID(s, "ann@example.org") + "/message"
	if r := mel.post(path, path, announceForm("send", "Ride", "Meet by the door")); r.status != 303 {
		t.Fatal(r.status)
	}
	s.Clock.Advance(25 * time.Hour)
	check := func(want int) {
		t.Helper()
		if err := notices.Cleanup(s.Exec)(t.Context(), write.Job{}); err != nil {
			t.Fatal(err)
		}
		if n := s.Count(t, "SELECT count(*) FROM member_messages"); n != want {
			t.Fatalf("kept %d delivery records, want %d", n, want)
		}
	}
	check(1) // the pending job still needs its routing
	s.work()
	check(0)
	if s.Count(t, `SELECT count(*) FROM jobs WHERE kind='mail.member' AND state='done' AND secret IS NULL`) != 1 {
		t.Fatal("the finished job kept its words")
	}
}
