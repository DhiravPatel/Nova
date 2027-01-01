package aud

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/redact"
)

// Chosen is a stored combination of filters. A period is kept by its name, so
// that "the last 7 days" stays the last 7 days.
type Chosen struct {
	Text       string `json:"text,omitempty"`
	Person     string `json:"person,omitempty"`
	Module     string `json:"module,omitempty"`
	Result     string `json:"result,omitempty"`
	Risk       string `json:"risk,omitempty"`
	Kind       string `json:"kind,omitempty"`
	Object     string `json:"object,omitempty"`
	ObjectName string `json:"objectName,omitempty"`
	Address    string `json:"address,omitempty"`
	Time       string `json:"time,omitempty"` // day, week, month, all, or empty with From and To
	From       string `json:"from,omitempty"`
	To         string `json:"to,omitempty"`
	Form       string `json:"form,omitempty"` // sentences or table
}

// Filter is one that was stored. Shared ones are seen by everybody who sees
// the whole log.
type Filter struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Shared bool   `json:"shared"`
	Mine   bool   `json:"mine"`
	By     string `json:"by,omitempty"`
	At     string `json:"at"`
	Chosen Chosen `json:"chosen"`
}

type FilterIn struct {
	ID     string `json:"id"` // empty for a new one
	Name   string `json:"name"`
	Shared bool   `json:"shared"`
	Chosen Chosen `json:"chosen"`
}

func (i FilterIn) Object() core.Object {
	return core.Object{Kind: "audit-filter", ID: i.ID, Name: i.Name}
}

type FilterRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (i FilterRef) Object() core.Object {
	return core.Object{Kind: "audit-filter", ID: i.ID, Name: i.Name}
}

const mostFilters = 50 // for each person

var hide = redact.New(nil)

func oneOf(s string, l ...string) bool {
	for _, x := range l {
		if s == x {
			return true
		}
	}
	return false
}

func (x Chosen) check() error {
	for _, s := range []string{x.Text, x.Person, x.Module, x.Risk, x.Kind, x.Object, x.ObjectName, x.Address, x.From, x.To} {
		if utf8.RuneCountInString(s) > 4096 {
			return fault.Invalid("chosen", "This filter is too long.")
		}
	}
	switch {
	case utf8.RuneCountInString(x.Text) > 200:
		return fault.Invalid("text", "Search for at most 200 characters.")
	case !oneOf(x.Result, "", Done, Failed, Refused, Unknown, Running):
		return fault.Invalid("result", "Choose one of the offered results.")
	case !oneOf(x.Time, "", "day", "week", "month", "all"):
		return fault.Invalid("time", "Choose one of the offered periods.")
	case !oneOf(x.Form, "", "sentences", "table"):
		return fault.Invalid("form", "Choose sentences or a table.")
	case x.Module != "" && len(x.Module) != 3:
		return fault.Invalid("module", "Choose one of the offered areas.")
	case hide.Text(x.Text) != x.Text:
		return fault.New(422, "AUD-FILTER-SECRET", "The search text looks like a secret.", "Secrets are never written to the log, so nothing would be found. Search for a name.")
	}
	for f, s := range map[string]string{"from": x.From, "to": x.To} {
		if s == "" {
			continue
		}
		if _, err := moment(f, s); err != nil {
			return err
		}
	}
	return nil
}

func (m *module) registerFilters() {
	k := m.k
	core.Handle(k, core.Action{Name: "audit.filters", Feature: "AUD-02"}, func(c *core.Ctx, _ struct{}) (out struct {
		Filters []Filter `json:"filters"`
		// Share tells whether this person can give filters to others.
		Share bool `json:"share"`
	}, err error) {
		out.Filters, out.Share = []Filter{}, c.MayAll(read)
		rows, err := k.DB().QueryContext(c, `SELECT id,name,shared,person,by_name,at,chosen FROM aud_filter WHERE person=? OR shared=1 AND ? ORDER BY lower(name), id LIMIT 500`, c.Person.ID, out.Share)
		if err != nil {
			return out, err
		}
		defer rows.Close()
		for rows.Next() {
			var f Filter
			var person, chosen string
			if err := rows.Scan(&f.ID, &f.Name, &f.Shared, &person, &f.By, &f.At, &chosen); err != nil {
				return out, err
			}
			if err := json.Unmarshal([]byte(chosen), &f.Chosen); err != nil {
				continue
			}
			f.Mine = person == c.Person.ID
			out.Filters = append(out.Filters, f)
		}
		return out, rows.Err()
	})
	core.Handle(k, core.Action{Name: "audit.filters.save", Feature: "AUD-02", Risk: core.Change}, m.saveFilter)
	core.Handle(k, core.Action{Name: "audit.filters.remove", Feature: "AUD-02", Risk: core.Change}, func(c *core.Ctx, in FilterRef) (none struct{}, err error) {
		return none, k.Tx(c, func(tx *sql.Tx) error {
			r, err := tx.Exec(`DELETE FROM aud_filter WHERE id=? AND person=?`, in.ID, c.Person.ID)
			if err != nil {
				return err
			}
			if n, err := r.RowsAffected(); err != nil || n == 0 {
				return errors.Join(err, fault.NotFound())
			}
			return nil
		})
	})
}

func (m *module) saveFilter(c *core.Ctx, in FilterIn) (Filter, error) {
	in.Name = strings.TrimSpace(in.Name)
	if n := utf8.RuneCountInString(in.Name); n == 0 || n > 60 || strings.ContainsFunc(in.Name, func(r rune) bool { return r < ' ' }) {
		return Filter{}, fault.Invalid("name", "Enter a name with up to 60 characters.")
	}
	if err := in.Chosen.check(); err != nil {
		return Filter{}, err
	}
	// Names in a filter could tell others about things that they do not see.
	if in.Shared && !c.MayAll(read) {
		return Filter{}, fault.Forbidden(read)
	}
	f := Filter{ID: in.ID, Name: in.Name, Shared: in.Shared, Mine: true, By: c.Person.Name, At: core.Now(), Chosen: in.Chosen}
	b, err := json.Marshal(f.Chosen)
	if err != nil {
		return f, err
	}
	c.Note("shared", in.Shared)
	return f, m.k.Tx(c, func(tx *sql.Tx) error {
		if f.ID != "" {
			r, err := tx.Exec(`UPDATE aud_filter SET name=?, shared=?, chosen=?, at=?, by_name=? WHERE id=? AND person=?`, f.Name, f.Shared, string(b), f.At, f.By, f.ID, c.Person.ID)
			if err != nil {
				return err
			}
			if n, err := r.RowsAffected(); err != nil || n == 0 {
				return errors.Join(err, fault.NotFound())
			}
			return nil
		}
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM aud_filter WHERE person=?`, c.Person.ID).Scan(&n); err != nil {
			return err
		}
		if n >= mostFilters {
			return fault.Invalid("name", "You have 50 filters. Remove one that you do not need any more.")
		}
		f.ID = core.NewID()
		_, err := tx.Exec(`INSERT INTO aud_filter (id,person,by_name,name,shared,chosen,at) VALUES (?,?,?,?,?,?,?)`, f.ID, c.Person.ID, f.By, f.Name, f.Shared, string(b), f.At)
		return err
	})
}
