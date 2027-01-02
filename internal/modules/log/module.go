// Package logs is the LOG module of Core. Every log line of NOVA passes
// through Follow or Tail in follow.go, which clean foreign text and hide
// secrets. There is no other way to a browser and no switch.
package logs

import (
	"context"
	"database/sql"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Module is what other modules may use: core.Use[*logs.Module](k, "log").
type Module struct {
	k      *core.Kernel
	hide   atomic.Pointer[redact.Redactor]
	mu     sync.Mutex
	stored *redact.Prints
	own    []scan.Own           // the own patterns, for the parts that search
	told   map[string]time.Time // source and kind -> last event

	hmu   sync.Mutex
	hunts map[string]*hunt // searches that run
	pasts map[string]pastTimes
	slots chan struct{}

	collecting sync.Mutex
	seen       atomic.Int64 // the last run of the collector, milliseconds
}

var steps = []string{`
CREATE TABLE log_pattern (id TEXT PRIMARY KEY, name TEXT NOT NULL UNIQUE, expr TEXT NOT NULL, at TEXT NOT NULL, person TEXT NOT NULL) STRICT;
`, `
CREATE TABLE log_meta (key TEXT PRIMARY KEY, zone TEXT NOT NULL, format TEXT NOT NULL, own TEXT NOT NULL, kept INTEGER NOT NULL, seen TEXT NOT NULL) STRICT;
CREATE TABLE log_added (id TEXT PRIMARY KEY, path TEXT NOT NULL, name TEXT NOT NULL, project TEXT NOT NULL, helper INTEGER NOT NULL, age INTEGER NOT NULL, account TEXT NOT NULL,
  at TEXT NOT NULL, person TEXT NOT NULL, removed_at TEXT NOT NULL) STRICT;
CREATE UNIQUE INDEX log_added_path ON log_added (path) WHERE removed_at = '';
CREATE TABLE log_group (id TEXT PRIMARY KEY, project TEXT NOT NULL, key TEXT NOT NULL, title TEXT NOT NULL, level TEXT NOT NULL, spot TEXT NOT NULL, source TEXT NOT NULL, source_name TEXT NOT NULL,
  state TEXT NOT NULL, first_at TEXT NOT NULL, last_at TEXT NOT NULL, count INTEGER NOT NULL, release TEXT NOT NULL, solved_at TEXT NOT NULL, returned INTEGER NOT NULL, split INTEGER NOT NULL,
  changed_by TEXT NOT NULL, changed_at TEXT NOT NULL) STRICT;
CREATE INDEX log_group_project ON log_group (project, last_at);
CREATE TABLE log_tell (person TEXT PRIMARY KEY, new INTEGER NOT NULL, returned INTEGER NOT NULL, many INTEGER NOT NULL) STRICT;
CREATE TABLE log_view (id TEXT PRIMARY KEY, project TEXT NOT NULL, owner TEXT NOT NULL, owner_name TEXT NOT NULL, home INTEGER NOT NULL, version INTEGER NOT NULL, used_at TEXT NOT NULL, removed_at TEXT NOT NULL) STRICT;
CREATE TABLE log_view_version (view TEXT NOT NULL REFERENCES log_view (id) ON DELETE CASCADE, version INTEGER NOT NULL, spec TEXT NOT NULL, at TEXT NOT NULL, person TEXT NOT NULL, PRIMARY KEY (view, version)) STRICT, WITHOUT ROWID;
`}

var volatileSteps = []string{`
CREATE TABLE log_find (source TEXT NOT NULL, kind TEXT NOT NULL, object TEXT NOT NULL, first_at TEXT NOT NULL, last_at TEXT NOT NULL, PRIMARY KEY (source, kind)) STRICT;
`, `
CREATE TABLE log_mark (key TEXT PRIMARY KEY, mark TEXT NOT NULL, at TEXT NOT NULL) STRICT;
CREATE TABLE log_sample (grp TEXT NOT NULL, n INTEGER NOT NULL, at TEXT NOT NULL, source TEXT NOT NULL, pos TEXT NOT NULL, text TEXT NOT NULL, PRIMARY KEY (grp, n)) STRICT, WITHOUT ROWID;
CREATE TABLE log_hour (grp TEXT NOT NULL, hour TEXT NOT NULL, count INTEGER NOT NULL, PRIMARY KEY (grp, hour)) STRICT, WITHOUT ROWID;
CREATE TABLE log_flow (key TEXT NOT NULL, hour TEXT NOT NULL, bytes INTEGER NOT NULL, entries INTEGER NOT NULL, PRIMARY KEY (key, hour)) STRICT, WITHOUT ROWID;
CREATE TABLE log_flood (key TEXT PRIMARY KEY, at TEXT NOT NULL) STRICT;
`}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	m := &Module{k: k, told: map[string]time.Time{}, hunts: map[string]*hunt{}, pasts: map[string]pastTimes{}, slots: make(chan struct{}, atOnce)}
	m.hide.Store(redact.New(nil))
	if err := k.Migrate("LOG", steps); err != nil {
		return err
	}
	if err := k.MigrateVolatile("LOG", volatileSteps); err != nil {
		return err
	}
	k.EventsNeed("LOG", "logs.read")
	for _, d := range []core.SettingDef{
		{Key: setKeep, Kind: core.Int, Default: 14, Min: 1, Max: 400, Unit: "days", Permission: "logs.manage"},
		{Key: setSize, Kind: core.Int, Default: 1024, Min: 10, Max: 102_400, Unit: "MB", Permission: "logs.manage"},
	} {
		if err := k.Setting(d); err != nil {
			return err
		}
	}
	k.Provide("log", m)
	k.Locate("log-source", func(ctx context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
		a, err := m.addedOne(ctx, o.ID)
		if err != nil {
			return nil, false
		}
		return []core.Object{a.place()}, true
	})
	k.OnStart(func(ctx context.Context) error {
		if err := m.reload(ctx); err != nil {
			return err
		}
		k.Every(time.Minute, m.collect)
		k.Every(6*time.Hour, m.tidy)
		k.Every(6*time.Hour, func(ctx context.Context) {
			_, _ = k.Volatile.Exec(ctx, `DELETE FROM log_find WHERE last_at < ?`, core.FormatTime(time.Now().Add(-30*24*time.Hour)))
		})
		return nil
	})

	look := core.Action{Name: "logs.sources", Feature: "LOG-02", Risk: core.View}
	core.Handle(k, look, m.sources)
	core.Stream(k, core.Action{Name: "logs.follow", Feature: "LOG-02"}, m.follow)
	m.register()
	manage := func(name string, r core.Risk) core.Action {
		return core.Action{Name: name, Feature: "LOG-10", Risk: r}
	}
	core.Handle(k, manage("logs.hiding", core.View), m.hiding)
	core.Handle(k, manage("logs.hiding.test", core.View), m.test)
	core.Handle(k, manage("logs.hiding.add", core.Change), m.add)
	core.Handle(k, manage("logs.hiding.remove", core.Change), m.remove)
	return nil
}

