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
)

// CanExportOwn: anyone signed in, a member or a guest, downloads their own
// data.
func CanExportOwn(p *Person, guest bool) bool { return guest || (p != nil && !p.Inactive) }

// CanExportChurch: an admin asks for the church's data, and the job builds
// it only while they still are one.
func CanExportChurch(p *Person) bool { return IsAdmin(p) }

// CanDownloadExport: only the admin who asked downloads the church's data,
// and only within ExportKept of it being ready.
func CanDownloadExport(p *Person, mine bool, readyAt, now time.Time) bool {
	return IsAdmin(p) && mine && !now.Before(readyAt) && now.Before(readyAt.Add(ExportKept))
}
