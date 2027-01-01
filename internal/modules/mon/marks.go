package mon

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/mon/history"
)

func formatFloat(f float64) string { return strconv.FormatFloat(f, 'f', -1, 64) }

const (
	markLife = 366 * 24 * time.Hour
	markMax  = 20_000
)

// Marks have their own place, because events are only kept for a day.
var markSteps = []string{`
CREATE TABLE mon_mark (
  id INTEGER PRIMARY KEY AUTOINCREMENT, event INTEGER NOT NULL UNIQUE, at TEXT NOT NULL, name TEXT NOT NULL, need TEXT NOT NULL,
  object_kind TEXT NOT NULL, object_id TEXT NOT NULL, object_name TEXT NOT NULL, person TEXT NOT NULL, detail TEXT NOT NULL
) STRICT;
CREATE INDEX mon_mark_at ON mon_mark(at);
`, `
ALTER TABLE mon_mark ADD COLUMN project TEXT NOT NULL DEFAULT '';
ALTER TABLE mon_mark ADD COLUMN data TEXT NOT NULL DEFAULT '';
CREATE INDEX mon_mark_name ON mon_mark(name, at);
`}

// marked events: the permission for seeing them, the kind for the filter, and
// what happened in words. Small ones are only shown on request.
type mark struct {
	need, kind, text string
	small            bool
}

// Kinds of changes (MON-14).
const (
	kindRelease = "release"
	kindPackage = "package"
	kindSetting = "setting"
	kindRun     = "run" // starts, stops and failures
	kindAccess  = "access"
	kindNetwork = "network"
	kindData    = "data"
	kindAlert   = "alert"
	kindFile    = "file"
	kindOther   = "other"
)

var changeKinds = []string{kindRelease, kindPackage, kindSetting, kindRun, kindAccess, kindNetwork, kindData, kindAlert, kindFile, kindOther}

