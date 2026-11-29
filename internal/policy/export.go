package policy

import "time"

// Exports (R80, R83): a person's own data, and the church's for an admin.

const (
	// OwnExportsPerDay is how often one person downloads their own data in
	// a day.
	OwnExportsPerDay = 3
	// ChurchExportEvery is how often the church's data may be asked for,
	// by every admin together.
	ChurchExportEvery = time.Hour
	// ExportKept is how long the church's data waits for its download.
	ExportKept = 24 * time.Hour
	// ExportBuildWithin is how long after the asking admin's code the job
	// may still build the church's data: the fresh window, and a little
	// for the queue.
	ExportBuildWithin = 15 * time.Minute
)

// CanExportOwn: anyone signed in, a member or a guest, downloads their own
// data.
func CanExportOwn(p *Person, guest bool) bool { return guest || (p != nil && !p.Inactive) }

// CanExportChurch: an admin asks for the church's data.
func CanExportChurch(p *Person) bool { return IsAdmin(p) }

// CanBuildChurchExport: the job builds it only for the asking session,
// still signed in as an admin, its code given within ExportBuildWithin.
func CanBuildChurchExport(p *Person, codeAt, now time.Time) bool {
	return IsAdmin(p) && !codeAt.IsZero() && !now.Before(codeAt) && now.Before(codeAt.Add(ExportBuildWithin))
}

// CanDownloadExport: only the admin who asked downloads the church's data,
// and only within ExportKept of it being ready.
func CanDownloadExport(p *Person, mine bool, readyAt, now time.Time) bool {
	return IsAdmin(p) && mine && !now.Before(readyAt) && now.Before(readyAt.Add(ExportKept))
}
