package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"sync"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/fault"
)

type Kind string

const (
	Int    Kind = "int"
	Bool   Kind = "bool"
	Text   Kind = "text"
	Choice Kind = "choice"
)

// SettingDef gives a setting of the catalogue its exact form.
type SettingDef struct {
	Key      string                `json:"key"`
	Kind     Kind                  `json:"kind"`
	Default  any                   `json:"default"`
	Min      int                   `json:"min,omitempty"`
	Max      int                   `json:"max,omitempty"`
	Unit     string                `json:"unit,omitempty"`
	Options  []string              `json:"options,omitempty"`
	Personal bool                  `json:"personal"`
	Name     string                `json:"name"`
	Meaning  string                `json:"meaning"`
	Module   string                `json:"module"`
	Check    func(value any) error `json:"-"`
	Changed  func(context.Context) `json:"-"`
	// Permission is needed besides the general one for changing settings.
	Permission string `json:"-"`
}

var settingSteps = []string{`
CREATE TABLE settings (person TEXT NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL, PRIMARY KEY (person, key)) STRICT;
CREATE TABLE settings_history (
  id INTEGER PRIMARY KEY AUTOINCREMENT, at TEXT NOT NULL, by_person TEXT NOT NULL, person TEXT NOT NULL,
  key TEXT NOT NULL, old TEXT, new TEXT
) STRICT;
CREATE INDEX settings_history_key ON settings_history(key, id);
`, `ALTER TABLE settings_history ADD COLUMN reason TEXT NOT NULL DEFAULT ''`, `ALTER TABLE settings_history ADD COLUMN batch TEXT NOT NULL DEFAULT ''`}

type Settings struct {
	s    *Store
	mu   sync.RWMutex
	defs map[string]*SettingDef
	vals map[string]any // person + "\x00" + key

	one      sync.Mutex // one change at a time, so that nobody overwrites unseen
	watchers []func(context.Context, SettingChange)
}

// SettingChange is one entry of the history. Old and New are JSON; an empty
// one is the starting value.
type SettingChange struct {
	ID     int64           `json:"id"`
	At     string          `json:"at"`
	By     string          `json:"by"`     // identity of the person, "" for NOVA
	Person string          `json:"person"` // whose personal setting, "" for the server
	Key    string          `json:"key"`
	Old    json.RawMessage `json:"old,omitempty"`
	New    json.RawMessage `json:"new,omitempty"`
	Reason string          `json:"reason,omitempty"`
	Batch  string          `json:"batch,omitempty"` // the same for changes that were made together
}

// OnChange calls fn after every change, whichever module made it. Register
// before the start.
func (s *Settings) OnChange(fn func(context.Context, SettingChange)) {
	s.watchers = append(s.watchers, fn)
}

func (s *Settings) define(d SettingDef) error {
	c, ok := catalog.Settings[d.Key]
	if !ok && d.Name == "" {
		return fmt.Errorf("setting %s is neither in the catalogue nor described", d.Key)
	}
	if ok {
		d.Name, d.Meaning, d.Module = c.Name, c.Meaning, c.Module
	}
	v, err := d.check(d.Default)
	if err != nil {
		return fmt.Errorf("setting %s: starting value: %w", d.Key, err)
	}
	d.Default = v
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.defs[d.Key]; dup {
		return fmt.Errorf("setting %s is defined twice", d.Key)
	}
	s.defs[d.Key] = &d
	return nil
}

// check returns the value in its canonical type.
func (d *SettingDef) check(v any) (any, error) {
	bad := func(m string) error { return fault.Invalid(d.Key, m) }
	switch d.Kind {
	case Int:
		var n int
		switch x := v.(type) {
		case int:
			n = x
		case float64:
			n = int(x)
			if float64(n) != x {
				return nil, bad("Enter a whole number.")
			}
		default:
			return nil, bad("Enter a whole number.")
		}
		if n < d.Min || n > d.Max {
			return nil, bad(fmt.Sprintf("Enter a number from %d to %d.", d.Min, d.Max))
		}
		v = n
	case Bool:
		if _, ok := v.(bool); !ok {
			return nil, bad("Choose on or off.")
		}
	case Text:
		x, ok := v.(string)
		if !ok || (d.Max > 0 && len([]rune(x)) > d.Max) || len([]rune(x)) < d.Min {
			return nil, bad(fmt.Sprintf("Enter a text of %d to %d characters.", d.Min, d.Max))
		}
	case Choice:
		if x, ok := v.(string); !ok || !slices.Contains(d.Options, x) {
			return nil, bad("Choose one of the offered values.")
		}
	default:
		return nil, fmt.Errorf("unknown kind %q", d.Kind)
	}
	if d.Check != nil {
		if err := d.Check(v); err != nil {
			return nil, err
		}
	}
	return v, nil
}

func (s *Settings) load(ctx context.Context) error {
	rows, err := s.s.Read().QueryContext(ctx, `SELECT person,key,value FROM settings`)
	if err != nil {
		return err
	}
	defer rows.Close()
	s.mu.Lock()
	defer s.mu.Unlock()
	for rows.Next() {
		var p, k, raw string
		if err := rows.Scan(&p, &k, &raw); err != nil {
			return err
		}
		var v any
		d := s.defs[k]
		if d == nil || json.Unmarshal([]byte(raw), &v) != nil {
			continue // of a module that no longer exists
		}
		if v, err := d.check(v); err == nil {
			s.vals[p+"\x00"+k] = v
		}
	}
	return rows.Err()
}

