package sec

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	"github.com/nova-desktop/nova/internal/modules/run"
)

// Checks about what other modules know (SEC-01): updates, people, repositories,
// backups, runtimes, containers and NOVA itself. A module that is not there
// has nothing to check.

const stateNotices = "nova-notices"

type backups interface {
	Last(ctx context.Context, project string) (last, test string, covered bool, err error)
}

type repositories interface {
	OpenFinds(ctx context.Context) (map[string]int, error)
}

type engines interface {
	Violations() (names []string, sure bool)
}

func (m *Module) otherChecks() {
	add := func(name string, fn func(c *core.Ctx, say func(check, severity, section string, o core.Object, d core.Data)) error) {
		m.AddCheck(Check{Name: name, Feature: "SEC-01", Run: func(c *core.Ctx) (out []Finding, err error) {
			err = fn(c, func(check, severity, section string, o core.Object, d core.Data) {
				out = append(out, Finding{Check: check, Severity: severity, Object: o, Section: section, Data: d})
			})
			return out, err
		}})
	}
	type sayer = func(check, severity, section string, o core.Object, d core.Data)
	updates := core.Object{Kind: "packages", ID: "updates", Name: "Updates"}

	add("updates", func(c *core.Ctx, say sayer) error {
		st, err := core.Call[pkgapi.Look](c, c.Helper(), pkgapi.OpLook, pkgapi.LookIn{What: pkgapi.LookState})
		if err != nil {
			return err
		}
		if st.State == nil {
			return fault.Unavailable("The package manager")
		}
		if t := st.State.ListsAt; t.IsZero() || m.now().Sub(t) > weakOld {
			at := ""
			if !t.IsZero() {
				at = core.FormatTime(t)
			}
			say("update-lists-old", Medium, "packages", updates, core.Data{"at": at})
		}
		if !st.State.Auto.On {
			say("updates-by-hand", Low, "packages", updates, core.Data{})
		}
		ups, err := core.Call[pkgapi.Look](c, c.Helper(), pkgapi.OpLook, pkgapi.LookIn{What: pkgapi.LookUpdates})
		if err != nil {
			return err
		}
		for _, u := range ups.Updates {
			if u.Kind == pkgapi.Security && u.Waits == "held" {
				say("update-held", Medium, "packages", core.Object{Kind: "package", ID: u.Name, Name: u.Name}, core.Data{"from": u.From, "to": u.To})
			}
		}
		return nil
	})
	add("people", func(c *core.Ctx, say sayer) error {
		p, ok := core.Use[people](m.k, "iam")
		if !ok {
			return nil
		}
		l, err := p.People(c)
		if err != nil {
			return err
		}
		for _, x := range l {
			// Who may do everything and needs only a password.
			if x.State == "active" && !x.Strong && slices.ContainsFunc(x.Roles, func(r string) bool { return r == "Owner" || r == "Administrator" }) {
				say("person-weak-sign-in", High, "people", core.Object{Kind: "person", ID: x.ID, Name: x.Name}, core.Data{})
			}
		}
		return nil
	})
	add("repositories", func(c *core.Ctx, say sayer) error {
		g, ok := core.Use[repositories](m.k, "git")
		if !ok {
			return nil
		}
		l, err := g.OpenFinds(c)
		if err != nil {
			return err
		}
		for _, o := range m.projectList() {
			if n := l[o.ID]; n > 0 {
				say("secret-in-repository", High, "git", core.Object{Kind: "project", ID: o.ID, Name: o.Name}, core.Data{"count": n})
			}
		}
		return nil
	})
	add("backups", func(c *core.Ctx, say sayer) error {
		b, ok := core.Use[backups](m.k, "backups")
		if !ok {
			return nil
		}
		for _, o := range m.projectList() {
			last, _, covered, err := b.Last(c, o.ID)
			if err != nil {
				return err
			}
			p := core.Object{Kind: "project", ID: o.ID, Name: o.Name}
			switch {
			case !covered:
				say("project-without-backup", Medium, "backups", p, core.Data{})
			case last == "" || m.now().Sub(core.ParseTime(last)) > 8*24*time.Hour:
				say("backup-old", Medium, "backups", p, core.Data{"last": last})
			}
		}
		return nil
	})
	add("runtimes", func(c *core.Ctx, say sayer) error {
		s, ok := core.Use[run.Supports](m.k, "run.support")
		if !ok {
			return nil
		}
		for _, o := range m.projectList() {
			l, err := s.EndingOf(c, o.ID)
			if err != nil {
				return err
			}
			for _, e := range l {
				check, how := "runtime-over", Medium
				switch e.Stage {
				case "over":
				case "month":
					check, how = "runtime-soon-over", Low
				default:
					continue
				}
				say(check, how, "runtimes", core.Object{Kind: "project", ID: o.ID + ":" + e.Lang, Name: o.Name}, core.Data{"project": o.ID, "language": e.Name, "version": e.Version, "end": e.End})
			}
		}
		return nil
	})
	add("containers", func(_ *core.Ctx, say sayer) error {
		e, ok := core.Use[engines](m.k, "ctr")
		if !ok {
			return nil
		}
		l, sure := e.Violations()
		if !sure {
			return fault.New(503, "SEC-ENGINE-SILENT", "The container engine does not answer.", "Look at the containers.")
		}
		for _, n := range l {
			say("container-risky", Medium, "containers", core.Object{Kind: "container", ID: n, Name: n}, core.Data{})
		}
		return nil
	})
	add("nova", func(c *core.Ctx, say sayer) error {
		for id, name := range m.notices(c) {
			say("nova-hole", Critical, "nova", core.Object{Kind: "notice", ID: id, Name: name}, core.Data{})
		}
		return nil
	})
	// Dangerous holes of NOVA itself (UPD-04).
	m.k.On("nova.security-notice", func(ctx context.Context, e core.Event) {
		l := m.notices(ctx)
		if yes, ok := e.Data["concerned"].(bool); ok && yes {
			l[e.Object.ID] = e.Object.Name
		} else {
			delete(l, e.Object.ID)
		}
		b, _ := json.Marshal(l)
		if err := m.setState(ctx, stateNotices, m.k.Version+"\n"+string(b)); err != nil {
			m.k.Log.Warn("a notice about NOVA was not noted", "err", err)
		}
	})
}

// notices of the running version: another one may have the correction.
func (m *Module) notices(ctx context.Context) map[string]string {
	version, text, _ := strings.Cut(m.state(ctx, stateNotices), "\n")
	out := map[string]string{}
	if version == m.k.Version {
		_ = json.Unmarshal([]byte(text), &out)
	}
	return out
}

func (m *Module) projectList() []core.Object {
	if p, ok := core.Use[whereabouts](m.k, "prj.where"); ok {
		return p.All()
	}
	return nil
}
