package main

import (
	"strings"
	"testing"
	"time"

	"fold/internal/audit"
	"fold/internal/backup"
)

// R65: a restore says plainly that email choices made since the backup
// are lost. It gives the checkpoint as seq:hash, as fold backup does.
func TestRestoreWarnsAboutEmailChoices(t *testing.T) {
	msg := restoredMessage(backup.Meta{Name: "20261125-100000", Checkpoint: audit.Checkpoint{Seq: 68, Hash: "ab12"}})
	if !strings.Contains(msg, "Email choices made since this backup are lost; people may need to turn them off again.") || !strings.Contains(msg, "20261125-100000") || !strings.Contains(msg, "erased again") {
		t.Fatalf("the restore says %q", msg)
	}
	if !strings.Contains(msg, "Audit checkpoint of the backup: 68:ab12\n") {
		t.Fatalf("the checkpoint: %q", msg)
	}
}

// fold backups names its times as UTC, like the backups' names, whatever
// the server's own zone.
func TestBackupsListTimesInUTC(t *testing.T) {
	boise, _ := time.LoadLocation("America/Boise")
	m := backup.Meta{Name: "20261125-100000", TakenAt: time.Date(2026, 11, 25, 3, 0, 0, 0, boise), Checkpoint: audit.Checkpoint{Seq: 68}}
	if got := backupLine(m); got != "20261125-100000  taken Wed 25 Nov 2026 10:00 UTC  audit row 68" {
		t.Fatalf("%q", got)
	}
}

// R69: fold clear-bounce wants one address, and answers plainly whether
// or not there was anything to clear, without the address.
func TestClearBounceSaysWhatHappened(t *testing.T) {
	for _, args := range [][]string{nil, {"not an address"}, {"a@example.org", "b@example.org"}} {
		if err := clearBounce(args); err == nil || !strings.Contains(err.Error(), "fold clear-bounce pat@example.org") {
			t.Errorf("%q: %v", args, err)
		}
	}
	if m := clearedMessage(true); !strings.HasPrefix(m, "Cleared.") {
		t.Errorf("cleared: %q", m)
	}
	if m := clearedMessage(false); !strings.HasPrefix(m, "Nothing to clear") {
		t.Errorf("nothing: %q", m)
	}
}

// R86: fold change-email wants the old address and a different new one,
// and its answer names neither.
func TestChangeEmailArguments(t *testing.T) {
	for _, args := range [][]string{nil, {"a@example.org"}, {"a@example.org", "not an address"}, {"a@example.org", "A@example.org"}, {"a@example.org", "b@example.org", "c@example.org"}} {
		if err := changeEmail(args); err == nil || !strings.Contains(err.Error(), "fold change-email pat@old.example pat@new.example") {
			t.Errorf("%q: %v", args, err)
		}
	}
	if strings.Contains(changeEmailMessage, "@") {
		t.Errorf("the answer: %q", changeEmailMessage)
	}
}

// R84: fold reset-second-factor wants one address, and its answer names
// none and is the same whether or not it had one.
func TestResetSecondFactorArguments(t *testing.T) {
	for _, args := range [][]string{nil, {"not an address"}, {"a@example.org", "b@example.org"}} {
		if err := resetSecondFactor(args); err == nil || !strings.Contains(err.Error(), "fold reset-second-factor pat@example.org") {
			t.Errorf("%q: %v", args, err)
		}
	}
	if strings.Contains(resetSecondFactorMessage, "@") || !strings.HasPrefix(resetSecondFactorMessage, "If that address has an authenticator app set up") {
		t.Errorf("the answer: %q", resetSecondFactorMessage)
	}
}
