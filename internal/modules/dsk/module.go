// Package dsk is the server side of the desktop shell: the layout of each
// person, the notifications and the search.
package dsk

import (
	"context"
	"encoding/json"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

const layoutMax = 256 << 10

var recordSteps = []string{`
CREATE TABLE dsk_layout (person TEXT PRIMARY KEY, layout TEXT NOT NULL, saved_at TEXT NOT NULL) STRICT;
CREATE TABLE dsk_person (id TEXT PRIMARY KEY, seen_at TEXT NOT NULL) STRICT;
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
	core.Handle(k, core.Action{Name: "desktop.layout.get", Feature: "DSK-01", Permission: core.SignedIn, Risk: core.View}, func(c *core.Ctx, _ struct{}) (Layout, error) {
		return getLayout(c)
	})
	// Quiet: moving a window is no act that anybody wants to find in the
	// audit log.
	core.Handle(k, core.Action{Name: "desktop.layout.set", Feature: "DSK-01", Permission: core.SignedIn, Risk: core.Change, Quiet: true}, func(c *core.Ctx, in Layout) (struct{}, error) {
		return struct{}{}, setLayout(c, in)
	})
	return nil
}

// Layout is one opaque object for each person.
type Layout struct {
	Layout json.RawMessage `json:"layout"`
}

func getLayout(c *core.Ctx) (Layout, error) {
	rows, err := c.K.DB().QueryContext(c, `SELECT layout FROM dsk_layout WHERE person=?`, c.Person.ID)
	if err != nil {
		return Layout{}, err
	}
	defer rows.Close()
	l := Layout{json.RawMessage("null")}
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return Layout{}, err
		}
		l.Layout = json.RawMessage(s)
	}
	return l, rows.Err()
}

func setLayout(c *core.Ctx, in Layout) error {
	if len(in.Layout) > layoutMax {
		return fault.New(413, "TOO-LARGE", "This desktop is too large to be stored.", "Close some windows.")
	}
	if len(in.Layout) == 0 || in.Layout[0] != '{' {
		return fault.Invalid("layout", "The layout has to be an object.")
	}
	_, err := c.K.Records.Exec(c, `INSERT INTO dsk_layout VALUES (?,?,?) ON CONFLICT DO UPDATE SET layout=excluded.layout, saved_at=excluded.saved_at`,
		c.Person.ID, string(in.Layout), core.Now())
	return err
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
