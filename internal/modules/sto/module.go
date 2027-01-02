// Package sto is Disks and storage (STO) in Core: how full disks are, when
// they will be full, what takes the space, and the way out of a full disk.
// docs/api-files.md describes all actions.
package sto

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

type Name = safefs.Name

const (
	emergency = 98 // percent, from the specification
	calm      = 90
	keepDays  = 90
)

// Usage tells other modules about disks: core.Use[sto.Usage](k, "sto.usage").
// The answers are at most a few minutes old and cost nothing.
type Usage interface {
	// Disks lists all disks. The slice belongs to the caller.
	Disks(ctx context.Context) []Disk
	// For finds the disk that holds a path.
	For(ctx context.Context, path safefs.Name) (Disk, bool)
}

// Forecast follows the steady growth and ignores single jumps.
type Forecast struct {
	// Days with measurements that were used; below 3 nothing is said.
	Days int `json:"days"`
	// PerDay is the steady growth in bytes; it can be negative.
	PerDay int64 `json:"perDay"`
	// FullAt is the expected day (2026-05-01), or empty.
	FullAt string `json:"fullAt,omitempty"`
	// In is the number of days until then.
	In int `json:"inDays,omitempty"`
}

type Disk struct {
	disks.Disk
	Percent     float64  `json:"percent"`
	Forecast    Forecast `json:"forecast"`
	NoMoreFiles bool     `json:"noMoreFiles,omitempty"`
	Emergency   bool     `json:"emergency,omitempty"`
	Warn        bool     `json:"warn,omitempty"` // above the level, or soon full
	// Held is the space of deleted files that programs keep open.
	Held []held `json:"held"`
}

type held struct {
	Program string `json:"program"`
	PID     int    `json:"pid"`
	Size    int64  `json:"size"`
}

type module struct {
	k   *core.Kernel
	now func() time.Time
	// local reads without the helper, for tests exchangeable
	local   func() (*stoapi.Facts, error)
	swapNow func() (used, total int64, ok bool)

	mu     sync.Mutex
	facts  *stoapi.Facts
	at     time.Time       // of facts
	built  time.Time       // last try to build the reserve
	rescue map[string]bool // disks in rescue
	said   map[string]bool // crossings that could not be stored
	maps   map[string]*running
	once   sync.Mutex // one reading at a time
}

var volatile = []string{`
CREATE TABLE sto_samples (disk TEXT NOT NULL, hour TEXT NOT NULL, used INTEGER NOT NULL, PRIMARY KEY (disk, hour)) STRICT, WITHOUT ROWID;
CREATE TABLE sto_warned (disk TEXT NOT NULL, kind TEXT NOT NULL, at TEXT NOT NULL, PRIMARY KEY (disk, kind)) STRICT;
CREATE TABLE sto_maps (person TEXT NOT NULL, path TEXT NOT NULL, at TEXT NOT NULL, map TEXT NOT NULL, PRIMARY KEY (person, path, at)) STRICT;
`, `
CREATE TABLE sto_swap (hour TEXT PRIMARY KEY, least INTEGER NOT NULL, most INTEGER NOT NULL, total INTEGER NOT NULL) STRICT, WITHOUT ROWID;
CREATE TABLE sto_weekly (at TEXT PRIMARY KEY) STRICT, WITHOUT ROWID;
`}

// Register adds the module to Core.
func Register(k *core.Kernel) error { _, err := register(k); return err }

