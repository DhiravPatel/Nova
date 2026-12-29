package trm

import (
	"database/sql"
	"encoding/json"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	arrangementsMax = 50
	partsMax        = 16
)

// Part is one place of a window: either a shell in a folder or two parts
// beside or below each other. It stores no running program, so opening an
// arrangement twice gives two independent sets of shells.
type Part struct {
	Folder safefs.Name `json:"folder,omitempty"`
	Name   string      `json:"name,omitempty"`

	Split string  `json:"split,omitempty"` // right or below
	Ratio float64 `json:"ratio,omitempty"` // share of the first part
	A     *Part   `json:"a,omitempty"`
	B     *Part   `json:"b,omitempty"`
}

type Arrangement struct {
	Name string `json:"name"`
	Tabs []Part `json:"tabs"`
}

type ArrangementIn struct {
	Name string `json:"name"`
}

func (p *Part) check(left *int) error {
	bad := fault.Invalid("tabs", "This arrangement does not fit.")
	switch p.Split {
	case "":
		if *left--; *left < 0 {
			return fault.Invalid("tabs", "A window has room for 16 parts.")
		}
		if p.A != nil || p.B != nil {
			return bad
		}
		return checkName(p.Name)
	case "right", "below":
		if p.A == nil || p.B == nil || p.Ratio < 0.05 || p.Ratio > 0.95 {
			return bad
		}
		if err := p.A.check(left); err != nil {
			return err
		}
		return p.B.check(left)
	}
	return bad
}

func (m *module) arrangements(c *core.Ctx, _ struct{}) ([]Arrangement, error) {
	out := []Arrangement{}
	rows, err := m.k.Records.Read().QueryContext(c, `SELECT name, layout FROM trm_arrangements WHERE person=? ORDER BY name`, c.Person.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var a Arrangement
		var l string
		if err := rows.Scan(&a.Name, &l); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(l), &a.Tabs); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (m *module) saveArrangement(c *core.Ctx, in Arrangement) (Arrangement, error) {
	if in.Name == "" {
		return in, fault.Invalid("name", "Give the arrangement a name.")
	}
	if err := checkName(in.Name); err != nil {
		return in, err
	}
	if len(in.Tabs) == 0 {
		return in, fault.Invalid("tabs", "This arrangement is empty.")
	}
	left := partsMax
	for i := range in.Tabs {
		if err := in.Tabs[i].check(&left); err != nil {
			return in, err
		}
	}
	l, err := json.Marshal(in.Tabs)
	if err != nil {
		return in, err
	}
	return in, m.k.Tx(c, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM trm_arrangements WHERE person=? AND name<>?`, c.Person.ID, in.Name).Scan(&n); err != nil {
			return err
		}
		if n >= arrangementsMax {
			return fault.New(409, "TRM-MANY", "You have 50 saved arrangements, which is the limit.", "Delete one that you no longer need.")
		}
		_, err := tx.Exec(`INSERT INTO trm_arrangements (person,name,layout,updated_at) VALUES (?,?,?,?)
			ON CONFLICT (person,name) DO UPDATE SET layout=excluded.layout, updated_at=excluded.updated_at`, c.Person.ID, in.Name, string(l), core.Now())
		return err
	})
}

// removeArrangement returns what was removed; saving it again is the way back.
func (m *module) removeArrangement(c *core.Ctx, in ArrangementIn) (Arrangement, error) {
	out := Arrangement{Name: in.Name}
	return out, m.k.Tx(c, func(tx *sql.Tx) error {
		var l string
		err := tx.QueryRow(`DELETE FROM trm_arrangements WHERE person=? AND name=? RETURNING layout`, c.Person.ID, in.Name).Scan(&l)
		if err == sql.ErrNoRows {
			return fault.NotFound()
		}
		if err != nil {
			return err
		}
		return json.Unmarshal([]byte(l), &out.Tabs)
	})
}
