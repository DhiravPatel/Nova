package setmod

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// light are server settings that can only be more or less pleasant: a wrong
// value loses nothing, protects nobody less and is put back with one click.
// Everything else is as critical as the feature says, also what a module adds
// later without thinking of this list.
var light = map[string]bool{
	keyLow: true, keyUsage: true, keyServerZone: true,
	"mon.measuring-interval": true,
	"sto.warn-at":            true, "sto.warn-days": true,
	"alr.repeat-critical-alerts": true, "alr.test-channels": true, "alr.messages-per-hour-and-channel": true,
	"trm.saved-lines": true, "trm.shells-per-person": true,
	"edt.largest-file-for-full-editing": true,
	"fil.largest-upload":                true,
}

// Setting is one choice with everything the page shows about it.
type Setting struct {
	Key      string    `json:"key"`
	Module   string    `json:"module"`
	Name     string    `json:"name"`
	Meaning  string    `json:"meaning"`
	Kind     core.Kind `json:"kind"`
	Default  any       `json:"default"`
	Value    any       `json:"value,omitempty"`
	Changed  bool      `json:"changed"`
	Hidden   bool      `json:"hidden,omitempty"` // the value may only be seen by people who may change it
	Min      int       `json:"min,omitempty"`
	Max      int       `json:"max,omitempty"`
	Unit     string    `json:"unit,omitempty"`
	Options  []string  `json:"options,omitempty"`
	Personal bool      `json:"personal"`
	May      bool      `json:"mayChange"`
	Light    bool      `json:"light"`        // changed without a typed confirmation
	By       *string   `json:"by,omitempty"` // empty: a removed person; missing: NOVA
	At       string    `json:"at,omitempty"`
}

type ListOut struct {
	Settings []Setting `json:"settings"`
}

// SetIn wishes for another value; null puts back the start.
type SetIn struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
	// Expect is the value on the screen. If somebody else changed it in the
	// meantime, that change is shown instead of being overwritten.
	Expect json.RawMessage `json:"expect,omitempty"`
	Reason string          `json:"reason,omitempty"`
}

func (in SetIn) Object() core.Object {
	o := core.Object{Kind: "setting", ID: in.Key, Name: catalog.Settings[in.Key].Name}
	if o.Name == "" {
		o.Name = in.Key
	}
	return o
}

type SetOut struct {
	Before json.RawMessage `json:"before"` // null is the starting value
	Value  any             `json:"value"`
}