func register(k *core.Kernel) (*module, error) {
	m := &module{k: k, now: time.Now, swapNow: swapNow, rescue: map[string]bool{}, said: map[string]bool{}, maps: map[string]*running{}}
	m.local = func() (*stoapi.Facts, error) {
		l, err := disks.List()
		return &stoapi.Facts{Disks: l, Unmounted: []disks.Part{}, Deleted: []disks.OpenDeleted{}}, err
	}
	err := errors.Join(
		k.MigrateVolatile("STO", volatile),
		k.Setting(core.SettingDef{Key: "sto.warn-at", Kind: core.Int, Default: 80, Min: 50, Max: 95, Unit: "percent"}),
		k.Setting(core.SettingDef{Key: "sto.warn-days", Kind: core.Int, Default: 14, Min: 1, Max: 60, Unit: "days",
			Name: "Warn days ahead", Meaning: "Warns when a disk is expected to be full within this time", Module: "STO"}),
	)
	if err != nil {
		return nil, err
	}
	k.EventsNeed("STO", "storage.read")
	k.Provide("sto.usage", Usage(m))
	k.Provide("sto.full", m.full)
	core.Handle(k, core.Action{Name: "disks.list", Feature: "STO-01"}, m.list)
	m.counting()
	m.rescuing()
	m.preparing()
	if err := m.tidying(); err != nil {
		return nil, err
	}
	k.OnStart(func(ctx context.Context) error { k.Go(m.look); return nil })
	k.Every(20*time.Second, m.look)
	return m, nil
}

// key names a disk across restarts, when the numbers of devices may change.
func key(d disks.Disk) string { return d.Device + "|" + d.Mount.Wire() }

// read asks the helper, which sees everything; without it Core looks itself.
func (m *module) read(c *core.Ctx) (*stoapi.Facts, error) {
	m.once.Lock()
	defer m.once.Unlock()
	if f, at := m.known(); f != nil && m.now().Sub(at) < time.Second {
		return f, nil
	}
	ctx, cancel := context.WithTimeout(c, 5*time.Second)
	defer cancel()
	f, err := core.Call[*stoapi.Facts](c.With(ctx), c.Helper(), "sto.disks", struct{}{})
	if err != nil || f == nil {
		if f, err = m.local(); err != nil {
			return nil, err
		}
	}
	m.mu.Lock()
	m.facts, m.at = f, m.now()
	m.mu.Unlock()
	return f, nil
}

func (m *module) known() (*stoapi.Facts, time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.facts, m.at
}

func (m *module) of(ctx context.Context, f *stoapi.Facts, days int) []Disk {
	out := make([]Disk, 0, len(f.Disks))
	for _, d := range f.Disks {
		x := Disk{Disk: d, Percent: d.Percent(), NoMoreFiles: d.NoMoreFiles(), Held: []held{}}
		x.Emergency = x.Percent >= emergency && !d.ReadOnly && !d.Silent
		x.Forecast = m.forecast(ctx, d, days)
		x.Warn = !d.ReadOnly && !d.Silent && (x.Percent >= float64(m.k.Settings.Int("sto.warn-at")) || x.NoMoreFiles ||
			(x.Forecast.FullAt != "" && x.Forecast.In <= m.k.Settings.Int("sto.warn-days")))
		for _, h := range f.Deleted {
			if h.Dev == d.ID && len(x.Held) < 20 {
				x.Held = append(x.Held, held{h.Program, h.PID, h.Size})
			}
		}
		out = append(out, x)
	}
	return out
}

func (m *module) Disks(ctx context.Context) []Disk {
	f, at := m.known()
	if f == nil || m.now().Sub(at) > 10*time.Minute {
		var err error
		if f, err = m.read(m.k.System(ctx, "disks.list", "STO-01")); err != nil {
			return []Disk{}
		}
	}
	return m.of(ctx, f, 30)
}

func (m *module) For(ctx context.Context, p Name) (Disk, bool) { return holds(m.Disks(ctx), p) }

func holds(l []Disk, p Name) (best Disk, ok bool) {
	long := -1
	for _, d := range l {
		for _, at := range append([]Name{d.Mount}, d.Also...) {
			if len(at) > long && p.Within(at) {
				best, ok, long = d, true, len(at)
			}
		}
	}
	return best, ok
}

type listIn struct {
	Days int `json:"days,omitempty"` // the forecast looks back so far; 30
}

type listOut struct {
	Disks     []Disk         `json:"disks"`
	Unmounted []disks.Part   `json:"unmounted"`
	Reserve   stoapi.Reserve `json:"reserve"`
	WarnAt    int            `json:"warnAt"`
	WarnDays  int            `json:"warnDays"`
}

