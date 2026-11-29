package policy

import (
	"testing"
	"time"
)

func TestAuditRefusal(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	ok := AuditAsk{Office: true, OtherAdmins: 1}
	for _, c := range []struct {
		name string
		a    AuditAsk
		want string
	}{
		{"another admin to approve", ok, ""},
		{"the only admin, with another leader to tell (R16)", AuditAsk{Office: true, OtherLeaders: 1}, ""},
		{"the only admin, and nobody else leads an active group (R17)", AuditAsk{Office: true}, AuditAlone},
		{"no office email (R79)", AuditAsk{OtherAdmins: 1}, AuditNoOffice},
		{"no office email, and alone: the office first", AuditAsk{}, AuditNoOffice},
		{"another request unfinished", AuditAsk{Office: true, OtherAdmins: 1, Unfinished: true}, AuditBusy},
		{"asked an hour ago", AuditAsk{Office: true, OtherAdmins: 1, LastAsked: now.Add(-time.Hour)}, AuditToday},
		{"asked a minute short of a day ago", AuditAsk{Office: true, OtherAdmins: 1, LastAsked: now.Add(-AuditAskEvery + time.Minute)}, AuditToday},
		{"asked a day ago", AuditAsk{Office: true, OtherAdmins: 1, LastAsked: now.Add(-AuditAskEvery)}, ""},
	} {
		if got := AuditRefusal(c.a, now); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestAuditDecisions(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	pat, ann, mel := &Person{ID: 1, Admin: true}, &Person{ID: 2, Admin: true}, &Person{ID: 3}
	open := AuditRequest{State: AuditOpen, AskerID: 1, AskedAt: now.Add(-time.Hour)}
	with := func(f func(*AuditRequest)) AuditRequest { r := open; f(&r); return r }
	for _, c := range []struct {
		name                string
		p                   *Person
		r                   AuditRequest
		decide, withdrawing bool
	}{
		{"another admin", ann, open, true, false},
		{"the asker", pat, open, false, true},
		{"a member", mel, open, false, false},
		{"signed out", nil, open, false, false},
		{"another admin turned off", &Person{ID: 2, Admin: true, Inactive: true}, open, false, false},
		{"the asker, no longer an admin", &Person{ID: 1}, open, false, false},
		{"another admin who is the person it is about", ann, with(func(r *AuditRequest) { r.PersonID = 2 }), false, false},
		{"a lone admin's: nobody approves it (R17)", ann, with(func(r *AuditRequest) { r.Lone = true }), false, false},
		{"a lone admin's, by its asker", pat, with(func(r *AuditRequest) { r.Lone = true }), false, true},
		{"a minute before it lapses", ann, with(func(r *AuditRequest) { r.AskedAt = now.Add(-AuditLapse + time.Minute) }), true, false},
		{"lapsed", ann, with(func(r *AuditRequest) { r.AskedAt = now.Add(-AuditLapse) }), false, false},
		{"the asker, lapsed", pat, with(func(r *AuditRequest) { r.AskedAt = now.Add(-AuditLapse) }), false, false},
		{"approved already", ann, with(func(r *AuditRequest) { r.State = AuditApproved }), false, false},
		{"the asker, once approved", pat, with(func(r *AuditRequest) { r.State = AuditApproved }), false, false},
		{"refused already", ann, with(func(r *AuditRequest) { r.State = AuditRefused }), false, false},
		{"withdrawn already", pat, with(func(r *AuditRequest) { r.State = AuditWithdrawn }), false, false},
	} {
		if got := CanDecideAudit(c.p, c.r, now); got != c.decide {
			t.Errorf("%s: decides %v", c.name, got)
		}
		if got := CanWithdrawAudit(c.p, c.r, now); got != c.withdrawing {
			t.Errorf("%s: withdraws %v", c.name, got)
		}
	}
}

func TestCanDownloadAudit(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	pat := &Person{ID: 1, Admin: true}
	ready := AuditRequest{State: AuditReleased, AskerID: 1, ReadyAt: now}
	for _, c := range []struct {
		name string
		p    *Person
		r    AuditRequest
		want bool
	}{
		{"the asker, just ready", pat, ready, true},
		{"the asker, a minute before its day is up", pat, AuditRequest{State: AuditReleased, AskerID: 1, ReadyAt: now.Add(-AuditKept + time.Minute)}, true},
		{"its day is up", pat, AuditRequest{State: AuditReleased, AskerID: 1, ReadyAt: now.Add(-AuditKept)}, false},
		{"another admin", &Person{ID: 2, Admin: true}, ready, false},
		{"the asker, no longer an admin", &Person{ID: 1}, ready, false},
		{"signed out", nil, ready, false},
		{"downloaded already", pat, AuditRequest{State: AuditDownloaded, AskerID: 1, ReadyAt: now}, false},
		{"approved, not yet released", pat, AuditRequest{State: AuditApproved, AskerID: 1}, false},
		{"ready in the future, a clock set back", pat, AuditRequest{State: AuditReleased, AskerID: 1, ReadyAt: now.Add(time.Hour)}, false},
	} {
		if got := CanDownloadAudit(c.p, c.r, now); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestAuditNext(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	asked := now.Add(-time.Hour)
	for _, c := range []struct {
		name string
		r    AuditRequest
		m    AuditMails
		want string
	}{
		{"waiting for another admin", AuditRequest{State: AuditOpen, AskedAt: asked}, AuditMails{}, ""},
		{"undecided for 7 days", AuditRequest{State: AuditOpen, AskedAt: now.Add(-AuditLapse)}, AuditMails{}, AuditLapses},
		{"approved", AuditRequest{State: AuditApproved, AskedAt: asked, DecidedAt: now}, AuditMails{}, AuditRelease},
		{"approved 7 days ago and still not released", AuditRequest{State: AuditApproved, AskedAt: now.Add(-8 * AuditLapse), DecidedAt: now.Add(-AuditLapse)}, AuditMails{}, AuditLapses},
		{"approved on its last day", AuditRequest{State: AuditApproved, AskedAt: now.Add(-AuditLapse), DecidedAt: now.Add(-time.Minute)}, AuditMails{}, AuditRelease},
		{"a lone admin's, its emails gone (R17)", AuditRequest{State: AuditOpen, Lone: true, AskedAt: asked}, AuditMails{}, AuditRelease},
		{"a lone admin's, an email still trying", AuditRequest{State: AuditOpen, Lone: true, AskedAt: asked}, AuditMails{Pending: 1}, AuditWait},
		{"a lone admin's, an email failed", AuditRequest{State: AuditOpen, Lone: true, AskedAt: asked}, AuditMails{Failed: 1}, ""},
		{"a lone admin's, an email failed and another trying", AuditRequest{State: AuditOpen, Lone: true, AskedAt: asked}, AuditMails{Pending: 1, Failed: 1}, AuditWait},
		{"a lone admin's held 7 days", AuditRequest{State: AuditOpen, Lone: true, AskedAt: now.Add(-AuditLapse)}, AuditMails{Failed: 1}, AuditLapses},
		{"released just now", AuditRequest{State: AuditReleased, ReadyAt: now}, AuditMails{}, ""},
		{"released a day ago, not downloaded", AuditRequest{State: AuditReleased, ReadyAt: now.Add(-AuditKept)}, AuditMails{}, AuditExpires},
		{"downloaded", AuditRequest{State: AuditDownloaded, ReadyAt: now.Add(-AuditKept)}, AuditMails{}, ""},
		{"withdrawn", AuditRequest{State: AuditWithdrawn, Lone: true, AskedAt: asked}, AuditMails{}, ""},
		{"refused", AuditRequest{State: AuditRefused, AskedAt: now.Add(-AuditLapse)}, AuditMails{}, ""},
	} {
		if got := AuditNext(c.r, c.m, now); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

func TestAuditUnfinished(t *testing.T) {
	for state, want := range map[string]bool{AuditOpen: true, AuditApproved: true, AuditReleased: true,
		AuditDownloaded: false, AuditExpired: false, AuditRefused: false, AuditWithdrawn: false, AuditLapsed: false} {
		if AuditUnfinished(state) != want {
			t.Errorf("%s: %v", state, !want)
		}
	}
}
