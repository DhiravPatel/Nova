// Package setmod is the SET module of Core: every choice in one place, with
// its explanation, its history and a way back. It also holds the mark of the
// server (DSK-11), the low-memory mode (SET-08) and the decision about usage
// data (UPD-09).
package setmod

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/redact"
)

const (
	manage   = "server.settings"
	keyLow   = "set.low-memory-mode"
	keyUsage = "upd.usage-facts"
)

var hide = redact.New(nil)

type module struct {
	k *core.Kernel

	mu   sync.RWMutex
	mark Mark

	memory func() (total, available uint64) // 0 is unknown
	total  uint64
	lowMu  sync.Mutex
	isLow  bool
	system func() (id, version string)

	switched  atomic.Pointer[map[string]string] // what is not on (SET-06)
	switching sync.Mutex
	programs  func() map[string]uint64
	zone      string // of the system
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := register(k)
	return err
}

func register(k *core.Kernel) (*module, error) {
	m := &module{k: k, memory: memory, system: distribution, programs: programMemory, zone: systemZone()}
	m.total, _ = m.memory()
	err := errors.Join(
		k.Migrate("SET", []string{`CREATE TABLE set_fact (key TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT`, `
CREATE TABLE set_copy (id TEXT PRIMARY KEY, person TEXT NOT NULL, at TEXT NOT NULL, by_person TEXT NOT NULL, count INTEGER NOT NULL, vals TEXT NOT NULL) STRICT;
CREATE INDEX set_copy_person ON set_copy(person, at);
`}),
		m.regionSettings(),
		k.Setting(core.SettingDef{Key: keyLow, Kind: core.Choice, Default: "automatic", Options: []string{"automatic", "on", "off"}}),
		k.Setting(core.SettingDef{Key: keyUsage, Kind: core.Choice, Default: usageNothing, Options: []string{usageNothing, usageFacts}}),
	)
	if err == nil {
		err = errors.Join(m.loadMark(context.Background()), m.loadSwitches(context.Background()))
	}
	if err != nil {
		return nil, err
	}
	k.EventsNeed("SET", manage)
	k.Settings.OnChange(m.changed)
	k.Provide("server.look", m.look)
	k.Provide("set.low-memory", m.low)
	m.registerValues()
	m.registerMark()
	m.registerMemory()
	m.registerUsage()
	m.registerBack()
	m.registerSwitches()
	m.registerRegion()
	k.OnStart(func(ctx context.Context) error {
		if s, ok := core.Use[*dsk.Search](k, "search"); ok {
			s.Add(dsk.Finder{Name: "SET", Kinds: []string{"setting"}, Permission: core.SignedIn, Find: m.find})
		}
		m.total, _ = m.memory()
		m.apply(ctx)
		m.pause(m.states())
		return nil
	})
	return m, nil
}

// changed tells the open desktops, whichever module changed a setting.
func (m *module) changed(ctx context.Context, c core.SettingChange) {
	d, _ := m.k.Settings.Def(c.Key)
	data := core.Data{"key": c.Key, "name": d.Name}
	for k, v := range map[string]json.RawMessage{"old": c.Old, "new": c.New} {
		if v != nil {
			data[k] = json.RawMessage(v)
		}
	}
	o := core.Object{Kind: "setting", ID: c.Key, Name: d.Name}
	if c.Batch != "" {
		data["batch"] = c.Batch
	}
	if c.Person != "" {
		m.k.EmitTo(c.Person, "setting.changed", o, data)
	} else {
		m.k.Emit("setting.changed", o, data)
	}
	switch c.Key {
	case keyLow:
		m.apply(ctx)
	case keyUsage:
		m.asked(ctx)
	}
}

func (m *module) fact(ctx context.Context, key string, to any) (bool, error) {
	var s string
	err := m.k.DB().QueryRowContext(ctx, `SELECT value FROM set_fact WHERE key=?`, key).Scan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(s), to)
}

func (m *module) keep(ctx context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = m.k.Records.Exec(ctx, `INSERT INTO set_fact VALUES (?,?) ON CONFLICT DO UPDATE SET value=excluded.value`, key, string(b))
	return err
}

// who names a person; a removed one has no name any more.
func (m *module) who(ctx context.Context, id string, known map[string]string) string {
	if id == "" {
		return ""
	}
	n, ok := known[id]
	if !ok {
		if p, err := m.k.IDs.Person(ctx, id); err == nil {
			n = p.Name
		}
		known[id] = n
	}
	return n
}
