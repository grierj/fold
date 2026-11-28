package main

import (
	"strings"
	"testing"

	"fold/internal/backup"
)

// R65: a restore says plainly that email choices made since the backup
// are lost.
func TestRestoreWarnsAboutEmailChoices(t *testing.T) {
	msg := restoredMessage(backup.Meta{Name: "20261125-030000"})
	if !strings.Contains(msg, "Email choices made since this backup are lost; people may need to turn them off again.") || !strings.Contains(msg, "20261125-030000") {
		t.Fatalf("the restore says %q", msg)
	}
}
