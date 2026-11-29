package accounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"fold/internal/db"
	"fold/internal/groups"
	"fold/internal/keys"
	"fold/internal/people"
	"fold/internal/policy"
	"fold/internal/write"
)

// The people import (R74, R91). A preview keeps a spreadsheet's rows, and
// what confirming would do with each, sealed for an hour; it writes no
// person, group or membership. Confirming rechecks every row and starts the
// batches, which recheck each row again as they write it.

const (
	// ImportLife is how long a preview waits for its admin.
	ImportLife = time.Hour
	// ImportBatch is how many rows one write of a confirmed import takes, so
	// a long import never holds the writer (docs/HAZARDS.md section 7).
	ImportBatch = 50
	// JobImportBatch writes a confirmed import, ImportBatch rows a write;
	// its ref is the import.
	JobImportBatch = "import.batch"
	// importStuck is how long a confirmed import whose batches never
	// finished keeps its rows.
	importStuck = 24 * time.Hour
)

// ErrNotAdult is a confirm without the admin saying everyone in the file is
// 18 or older. Nothing is changed.
var ErrNotAdult = errors.New("accounts: the import was not said to be of adults")

// PlannedRow is one row of a preview: as read, and what confirming does
// with it.
type PlannedRow struct {
	Row   int    `json:"n"`
	Name  string `json:"a"`
	Email string `json:"e"`
	Do    string `json:"o"` // a policy.Import outcome
	// Why is a refused row's problem, or the status of an account left as
	// it is ("bouncing" for an active one whose email bounces).
	Why string `json:"w,omitempty"`
	// Groups are the groups it joins.
	Groups []PlannedGroup `json:"g,omitempty"`
}

type PlannedGroup struct {
	ID   int64  `json:"i"`
	Name string `json:"n"`
}

type sealedImport struct {
	Rows    []PlannedRow `json:"r"`
	Skipped []string     `json:"s,omitempty"`
}

func openImport(k opener, sealed []byte) (sealedImport, error) {
	var s sealedImport
	plain, _, err := k.Open(keys.Import, sealed)
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(plain, &s)
}

// storedImport is an imports row.
type storedImport struct {
	ID, OwnerID int64
	UID         string
	Rows, Done  int
	sealed      []byte
	facts       policy.ImportPreview
}

func loadImport(ctx context.Context, q db.Querier, where string, arg any) (storedImport, error) {
	var s storedImport
	var expires int64
	var confirmed sql.NullInt64
	err := q.QueryRowContext(ctx, `SELECT id, uid, person_id, sealed, rows, done, expires_at, confirmed_at FROM imports WHERE `+where, arg).
		Scan(&s.ID, &s.UID, &s.OwnerID, &s.sealed, &s.Rows, &s.Done, &expires, &confirmed)
	if errors.Is(err, sql.ErrNoRows) {
		return storedImport{}, nil
	}
	if err != nil {
		return storedImport{}, err
	}
	s.facts = policy.ImportPreview{Found: true, OwnerID: s.OwnerID, Confirmed: confirmed.Valid, ExpiresAt: time.Unix(expires, 0)}
	return s, nil
}

// groupKey matches a group's name as a spreadsheet might type it: in any
// case, with any spacing.
func groupKey(name string) string { return strings.ToLower(strings.Join(strings.Fields(name), " ")) }

