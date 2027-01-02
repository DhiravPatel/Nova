package setmod

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// This file puts settings back: to what they were (SET-05), to the standard or
// to a copy (SET-10). All three are the same work: a target for some settings,
// shown first and then carried out as new changes.

const copiesKept = 10 // for each person, and for the server

// connection are settings that decide who reaches NOVA at all. They stay out
// of everything that was not chosen by name.
var connection = map[string]bool{
	"iam.never-block": true, "iam.second-factor": true,
	"iam.idle-limit-on-a-public-address": true, "iam.absolute-limit-on-a-public-address": true,
}

// Where a setting goes back to.
const (
	toBefore = "before" // what it was before a change, or at a moment
	toStart  = "start"
	toCopy   = "copy"
)

type BackIn struct {
	Area  string `json:"area"`            // own or server
	To    string `json:"to"`              // before, start or copy
	Scope string `json:"scope"`           // one, group, since or all
	Key   string `json:"key,omitempty"`   // start, one
	Group string `json:"group,omitempty"` // start, group: the code of a module
	ID    int64  `json:"id,omitempty"`    // before, one or group: the change
	Since string `json:"since,omitempty"` // before, since
	Copy  string `json:"copy,omitempty"`
	// Connection also takes what decides who reaches NOVA.
	Connection bool `json:"connection,omitempty"`
}

func (in BackIn) Object() core.Object {
	if in.Area == "own" {
		return core.Object{Kind: "setting", Name: "my settings"}
	}
	return core.Object{Kind: "setting", Name: "settings of this server"}
}

// BackItem is one setting that will change.
type BackItem struct {
	Key     string `json:"key"`
	Name    string `json:"name"`
	Now     any    `json:"now"`
	Value   any    `json:"value"`             // what it becomes
	Start   bool   `json:"start,omitempty"`   // that is the standard
	Nearest bool   `json:"nearest,omitempty"` // the old value no longer exists (SET-05-E1)
	Was     any    `json:"was,omitempty"`     // that old value
	With    string `json:"with,omitempty"`    // it changes only because this one needs it
	Later   int    `json:"later,omitempty"`   // newer changes that are undone as well

	to any // nil: the standard
}

// BackLeft is one that stays, and why: gone, right, connection.
type BackLeft struct {
	Key  string `json:"key"`
	Name string `json:"name"`
	Why  string `json:"why"`
}

type BackPlan struct {
	Items []BackItem   `json:"items"`
	Left  []BackLeft   `json:"left"`
	Held  *fault.Fault `json:"held,omitempty"`
	Light bool         `json:"light"` // needs no typed confirmation
	Mark  string       `json:"mark"`  // of exactly this plan
}

type BackDo struct {
	BackIn
	Mark   string `json:"mark"` // of the plan that the person has seen
	Reason string `json:"reason,omitempty"`
}

type BackOut struct {
	Done   int        `json:"done"`
	Failed []BackLeft `json:"failed"`
	Copy   string     `json:"copy"` // the state before
}

// Kept is a copy of the changed settings of one area.
type Kept struct {
	ID    string `json:"id"`
	At    string `json:"at"`
	By    string `json:"by"`
	Count int    `json:"count"`
}

type AreaIn struct {
	Area string `json:"area"`
}

func (m *module) registerBack() {
	k := m.k
	core.Handle(k, core.Action{Name: "settings.back.look", Feature: "SET-05", Permission: core.SignedIn, Risk: core.View}, func(c *core.Ctx, in BackIn) (BackPlan, error) { return m.plan(c, in) })
	core.Handle(k, core.Action{Name: "settings.back.own", Feature: "SET-10", Permission: core.SignedIn}, func(c *core.Ctx, in BackDo) (BackOut, error) {
		if in.Area != "own" {
			return BackOut{}, fault.Invalid("area", "This changes only your own settings.")
		}
		return m.back(c, in)
	})
	core.Handle(k, core.Action{Name: "settings.back.server", Feature: "SET-05"}, func(c *core.Ctx, in BackDo) (BackOut, error) { return m.backServer(c, in, false) })
	// As critical as changing one of them by hand.
	core.Handle(k, core.Action{Name: "settings.back.important", Feature: "SET-02"}, func(c *core.Ctx, in BackDo) (BackOut, error) { return m.backServer(c, in, true) })
	core.Handle(k, core.Action{Name: "settings.copies", Feature: "SET-10", Permission: core.SignedIn, Risk: core.View}, m.copies)
}

