package app

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"testing"

	"fold/internal/backup"
)

// The templates' words and the backup days they name are pinned beside
// templatesWritten: a change to either must move that day, or a page still
// showing its template would change under an old "Last updated".
func TestTemplatesWrittenMovesWithTheirWords(t *testing.T) {
	sum := sha256.Sum256([]byte(legalPages["privacy"].template + "\x00" + legalPages["terms"].template + "\x00" + strconv.Itoa(backup.Keep)))
	if got := hex.EncodeToString(sum[:]); got != templatesHash {
		t.Fatalf("a template or backup.Keep changed: set templatesWritten to today and templatesHash to %s", got)
	}
}
