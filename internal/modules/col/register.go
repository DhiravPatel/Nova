// Package col is the module for working together (COL): who is here, comments,
// the activity, shared shells and outside helpers.
//
// Everything here tells people about people, so one rule stands above the
// others: nobody learns through it that something exists which they may not
// see. Who reads is decided anew for every answer and every message of a
// stream, with the rights of that moment.
package col

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

const (
	setPresence = "col.show-presence"
	setLongest  = "col.longest-shared-shell"
	setHelpers  = "col.outside-helpers"

	comment = "collab.comment"
)

var steps = []string{`
CREATE TABLE col_person (person TEXT PRIMARY KEY, state TEXT NOT NULL, weekly INTEGER NOT NULL) STRICT, WITHOUT ROWID;
CREATE TABLE col_comment (
  id TEXT PRIMARY KEY, kind TEXT NOT NULL, object TEXT NOT NULL, name TEXT NOT NULL, project TEXT NOT NULL,
  line INTEGER NOT NULL, anchor TEXT NOT NULL, body TEXT NOT NULL, person TEXT NOT NULL, by_name TEXT NOT NULL, at TEXT NOT NULL,
  edited_at TEXT NOT NULL DEFAULT '', done_by TEXT NOT NULL DEFAULT '', done_at TEXT NOT NULL DEFAULT ''
) STRICT, WITHOUT ROWID;
CREATE INDEX col_comment_object ON col_comment(kind, object, at);
CREATE INDEX col_comment_project ON col_comment(project, at);
CREATE TABLE col_mention (comment TEXT NOT NULL REFERENCES col_comment(id) ON DELETE CASCADE, person TEXT NOT NULL, name TEXT NOT NULL, PRIMARY KEY (comment, person)) STRICT, WITHOUT ROWID;
CREATE TABLE col_activity (
  event INTEGER PRIMARY KEY, at TEXT NOT NULL, name TEXT NOT NULL, kind TEXT NOT NULL, object TEXT NOT NULL, label TEXT NOT NULL,
  project TEXT NOT NULL, by_name TEXT NOT NULL, detail TEXT NOT NULL
) STRICT;
CREATE INDEX col_activity_at ON col_activity(at);
CREATE TABLE col_helper (
  id TEXT PRIMARY KEY, invitation TEXT NOT NULL, person TEXT NOT NULL, name TEXT NOT NULL, project TEXT NOT NULL, project_name TEXT NOT NULL,
  may TEXT NOT NULL, host TEXT NOT NULL, host_name TEXT NOT NULL,
  created_at TEXT NOT NULL, until TEXT NOT NULL, joined_at TEXT NOT NULL, ended_at TEXT NOT NULL, ended_by TEXT NOT NULL, report TEXT NOT NULL
) STRICT, WITHOUT ROWID;
`}

// Module is the module for working together.
type Module struct {
	k   *core.Kernel
	now func() time.Time

	mu    sync.Mutex
	here  map[string]*spot // open places by session and window
	ears  map[chan struct{}]bool
	rate  map[string][]time.Time
	jobs  []core.JobInfo
	jobAt time.Time

	shares    map[string]*share
	shareEars map[chan struct{}]bool
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	m := &Module{k: k, now: time.Now, here: map[string]*spot{}, ears: map[chan struct{}]bool{}, rate: map[string][]time.Time{}, shares: map[string]*share{}, shareEars: map[chan struct{}]bool{}}
	if err := errors.Join(
		k.Migrate("COL", steps),
		k.Setting(core.SettingDef{Key: setPresence, Kind: core.Bool, Default: true}),
		k.Setting(core.SettingDef{Key: setLongest, Kind: core.Int, Default: 480, Min: 15, Max: 1440, Unit: "min"}),
		k.Setting(core.SettingDef{Key: setHelpers, Kind: core.Bool, Default: true}),
	); err != nil {
		return err
	}
	k.Provide("col", m)
	k.EventsNeed("COL", comment)
	m.registerPresence()
	m.registerComments()
	m.registerActivity()
	m.registerShares()
	m.registerHelpers()
	return nil
}

// places are the objects that can carry a comment or show a person. All of
// them have a locator, so what the browser says about them is never believed.
var placeable = map[string]bool{"project": true, "app": true, "container": true, "database": true, "service": true, "schedule": true, "file": true, "alert": true, "address": true, "secret": true}

// locate returns the object as the server knows it, at a place that the person
// may see. Unknown and hidden ones give the same answer.
func (m *Module) locate(ctx context.Context, p *core.Person, kind, id string) (core.Object, error) {
	if !placeable[kind] || id == "" || len(id) > 4096 || p == nil {
		return core.Object{}, fault.NotFound()
	}
	l, ok := m.k.Places(ctx, p, core.Object{Kind: kind, ID: id})
	if !ok {
		return core.Object{}, fault.NotFound()
	}
	for _, o := range l {
		if m.k.Visible(p, o) {
			o.Env = ""
			if o.Name == "" {
				o.Name = o.ID
			}
			return o, nil
		}
	}
	return core.Object{}, fault.NotFound()
}

// clean takes out of a text of people what a screen could take for something
// else: control characters, and signs that turn the direction of the writing.
func clean(s string) string {
	s = strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\r\n", "\n")
	return strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) || r >= 0x202A && r <= 0x202E || r >= 0x2066 && r <= 0x2069 || r == 0x200E || r == 0x200F || r == 0x061C || r == 0xFEFF || r >= 0xE0000 && r <= 0xE007F {
			return -1
		}
		return r
	}, s))
}

// often refuses floods: at most n in the time d for one person.
func (m *Module) often(key string, n int, d time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	l := m.rate[key][:0:0]
	for _, t := range m.rate[key] {
		if now.Sub(t) < d {
			l = append(l, t)
		}
	}
	if len(l) >= n {
		m.rate[key] = l
		return fault.New(429, "COL-TOO-MANY", "That was a lot in a short time.", "Wait a minute, then go on.")
	}
	m.rate[key] = append(l, now)
	return nil
}

func length(s string) int { return utf8.RuneCountInString(s) }

func (m *Module) desk() (*dsk.Desk, bool) { return core.Use[*dsk.Desk](m.k, "desk") }

func (m *Module) tell(ctx context.Context, person string, n dsk.Note) {
	if d, ok := m.desk(); ok {
		n.Module = "COL"
		if err := d.Tell(context.WithoutCancel(ctx), person, n); err != nil {
			m.k.Log.Warn("a message about working together was not told", "err", err)
		}
	}
}

// projects are all projects, for asking what two people have in common.
func (m *Module) projects() []core.Object {
	if w, ok := core.Use[interface{ All() []core.Object }](m.k, "prj.where"); ok {
		return w.All()
	}
	return nil
}

// knows tells whether one person may learn about another: both work on a
// project, or the one manages people.
func (m *Module) knows(one, other *core.Person) bool {
	if one == nil || other == nil {
		return false
	}
	if one.ID == other.ID || m.k.Everywhere(one, "people.manage") {
		return true
	}
	for _, p := range m.projects() {
		if m.k.Decide(one, comment, p).Allowed && m.k.Visible(other, p) {
			return true
		}
	}
	return false
}