func (m *module) area(c *core.Ctx, area string) (person string, err error) {
	switch area {
	case "own":
		return c.Person.ID, nil
	case "server":
		if !c.MayAll(manage) {
			return "", fault.Forbidden(manage)
		}
		return "", nil
	}
	return "", fault.Invalid("area", "Choose own or server.")
}

// target is where one setting shall go. A missing value is the standard.
type target struct {
	to    json.RawMessage
	later int
}

func (m *module) targets(c *core.Ctx, in BackIn, person string) (map[string]target, error) {
	out := map[string]target{}
	// before takes the oldest change of each setting in the list.
	before := func(l []core.SettingChange) {
		for _, h := range l {
			t, ok := out[h.Key]
			if t.to = h.Old; ok {
				t.later++
			}
			out[h.Key] = t
		}
	}
	history := func(tail string, args ...any) error {
		l, err := m.k.Settings.History(c, `WHERE person=? AND `+tail+` ORDER BY id DESC`, append([]any{person}, args...)...)
		before(l)
		return err
	}
	defs := m.k.Settings.Defs()
	defs = slices.DeleteFunc(defs, func(d core.SettingDef) bool { return d.Personal != (person != "") })
	switch in.To + " " + in.Scope {
	case toBefore + " one", toBefore + " group":
		l, err := m.k.Settings.History(c, `WHERE person=? AND id=?`, person, in.ID)
		if err != nil {
			return nil, err
		}
		if len(l) != 1 {
			return nil, fault.NotFound()
		}
		if in.Scope == "group" && l[0].Batch != "" {
			// Later changes of the same settings build on it and go with it.
			return out, history(`id>=? AND key IN (SELECT key FROM settings_history WHERE batch=? AND person=?) AND id>=(SELECT min(id) FROM settings_history WHERE batch=? AND person=?)`, 0, l[0].Batch, person, l[0].Batch, person)
		}
		return out, history(`id>=? AND key=?`, in.ID, l[0].Key)
	case toBefore + " since":
		at, err := time.Parse(time.RFC3339Nano, in.Since)
		if err != nil {
			return nil, fault.Invalid("since", "Choose a moment.")
		}
		return out, history(`at>=?`, core.FormatTime(at))
	case toStart + " one", toStart + " group", toStart + " all":
		for _, d := range defs {
			if in.Scope == "all" || in.Scope == "one" && d.Key == in.Key || in.Scope == "group" && moduleOf(d.Key) == in.Group {
				out[d.Key] = target{}
			}
		}
		if len(out) == 0 {
			return nil, fault.NotFound()
		}
		return out, nil
	case toCopy + " all":
		var s string
		err := m.k.DB().QueryRowContext(c, `SELECT vals FROM set_copy WHERE id=? AND person=?`, in.Copy, person).Scan(&s)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fault.NotFound()
		}
		old := map[string]json.RawMessage{}
		if err = errors.Join(err, json.Unmarshal([]byte(s), &old)); err != nil {
			return nil, err
		}
		for _, d := range defs {
			out[d.Key] = target{}
		}
		for k, v := range old {
			out[k] = target{to: v}
		}
		return out, nil
	}
	return nil, fault.Invalid("scope", "Choose one value, a group, everything since a moment, or everything.")
}

func moduleOf(key string) string { m, _, _ := strings.Cut(key, "."); return strings.ToUpper(m) }

// near gives the value that is closest to one that no longer fits.
func (m *module) near(d core.SettingDef, v any) any {
	if n, ok := v.(float64); ok && d.Kind == core.Int {
		if x, err := m.k.Settings.Check(d.Key, max(d.Min, min(d.Max, int(n)))); err == nil {
			return x
		}
	}
	return nil
}

