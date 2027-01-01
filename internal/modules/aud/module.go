// Package aud is the AUD module of Core: the view of the audit log, the check
// of its chain and its kept time. The entries themselves are written by the
// kernel (internal/core/audit.go), because no action may pass it by.
package aud

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
)

const (
	keyKeep = "aud.keep-entries"
	read    = "audit.read"
	day     = 24 * time.Hour
)

type module struct {
	k    *core.Kernel
	now  func() time.Time
	last int64 // the newest entry of the run before

	care sync.Mutex // one check, removal or shortening at a time

	ruleMu sync.Mutex
	rule   Rules // as it was told last
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := register(k)
	return err
}

func register(k *core.Kernel) (*module, error) {
	m := &module{k: k, now: time.Now}
	err := errors.Join(
		k.Migrate("AUD", []string{`CREATE TABLE aud_fact (key TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT`, `
CREATE TABLE aud_filter (id TEXT PRIMARY KEY, person TEXT NOT NULL, by_name TEXT NOT NULL, name TEXT NOT NULL, shared INTEGER NOT NULL, chosen TEXT NOT NULL, at TEXT NOT NULL) STRICT;
CREATE INDEX aud_filter_person ON aud_filter(person);
`}),
		k.Setting(core.SettingDef{Key: keyKeep, Kind: core.Int, Default: 365, Min: 30, Max: 3650, Unit: "days", Permission: manage, Check: m.keepable, Changed: m.ruled}),
		k.Setting(core.SettingDef{Key: keyAddresses, Kind: core.Choice, Default: AddressesShortened, Options: []string{AddressesFull, AddressesShortened, AddressesNone}, Permission: manage, Changed: m.ruled}),
		k.Setting(core.SettingDef{Key: core.SettingLooks, Kind: core.Choice, Default: core.LooksSensitive, Options: []string{core.LooksNone, core.LooksSensitive, core.LooksAll}}),
		k.DB().QueryRow(`SELECT coalesce(max(seq),0) FROM audit`).Scan(&m.last),
	)
	if err != nil {
		return nil, err
	}
	k.EventsNeed("AUD", read)
	m.registerList()
	m.registerFilters()
	m.registerCheck()
	m.registerRules()
	core.Handle(k, core.Action{Name: "audit.history", Feature: "AUD-03", Permission: core.SignedIn, Risk: core.View}, m.history)
	k.OnStart(func(ctx context.Context) error {
		m.ruled(ctx)
		if err := m.settle(ctx); err != nil {
			// The server is worth more than a complete story about yesterday.
			k.Log.Error("cut off actions could not be closed in the audit log", "err", err)
		}
		k.Go(func(ctx context.Context) {
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Minute): // the start has better things to do
				m.daily(ctx)
			}
		})
		k.Every(time.Hour, m.daily)
		return nil
	})
	return m, nil
}

// settle closes what the end of the former run has cut off (AUD-01-E2).
func (m *module) settle(ctx context.Context) error {
	var from int64
	if err := m.fact(ctx, "settled", &from); err != nil {
		return err
	}
	l, err := m.k.Audit.Query(ctx, `a WHERE a.phase='intent' AND a.seq > ? AND a.seq <= ?
		AND NOT EXISTS (SELECT 1 FROM audit b WHERE b.id=a.id AND b.phase<>'intent') ORDER BY a.seq`, from, m.last)
	if err != nil {
		return err
	}
	for _, e := range l {
		if err := m.k.Audit.Unknown(ctx, e); err != nil {
			return err
		}
	}
	return m.setFact(ctx, "settled", m.last)
}

func (m *module) fact(ctx context.Context, key string, v any) error {
	var s string
	err := m.k.DB().QueryRowContext(ctx, `SELECT value FROM aud_fact WHERE key=?`, key).Scan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal([]byte(s), v)
}

func (m *module) setFact(ctx context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return m.k.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO aud_fact VALUES (?,?) ON CONFLICT DO UPDATE SET value=excluded.value`, key, string(b))
		return err
	})
}