func (s *Settings) Def(key string) (SettingDef, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.defs[key]
	if !ok {
		return SettingDef{}, false
	}
	return *d, true
}

// Check tells whether a value fits a setting now, and gives its exact form.
func (s *Settings) Check(key string, value any) (any, error) {
	d, ok := s.Def(key)
	if !ok {
		return nil, fault.NotFound()
	}
	return d.check(value)
}

func (s *Settings) Defs() []SettingDef {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]SettingDef, 0, len(s.defs))
	for _, d := range s.defs {
		out = append(out, *d)
	}
	slices.SortFunc(out, func(a, b SettingDef) int {
		if a.Key < b.Key {
			return -1
		}
		return 1
	})
	return out
}

// Get returns the value for a person ("" for the server) and whether it
// differs from the starting value.
func (s *Settings) Get(person, key string) (v any, changed bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.defs[key]
	if !ok {
		panic("setting is not defined: " + key)
	}
	if v, ok := s.vals[person+"\x00"+key]; ok {
		return v, true
	}
	return d.Default, false
}

func (s *Settings) Int(key string) int       { v, _ := s.Get("", key); return v.(int) }
func (s *Settings) Bool(key string) bool     { v, _ := s.Get("", key); return v.(bool) }
func (s *Settings) String(key string) string { v, _ := s.Get("", key); return v.(string) }

// Set stores a value with its history. A nil value puts back the start.
func (s *Settings) Set(ctx context.Context, by, person, key string, value any) (old any, err error) {
	return s.Change(ctx, SettingWish{By: by, Person: person, Key: key, Value: value})
}

// SettingWish is a wish for another value.
type SettingWish struct {
	By, Person, Key string
	Value           any // nil puts back the start
	Reason          string
	Batch           string // the same for changes that belong together
	// Before looks at the present value while nobody else can change it. An
	// error leaves everything as it is.
	Before func(now any) error
}

// Change stores a value with its history and returns the former one. The same
// value again leaves no trace.
func (s *Settings) Change(ctx context.Context, w SettingWish) (old any, err error) {
	d, ok := s.Def(w.Key)
	if !ok {
		return nil, fault.NotFound()
	}
	person, key, value := w.Person, w.Key, w.Value
	if d.Personal != (person != "") {
		return nil, fault.Invalid(key, "This setting belongs to a different area.")
	}
	if value != nil {
		if value, err = d.check(value); err != nil {
			return nil, err
		}
	}
	c, same, old, err := s.store(ctx, w, value)
	if err != nil || same {
		return old, err
	}
	// Without the lock, so that these may change settings themselves.
	if d.Changed != nil {
		d.Changed(ctx)
	}
	for _, fn := range s.watchers {
		fn(ctx, c)
	}
	return old, nil
}

func (s *Settings) store(ctx context.Context, w SettingWish, value any) (c SettingChange, same bool, old any, err error) {
	person, key := w.Person, w.Key
	s.one.Lock()
	defer s.one.Unlock()
	old, had := s.Get(person, key)
	if w.Before != nil {
		if err := w.Before(old); err != nil {
			return c, false, nil, err
		}
	}
	if had == (value != nil) && (value == nil || old == value) {
		return c, true, old, nil
	}
	c = SettingChange{At: Now(), By: w.By, Person: person, Key: key, Reason: w.Reason, Batch: w.Batch}
	var o, n sql.NullString
	if had {
		c.Old, _ = json.Marshal(old)
		o = sql.NullString{String: string(c.Old), Valid: true}
	}
	if value != nil {
		c.New, _ = json.Marshal(value)
		n = sql.NullString{String: string(c.New), Valid: true}
	}
	err = s.s.Tx(ctx, func(tx *sql.Tx) error {
		if value == nil {
			if _, err := tx.Exec(`DELETE FROM settings WHERE person=? AND key=?`, person, key); err != nil {
				return err
			}
		} else if _, err := tx.Exec(`INSERT INTO settings VALUES (?,?,?) ON CONFLICT DO UPDATE SET value=excluded.value`, person, key, n.String); err != nil {
			return err
		}
		r, err := tx.Exec(`INSERT INTO settings_history (at,by_person,person,key,old,new,reason,batch) VALUES (?,?,?,?,?,?,?,?)`, c.At, c.By, person, key, o, n, w.Reason, w.Batch)
		if err == nil {
			c.ID, err = r.LastInsertId()
		}
		return err
	})
	if err != nil {
		return c, false, nil, err
	}
	s.mu.Lock()
	if value == nil {
		delete(s.vals, person+"\x00"+key)
	} else {
		s.vals[person+"\x00"+key] = value
	}
	s.mu.Unlock()
	return c, false, old, nil
}

// History returns changes for a condition with placeholders.
func (s *Settings) History(ctx context.Context, tail string, args ...any) ([]SettingChange, error) {
	rows, err := s.s.Read().QueryContext(ctx, `SELECT id,at,by_person,person,key,old,new,reason,batch FROM settings_history `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SettingChange{}
	for rows.Next() {
		var c SettingChange
		var o, n sql.NullString
		if err := rows.Scan(&c.ID, &c.At, &c.By, &c.Person, &c.Key, &o, &n, &c.Reason, &c.Batch); err != nil {
			return nil, err
		}
		if o.Valid {
			c.Old = json.RawMessage(o.String)
		}
		if n.Valid {
			c.New = json.RawMessage(n.String)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