// openGroups are the groups a row may join for the admin, by name, and
// whether each group is still one.
func openGroups(ctx context.Context, q db.Querier, admin *policy.Person) (map[string][]PlannedGroup, map[int64]bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, name, status, visibility FROM groups`)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	byName, open := map[string][]PlannedGroup{}, map[int64]bool{}
	for rows.Next() {
		var g PlannedGroup
		var pg policy.Group
		if err := rows.Scan(&g.ID, &g.Name, &pg.Status, &pg.Visibility); err != nil {
			return nil, nil, err
		}
		if policy.ImportInto(admin, pg) {
			byName[groupKey(g.Name)] = append(byName[groupKey(g.Name)], g)
			open[g.ID] = true
		}
	}
	return byName, open, rows.Err()
}

// account is a row's address as the database has it now.
type account struct {
	id     int64
	uid    string
	status string
	facts  policy.ImportAccount
	// groups are those of want still open that the person is not in.
	groups []PlannedGroup
}

func accountFor(ctx context.Context, q db.Querier, open map[int64]bool, email string, want []PlannedGroup) (account, error) {
	var a account
	for _, g := range want {
		if open[g.ID] {
			a.groups = append(a.groups, g)
		}
	}
	err := q.QueryRowContext(ctx, `SELECT p.id, p.uid, p.status, EXISTS (SELECT 1 FROM live_mail_stops s WHERE s.person_id = p.id AND s.kind = 'bounce')
		FROM people p WHERE p.email = ?`, email).Scan(&a.id, &a.uid, &a.status, &a.facts.Bouncing)
	if errors.Is(err, sql.ErrNoRows) {
		return a, nil
	}
	if err != nil {
		return a, err
	}
	a.facts.Exists, a.facts.Active = true, a.status == string(people.StatusActive)
	if !a.facts.Active {
		a.groups = nil
		return a, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT group_id FROM memberships WHERE person_id = ? AND state = 'active'`, a.id)
	if err != nil {
		return a, err
	}
	in := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return a, err
		}
		in[id] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return a, err
	}
	var out []PlannedGroup
	for _, g := range a.groups {
		if !in[g.ID] {
			out = append(out, g)
		}
	}
	a.groups, a.facts.NewGroups = out, len(out)
	return a, nil
}

// plan is what confirming would do with a row, read now.
func plan(ctx context.Context, q db.Querier, byName map[string][]PlannedGroup, open map[int64]bool, r ImportRow) (PlannedRow, error) {
	p := PlannedRow{Row: r.Row, Name: r.Name, Email: r.Email, Do: policy.ImportRefuse, Why: r.Problem}
	if r.Problem != "" {
		return p, nil
	}
	var want []PlannedGroup
	seen := map[int64]bool{}
	for _, name := range r.Groups {
		switch m := byName[groupKey(name)]; len(m) {
		case 0:
			p.Why = fmt.Sprintf("no active group is called “%s”", shown(name, groups.MaxName))
			return p, nil
		case 1:
			if !seen[m[0].ID] {
				seen[m[0].ID] = true
				want = append(want, m[0])
			}
		default:
			p.Why = fmt.Sprintf("more than one active group is called “%s”", shown(name, groups.MaxName))
			return p, nil
		}
	}
	a, err := accountFor(ctx, q, open, r.Email, want)
	if err != nil {
		return p, err
	}
	p.Do, p.Why = policy.ImportOutcome(a.facts), ""
	switch p.Do {
	case policy.ImportCreate, policy.ImportJoin:
		p.Groups = a.groups
	case policy.ImportLeave:
		p.Why = a.status
		if a.facts.Active {
			p.Why = "bouncing"
		}
	}
	return p, nil
}

// recheck is what a previewed row still does now (ImportSame when it is
// skipped), and its account as it stands.
func recheck(ctx context.Context, q db.Querier, open map[int64]bool, r PlannedRow) (string, account, error) {
	if r.Do != policy.ImportCreate && r.Do != policy.ImportJoin {
		return r.Do, account{}, nil
	}
	a, err := accountFor(ctx, q, open, r.Email, r.Groups)
	if err != nil || !policy.ImportStillDoes(r.Do, a.facts) {
		return policy.ImportSame, a, err
	}
	return r.Do, a, nil
}

// PreviewImport keeps File's rows sealed for ImportLife, each with what
// confirming would do with it, and changes nothing else. An admin's newer
// preview replaces their older one.
type PreviewImport struct {
	File ImportFile
	UID  string // set on success
}

func (*PreviewImport) Action() string { return "people.import_preview" }

