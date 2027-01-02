// Package dsk is the server side of the desktop shell: the layout of each
// person, the notifications and the search.
package dsk

import (
	"context"
	"time"

	"github.com/nova-desktop/nova/internal/core"
)

var recordSteps = []string{`
CREATE TABLE dsk_layout (person TEXT PRIMARY KEY, layout TEXT NOT NULL, saved_at TEXT NOT NULL) STRICT;
CREATE TABLE dsk_person (id TEXT PRIMARY KEY, seen_at TEXT NOT NULL) STRICT;
`, `
ALTER TABLE dsk_layout ADD COLUMN page TEXT NOT NULL DEFAULT '';
CREATE TABLE dsk_layout_past (id INTEGER PRIMARY KEY AUTOINCREMENT, person TEXT NOT NULL, at TEXT NOT NULL, windows INTEGER NOT NULL, spaces INTEGER NOT NULL, layout TEXT NOT NULL) STRICT;
CREATE INDEX dsk_layout_past_person ON dsk_layout_past(person, id);
CREATE TABLE dsk_workspace (project TEXT PRIMARY KEY, workspace TEXT NOT NULL, by_name TEXT NOT NULL, at TEXT NOT NULL) STRICT;
CREATE TABLE dsk_fact (key TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT;
`}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	if err := k.Migrate("DSK", recordSteps); err != nil {
		return err
	}
	k.EventsNeed("DSK", core.SignedIn)
	d, err := newDesk(k)
	if err != nil {
		return err
	}
	k.Provide("desk", d)
	k.Provide("search", newSearch(k))
	return nil
}

// directory lists people. IAM can offer it; until then those are known who
// have opened a desktop.
type directory interface {
	People(context.Context) ([]*core.Person, error)
}

// People returns everybody who can sign in.
func People(ctx context.Context, k *core.Kernel) ([]*core.Person, error) {
	if d, ok := core.Use[directory](k, "iam"); ok {
		l, err := d.People(ctx)
		if err != nil {
			return nil, err
		}
		out := l[:0:0]
		for _, p := range l {
			if p.State == "active" {
				out = append(out, p)
			}
		}
		return out, nil
	}
	rows, err := k.DB().QueryContext(ctx, `SELECT id FROM dsk_person ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*core.Person
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if p, err := k.IDs.Person(ctx, id); err == nil && p.State == "active" {
			out = append(out, p)
		}
	}
	return out, rows.Err()
}

// remember notes that a person uses a desktop, at most once a day.
func remember(c *core.Ctx) {
	_, err := c.K.Records.Exec(c, `INSERT INTO dsk_person VALUES (?,?) ON CONFLICT DO UPDATE SET seen_at=excluded.seen_at WHERE seen_at < ?`,
		c.Person.ID, core.Now(), core.FormatTime(time.Now().Add(-24*time.Hour)))
	if err != nil {
		c.K.Log.Warn("person was not noted", "err", err)
	}
}