var marked = map[string]mark{
	"server.started": {"metrics.read", kindRun, "The server started", false}, "server.restarting": {"metrics.read", kindRun, "The server was restarted", false}, "memory.emergency-stop": {"metrics.read", kindRun, "The system stopped a program, because memory was used up", false},
	"health.changed": {}, "nova.updated": {"metrics.read", kindPackage, "NOVA was updated", false}, "nova.downgraded": {"metrics.read", kindPackage, "NOVA went back to an earlier version", false},
	"disk.emergency": {"metrics.read", kindData, "The disk became full", false}, "disk.cleaned": {"metrics.read", kindData, "The disk was cleaned up", false}, "disk.grown": {"storage.read", kindData, "A disk was enlarged", false}, "disk.added": {"storage.read", kindData, "A disk was added", false},
	"service.state-changed": {"services.read", kindRun, "The state of a service changed", false}, "service.failed": {"services.read", kindRun, "A service failed", false}, "service.settings-changed": {"services.read", kindSetting, "The settings of a service changed", false}, "service.created": {"services.read", kindRun, "A service was created", false},
	"container.state-changed": {"containers.read", kindRun, "The state of a container changed", false}, "container.created": {"containers.read", kindRun, "A container was created", false}, "container.recreated": {"containers.read", kindRun, "A container was made anew", false},
	"container.removed": {"containers.read", kindRun, "A container was removed", false}, "container.updated": {"containers.read", kindPackage, "A container got a new image", false}, "container.limits-changed": {"containers.read", kindSetting, "The limits of a container changed", false},
	"image.pulled": {"containers.read", kindPackage, "An image was fetched", true}, "image.built": {"containers.read", kindPackage, "An image was built", true}, "engine.settings-changed": {"containers.read", kindSetting, "The settings of the container engine changed", false}, "stack.deployed": {"containers.read", kindRelease, "A stack was started or changed", false}, "stack.changed": {"containers.read", kindSetting, "The description of a stack changed", false},
	"network.changed": {"containers.read", kindNetwork, "A container network changed", false},
	"project.started": {"projects.read", kindRun, "A project was started", false}, "project.stopped": {"projects.read", kindRun, "A project was stopped", false}, "project.runtime-changed": {"projects.read", kindSetting, "A project got another language version", false}, "project.dependencies-installed": {"projects.read", kindPackage, "Packages of a project were installed", false},
	"project.variables-changed": {"projects.edit", kindSetting, "Variables of a project changed", false}, "project.created": {"projects.read", kindOther, "A project was created", true}, "project.archived": {"projects.read", kindOther, "A project was archived", true}, "project.deleted": {"projects.read", kindOther, "A project was deleted", false},
	"deployment.started": {"apps.read", kindRelease, "A release began", true}, "deployment.switched": {"apps.read", kindRelease, "A new release went live", false}, "deployment.rolled-back": {"apps.read", kindRelease, "A person went back to an earlier release", false}, "deployment.reversed": {"apps.read", kindRelease, "NOVA took a release back", false}, "deployment.database-changed": {"apps.read", kindRelease, "A release changed the database", false},
	"app.maintenance": {"apps.read", kindRelease, "The maintenance page was switched", false}, "app.scaled": {"apps.read", kindSetting, "The number of copies changed", false}, "environment.changed": {"apps.read", kindSetting, "An environment changed", false}, "app.installed": {"metrics.read", kindPackage, "An application was installed", false}, "app.updated": {"metrics.read", kindPackage, "An application was updated", false}, "app.removed": {"metrics.read", kindPackage, "An application was removed", false},
	"package.installed": {"packages.read", kindPackage, "Packages were installed", false}, "package.removed": {"packages.read", kindPackage, "Packages were removed", false}, "package.source-added": {"packages.read", kindPackage, "A source of packages was added", false}, "update.finished": {"packages.read", kindPackage, "Updates were installed", false}, "update.automatic-run": {"packages.read", kindPackage, "Updates were installed automatically", false}, "system.upgraded": {"packages.read", kindPackage, "The operating system got a new version", false},
	"runtime.installed": {"runtimes.read", kindPackage, "A language version was installed", true}, "runtime.removed": {"runtimes.read", kindPackage, "A language version was removed", false},
	"route.changed": {"domains.read", kindNetwork, "The way of an address changed", false}, "domain.connected": {"domains.read", kindNetwork, "An address was connected", false}, "certificate.renewed": {"domains.read", kindNetwork, "A certificate was renewed", false}, "certificate.failing": {"domains.read", kindNetwork, "A certificate could not be renewed", false}, "dns.changed": {"domains.read", kindNetwork, "Records of a name changed", false}, "address.protection-changed": {"domains.read", kindNetwork, "The protection of an address changed", false}, "proxy.adopted": {"domains.read", kindNetwork, "The web server changed hands", false},
	"firewall.changed": {"security.read", kindNetwork, "The firewall changed", false}, "cloud.firewall-changed": {"cloud.read", kindNetwork, "The firewall of the provider changed", false}, "ssh.settings-changed": {"security.read", kindAccess, "The settings of SSH changed", false}, "ssh.key-changed": {"security.read", kindAccess, "A key for SSH changed", false}, "network.settings-changed": {"network.read", kindNetwork, "The network settings changed", false}, "vpn.member-changed": {"network.read", kindNetwork, "A member of the private network changed", false},
	"integrity.changed": {"security.read", kindFile, "An important file changed", false}, "login.unusual": {"security.read", kindAccess, "An unusual sign-in", false}, "intrusion.suspected": {"security.read", kindAccess, "Signs of a break-in", false}, "exposure.found": {"security.read", kindNetwork, "A door is open to the internet", false},
	"config.changed": {"files.read", kindSetting, "A configuration file changed", false}, "setting.changed": {"server.settings", kindSetting, "A setting of NOVA changed", false}, "module.switched": {"server.settings", kindSetting, "A part of NOVA was switched", false},
	"person.joined": {"people.manage", kindAccess, "A person joined", false}, "person.removed": {"people.manage", kindAccess, "A person was removed", false}, "person.role-changed": {"people.manage", kindAccess, "The role of a person changed", false}, "token.created": {"people.manage", kindAccess, "An access token was created", false}, "token.revoked": {"people.manage", kindAccess, "An access token was withdrawn", false},
	"secret.rotated": {"secrets.read", kindSetting, "A secret was changed", false}, "secret.assigned": {"secrets.read", kindSetting, "A secret was given to a program", false},
	"database.restored": {"databases.read", kindData, "A database was restored", false}, "database.imported": {"databases.read", kindData, "Data was brought into a database", false}, "database.structure-changed": {"databases.read", kindData, "The structure of a database changed", false}, "database.upgraded": {"databases.read", kindData, "A database got a new version", false}, "database.created": {"databases.read", kindData, "A database was created", false},
	"backup.finished": {"backups.read", kindData, "A backup ran", false}, "backup.restored": {"backups.read", kindData, "Something was restored from a backup", false}, "server.restored": {"backups.read", kindData, "The server was restored", false},
	"run.finished": {"automation.read", kindRun, "A schedule ran", true}, "schedule.changed": {"automation.read", kindSetting, "A schedule changed", false}, "job.missed": {"apps.read", kindRun, "A job did not run", false},
	"process.ended": {"processes.read", kindRun, "A person ended a program", false}, "check.failed": {"metrics.read", kindAlert, "An address did not answer", false}, "cloud.throttled": {"metrics.read", kindRun, "The provider slowed the machine down", false}, "cloud.resized": {"cloud.read", kindRun, "The machine got another size", false},
}

