// Package bkp is the BKP module of Core. In the Alpha stage it keeps the
// copies of NOVA's own records (BKP-14).
package bkp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/bkp/copies"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

const (
	keyKeep = "bkp.copies-of-nova-s-records"
	manage  = "server.settings"
	hour    = 2 // of the night, in the time of the server
	again   = time.Hour
)

// Copier makes a copy before a risky step: core.Use[bkp.Copier](k, "bkp.records").
// It returns only after the copy has been opened and checked. why is one of
// the reasons of the package copies.
type Copier interface {
	CopyRecords(ctx context.Context, why string) (copies.Copy, error)
}

type module struct {
	k   *core.Kernel
	now func() time.Time

	one    sync.Mutex // one copy at a time
	mu     sync.Mutex
	failed *failure
	told   time.Time
}

type failure struct {
	At    string       `json:"at"`
	Error *fault.Fault `json:"error"`
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := register(k)
	return err
}

func register(k *core.Kernel) (*module, error) {
	m := &module{k: k, now: time.Now}
	ctx := context.Background()
	err := errors.Join(
		k.Migrate("BKP", []string{`CREATE TABLE bkp_fact (key TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT`}),
		k.Setting(core.SettingDef{Key: keyKeep, Kind: core.Int, Default: 14, Min: 7, Max: 90, Unit: "days"}),
	)
	if err == nil {
		err = copies.Lost(ctx, k.Dirs, k.Records)
	}
	if err != nil {
		return nil, err
	}
	k.EventsNeed("BKP", manage)
	k.Provide("bkp.records", Copier(m))
	m.actions()
	k.OnStart(func(ctx context.Context) error {
		if err := copies.MarkKey(ctx, k.Records, k.Dirs); err != nil {
			k.Log.Error("the records were not marked with the key", "err", err)
		}
		if err := copies.Tidy(k.Dirs); err != nil {
			k.Log.Warn("remains of a copy could not be removed", "err", err)
		}
		if err := m.restored(ctx); err != nil {
			return err // sessions of an earlier state must not come alive again
		}
		k.Every(10*time.Minute, m.nightly)
		return nil
	})
	return m, nil
}

func (m *module) fact(ctx context.Context, key string, to any) (bool, error) {
	var s string
	err := m.k.DB().QueryRowContext(ctx, `SELECT value FROM bkp_fact WHERE key=?`, key).Scan(&s)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal([]byte(s), to)
}

// restored completes a restoring from the console: it is recorded, and
// everybody signs in again.
func (m *module) restored(ctx context.Context) error {
	var r copies.Restored
	had, err := m.fact(ctx, "restored", &r)
	if err != nil || !had {
		return err
	}
	ended := 0
	if i, ok := core.Use[*iam.Module](m.k, "iam"); ok {
		l, err := i.People(ctx)
		if err != nil {
			return err
		}
		for _, p := range l {
			n, err := i.EndAll(ctx, p.ID, "records-restored", "NOVA")
			if err != nil {
				return err
			}
			ended += n
		}
	}
	o := core.Object{Kind: "records", ID: "records", Name: r.Copy}
	if err := m.k.Audit.System(ctx, "records.restore", "BKP-14", o, core.Data{"copyAt": r.CopyAt, "restoredAt": r.At, "account": r.By, "endedSessions": ended}); err != nil {
		return err
	}
	if err := copies.Keep(ctx, m.k.Records, "lastRestore", r); err != nil {
		return err
	}
	_, err = m.k.Records.Exec(ctx, `DELETE FROM bkp_fact WHERE key='restored'`)
	return err
}

// CopyRecords implements Copier.
func (m *module) CopyRecords(ctx context.Context, why string) (copies.Copy, error) {
	switch why {
	case copies.Nightly, copies.ByHand, copies.Before:
	default:
		return copies.Copy{}, fault.Invalid("why", "Name a known reason.")
	}
	m.one.Lock()
	defer m.one.Unlock()
	if i, ok := core.Use[*iam.Module](m.k, "iam"); ok {
		if l, err := i.People(ctx); err == nil {
			old := 0
			if _, err := m.fact(ctx, "people", &old); err == nil && old != len(l) {
				_ = copies.Keep(ctx, m.k.Records, "people", len(l)) // only a help when choosing a copy
			}
		}
	}
	c, _, err := copies.Make(ctx, m.k.Dirs, m.k.Records, why, m.now())
	m.mu.Lock()
	if err == nil {
		m.failed = nil
	} else if ctx.Err() == nil {
		m.failed = &failure{core.FormatTime(m.now()), fault.From(err)}
	}
	m.mu.Unlock()
	if err != nil {
		return c, err
	}
	if _, err := copies.Prune(m.k.Dirs, m.now().AddDate(0, 0, -m.k.Settings.Int(keyKeep))); err != nil {
		m.k.Log.Warn("old copies of the records could not be removed", "err", err)
	}
	return c, nil
}

