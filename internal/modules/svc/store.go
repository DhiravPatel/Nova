package svc

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	helper "github.com/nova-desktop/nova/internal/helper/svc"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

// Entry is what NOVA knows about a service that somebody has created with it.
// The service itself does not need it.
type Entry struct {
	Unit    string
	Project string
	Person  string
	At      string
}

// Seen is a failure that does not matter to the people of this server. With
// another cause it counts again.
type Seen struct{ Cause, Person, At string }

// Past is one line of the history of a service.
type Past struct {
	At     string `json:"at"`
	Kind   string `json:"kind"`   // started, stopped, restarted, failed, again, changed
	Reason string `json:"reason"` // asked, or the cause of a failure
	By     string `json:"by,omitempty"`
}

const keepPast = 30 * 24 * time.Hour

func (m *Module) load(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	rows, err := m.k.DB().QueryContext(ctx, `SELECT unit, project, person, at FROM svc_entry`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var e Entry
		if err := rows.Scan(&e.Unit, &e.Project, &e.Person, &e.At); err != nil {
			return err
		}
		m.entries[e.Unit] = e
	}
	if err := rows.Err(); err != nil {
		return err
	}
	seen, err := m.k.DB().QueryContext(ctx, `SELECT unit, cause, person, at FROM svc_seen`)
	if err != nil {
		return err
	}
	defer seen.Close()
	for seen.Next() {
		var n string
		var s Seen
		if err := seen.Scan(&n, &s.Cause, &s.Person, &s.At); err != nil {
			return err
		}
		m.seen[n] = s
	}
	return seen.Err()
}

func (m *Module) enter(ctx context.Context, e Entry) error {
	_, err := m.k.Records.Exec(ctx, `INSERT INTO svc_entry (unit,project,person,at) VALUES (?,?,?,?) ON CONFLICT (unit) DO UPDATE SET project=excluded.project, person=excluded.person, at=excluded.at`, e.Unit, e.Project, e.Person, e.At)
	if err == nil {
		m.mu.Lock()
		m.entries[e.Unit] = e
		m.mu.Unlock()
	}
	return err
}

// own: the service carries NOVA's mark, in its name and inside.
func (m *Module) own(unit string) bool {
	return strings.HasPrefix(unit, helper.Mark) && helper.Marked(unit, filepath.Join("/etc/systemd/system", unit))
}

// marked: somebody has said that this failure does not matter.
func (m *Module) marked(u *units.Unit) bool {
	m.mu.Lock()
	s, ok := m.seen[u.Name]
	m.mu.Unlock()
	return ok && u.Active == "failed" && s.Cause == diagnose(u, nil).ID
}

func (m *Module) note(unit, kind, reason, by string) {
	if _, err := m.k.Records.Exec(context.Background(), `INSERT INTO svc_past (unit,at,kind,reason,by) VALUES (?,?,?,?,?)`, unit, core.Now(), kind, reason, by); err != nil {
		m.k.Log.Error("the history of a service is not complete", "err", err)
	}
}

// times counts the failures of the last 30 days.
func (m *Module) times(unit string) (n int) {
	_ = m.k.DB().QueryRowContext(context.Background(), `SELECT count(*) FROM svc_past WHERE unit=? AND kind='failed' AND at>?`, unit, core.FormatTime(time.Now().Add(-keepPast))).Scan(&n)
	return n
}

func (m *Module) past(ctx context.Context, unit string) ([]Past, error) {
	out := []Past{}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT at, kind, reason, by FROM svc_past WHERE unit=? ORDER BY id DESC LIMIT 100`, unit)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var p Past
		if err := rows.Scan(&p.At, &p.Kind, &p.Reason, &p.By); err != nil {
			return out, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (m *Module) forget(ctx context.Context) {
	if _, err := m.k.Records.Exec(ctx, `DELETE FROM svc_past WHERE at < ?`, core.FormatTime(time.Now().Add(-keepPast))); err != nil {
		m.k.Log.Error("old history of services stayed", "err", err)
	}
}

// count notices services that have started again by themselves, which systemd
// only counts.
func (m *Module) count(ctx context.Context) {
	l, err := m.present(ctx)
	if err != nil {
		return
	}
	m.mu.Lock()
	first := len(m.counted) == 0
	var again []*units.Unit
	for n, u := range l.units {
		if was, known := m.counted[n]; !first && u.Restarts > was && (known || u.Restarts > 0) {
			again = append(again, u)
		}
		m.counted[n] = u.Restarts
	}
	for n := range m.counted {
		if l.units[n] == nil {
			delete(m.counted, n)
		}
	}
	m.mu.Unlock()
	for _, u := range again {
		if m.told(u) {
			m.note(u.Name, "again", diagnose(u, nil).ID, "")
		}
	}
}

// missing: it runs, and nothing would start it after a restart of the server.
func missing(u *units.Unit, armed func(string) bool) bool {
	return u.Active == "active" && u.Sub != "exited" && u.FileState == "disabled" && u.GroupOf() != units.System && len(u.WantedBy) == 0 && len(u.RequiredBy) == 0 && len(u.BoundBy) == 0 &&
		!slices.ContainsFunc(u.TriggeredBy, armed)
}

type modeIn struct {
	Unit string `json:"unit"`
	Mode string `json:"mode"`
}

func (in modeIn) Object() core.Object {
	return core.Object{Kind: "service", ID: in.Unit, Name: short(in.Unit)}
}

func (m *Module) registerStart() {
	core.Handle(m.k, core.Action{Name: "services.start-mode", Feature: "SVC-03", Timeout: time.Minute}, func(c *core.Ctx, in modeIn) (helper.Enabled, error) {
		if !slices.Contains([]string{helper.WithServer, helper.WhenNeeded, helper.Never}, in.Mode) {
			return helper.Enabled{}, fault.Invalid("mode", "Choose with the server, when needed, or never.")
		}
		c.Note("unit", in.Unit)
		c.Note("mode", in.Mode)
		out, err := core.Call[helper.Enabled](c, c.Helper(), "svc.enable", helper.Enable{Unit: in.Unit, Mode: in.Mode})
		if err != nil {
			return out, err
		}
		c.Note("before", out.Before)
		if out.Before != out.Mode {
			c.EmitFor("service.settings-changed", m.named(c, out.Unit), core.Data{"settings": []string{"start"}, "mode": out.Mode})
		}
		return out, nil
	})
	core.Handle(m.k, core.Action{Name: "services.load", Feature: "SVC-06", Risk: core.Change, Fresh: core.No, Timeout: time.Minute}, func(c *core.Ctx, _ struct{}) (struct{}, error) {
		return core.Call[struct{}](c, c.Helper(), "svc.load", struct{}{})
	})
}

// named is the object of a unit, with its project.
func (m *Module) named(ctx context.Context, unit string) core.Object {
	if u, _, err := m.find(ctx, unit); err == nil {
		return m.object(u)
	}
	return core.Object{Kind: "service", ID: unit, Name: short(unit)}
}

// thisStart names the present run of the machine, and how long it lasts.
func thisStart() (string, time.Duration) {
	b, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	up, _ := os.ReadFile("/proc/uptime")
	d, _ := time.ParseDuration(strings.Fields(string(up) + "0 ")[0] + "s")
	return strings.TrimSpace(string(b)), d
}
