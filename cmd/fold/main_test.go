package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"fold/internal/audit"
	"fold/internal/backup"
	"fold/internal/testenv"
)

func TestDiscardRestoreCopiesAfterRollback(t *testing.T) {
	env := testenv.New(t)
	t.Setenv("DATA_DIR", env.Dir)
	ctx := t.Context()
	m, err := backup.Take(ctx, env.Exec, env.Dir)
	if err != nil {
		t.Fatal(err)
	}
	env.Reader.Close()
	env.Writer.Close()
	if _, err := backup.RestoreOffline(ctx, env.Dir, env.Path, m.Name, env.Clock, env.Keys); err != nil {
		t.Fatal(err)
	}
	copy := filepath.Join(env.Dir, "before-restore-"+m.Name)
	parked := env.Path + ".parked"
	if err := os.Rename(env.Path, parked); err != nil {
		t.Fatal(err)
	}
	if err := run("discard-restore-copies", nil); err == nil {
		t.Fatal("discarded recovery copies without a working database")
	}
	if _, err := os.Stat(copy); err != nil {
		t.Fatal("the recovery copy was lost without a working database:", err)
	}
	if err := os.Rename(parked, env.Path); err != nil {
		t.Fatal(err)
	}
	if err := run("discard-restore-copies", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(copy); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the rollback copy is still on disk (stat error: %v)", err)
	}
	if _, err := backup.ReadMeta(env.Dir, m.Name); err != nil {
		t.Fatal("the regular backup was removed:", err)
	}
	if err := verify(); err != nil {
		t.Fatal("the restored database was damaged:", err)
	}
}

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