// Mark is a moment on the time line.
type Mark struct {
	At     string      `json:"at"`
	Name   string      `json:"name"`
	Object core.Object `json:"object"`
	By     string      `json:"by,omitempty"`
	Detail string      `json:"detail,omitempty"`
}

func (m *Module) listen() {
	for name, k := range marked {
		need := k.need
		if need == "" {
			continue
		}
		m.k.On(name, func(ctx context.Context, e core.Event) {
			if e.Person != "" {
				return
			}
			by, _ := e.Data["by"].(string)
			if s, ok := e.Data["victim"].(string); ok && e.Object.Kind == "server" {
				e.Object.Name = s
			}
			data := ""
			if e.Name == "memory.emergency-stop" { // the page explains it later
				b, _ := json.Marshal(map[string]any{"victim": e.Data["victim"], "largest": e.Data["largest"], "limit": e.Data["limit"] == true})
				data = string(b)
			}
			detail := ""
			for _, f := range []string{"to", "state", "new"} {
				if v, ok := e.Data[f].(string); ok && detail == "" {
					detail = v
				}
			}
			_, err := m.k.Volatile.Exec(ctx, `INSERT OR IGNORE INTO mon_mark (event,at,name,need,object_kind,object_id,object_name,person,detail,project,data) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
				e.ID, e.At, e.Name, need, e.Object.Kind, e.Object.ID, e.Object.Name, by, detail, e.Object.Project, data)
			if err != nil && ctx.Err() == nil {
				m.k.Log.Warn("mark was not stored", "err", err)
			}
		})
	}
	m.k.Every(6*time.Hour, func(ctx context.Context) {
		_, err := m.k.Volatile.Exec(ctx, `DELETE FROM mon_mark WHERE at < ? OR id <= (SELECT max(id) FROM mon_mark) - ?`, core.FormatTime(time.Now().Add(-markLife)), markMax)
		if err != nil && ctx.Err() == nil {
			m.k.Log.Warn("marks were not cleaned", "err", err)
		}
	})
}

func (m *Module) marks(c *core.Ctx, from, to time.Time, limit int) ([]Mark, error) {
	rows, err := m.k.Volatile.Read().QueryContext(c, `SELECT at,name,need,object_kind,object_id,object_name,person,detail,project FROM mon_mark WHERE at >= ? AND at < ? ORDER BY at DESC`,
		core.FormatTime(from), core.FormatTime(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Mark{}
	for rows.Next() && len(out) < limit {
		var x Mark
		var need string
		if err := rows.Scan(&x.At, &x.Name, &need, &x.Object.Kind, &x.Object.ID, &x.Object.Name, &x.By, &x.Detail, &x.Object.Project); err != nil {
			return nil, err
		}
		if c.MayAt(need, x.Object) {
			out = append(out, x)
		}
	}
	return out, rows.Err()
}

type historyIn struct {
	Series  []string `json:"series"`
	From    string   `json:"from"`
	To      string   `json:"to"`
	Points  int      `json:"points"`
	Compare bool     `json:"compare"`
}

// Row is [time in milliseconds, lowest, average, highest].
type Row [4]Value

type historyOut struct {
	StepMs int64            `json:"stepMs"`
	Began  string           `json:"began"`
	Series map[string][]Row `json:"series"`
	// Before holds the period before, moved to the present one.
	Before map[string][]Row `json:"before,omitempty"`
	Marks  []Mark           `json:"marks"`
	Notice *fault.Fault     `json:"notice,omitempty"`
}

const (
	shortest = time.Minute
	longest  = 366 * 24 * time.Hour
)

func parseRange(from, to string, now time.Time) (a, b time.Time, err error) {
	b = now
	if to != "" {
		if b, err = time.Parse(time.RFC3339, to); err != nil {
			return a, b, fault.Invalid("to", "This is not a time.")
		}
	}
	if a, err = time.Parse(time.RFC3339, from); err != nil {
		return a, b, fault.Invalid("from", "This is not a time.")
	}
	if d := b.Sub(a); d < shortest || d > longest || b.After(now.Add(time.Hour)) {
		return a, b, fault.Invalid("from", "Choose a period between one minute and one year that has already begun.")
	}
	return a, b, nil
}

func rows(s history.Series, shift time.Duration) map[string][]Row {
	out := make(map[string][]Row, len(s.Points))
	for n, l := range s.Points {
		r := make([]Row, len(l))
		for i, p := range l {
			r[i] = Row{Value(p.At + shift.Milliseconds()), Value(p.Min), Value(p.Avg), Value(p.Max)}
		}
		out[n] = r
	}
	return out
}

func (m *Module) registerHistory() {
	core.Handle(m.k, core.Action{Name: "mon.history", Feature: "MON-02"}, func(c *core.Ctx, in historyIn) (historyOut, error) {
		var out historyOut
		if err := m.unsupported(); err != nil {
			return out, err
		}
		if m.store == nil {
			return out, fault.New(503, "MON-NO-HISTORY", "The history cannot be opened right now.", "Look at the space on the disk and restart NOVA.")
		}
		if len(in.Series) == 0 || len(in.Series) > 12 {
			return out, fault.Invalid("series", "Choose between 1 and 12 curves.")
		}
		from, to, err := parseRange(in.From, in.To, m.now())
		if err != nil {
			return out, err
		}
		if in.Points <= 0 || in.Points > 2000 {
			in.Points = 400
		}
		began := m.store.Began()
		if !began.IsZero() {
			out.Began = core.FormatTime(began)
			if to.Before(began) {
				out.Notice = fault.Spec("MON-02-E1")
			}
		}
		s, err := m.store.Query(in.Series, from, to, in.Points)
		if err != nil {
			return out, err
		}
		out.StepMs, out.Series = s.Step.Milliseconds(), rows(s, 0)
		if in.Compare {
			d := to.Sub(from)
			b, err := m.store.Query(in.Series, from.Add(-d), from, in.Points)
			if err != nil {
				return out, err
			}
			out.Before = rows(b, d)
		}
		out.Marks, err = m.marks(c, from, to, 200)
		return out, err
	})
	core.Handle(m.k, core.Action{Name: "mon.series", Feature: "MON-02"}, func(c *core.Ctx, _ struct{}) (map[string]any, error) {
		if err := m.unsupported(); err != nil {
			return nil, err
		}
		out := map[string]any{"series": []string{}, "used": 0, "limit": 0}
		if m.store != nil {
			used, limit := m.store.Size()
			out["series"], out["used"], out["limit"] = m.store.Names(), used, limit
		}
		return out, nil
	})
	core.Handle(m.k, core.Action{Name: "mon.marks", Feature: "MON-02"}, func(c *core.Ctx, in struct {
		Limit int `json:"limit"`
	}) ([]Mark, error) {
		return m.marks(c, m.now().Add(-7*24*time.Hour), m.now().Add(time.Minute), min(max(in.Limit, 1), 100))
	})
}

// Day tells when a file system is full, from the steady growth of the last
// days. Single jumps such as an imported database are left out. ok is false
// if it does not grow or too little is known.
func (m *Module) Day(mount string, window time.Duration) (left time.Duration, ok bool) {
	if m.store == nil {
		return 0, false
	}
	now := m.now()
	name := FileSystemSeries(mount)
	s, err := m.store.Query([]string{name}, now.Add(-window), now, int(window/time.Hour))
	if err != nil {
		return 0, false
	}
	return fullIn(s.Points[name])
}

func fullIn(p []history.Point) (time.Duration, bool) {
	const day = 86_400_000
	if len(p) < 48 || p[len(p)-1].At-p[0].At < 3*day {
		return 0, false
	}
	// The middle of the steps is blind to jumps in both directions.
	type step struct{ v, ms float64 }
	var steps []step
	total := 0.0
	per := max(1, len(p)/48)
	for i := per; i < len(p); i += per {
		s := step{p[i].Avg - p[i-per].Avg, float64(p[i].At - p[i-per].At)}
		steps = append(steps, s)
	}
	rates := make([]float64, len(steps))
	for i, s := range steps {
		rates[i] = s.v / s.ms
	}
	sortFloats(rates)
	// The outer tenth on both sides is left out, the rest is averaged.
	cut := max(1, len(rates)/10)
	rates = rates[cut : len(rates)-cut]
	for _, r := range rates {
		total += r
	}
	r := total / float64(len(rates)) // percent for each millisecond
	if r*day < 0.02 {
		return 0, false
	}
	return time.Duration((100-p[len(p)-1].Avg)/r) * time.Millisecond, true
}