func (c *PreviewImport) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	if p == nil || !policy.CanImport(p.Policy()) || len(c.File.Rows) == 0 || len(c.File.Rows) > MaxImportRows {
		return write.ErrNotAllowed
	}
	byName, open, err := openGroups(tx.Context(), tx, p.Policy())
	if err != nil {
		return err
	}
	s := sealedImport{Skipped: c.File.Skipped, Rows: make([]PlannedRow, len(c.File.Rows))}
	counts := map[string]int{}
	for i, r := range c.File.Rows {
		if s.Rows[i], err = plan(tx.Context(), tx, byName, open, r); err != nil {
			return err
		}
		counts[s.Rows[i].Do]++
	}
	plain, err := json.Marshal(s)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM imports WHERE person_id = ? AND confirmed_at IS NULL`, p.ID); err != nil {
		return err
	}
	c.UID = people.NewUID()
	expires := tx.Now.Add(ImportLife)
	if _, err := tx.Exec(`INSERT INTO imports (uid, person_id, sealed, rows, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		c.UID, p.ID, tx.Seal(keys.Import, plain), len(s.Rows), tx.Now.Unix(), expires.Unix()); err != nil {
		return err
	}
	tx.Subject(c.UID)
	tx.Detail("rows", strconv.Itoa(len(s.Rows)))
	for _, do := range []string{policy.ImportCreate, policy.ImportJoin, policy.ImportSame, policy.ImportLeave, policy.ImportRefuse} {
		tx.Detail(do, strconv.Itoa(counts[do]))
	}
	return tx.Enqueue(write.NewJob{Kind: JobLinkCleanup, RunAt: expires})
}

// ImportView is a preview as its page shows it.
type ImportView struct {
	UID       string
	Rows      []PlannedRow
	Skipped   []string
	ExpiresAt time.Time
}

// Count is how many rows do what.
func (v ImportView) Count(do string) int {
	n := 0
	for _, r := range v.Rows {
		if r.Do == do {
			n++
		}
	}
	return n
}

// ImportPreviewFor reads a preview for the admin who made it. To anyone
// else, and once it is confirmed or its hour is up, it is not there.
func ImportPreviewFor(ctx context.Context, q db.Querier, k *keys.Keys, uid string, viewer *policy.Person, now time.Time) (ImportView, bool, error) {
	im, err := loadImport(ctx, q, `uid = ?`, uid)
	if err != nil || !policy.UseImportPreview(viewer, im.facts, now) {
		return ImportView{}, false, err
	}
	s, err := openImport(k, im.sealed)
	if err != nil {
		return ImportView{}, false, nil // sealed under a key this server no longer has
	}
	return ImportView{UID: im.UID, Rows: s.Rows, Skipped: s.Skipped, ExpiresAt: im.facts.ExpiresAt}, true, nil
}

// ConfirmImport is the admin who made a preview, having given their code
// just now and said everyone in it is 18 or older, importing it. Every row
// is rechecked against the database as it is now, for the counts the audit
// keeps; the batches write them.
type ConfirmImport struct {
	UID   string
	Adult bool
	// Set on success: what the recheck found to do.
	Created, Joined, Skipped, Refused int
}

func (*ConfirmImport) Action() string { return "people.import" }

func (c *ConfirmImport) Apply(tx *write.Tx) error {
	p := tx.Actor.Person
	im, err := loadImport(tx.Context(), tx, `uid = ?`, c.UID)
	if err != nil {
		return err
	}
	if p == nil || !policy.UseImportPreview(p.Policy(), im.facts, tx.Now) {
		return write.ErrNotAllowed
	}
	if err := tx.NeedFreshCode(); err != nil {
		return err
	}
	if !c.Adult {
		return ErrNotAdult
	}
	s, err := openImport(tx, im.sealed)
	if err != nil {
		return write.ErrNotAllowed
	}
	_, open, err := openGroups(tx.Context(), tx, p.Policy())
	if err != nil {
		return err
	}
	for _, r := range s.Rows {
		do, _, err := recheck(tx.Context(), tx, open, r)
		if err != nil {
			return err
		}
		switch do {
		case policy.ImportCreate:
			c.Created++
		case policy.ImportJoin:
			c.Joined++
		case policy.ImportRefuse:
			c.Refused++
		default:
			c.Skipped++
		}
	}
	if _, err := tx.Exec(`UPDATE imports SET confirmed_at = ? WHERE id = ?`, tx.Now.Unix(), im.ID); err != nil {
		return err
	}
	tx.Subject(im.UID)
	tx.Detail("adults", "yes")
	tx.Detail("created", strconv.Itoa(c.Created))
	tx.Detail("joined", strconv.Itoa(c.Joined))
	tx.Detail("skipped", strconv.Itoa(c.Skipped))
	tx.Detail("refused", strconv.Itoa(c.Refused))
	return tx.Enqueue(write.NewJob{Kind: JobImportBatch, Ref: im.ID})
}

