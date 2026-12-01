package people

import (
	"context"

	"fold/internal/db"
)

// Named holds the name and teen badge used in name searches.
type Named struct {
	UID, Name string
	Teen      bool
}

// Names selects the same fields for each picker. The caller supplies the
// FROM and filter for the people they can list, naming the people table p.
func Names(ctx context.Context, q db.Querier, from string, args ...any) ([]Named, error) {
	rows, err := q.QueryContext(ctx, "SELECT p.uid, p.name, p.teen_birth_date IS NOT NULL "+from, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Named
	for rows.Next() {
		var p Named
		if err := rows.Scan(&p.UID, &p.Name, &p.Teen); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func ByUID(ctx context.Context, q db.Querier, uid string) (Person, error) {
	p, err := scan(q.QueryRowContext(ctx, "SELECT "+columns+" FROM people p WHERE p.uid = ?", uid))
	return p, notFound(err)
}