func (m *module) list(c *core.Ctx, in listIn) (*listOut, error) {
	if in.Days == 0 {
		in.Days = 30
	}
	if in.Days < 7 || in.Days > keepDays {
		return nil, fault.Invalid("days", "Choose 7 to 90 days.")
	}
	f, err := m.read(c)
	if err != nil {
		return nil, err
	}
	return &listOut{Disks: m.of(c, f, in.Days), Unmounted: f.Unmounted, Reserve: f.Reserve,
		WarnAt: m.k.Settings.Int("sto.warn-at"), WarnDays: m.k.Settings.Int("sto.warn-days")}, nil
}

// look runs every minute. Disks with room are read every five minutes.
func (m *module) look(ctx context.Context) {
	if f, at := m.known(); f != nil && m.now().Sub(at) < 5*time.Minute-10*time.Second {
		tight := func(d disks.Disk) bool { return d.Percent() >= calm && !d.ReadOnly && !d.Silent }
		if !slices.ContainsFunc(f.Disks, tight) {
			// A large copy fills a disk within seconds. Asking the kernel for
			// the free space costs next to nothing and needs no helper. In the
			// sandbox of Core every disk looks read-only, so whether one can be
			// written comes from the last answer of the helper.
			l, err := m.local()
			if err != nil || !slices.ContainsFunc(l.Disks, func(d disks.Disk) bool {
				return d.Percent() >= calm && !d.Silent && slices.ContainsFunc(f.Disks, func(o disks.Disk) bool { return o.ID == d.ID && !o.ReadOnly && !o.Silent })
			}) {
				return
			}
		} else if m.now().Sub(at) < time.Minute-5*time.Second {
			return
		}
	}
	c := m.k.System(ctx, "disks.watch", "STO-01")
	f, err := m.read(c)
	if err != nil {
		m.k.Log.Warn("disks could not be read", "err", err)
		return
	}
	hour := m.now().UTC().Format("2006-01-02T15")
	for _, d := range f.Disks {
		if d.Silent || d.Kind == "memory" {
			continue
		}
		// On a full disk this may fail; it can wait.
		_, _ = m.k.Volatile.Exec(ctx, `INSERT INTO sto_samples VALUES (?,?,?) ON CONFLICT DO UPDATE SET used=excluded.used`, key(d), hour, d.Used)
	}
	_, _ = m.k.Volatile.Exec(ctx, `DELETE FROM sto_samples WHERE hour < ?`, m.now().UTC().AddDate(0, 0, -keepDays-1).Format("2006-01-02T15"))
	m.noteSwap(ctx)
	for _, d := range m.of(ctx, f, 30) {
		m.tell(ctx, d)
	}
	m.rebuild(c, f)
}

// tell announces a crossing once. It is forgotten when there is clearly more
// room again.
func (m *module) tell(ctx context.Context, d Disk) {
	o := core.Object{Kind: "disk", ID: d.ID, Name: d.Mount.Display()}
	data := func() core.Data {
		return core.Data{"disk": d.Device, "mount": d.Mount, "percent": int(d.Percent), "free": d.Free, "day": d.Forecast.FullAt}
	}
	level := float64(m.k.Settings.Int("sto.warn-at"))
	if m.crossed(ctx, d, "filling", d.Warn, !d.Warn && d.Percent < level-3) {
		m.k.Emit("disk.filling", o, data())
	}
	m.mu.Lock()
	if d.Emergency {
		m.rescue[d.ID] = true
	} else if d.Percent < calm {
		delete(m.rescue, d.ID)
	}
	m.mu.Unlock()
	if m.crossed(ctx, d, "emergency", d.Emergency, d.Percent < emergency-2) {
		x := data()
		x["cause"] = "The disk is full."
		if len(d.Held) > 0 {
			x["cause"] = "Deleted files are still in use by " + d.Held[0].Program + "."
		}
		x["first"] = "disks.reserve.release"
		m.k.Emit("disk.emergency", o, x)
	}
}