// importBatch writes a confirmed import's next ImportBatch rows, each
// rechecked now, for the admin who confirmed it while they still may. Its
// audit row names everyone it created or added to a group, by id. The
// cursor moves in the same write as the rows, so a second run after a crash
// takes up where the first stopped. Finished is set once nothing is left.
type importBatch struct {
	ID       int64
	Finished bool
}

func (*importBatch) Action() string { return "people.import_batch" }

func (c *importBatch) Apply(tx *write.Tx) error {
	ctx := tx.Context()
	im, err := loadImport(ctx, tx, `id = ?`, c.ID)
	if err != nil || !im.facts.Found || !im.facts.Confirmed {
		if err == nil {
			c.Finished, err = true, write.ErrNothing
		}
		return err
	}
	tx.Subject(im.UID)
	admin, err := people.ByID(ctx, tx, im.OwnerID)
	if err != nil && !errors.Is(err, people.ErrNotFound) {
		return err
	}
	s, openErr := openImport(tx, im.sealed)
	if err != nil || !policy.CanImport(admin.Policy()) || openErr != nil {
		tx.Detail("stopped", "1")
		c.Finished = true
		_, err := tx.Exec(`DELETE FROM imports WHERE id = ?`, im.ID)
		return err
	}
	tx.Detail("admin", admin.UID)
	_, open, err := openGroups(ctx, tx, admin.Policy())
	if err != nil {
		return err
	}
	end := min(im.Done+ImportBatch, len(s.Rows))
	created, joined, skipped := 0, 0, 0
	for _, r := range s.Rows[im.Done:end] {
		do, a, err := recheck(ctx, tx, open, r)
		if err != nil {
			return err
		}
		switch do {
		case policy.ImportCreate:
			err = createImported(tx, admin.ID, r, a.groups)
			created++
		case policy.ImportJoin:
			tx.Subject(a.uid)
			for _, g := range a.groups {
				if err = groups.AddDirect(tx, admin.ID, g.ID, a.id); err != nil {
					break
				}
			}
			joined++
		default:
			skipped++
		}
		if err != nil {
			return err
		}
	}
	tx.Detail("rows", fmt.Sprintf("%d-%d", im.Done+1, end))
	tx.Detail("created", strconv.Itoa(created))
	tx.Detail("joined", strconv.Itoa(joined))
	tx.Detail("skipped", strconv.Itoa(skipped))
	if end == len(s.Rows) {
		c.Finished = true
		_, err := tx.Exec(`DELETE FROM imports WHERE id = ?`, im.ID)
		return err
	}
	_, err = tx.Exec(`UPDATE imports SET done = ? WHERE id = ?`, end, im.ID)
	return err
}

// createImported makes a row's person an active member with a welcome
// link, and puts them in its groups.
func createImported(tx *write.Tx, adminID int64, r PlannedRow, into []PlannedGroup) error {
	uid := people.NewUID()
	res, err := tx.Exec(`INSERT INTO people (uid, name, email, status, created_at, updated_at) VALUES (?, ?, ?, 'active', ?, ?)`,
		uid, r.Name, r.Email, tx.Now.Unix(), tx.Now.Unix())
	if err != nil {
		return err
	}
	id, _ := res.LastInsertId()
	tx.Subject(uid)
	if _, err := issueLink(tx, id, policy.LinkWelcome); err != nil {
		return err
	}
	for _, g := range into {
		if err := groups.AddDirect(tx, adminID, g.ID, id); err != nil {
			return err
		}
	}
	return nil
}

// ImportHandlers are the import's jobs. One job runs every batch, each its
// own short write, so all its people exist before the runner turns to the
// welcome emails the batches queued.
func ImportHandlers(e *write.Executor, r *write.Runner) {
	r.Handle(JobImportBatch, func(ctx context.Context, j write.Job) error {
		for {
			b := &importBatch{ID: j.Ref}
			if err := e.Run(ctx, write.System(), b); err != nil || b.Finished {
				return err
			}
		}
	})
}

// cleanupImports deletes the previews whose hour is up, and confirmed
// imports whose batches never finished, with the rows sealed in them.
func cleanupImports(tx *write.Tx) (int64, error) {
	res, err := tx.Exec(`DELETE FROM imports WHERE (confirmed_at IS NULL AND expires_at <= ?) OR confirmed_at <= ?`,
		tx.Now.Unix(), tx.Now.Add(-importStuck).Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
