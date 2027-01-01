package edt

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"slices"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// How the editor looks and behaves, for a person and as exceptions for one
// project (EDT-15). Only values that were chosen are kept; what the starting
// value is, and what the project itself demands, the page knows.

type Style map[string]any

type StyleIn struct {
	// Path is the folder that is open, empty for none.
	Path *Name `json:"path,omitempty"`
}

type StyleOut struct {
	Mine Style `json:"mine"`
	// Here are the exceptions for the project.
	Here Style `json:"here"`
	// Root is the folder that they are for.
	Root Name `json:"root,omitempty"`
}

type StyleSave struct {
	Path *Name `json:"path,omitempty"`
	// Here keeps the values for this project only.
	Here bool `json:"here,omitempty"`
	// Values: null goes back to the starting value.
	Values Style `json:"values"`
}

func (in StyleSave) Object() core.Object {
	return core.Object{Kind: "setting", ID: "editor", Name: "Editor"}
}

var fontRule = regexp.MustCompile(`^[\pL\pN ,"'_-]{0,200}$`)

func oneOf(l ...string) func(any) bool {
	return func(v any) bool { s, ok := v.(string); return ok && slices.Contains(l, s) }
}
func between(a, b float64, whole bool) func(any) bool {
	return func(v any) bool {
		f, ok := v.(float64)
		return ok && f >= a && f <= b && (!whole || f == math.Trunc(f))
	}
}
func yesNo(v any) bool { _, ok := v.(bool); return ok }

var styles = map[string]func(any) bool{
	"keys":          oneOf("nova", "vscode", "jetbrains", "modal"),
	"font":          func(v any) bool { s, ok := v.(string); return ok && fontRule.MatchString(s) },
	"fontSize":      between(8, 40, true),
	"lineHeight":    between(1, 3, false),
	"letterSpacing": between(-1, 5, false),
	"colours":       oneOf("desktop", "light", "dark", "contrast"),
	"wrap":          yesNo,
	"lineNumbers":   oneOf("on", "off", "relative"),
	"minimap":       yesNo,
	"whitespace":    oneOf("none", "boundary", "all"),
	"cursor":        oneOf("line", "block", "underline"),
	"cursorBlink":   yesNo,
	"rulers": func(v any) bool {
		l, ok := v.([]any)
		return ok && len(l) <= 5 && !slices.ContainsFunc(l, func(v any) bool { return !between(1, 400, true)(v) })
	},
	"tabSize":      between(1, 16, true),
	"insertSpaces": yesNo,
	"brackets":     yesNo,
	"autoClose":    yesNo,
	"sticky":       yesNo,
	"folding":      yesNo,
	"suggest":      yesNo,
	"scrollPast":   yesNo,
	"tabLimit":     between(0, 100, true),
}

func (m *module) styleOf(c *core.Ctx, root string) (Style, error) {
	out, s := Style{}, ""
	err := m.k.DB().QueryRowContext(c, `SELECT data FROM edt_style WHERE person=? AND path=?`, c.Person.ID, root).Scan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(s), &out)
	}
	return out, err
}

// styleRoot is the folder of the project around a path, or the folder itself.
func (m *module) styleRoot(c *core.Ctx, p *Name) (Name, error) {
	if p == nil {
		return "", nil
	}
	if p.CheckPath() != nil {
		return "", fault.Invalid("path", "This path is not valid.")
	}
	if x := m.around(c, *p); x != nil {
		return x.Dir, nil
	}
	return *p, nil
}

func (m *module) style(c *core.Ctx, in StyleIn) (StyleOut, error) {
	out := StyleOut{Here: Style{}}
	var err error
	if out.Root, err = m.styleRoot(c, in.Path); err != nil {
		return out, err
	}
	if out.Mine, err = m.styleOf(c, ""); err == nil && out.Root != "" {
		out.Here, err = m.styleOf(c, out.Root.Wire())
	}
	return out, err
}

func (m *module) styleSave(c *core.Ctx, in StyleSave) (StyleOut, error) {
	for k, v := range in.Values {
		fits, ok := styles[k]
		if !ok {
			return StyleOut{}, fault.Invalid("values", "The setting “"+cut(k, 40)+"” does not exist.")
		}
		if v != nil && !fits(v) {
			return StyleOut{}, fault.Invalid("values", "This value does not fit “"+k+"”.").With("setting", k)
		}
	}
	root, err := m.styleRoot(c, in.Path)
	if err != nil {
		return StyleOut{}, err
	}
	if !in.Here {
		root = ""
	} else if root == "" {
		return StyleOut{}, fault.Invalid("path", "No project is open.")
	}
	m.styleMu.Lock() // two windows of one person
	defer m.styleMu.Unlock()
	all, err := m.styleOf(c, root.Wire())
	if err != nil {
		return StyleOut{}, err
	}
	names := []string{}
	for k, v := range in.Values {
		names = append(names, k)
		if v == nil {
			delete(all, k)
		} else {
			all[k] = v
		}
	}
	slices.Sort(names)
	c.Note("settings", names)
	c.Note("here", in.Here)
	b, err := json.Marshal(all)
	if err != nil {
		return StyleOut{}, err
	}
	if _, err := m.k.Records.Exec(context.WithoutCancel(c), `INSERT INTO edt_style(person, path, data, at) VALUES (?,?,?,?) ON CONFLICT DO UPDATE SET data=excluded.data, at=excluded.at`, c.Person.ID, root.Wire(), string(b), core.Now()); err != nil {
		return StyleOut{}, err
	}
	m.k.EmitTo(c.Person.ID, "setting.changed", in.Object(), core.Data{"key": "editor.style", "name": "Editor"})
	return m.style(c, StyleIn{Path: in.Path})
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

func (m *module) registerStyle() {
	core.Handle(m.k, core.Action{Name: "editor.style", Feature: "EDT-15", Permission: core.SignedIn, Risk: core.View}, m.style)
	core.Handle(m.k, core.Action{Name: "editor.style.save", Feature: "EDT-15", Permission: core.SignedIn, Risk: core.Change}, m.styleSave)
}