// due is the last moment at which a nightly copy should have been made.
func due(now time.Time) time.Time {
	d := time.Date(now.Year(), now.Month(), now.Day(), hour, 0, 0, 0, now.Location())
	if d.After(now) {
		d = d.AddDate(0, 0, -1)
	}
	return d
}

func newest(l []copies.Copy) string {
	for _, c := range l {
		if c.Why != copies.Aside {
			return c.At
		}
	}
	return ""
}

// nightly makes the copy of the day. A server that slept at night makes it
// when it wakes up; a failed one is tried again every hour.
func (m *module) nightly(ctx context.Context) {
	now := m.now()
	l, err := copies.List(m.k.Dirs)
	if err != nil {
		m.k.Log.Error("copies of the records cannot be listed", "err", err)
		return
	}
	last := newest(l)
	if last != "" && !core.ParseTime(last).Before(due(now)) {
		return
	}
	m.mu.Lock()
	wait := m.failed != nil && now.Sub(core.ParseTime(m.failed.At)) < again
	m.mu.Unlock()
	if wait {
		return
	}
	if _, err = m.CopyRecords(ctx, copies.Nightly); err != nil && ctx.Err() == nil {
		m.missed(ctx, last, err)
	}
}

// missed tells the people about it, at most once a day.
func (m *module) missed(ctx context.Context, last string, cause error) {
	f := fault.From(cause)
	m.k.Log.Error("the copy of the records failed", "code", f.Code, "err", cause)
	m.mu.Lock()
	quiet := m.now().Sub(m.told) < 23*time.Hour
	if !quiet {
		m.told = m.now()
	}
	m.mu.Unlock()
	if quiet {
		return
	}
	o := core.Object{Kind: "records", ID: "records"}
	m.k.Emit("backup.missed", o, core.Data{"plan": "records", "last": last, "cause": f.Code})
	if d, ok := core.Use[*dsk.Desk](m.k, "desk"); ok {
		n := dsk.Note{Cause: "bkp.records:" + core.FormatTime(m.now())[:10], Kind: dsk.KindNews, Module: "BKP", Severity: dsk.Error, Need: manage, Object: o,
			Title: "The daily copy of NOVA's own records failed.", Body: f.Message + " " + f.Next}
		if err := d.TellAll(ctx, n); err != nil {
			m.k.Log.Warn("a failed copy was not told", "err", err)
		}
	}
}

// StateOut is what the page shows.
type StateOut struct {
	Copies   []copies.Copy    `json:"copies"`
	KeepDays int              `json:"keepDays"`
	Bytes    int64            `json:"bytes"`
	Folder   string           `json:"folder"`
	Next     string           `json:"next"`
	Failed   *failure         `json:"failed,omitempty"`
	Restored *copies.Restored `json:"restored,omitempty"`
}

type nameIn struct {
	Name string `json:"name"`
}

func (n nameIn) Object() core.Object { return core.Object{Kind: "records", ID: n.Name, Name: n.Name} }

func (m *module) actions() {
	core.Handle(m.k, core.Action{Name: "records.copies", Feature: "BKP-14", Risk: core.View}, func(c *core.Ctx, _ struct{}) (StateOut, error) {
		l, err := copies.List(m.k.Dirs)
		if err != nil {
			return StateOut{}, err
		}
		o := StateOut{Copies: l, KeepDays: m.k.Settings.Int(keyKeep), Folder: copies.Dir(m.k.Dirs), Next: core.FormatTime(due(m.now()).AddDate(0, 0, 1))}
		for _, x := range l {
			o.Bytes += x.Size
		}
		m.mu.Lock()
		o.Failed = m.failed
		m.mu.Unlock()
		var r copies.Restored
		if had, err := m.fact(c, "lastRestore", &r); err == nil && had {
			o.Restored = &r
		}
		return o, nil
	})
	core.Handle(m.k, core.Action{Name: "records.copy", Feature: "BKP-14"}, func(c *core.Ctx, _ struct{}) (core.JobInfo, error) {
		return m.k.Jobs.Start(c, core.JobSpec{Kind: "records.copy", Title: "Copy NOVA's records"}, func(j *core.Job) (any, error) {
			return m.CopyRecords(j, copies.ByHand)
		})
	})
	core.Handle(m.k, core.Action{Name: "records.console-copy", Feature: "BKP-14", Permission: core.Local, Timeout: 5 * time.Minute}, func(c *core.Ctx, _ struct{}) (copies.Copy, error) {
		return m.CopyRecords(c, copies.ByHand)
	})
	core.Handle(m.k, core.Action{Name: "records.check", Feature: "BKP-14", Risk: core.View}, func(c *core.Ctx, in nameIn) (copies.Report, error) {
		l, err := copies.List(m.k.Dirs)
		if err != nil {
			return copies.Report{}, err
		}
		for _, x := range l {
			if x.Name == in.Name && x.Why != copies.Aside {
				r, err := copies.Check(c, m.k.Dirs, copies.Dir(m.k.Dirs)+"/"+x.Name)
				if err != nil && c.Err() != nil {
					return r, err
				}
				return r, nil // an unsound copy is an answer
			}
		}
		return copies.Report{}, fault.NotFound()
	})
}
