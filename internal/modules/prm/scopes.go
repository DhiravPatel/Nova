package prm

import (
	"context"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const mostScopes = 100

// scopes lists what a right can be limited to. Only people who manage people
// for the whole server get here.
func (m *Module) scopes(c *core.Ctx, in ScopesIn) ([]ScopeOut, error) {
	out := []ScopeOut{}
	fit := func(name string) bool {
		return len(out) < mostScopes && strings.Contains(strings.ToLower(name), strings.ToLower(strings.TrimSpace(in.Search)))
	}
	names := map[string]string{}
	for _, p := range m.projects() {
		names[p.ID] = p.Name
	}
	switch in.Kind {
	case core.ScopeEverything:
		return []ScopeOut{{Scope: core.Scope{Kind: in.Kind}, Includes: []Count{}}}, nil
	case core.ScopeProject:
		for _, p := range m.projects() {
			if fit(p.Name) {
				out = append(out, ScopeOut{Scope: core.Scope{Kind: in.Kind, ID: p.ID, Name: p.Name}, Includes: m.includes(c, p.ID)})
			}
		}
	case core.ScopeEnvironment:
		for _, a := range m.k.Listed(c, "app") {
			if fit(a.Name + " " + a.Env) {
				out = append(out, ScopeOut{Scope: core.Scope{Kind: in.Kind, ID: a.ID, Env: a.Env, Name: a.Name}, Includes: []Count{}, ProjectName: names[a.Project]})
			}
		}
	case core.ScopeFolder:
		// A folder is typed or chosen in the file dialog. The projects are the
		// ones that are meant most often.
		if p := strings.TrimSpace(in.Search); strings.HasPrefix(p, "/") {
			if s, err := m.scope(c, core.Scope{Kind: in.Kind, ID: p}, false); err == nil {
				out = append(out, ScopeOut{Scope: s, Includes: []Count{}})
			}
		}
		if w, ok := core.Use[interface{ Folder(string) string }](m.k, "prj.where"); ok {
			for _, p := range m.projects() {
				if d := w.Folder(p.ID); d != "" && fit(d) && !slices.ContainsFunc(out, func(x ScopeOut) bool { return x.Scope.ID == d }) {
					out = append(out, ScopeOut{Scope: core.Scope{Kind: in.Kind, ID: d, Name: safefs.Name(d).Display()}, Includes: []Count{}, ProjectName: p.Name})
				}
			}
		}
	case core.ScopeContainer, core.ScopeDatabase, core.ScopeService:
		l := m.k.Listed(c, in.Kind)
		slices.SortFunc(l, func(a, b core.Object) int { return strings.Compare(a.Name+a.ID, b.Name+b.ID) })
		for _, o := range l {
			if fit(o.Name) {
				out = append(out, ScopeOut{Scope: core.Scope{Kind: in.Kind, ID: o.ID, Name: o.Name}, Includes: []Count{}, ProjectName: names[o.Project]})
			}
		}
	default:
		return nil, fault.Invalid("kind", "Choose what the right is limited to.")
	}
	return out, nil
}

// includes counts what belongs to a project and so comes with it.
func (m *Module) includes(ctx context.Context, project string) []Count {
	out := []Count{}
	for _, k := range []struct{ kind, shown string }{{"app", "application"}, {"container", "container"}, {"database", "database"}, {"address", "domain"}, {"secret", "secret"}, {"service", "service"}} {
		ids := map[string]bool{}
		for _, o := range m.k.Listed(ctx, k.kind) {
			if o.Project == project {
				ids[o.ID] = true
			}
		}
		if len(ids) > 0 {
			out = append(out, Count{k.shown, len(ids)})
		}
	}
	return out
}