// Hide returns the present rules, for other text that leaves the server.
func (m *Module) Hide() *redact.Redactor { return m.hide.Load() }

// Stored replaces the fingerprints of the secret store (SCR). nil removes
// them.
func (m *Module) Stored(ctx context.Context, p *redact.Prints) error {
	m.mu.Lock()
	m.stored = p
	m.mu.Unlock()
	return m.reload(ctx)
}

func (m *Module) reload(ctx context.Context) error {
	l, err := m.patterns(ctx)
	if err != nil {
		return err
	}
	var own []redact.Pattern
	var texts []scan.Own
	for _, p := range l {
		if x, err := compile(p.Expr); err == nil {
			own = append(own, redact.Pattern{Name: p.Name, Expr: x})
			texts = append(texts, scan.Own{Name: p.Name, Expr: p.Expr})
		} else {
			m.k.Log.Error("own pattern cannot be read", "name", p.Name, "err", err)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.own = texts
	var prints []redact.Prints
	if m.stored != nil {
		prints = append(prints, *m.stored)
	}
	m.hide.Store(redact.New(own, prints...))
	return nil
}

// ---- Sources ---------------------------------------------------------------

type sourcesOut struct {
	Sources []logapi.Source `json:"sources"`
	// Missing says why the logs of the system are not in the list.
	Missing *fault.Fault `json:"missing,omitempty"`
}

func (m *Module) sources(c *core.Ctx, _ struct{}) (sourcesOut, error) {
	l, err := core.Call[[]logapi.Source](c, c.Helper(), logapi.OpSources, struct{}{})
	if err != nil {
		return sourcesOut{Sources: []logapi.Source{}, Missing: fault.From(err)}, nil
	}
	if !c.MayAll("logs.read") {
		l = slices.DeleteFunc(l, func(s logapi.Source) bool {
			return s.Kind != logapi.Service || !c.May("logs.read", core.Object{Kind: "service", ID: s.Name})
		})
	}
	return sourcesOut{Sources: append([]logapi.Source{}, l...)}, nil
}

type followIn struct {
	Kind string      `json:"kind"` // service, kernel, file, path
	Name string      `json:"name"`
	Path safefs.Name `json:"path"`
	Ask
}

func (m *Module) follow(c *core.Ctx, in followIn, s *rpc.Stream) error {
	src := Source{Object: core.Object{Kind: "log", ID: in.Kind + ":" + in.Name, Name: in.Name}, Name: in.Name}
	switch in.Kind {
	case "path": // the account of the person decides whether it can be read
		src.Object = core.Object{Kind: "file", ID: in.Path.Wire(), Name: in.Path.Base().Display()}
		if !c.Can("files.read") {
			return fault.Forbidden("files.read")
		}
		if !c.While("files.read", src.Object) || !c.While("logs.read", src.Object) {
			return fault.NotFound()
		}
		src.Name, src.Bytes = src.Object.Name, true
		src.Open = func(p logapi.Place) (*rpc.Call, error) {
			return core.Open(c, c.Worker(), logapi.OpFollow, logapi.FileIn{Path: in.Path, Place: p})
		}
	case logapi.Service, logapi.Kernel, logapi.File:
		if in.Kind == logapi.Service {
			src.Object = core.Object{Kind: "service", ID: in.Name, Name: in.Name}
		}
		if !c.While("logs.read", src.Object) {
			return fault.NotFound()
		}
		src.Bytes = in.Kind == logapi.File
		src.Open = func(p logapi.Place) (*rpc.Call, error) {
			return core.Open(c, c.Helper(), logapi.OpFollow, logapi.FollowIn{Kind: in.Kind, Name: in.Name, Place: p})
		}
	default:
		return fault.Invalid("kind", "Choose one of the listed logs.")
	}
	return m.Follow(c, s, in.Ask, []Source{src})
}

// ---- Own patterns (LOG-10) -------------------------------------------------

type Pattern struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Expr string `json:"expr"`
	At   string `json:"at"`
	By   string `json:"by"`
}

func (m *Module) patterns(ctx context.Context) ([]Pattern, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id,name,expr,at,person FROM log_pattern ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Pattern{}
	for rows.Next() {
		var p Pattern
		if err := rows.Scan(&p.ID, &p.Name, &p.Expr, &p.At, &p.By); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type find struct {
	Source  string `json:"source"`
	Kind    string `json:"kind"`
	FirstAt string `json:"firstAt"`
	LastAt  string `json:"lastAt"`
}

type hidingOut struct {
	Patterns []Pattern `json:"patterns"`
	Finds    []find    `json:"finds"`
}

func (m *Module) hiding(c *core.Ctx, _ struct{}) (out hidingOut, err error) {
	if out.Patterns, err = m.patterns(c); err != nil {
		return out, err
	}
	out.Finds = []find{}
	rows, err := m.k.Volatile.Read().QueryContext(c, `SELECT object,kind,first_at,last_at FROM log_find ORDER BY last_at DESC LIMIT 200`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var f find
		if err := rows.Scan(&f.Source, &f.Kind, &f.FirstAt, &f.LastAt); err != nil {
			return out, err
		}
		out.Finds = append(out.Finds, f)
	}
	return out, rows.Err()
}

const (
	maxPatterns = 50
	tooMuch     = 0.2 // LOG-10-E1
	sampleLines = 1000
)

func compile(expr string) (*regexp.Regexp, error) {
	if n := utf8.RuneCountInString(expr); n < 3 || n > 500 {
		return nil, fault.Invalid("expr", "Enter a pattern of 3 to 500 characters.")
	}
	x, err := regexp.Compile(expr)
	if err != nil {
		return nil, fault.Invalid("expr", "This pattern cannot be read.").WithDetail(err.Error())
	}
	if x.MatchString("") {
		return nil, fault.Invalid("expr", "This pattern also fits where nothing stands. Name at least one character that must be there.")
	}
	return x, nil
}

type testIn struct {
	Expr string `json:"expr"`
}

type testOut struct {
	Lines  int     `json:"lines"` // looked at
	Hidden int     `json:"hidden"`
	Share  float64 `json:"share"`
	// Own is false if this server has no lines yet and examples were used.
	Own      bool     `json:"own"`
	Examples []string `json:"examples"` // already hidden
	Allowed  bool     `json:"allowed"`
}

func (m *Module) test(c *core.Ctx, in testIn) (testOut, error) {
	x, err := compile(in.Expr)
	if err != nil {
		return testOut{}, err
	}
	return m.measure(c, x), nil
}

// ordinary lines, for a server whose journal cannot be read.
var ordinary = []string{
	"Started nginx.service - A high performance web server.", "10.0.0.5 - - [27/Dec/2026:10:00:00 +0000] \"GET /products?id=5 HTTP/1.1\" 200 5123", "Accepted publickey for bob from 10.0.0.5 port 50022 ssh2",
	"level=info msg=\"request finished\" path=/api/orders status=200 duration=12ms", "checkpoint complete: wrote 42 buffers (0.3%)", "pam_unix(cron:session): session opened for user root(uid=0)", "ERROR could not connect to 127.0.0.1:5432",
	"Connection closed by 10.0.0.7 port 22 [preauth]", "Finished logrotate.service - Rotate log files.", "worker 3 is ready after 1.2 seconds",
}

func (m *Module) measure(c *core.Ctx, x *regexp.Regexp) testOut {
	lines, own := ordinary, false
	src := Source{Open: func(p logapi.Place) (*rpc.Call, error) {
		return core.Open(c, c.Helper(), logapi.OpFollow, logapi.FollowIn{Kind: logapi.Kernel, Place: p})
	}}
	var real []string
	for _, unit := range []string{"", "ssh.service", "sshd.service", "systemd-logind.service", "cron.service", "docker.service", "nginx.service"} {
		if unit != "" {
			src.Open = func(p logapi.Place) (*rpc.Call, error) {
				return core.Open(c, c.Helper(), logapi.OpFollow, logapi.FollowIn{Kind: logapi.Service, Name: unit, Place: p})
			}
		}
		l, err := m.Tail(c, src, logapi.Place{Lines: sampleLines / 5, Limit: sampleLines / 5})
		if err != nil {
			continue
		}
		for _, e := range l {
			real = append(real, e.Text)
		}
	}
	if len(real) >= 100 {
		lines, own = real, true
	}
	out := testOut{Lines: len(lines), Own: own, Examples: []string{}}
	mark := redact.New([]redact.Pattern{{Name: "own", Expr: x}})
	for _, l := range lines {
		if !x.MatchString(l) {
			continue
		}
		if out.Hidden++; len(out.Examples) < 5 {
			s := mark.Text(l)
			if len(s) > 300 {
				s = strings.ToValidUTF8(s[:300], "") + "…"
			}
			out.Examples = append(out.Examples, s)
		}
	}
	out.Share = float64(out.Hidden) / float64(max(1, len(lines)))
	out.Allowed = out.Share <= tooMuch
	return out
}

type addIn struct {
	Name string `json:"name"`
	Expr string `json:"expr"`
}

func (i addIn) Object() core.Object { return core.Object{Kind: "pattern", Name: i.Name} }

var patternName = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._-]{1,39}$`)

func (m *Module) add(c *core.Ctx, in addIn) (Pattern, error) {
	in.Name = strings.TrimSpace(in.Name)
	if !patternName.MatchString(in.Name) {
		return Pattern{}, fault.Invalid("name", "Enter a name of 2 to 40 letters, digits, spaces or dashes.")
	}
	x, err := compile(in.Expr)
	if err != nil {
		return Pattern{}, err
	}
	have, err := m.patterns(c)
	if err != nil {
		return Pattern{}, err
	}
	if len(have) >= maxPatterns {
		return Pattern{}, fault.New(409, "LOG-TOO-MANY", "There are already 50 own patterns.", "Remove one that is no longer needed.")
	}
	if slices.ContainsFunc(have, func(p Pattern) bool { return strings.EqualFold(p.Name, in.Name) }) {
		return Pattern{}, fault.Invalid("name", "A pattern with this name exists already.")
	}
	if t := m.measure(c, x); !t.Allowed {
		f := fault.Spec("LOG-10-E1").With("field", "expr").With("share", t.Share)
		f.Message = "This pattern would hide " + percent(t.Share) + " percent of all lines."
		f.Next = "It was not added. Describe the secret more exactly."
		return Pattern{}, f
	}
	p := Pattern{ID: core.NewID(), Name: in.Name, Expr: in.Expr, At: core.Now(), By: c.Person.Name}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO log_pattern VALUES (?,?,?,?,?)`, p.ID, p.Name, p.Expr, p.At, p.By)
		return err
	})
	if err != nil {
		return Pattern{}, err
	}
	c.Note("pattern", p.Name)
	return p, m.reload(c)
}

type removeIn struct {
	ID string `json:"id"`
}

func (m *Module) remove(c *core.Ctx, in removeIn) (Pattern, error) {
	l, err := m.patterns(c)
	if err != nil {
		return Pattern{}, err
	}
	i := slices.IndexFunc(l, func(p Pattern) bool { return p.ID == in.ID })
	if i < 0 {
		return Pattern{}, fault.NotFound()
	}
	c.Note("pattern", l[i].Name)
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM log_pattern WHERE id=?`, in.ID)
		return err
	})
	if err != nil {
		return Pattern{}, err
	}
	return l[i], m.reload(c)
}
