package hlp

import (
	"database/sql"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// How much is shown (HLP-07): in general it is a personal setting, and each
// window can differ. It changes only what the browser shows, never a right.

const normal = "normal"

var views = []string{"calm", normal, "complete"}

// State is what the desktop needs of help from the beginning.
type State struct {
	View     string            `json:"view"`
	Windows  map[string]string `json:"windows"` // those with a view of their own
	Learning bool              `json:"learning"`
	// Commands are the actions with a counterpart in the terminal.
	Commands []string `json:"commands"`
}

// ViewIn chooses a view for one window, or for all without a name.
type ViewIn struct {
	Window string `json:"window,omitempty"`
	// View is empty to let a window follow the general choice again.
	View string `json:"view"`
}

func (v ViewIn) Object() core.Object {
	if v.Window == "" {
		return core.Object{Kind: "setting", ID: viewKey, Name: "View"}
	}
	return core.Object{Kind: "window", ID: v.Window, Name: v.Window}
}

// ViewOut tells what it was before, for the undo.
type ViewOut struct {
	Before string `json:"before"`
	State  State  `json:"state"`
}

var window = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

const mostWindows = 100

func (m *module) state(c *core.Ctx, _ struct{}) (State, error) {
	v, _ := m.k.Settings.Get(c.Person.ID, viewKey)
	l, _ := m.k.Settings.Get(c.Person.ID, learning)
	out := State{View: v.(string), Learning: l.(bool), Windows: map[string]string{}, Commands: known()}
	rows, err := m.k.DB().QueryContext(c, `SELECT window,view FROM hlp_view WHERE person=?`, c.Person.ID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var w, v string
		if err := rows.Scan(&w, &v); err != nil {
			return out, err
		}
		out.Windows[w] = v
	}
	return out, rows.Err()
}

func (m *module) setView(c *core.Ctx, in ViewIn) (out ViewOut, err error) {
	if !slices.Contains(views, in.View) && (in.View != "" || in.Window == "") {
		return out, fault.Invalid("view", "Choose calm, normal or complete.")
	}
	if in.Window != "" && !window.MatchString(in.Window) {
		return out, fault.Invalid("window", "This is not the name of a window.")
	}
	if in.Window == "" {
		old, err := m.k.Settings.Change(c, core.SettingWish{By: c.Person.ID, Person: c.Person.ID, Key: viewKey, Value: in.View})
		if err != nil {
			return out, err
		}
		out.Before = fmt.Sprint(old)
	} else if err := m.k.Tx(c, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(c, `SELECT view FROM hlp_view WHERE person=? AND window=?`, c.Person.ID, in.Window).Scan(&out.Before); err != nil && !none(err) {
			return err
		}
		if in.View == "" {
			_, err := tx.ExecContext(c, `DELETE FROM hlp_view WHERE person=? AND window=?`, c.Person.ID, in.Window)
			return err
		}
		var n int
		if err := tx.QueryRowContext(c, `SELECT count(*) FROM hlp_view WHERE person=? AND window<>?`, c.Person.ID, in.Window).Scan(&n); err != nil {
			return err
		}
		if n >= mostWindows {
			return fault.Invalid("window", "Too many windows have a view of their own.")
		}
		_, err := tx.ExecContext(c, `INSERT INTO hlp_view(person,window,view) VALUES(?,?,?) ON CONFLICT DO UPDATE SET view=excluded.view`, c.Person.ID, in.Window, in.View)
		return err
	}); err != nil {
		return out, err
	}
	c.Note("before", out.Before)
	c.Note("after", in.View)
	m.k.EmitTo(c.Person.ID, "setting.changed", core.Object{Kind: "setting", ID: viewKey, Name: "View"}, core.Data{"key": viewKey, "name": "View"})
	out.State, err = m.state(c, struct{}{})
	return out, err
}

// present is the value of a setting as an article shows it.
func (m *module) present(c *core.Ctx, key string) string {
	d, ok := m.k.Settings.Def(key)
	switch {
	case !ok:
		return "the chosen value" // the module of the setting is switched off
	case d.Personal:
		v, _ := m.k.Settings.Get(c.Person.ID, key)
		return show(d, v)
	case c.Can("server.settings"):
		v, _ := m.k.Settings.Get("", key)
		return show(d, v)
	}
	return show(d, d.Default) + " unless it was changed on this server"
}

func show(d core.SettingDef, v any) string {
	switch v := v.(type) {
	case bool:
		if v {
			return "on"
		}
		return "off"
	case string:
		if v == "" {
			return "nothing"
		}
		return strings.ReplaceAll(v, "-", " ")
	case int64:
		return amount(v, d.Unit)
	case int:
		return amount(int64(v), d.Unit)
	case float64:
		if v == math.Trunc(v) {
			return amount(int64(v), d.Unit)
		}
	}
	return strings.TrimSpace(fmt.Sprint(v, " ", d.Unit))
}

var times = []struct {
	units   []string
	word    string
	seconds int64
}{{[]string{"days", "d"}, "day", 86400}, {[]string{"hours", "h"}, "hour", 3600}, {[]string{"minutes", "min"}, "minute", 60}, {[]string{"seconds", "s"}, "second", 1}}

// amount writes a number as one says it: 240 min are 4 hours.
func amount(n int64, unit string) string {
	for _, u := range times {
		if !slices.Contains(u.units, unit) {
			continue
		}
		if n == 0 {
			return "never"
		}
		for _, x := range times[1:] { // hours at most: 24 hours are clearer than 1 day
			if x.seconds >= u.seconds && n*u.seconds%x.seconds == 0 {
				n, u.word = n*u.seconds/x.seconds, x.word
				break
			}
		}
		if n == 1 {
			return "1 " + u.word
		}
		return fmt.Sprint(n, " ", u.word, "s")
	}
	return strings.TrimSpace(fmt.Sprint(n, " ", unit))
}
