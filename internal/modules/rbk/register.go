// Package rbk is the module for runbooks and snippets (RBK). A snippet is a
// command with a name, an explanation and blanks. It is always shown
// completely before it runs, and what is filled in can never become a command
// of its own; see package form.
package rbk

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/aut"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/trm"
)

const (
	write  = "runbooks.write"
	run    = "runbooks.run"
	shell  = "terminal.use"
	manage = "people.manage" // releases buttons for people without a terminal

	most     = 2000
	versions = 50
	keepRuns = 90 * 24 * time.Hour
)

var steps = []string{`
CREATE TABLE rbk_snippets (
  id TEXT PRIMARY KEY, owner TEXT NOT NULL, visible TEXT NOT NULL, project TEXT NOT NULL, name TEXT NOT NULL, body TEXT NOT NULL,
  version INTEGER NOT NULL, changed_at TEXT NOT NULL, released TEXT NOT NULL DEFAULT '', origin TEXT NOT NULL DEFAULT '', removed_at TEXT NOT NULL DEFAULT ''
) STRICT, WITHOUT ROWID;
CREATE INDEX rbk_snippets_owner ON rbk_snippets(owner);
CREATE TABLE rbk_versions (
  snippet TEXT NOT NULL, version INTEGER NOT NULL, name TEXT NOT NULL, body TEXT NOT NULL, at TEXT NOT NULL, by TEXT NOT NULL, PRIMARY KEY (snippet, version)
) STRICT, WITHOUT ROWID;
CREATE TABLE rbk_secrets (snippet TEXT NOT NULL, blank TEXT NOT NULL, secret TEXT NOT NULL, PRIMARY KEY (snippet, blank)) STRICT, WITHOUT ROWID;
CREATE TABLE rbk_last (person TEXT NOT NULL, snippet TEXT NOT NULL, given TEXT NOT NULL, place TEXT NOT NULL, at TEXT NOT NULL, PRIMARY KEY (person, snippet)) STRICT, WITHOUT ROWID;
CREATE TABLE rbk_runs (
  id TEXT PRIMARY KEY, snippet TEXT NOT NULL, name TEXT NOT NULL, person TEXT NOT NULL, project TEXT NOT NULL, place TEXT NOT NULL, whither TEXT NOT NULL,
  at TEXT NOT NULL, state TEXT NOT NULL, code INTEGER NOT NULL DEFAULT 0, ms INTEGER NOT NULL DEFAULT 0
) STRICT, WITHOUT ROWID;
CREATE INDEX rbk_runs_person ON rbk_runs(person, snippet, at);
`}

// Module keeps the snippets.
type Module struct {
	k       *core.Kernel
	system  string // of this server, as in "ubuntu"
	label   string // as in "Ubuntu 24.04"
	mu      sync.Mutex
	changed chan struct{}
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	if err := errors.Join(k.Migrate("RBK", steps)); err != nil {
		return err
	}
	m := &Module{k: k, changed: make(chan struct{})}
	m.system, m.label = systemOf("/etc/os-release")

	core.Handle(k, core.Action{Name: "snippets.list", Feature: "RBK-02", Permission: run, Risk: core.View}, m.list)
	core.Handle(k, core.Action{Name: "snippets.get", Feature: "RBK-02", Permission: run, Risk: core.View}, m.get)
	core.Handle(k, core.Action{Name: "snippets.suggest", Feature: "RBK-01", Permission: write, Risk: core.View, Sensitive: true}, m.suggest)
	core.Handle(k, core.Action{Name: "snippets.save", Feature: "RBK-01", Permission: write}, m.save)
	core.Handle(k, core.Action{Name: "snippets.remove", Feature: "RBK-01", Permission: write}, m.remove)
	core.Handle(k, core.Action{Name: "snippets.return", Feature: "RBK-01", Permission: write}, m.giveBack)
	core.Handle(k, core.Action{Name: "snippets.versions", Feature: "RBK-01", Permission: write, Risk: core.View}, m.versions)
	core.Handle(k, core.Action{Name: "snippets.restore", Feature: "RBK-01", Permission: write}, m.restore)
	core.Handle(k, core.Action{Name: "snippets.release", Feature: "RBK-02", Permission: manage}, m.release)
	core.Handle(k, core.Action{Name: "snippets.fill", Feature: "RBK-02", Permission: run, Risk: core.View}, m.fill)
	core.Handle(k, core.Action{Name: "snippets.run", Feature: "RBK-02", Permission: run}, m.run)
	core.Handle(k, core.Action{Name: "snippets.runs", Feature: "RBK-02", Permission: run, Risk: core.View}, m.runs)
	core.Stream(k, core.Action{Name: "snippets.watch", Feature: "RBK-02", Permission: run, Risk: core.View}, m.watch)

	k.Provide("rbk.start", starts{m})
	k.Provide("aut.source.snippet", aut.Source(source{m}))
	k.Works(m.handsOver())
	k.OnStart(func(ctx context.Context) error {
		if s, ok := core.Use[*dsk.Search](k, "search"); ok {
			s.Add(dsk.Finder{Name: "RBK", Kinds: []string{"snippet"}, Permission: run, Find: m.find})
		}
		if t, ok := core.Use[*trm.Module](k, "trm"); ok {
			t.OnResult(m.ended)
		}
		// What ran when Core ended may have gone on. Nobody knows how it ended.
		if _, err := k.Records.Exec(ctx, `UPDATE rbk_runs SET state=? WHERE state=? AND place=?`, Unknown, Running, Background); err != nil {
			return err
		}
		k.Every(time.Hour, func(ctx context.Context) {
			_, _ = k.Records.Exec(ctx, `UPDATE rbk_runs SET state=? WHERE state=? AND at<?`, Unknown, Running, core.FormatTime(time.Now().Add(-7*24*time.Hour)))
			_, _ = k.Records.Exec(ctx, `DELETE FROM rbk_runs WHERE at<?`, core.FormatTime(time.Now().Add(-keepRuns)))
		})
		return nil
	})
	return nil
}

func systemOf(file string) (id, label string) {
	b, _ := os.ReadFile(file)
	v := map[string]string{}
	for l := range strings.Lines(string(b)) {
		if n, x, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
			v[n] = strings.Trim(x, `"'`)
		}
	}
	if v["ID"] == "" {
		return "unknown", ""
	}
	return v["ID"], strings.TrimSpace(v["NAME"] + " " + v["VERSION_ID"])
}

// tell wakes the lists that are open.
func (m *Module) tell() {
	m.mu.Lock()
	defer m.mu.Unlock()
	close(m.changed)
	m.changed = make(chan struct{})
}
