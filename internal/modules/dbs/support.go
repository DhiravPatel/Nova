package dbs

import (
	"time"

	"github.com/nova-desktop/nova/internal/db"
)

// ends are the days on which the makers stop to repair a version, as they have
// published them. Versions that are missing are unknown and not judged.
var ends = map[string]map[int]string{
	db.Postgres: {12: "2024-11-21", 13: "2025-11-13", 14: "2026-11-12", 15: "2027-11-11", 16: "2028-11-09", 17: "2029-11-08", 18: "2030-11-14"},
	db.MySQL:    {507: "2023-10-31", 800: "2026-04-30", 804: "2032-04-30"},
	db.MariaDB:  {1005: "2025-06-24", 1006: "2026-07-06", 1011: "2028-02-16", 1104: "2029-05-29", 1108: "2028-06-04"},
}

// endingTime is how long before the end a version is marked.
const endingTime = 180 * 24 * time.Hour

// supported judges the comparable number of a version (db.Hello).
func supported(kind string, number int, now time.Time) (state, until string) {
	n := number / 100 // MySQL and MariaDB: 80036 is 8.0, 101106 is 10.11
	if kind == db.Postgres {
		n = number / 10000
	}
	until = ends[kind][n]
	if until == "" {
		if kind == db.Postgres && n > 0 && n < 12 {
			return "ended", ""
		}
		return "unknown", ""
	}
	t, err := time.Parse(time.DateOnly, until)
	switch {
	case err != nil:
		return "unknown", ""
	case !now.Before(t.AddDate(0, 0, 1)):
		return "ended", until
	case now.Add(endingTime).After(t):
		return "ending", until
	}
	return "supported", until
}

// dress adds what is not stored.
func (m *Module) dress(x *Connection) {
	x.Support, x.SupportUntil = supported(x.Kind, x.Number, m.now())
	// MySQL 8.0 is offered only for reading, copying and moving on.
	x.Stage = x.Kind == db.MySQL && x.Number > 0 && x.Number < 80400
	p := m.pool(x.ID)
	p.mu.Lock()
	defer p.mu.Unlock()
	x.State, x.Failure, x.Bytes = p.seen.state, p.seen.failure, p.seen.bytes
	if x.Load = nil; x.State == "works" {
		x.Load = p.seen.load
	}
	if !p.seen.at.IsZero() {
		x.CheckedAt = p.seen.at.UTC().Format(time.RFC3339)
	}
}