// full tells that a disk of this server has no room left. Everybody may know
// it, also before the sign-in, because then nothing works as usual.
func (m *module) full() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.facts == nil {
		return false
	}
	for _, d := range m.facts.Disks { // a disk that was taken away does not count
		if m.rescue[d.ID] {
			return true
		}
	}
	return false
}

func (m *module) crossed(ctx context.Context, d Disk, kind string, on, off bool) bool {
	k := key(d.Disk)
	if on {
		r, err := m.k.Volatile.Exec(ctx, `INSERT OR IGNORE INTO sto_warned VALUES (?,?,?)`, k, kind, core.FormatTime(m.now()))
		if err != nil {
			// Nothing can be written: said again rather than not at all, but
			// only once in this run.
			m.mu.Lock()
			defer m.mu.Unlock()
			was := m.said[kind+k]
			m.said[kind+k] = true
			return !was
		}
		n, _ := r.RowsAffected()
		m.mu.Lock()
		defer m.mu.Unlock()
		was := m.said[kind+k]
		delete(m.said, kind+k)
		return n > 0 && !was
	}
	if off {
		_, _ = m.k.Volatile.Exec(ctx, `DELETE FROM sto_warned WHERE disk=? AND kind=?`, k, kind)
	}
	return false
}

// forecast uses the last value of each day. Days that differ strongly from
// the usual change, such as an imported database, do not count.
func (m *module) forecast(ctx context.Context, d disks.Disk, days int) (f Forecast) {
	since := m.now().UTC().AddDate(0, 0, -days).Format("2006-01-02T15")
	rows, err := m.k.Volatile.Read().QueryContext(ctx, `SELECT substr(hour,1,10) AS day, used, max(hour) FROM sto_samples WHERE disk=? AND hour>=? GROUP BY day ORDER BY day`, key(d), since)
	if err != nil {
		return f
	}
	defer rows.Close()
	var changes []float64
	var last time.Time
	var was int64
	for rows.Next() {
		var day, hour string
		var used int64
		if rows.Scan(&day, &used, &hour) != nil {
			return f
		}
		at, err := time.Parse("2006-01-02", day)
		if err != nil {
			continue
		}
		if !last.IsZero() {
			changes = append(changes, float64(used-was)/(at.Sub(last).Hours()/24))
		}
		last, was = at, used
	}
	f.Days = len(changes)
	if f.Days < 3 {
		return f
	}
	f.PerDay = int64(steady(changes, float64(d.Total)))
	if f.PerDay > 0 && !d.ReadOnly {
		if in := d.Free / f.PerDay; in < 3650 {
			f.In, f.FullAt = int(in), m.now().AddDate(0, 0, int(in)).Format("2006-01-02")
		}
	}
	return f
}

// steady is the mean of all changes that are not far from the middle one.
func steady(l []float64, total float64) float64 {
	mid := median(l)
	off := make([]float64, len(l))
	for i, v := range l {
		off[i] = max(v-mid, mid-v)
	}
	far := max(5*median(off), total/1000)
	var sum float64
	n := 0
	for i, v := range l {
		if off[i] <= far {
			sum, n = sum+v, n+1
		}
	}
	return sum / float64(max(n, 1))
}

func median(l []float64) float64 {
	s := slices.Sorted(slices.Values(l))
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

func (m *module) disk(c *core.Ctx, mount Name) (Disk, *stoapi.Facts, error) {
	f, err := m.read(c)
	if err != nil {
		return Disk{}, nil, err
	}
	l := m.of(c, f, 30)
	if mount == "" { // the fullest that can be written
		l = slices.DeleteFunc(l, func(d Disk) bool { return d.ReadOnly || d.Silent })
		slices.SortStableFunc(l, func(a, b Disk) int { return int(b.Percent*100) - int(a.Percent*100) })
		if len(l) > 0 {
			return l[0], f, nil
		}
	}
	for _, d := range l {
		if d.Mount == mount {
			return d, f, nil
		}
	}
	return Disk{}, nil, fault.New(404, "STO-NO-DISK", "This disk is not there any more.", "Look at the list of disks again.")
}
