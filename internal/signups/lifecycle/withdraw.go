// Package lifecycle lets groups withdraw claims without depending on events,
// which itself depends on groups.
package lifecycle

import (
	"fold/internal/db"
	"fold/internal/write"
)

// Withdraw includes cancelled dates so restoring one cannot bring back a claim
// after the person has left the group.
func Withdraw(tx *write.Tx, groupID, personID int64) (int, error) {
	const future = `FROM dates d JOIN events e ON e.id = d.event_id
		WHERE e.group_id = ? AND d.starts_at > ?`
	uids, err := db.Column[string](tx.Query(`SELECT d.uid `+future+`
		AND EXISTS (SELECT 1 FROM signup_claims c WHERE c.date_id = d.id AND c.person_id = ?)`,
		groupID, tx.Now.Unix(), personID))
	if err != nil || len(uids) == 0 {
		return 0, err
	}
	n, err := tx.ExecCount(`DELETE FROM signup_claims WHERE person_id = ? AND date_id IN (SELECT d.id `+future+`)`,
		personID, groupID, tx.Now.Unix())
	if err != nil {
		return 0, err
	}
	for _, uid := range uids {
		tx.Notify("date:" + uid)
	}
	return int(n), nil
}