func (m *module) plan(c *core.Ctx, in BackIn) (BackPlan, error) {
	out := BackPlan{Items: []BackItem{}, Left: []BackLeft{}, Light: true}
	person, err := m.area(c, in.Area)
	if err != nil {
		return out, err
	}
	to, err := m.targets(c, in, person)
	if err != nil {
		return out, err
	}
	named := in.Scope == "one"
	held := 0
	for key, t := range to {
		d, ok := m.k.Settings.Def(key)
		if !ok {
			out.Left = append(out.Left, BackLeft{key, key, "gone"})
			continue
		}
		i := BackItem{Key: key, Name: d.Name, Later: t.later, Value: d.Default}
		i.Now, _ = m.k.Settings.Get(person, key)
		if !null(t.to) {
			var v any
			if json.Unmarshal(t.to, &v) == nil {
				if x, err := m.k.Settings.Check(key, v); err == nil {
					i.Value, i.to = x, x
				} else {
					i.Nearest, i.Was = true, v
					if i.to = m.near(d, v); i.to != nil {
						i.Value = i.to
					}
				}
			}
		}
		i.Start = i.Value == d.Default
		if i.Start {
			i.to = nil
		}
		switch {
		case i.Value == i.Now:
			continue
		case d.Permission != "" && !c.MayAll(d.Permission):
			held++
			out.Left = append(out.Left, BackLeft{key, d.Name, "right"})
			continue
		case connection[key] && !named && !in.Connection:
			out.Left = append(out.Left, BackLeft{key, d.Name, "connection"})
			continue
		}
		out.Items = append(out.Items, i)
	}
	if out.Items, err = m.together(out.Items); err != nil {
		return out, err
	}
	slices.SortFunc(out.Items, func(a, b BackItem) int { return strings.Compare(a.Key, b.Key) })
	slices.SortFunc(out.Left, func(a, b BackLeft) int { return strings.Compare(a.Key, b.Key) })
	if held > 0 {
		out.Held = fault.New(409, "SET-10-E1", "Some values stay, because you may not change them.", "They are listed.").With("count", held)
	}
	h := sha256.New()
	e := json.NewEncoder(h)
	for _, i := range out.Items {
		if person == "" && !light[i.Key] {
			out.Light = false
		}
		_ = e.Encode([]any{i.Key, i.Now, i.Value})
	}
	out.Mark = hex.EncodeToString(h.Sum(nil)[:12])
	return out, nil
}

// together adds the other half of a pair, if one of the two alone would not
// fit (SET-05-T03).
func (m *module) together(l []BackItem) ([]BackItem, error) {
	value := func(key string) (any, bool) {
		for _, i := range l {
			if i.Key == key {
				return i.Value, true
			}
		}
		if _, ok := m.k.Settings.Def(key); !ok {
			return nil, false
		}
		v, _ := m.k.Settings.Get("", key)
		return v, true
	}
	for _, p := range pairs {
		has := [2]bool{}
		for _, i := range l {
			has[0], has[1] = has[0] || i.Key == p[0], has[1] || i.Key == p[1]
		}
		if !has[0] && !has[1] {
			continue
		}
		a, ok := value(p[0])
		b, also := value(p[1])
		if !ok || !also || paired(a, b) {
			continue
		}
		if has[0] && has[1] {
			return nil, tooLong(a, b)
		}
		other, mine := p[1], p[0]
		if has[1] {
			other, mine = p[0], p[1]
		}
		d, _ := m.k.Settings.Def(other)
		if other == p[0] && !paired(d.Default, b) || other == p[1] && !paired(a, d.Default) {
			return nil, tooLong(a, b)
		}
		now, _ := m.k.Settings.Get("", other)
		l = append(l, BackItem{Key: other, Name: d.Name, Now: now, Value: d.Default, Start: true, With: mine})
	}
	return l, nil
}

func (m *module) backServer(c *core.Ctx, in BackDo, important bool) (BackOut, error) {
	if in.Area != "server" {
		return BackOut{}, fault.Invalid("area", "This changes only settings of the server.")
	}
	if !important {
		p, err := m.plan(c, in.BackIn)
		if err != nil {
			return BackOut{}, err
		}
		if !p.Light {
			return BackOut{}, errImportant()
		}
	}
	return m.back(c, in)
}