type HistoryIn struct {
	Scope  string `json:"scope"` // own or server
	Key    string `json:"key,omitempty"`
	Before int64  `json:"before,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

type Change struct {
	core.SettingChange
	ByName string `json:"byName"`
	Name   string `json:"name"`
	Known  bool   `json:"known"` // the setting still exists
}

type HistoryOut struct {
	Changes []Change `json:"changes"`
	Next    int64    `json:"next,omitempty"`
}

func (m *module) registerValues() {
	k := m.k
	core.Handle(k, core.Action{Name: "settings.list", Feature: "SET-03", Permission: core.SignedIn}, m.list)
	core.Handle(k, core.Action{Name: "settings.history", Feature: "SET-02", Permission: core.SignedIn, Risk: core.View}, m.history)
	core.Handle(k, core.Action{Name: "settings.personal.set", Feature: "SET-01", Permission: core.SignedIn}, func(c *core.Ctx, in SetIn) (SetOut, error) {
		return m.set(c, in, c.Person.ID)
	})
	core.Handle(k, core.Action{Name: "settings.server.set", Feature: "SET-02"}, func(c *core.Ctx, in SetIn) (SetOut, error) { return m.set(c, in, "") })
	core.Handle(k, core.Action{Name: "settings.server.adjust", Feature: "SET-02", Risk: core.Change}, func(c *core.Ctx, in SetIn) (SetOut, error) {
		if !light[in.Key] {
			return SetOut{}, errImportant()
		}
		return m.set(c, in, "")
	})
}

func (m *module) list(c *core.Ctx, _ struct{}) (ListOut, error) {
	last, err := m.k.Settings.History(c, `WHERE id IN (SELECT max(id) FROM settings_history WHERE person IN ('',?) GROUP BY person,key)`, c.Person.ID)
	if err != nil {
		return ListOut{}, err
	}
	by := make(map[string]core.SettingChange, len(last))
	for _, h := range last {
		by[h.Key] = h
	}
	server, names := c.Can(manage), map[string]string{}
	out := ListOut{Settings: []Setting{}}
	for _, d := range m.k.Settings.Defs() {
		s := Setting{Key: d.Key, Module: d.Module, Name: d.Name, Meaning: d.Meaning, Kind: d.Kind, Default: d.Default, Min: d.Min, Max: d.Max,
			Unit: d.Unit, Options: d.Options, Personal: d.Personal, May: d.Personal || server, Light: d.Personal || light[d.Key]}
		person := ""
		if d.Personal {
			person = c.Person.ID
		}
		if d.Permission != "" && !c.Can(d.Permission) {
			s.May = false
		}
		s.Value, s.Changed = m.k.Settings.Get(person, d.Key)
		if !s.May && d.Kind == core.Text {
			s.Value, s.Default, s.Hidden = nil, nil, true
		}
		if h, ok := by[d.Key]; ok && s.May {
			if s.At = h.At; h.By != "" {
				n := m.who(c, h.By, names)
				s.By = &n
			}
		}
		out.Settings = append(out.Settings, s)
	}
	return out, nil
}

func null(b json.RawMessage) bool {
	b = bytes.TrimSpace(b)
	return len(b) == 0 || string(b) == "null"
}

func (m *module) set(c *core.Ctx, in SetIn, person string) (SetOut, error) {
	d, ok := m.k.Settings.Def(in.Key)
	if !ok {
		return SetOut{}, fault.NotFound()
	}
	if d.Permission != "" && !c.MayAll(d.Permission) {
		return SetOut{}, fault.Forbidden(d.Permission)
	}
	var value any
	if !null(in.Value) {
		if err := json.Unmarshal(in.Value, &value); err != nil {
			return SetOut{}, fault.Invalid("value", "This value cannot be read.")
		}
	}
	if s, ok := value.(string); ok && hide.Text(s) != s {
		return SetOut{}, fault.Invalid("value", "This looks like a secret. Settings and their history can be read by others.")
	}
	var err error
	if in.Reason, err = reasonOf(in.Reason); err != nil {
		return SetOut{}, err
	}
	var now any
	_, err = m.k.Settings.Change(c, core.SettingWish{By: c.Person.ID, Person: person, Key: in.Key, Value: value, Reason: in.Reason, Before: func(v any) error {
		now = v
		if len(in.Expect) > 0 {
			var want any
			if json.Unmarshal(in.Expect, &want) != nil || !same(want, v) {
				return m.crossed(c, person, in.Key, v)
			}
		}
		if value == nil {
			value = d.Default
		}
		return m.fits(in.Key, value)
	}})
	if err != nil {
		return SetOut{}, err
	}
	c.Note("old", now)
	c.Note("new", value)
	if in.Reason != "" {
		c.Note("reason", in.Reason)
	}
	out := SetOut{}
	out.Value, _ = m.k.Settings.Get(person, in.Key)
	if now != d.Default {
		out.Before, _ = json.Marshal(now)
	}
	return out, nil
}

func reasonOf(s string) (string, error) {
	s = strings.TrimSpace(s)
	if len([]rune(s)) > 500 {
		return "", fault.Invalid("reason", "Enter at most 500 characters.")
	}
	return hide.Text(s), nil
}

// same compares a value of the browser with a stored one.
func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

func (m *module) crossed(ctx context.Context, person, key string, now any) error {
	f := fault.New(409, "SET-CHANGED", "Somebody else has changed this setting in the meantime.", "Look at the new value and decide again.").With("value", now)
	if h, err := m.k.Settings.History(ctx, `WHERE key=? AND person=? ORDER BY id DESC LIMIT 1`, key, person); err == nil && len(h) == 1 {
		f = f.With("by", m.who(ctx, h[0].By, map[string]string{})).With("at", h[0].At)
	}
	return f
}

// pairs are limits of which the first, in minutes, must not be longer than
// the second, in hours.
var pairs = [][2]string{
	{"iam.idle-limit-in-a-tunnel", "iam.absolute-limit-in-a-tunnel"},
	{"iam.idle-limit-on-a-public-address", "iam.absolute-limit-on-a-public-address"},
}

// fits compares a new value with the settings beside it (SET-02-E1). It runs
// while no other setting can change.
func (m *module) fits(key string, value any) error {
	for _, p := range pairs {
		if key != p[0] && key != p[1] {
			continue
		}
		get := func(k string) float64 {
			v := value
			if k != key {
				if _, ok := m.k.Settings.Def(k); !ok {
					return -1
				}
				v, _ = m.k.Settings.Get("", k)
			}
			return number(v) // the check of the kind refuses anything else
		}
		idle, absolute := get(p[0]), get(p[1])
		if !paired(idle, absolute) {
			return tooLong(idle, absolute)
		}
	}
	return nil
}

func number(v any) float64 {
	switch n := v.(type) {
	case int:
		return float64(n)
	case float64:
		return n
	}
	return -1
}

func paired(idle, absolute any) bool {
	i, a := number(idle), number(absolute)
	return i < 0 || a < 0 || i <= a*60
}

func tooLong(idle, absolute any) error {
	return fault.Spec("SET-02-E1").With("idleMin", number(idle)).With("absoluteHours", number(absolute))
}

func (m *module) history(c *core.Ctx, in HistoryIn) (HistoryOut, error) {
	out := HistoryOut{Changes: []Change{}}
	person := ""
	switch in.Scope {
	case "own":
		person = c.Person.ID
	case "server":
		if !c.Can(manage) {
			return out, fault.Forbidden(manage)
		}
	default:
		return out, fault.Invalid("scope", "Choose own or server.")
	}
	if in.Limit <= 0 || in.Limit > 200 {
		in.Limit = 50
	}
	q, args := `WHERE person=?`, []any{person}
	if in.Key != "" {
		q, args = q+` AND key=?`, append(args, in.Key)
	}
	if in.Before > 0 {
		q, args = q+` AND id<?`, append(args, in.Before)
	}
	l, err := m.k.Settings.History(c, q+` ORDER BY id DESC LIMIT ?`, append(args, in.Limit+1)...)
	if err != nil {
		return out, err
	}
	if len(l) > in.Limit {
		l = l[:in.Limit]
		out.Next = l[in.Limit-1].ID
	}
	names := map[string]string{}
	for _, h := range l {
		d, ok := m.k.Settings.Def(h.Key)
		if !ok {
			d.Name = h.Key
		}
		out.Changes = append(out.Changes, Change{SettingChange: h, ByName: m.who(c, h.By, names), Name: d.Name, Known: ok})
	}
	return out, nil
}

// find is the part of the global search (DSK-04). The search ranks by name;
// the page of the settings also knows other words.
func (m *module) find(*core.Ctx, dsk.Query) ([]dsk.Found, error) {
	var out []dsk.Found
	for _, d := range m.k.Settings.Defs() {
		out = append(out, dsk.Found{Kind: "setting", ID: d.Key, Name: d.Name})
	}
	return out, nil
}