func errImportant() error {
	return fault.New(403, "SET-IMPORTANT", "This setting concerns the safety or the data of everyone here.", "Change it in the settings, with a confirmation.")
}

func (m *module) back(c *core.Ctx, in BackDo) (BackOut, error) {
	out := BackOut{Failed: []BackLeft{}}
	reason, err := reasonOf(in.Reason)
	if err != nil {
		return out, err
	}
	person, err := m.area(c, in.Area)
	if err != nil {
		return out, err
	}
	p, err := m.plan(c, in.BackIn)
	if err != nil {
		return out, err
	}
	if p.Mark != in.Mark {
		return out, fault.New(409, "SET-PLAN-CHANGED", "Somebody has changed a setting in the meantime.", "Look at the new list and decide again.")
	}
	if len(p.Items) == 0 {
		return out, fault.New(409, "SET-NOTHING", "There is nothing to put back.", "Everything has this value already.")
	}
	if out.Copy, err = m.copyNow(c, person); err != nil {
		return out, err
	}
	batch := core.NewID()
	names := []string{}
	// One half of a pair may only fit after the other, so what is refused is
	// tried once more.
	rest := p.Items
	for len(rest) > 0 {
		var again []BackItem
		for _, i := range rest {
			value := i.to
			_, err = m.k.Settings.Change(c, core.SettingWish{By: c.Person.ID, Person: person, Key: i.Key, Value: value, Reason: reason, Batch: batch, Before: func(now any) error {
				if now != i.Now {
					return m.crossed(c, person, i.Key, now)
				}
				return m.fits(i.Key, i.Value)
			}})
			if err != nil {
				again = append(again, i)
				continue
			}
			out.Done++
			names = append(names, i.Name)
		}
		if len(again) == len(rest) {
			for _, i := range again {
				out.Failed = append(out.Failed, BackLeft{i.Key, i.Name, "changed"})
			}
			break
		}
		rest = again
	}
	c.Note("scope", in.To+" "+in.Scope)
	c.Note("count", out.Done)
	c.Note("names", names)
	if reason != "" {
		c.Note("reason", reason)
	}
	if out.Done == 0 {
		return out, err
	}
	return out, nil
}

// copyNow keeps the changed settings of an area as they are.
func (m *module) copyNow(c *core.Ctx, person string) (string, error) {
	vals := map[string]any{}
	for _, d := range m.k.Settings.Defs() {
		if d.Personal == (person != "") {
			if v, changed := m.k.Settings.Get(person, d.Key); changed {
				vals[d.Key] = v
			}
		}
	}
	b, err := json.Marshal(vals)
	if err != nil {
		return "", err
	}
	id := core.NewID()
	return id, m.k.Tx(c, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO set_copy VALUES (?,?,?,?,?,?)`, id, person, core.Now(), c.Person.ID, len(vals), string(b)); err != nil {
			return err
		}
		_, err := tx.Exec(`DELETE FROM set_copy WHERE person=? AND id NOT IN (SELECT id FROM set_copy WHERE person=? ORDER BY at DESC, rowid DESC LIMIT ?)`, person, person, copiesKept)
		return err
	})
}

func (m *module) copies(c *core.Ctx, in AreaIn) (out struct {
	Copies []Kept `json:"copies"`
}, err error) {
	out.Copies = []Kept{}
	person, err := m.area(c, in.Area)
	if err != nil {
		return out, err
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT id,at,by_person,count FROM set_copy WHERE person=? ORDER BY at DESC, rowid DESC`, person)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var x Kept
		if err := rows.Scan(&x.ID, &x.At, &x.By, &x.Count); err != nil {
			return out, err
		}
		out.Copies = append(out.Copies, x)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows.Close()
	names := map[string]string{}
	for i := range out.Copies {
		out.Copies[i].By = m.who(context.WithoutCancel(c), out.Copies[i].By, names)
	}
	return out, nil
}
