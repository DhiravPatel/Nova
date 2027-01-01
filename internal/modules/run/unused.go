package run

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/run"
)

// ItemsIn names what goes to the trash, as runtimes.unused has listed it.
type ItemsIn struct {
	Items []ItemIn `json:"items"`
}

type ItemIn struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

type TrashIn struct {
	ID string `json:"id,omitempty"`
}

// Discarded is the result. Space is only free once the trash is empty.
type Discarded struct {
	Items []run.Trashed `json:"items"`
	Size  int64         `json:"size"`  // in the trash
	Freed int64         `json:"freed"` // at once
}

// usage asks the worker of the person, with the projects of that account.
func (m *Module) usage(c *core.Ctx) (run.UsageOut, error) {
	in, err := m.owners(c, c.Person.Account)
	if err != nil {
		return run.UsageOut{}, err
	}
	return core.Call[run.UsageOut](c, c.Worker(), "run.usage", in)
}

func (m *Module) owners(ctx context.Context, account string) (run.UsageIn, error) {
	in := run.UsageIn{Projects: []run.Owner{}}
	ps, err := m.projects()
	if err != nil {
		return in, nil //nolint:nilerr // without the module there are no projects
	}
	l, err := ps.OfAccount(ctx, account)
	if err != nil {
		return in, err
	}
	chosen, err := m.chosenBy(ctx)
	if err != nil {
		return in, err
	}
	for _, p := range l {
		in.Projects = append(in.Projects, run.Owner{ID: p.ID, Name: p.Name, Dir: p.Dir, Use: chosen[p.ID]})
	}
	return in, nil
}

func (m *Module) unused(k *core.Kernel) {
	core.Handle(k, core.Action{Name: "runtimes.unused", Feature: "RUN-06", Permission: "runtimes.read", Risk: core.View, Timeout: time.Minute}, func(c *core.Ctx, _ struct{}) (run.UsageOut, error) {
		// Versions that were never looked at belong to somebody too.
		l, err := m.owners(c, c.Person.Account)
		if err != nil {
			return run.UsageOut{}, err
		}
		for _, p := range l.Projects {
			if p.Use == nil {
				if _, err := m.needsOf(c, Project{ID: p.ID, Name: p.Name, Dir: p.Dir, Account: c.Person.Account}); err != nil && c.Err() != nil {
					return run.UsageOut{}, err
				}
			}
		}
		return m.usage(c)
	})
	core.Handle(k, core.Action{Name: "runtimes.unused.remove", Feature: "RUN-06", Timeout: long}, func(c *core.Ctx, in ItemsIn) (Discarded, error) {
		out := Discarded{Items: []run.Trashed{}}
		if len(in.Items) == 0 || len(in.Items) > 200 {
			return out, fault.Invalid("items", "Choose what goes to the trash.")
		}
		u, err := m.usage(c)
		if err != nil {
			return out, err
		}
		// First all are looked at, so that a refusal leaves everything as it is.
		for _, x := range in.Items {
			i := slices.IndexFunc(u.Items, func(y run.Item) bool { return y.Kind == x.Kind && y.ID == x.ID })
			if i < 0 {
				return out, fault.NotFound()
			}
			if l := u.Items[i].Users; len(l) > 0 {
				return out, run.InUse(u.Items[i].Name, l[0])
			}
		}
		names := []string{}
		for _, x := range in.Items {
			t, err := m.discard(c, x)
			if err != nil {
				return out, err
			}
			names = append(names, t.Name)
			if t.Until == "" {
				out.Freed += t.Size
				continue
			}
			out.Items = append(out.Items, t)
			out.Size += t.Size
		}
		c.Note("versions", strings.Join(names, ", "))
		c.Note("size", out.Size+out.Freed)
		return out, nil
	})
	core.Handle(k, core.Action{Name: "runtimes.trash.return", Feature: "RUN-06"}, func(c *core.Ctx, in TrashIn) (run.Trashed, error) {
		if in.ID == "" {
			return run.Trashed{}, fault.Invalid("id", "Choose something from the trash.")
		}
		t, err := core.Call[run.Trashed](c, c.Worker(), "run.trash-return", run.TrashIn{ID: in.ID})
		if err != nil {
			return t, err
		}
		c.Note("versions", t.Name)
		if t.Kind == run.KindVersion {
			c.EmitFor("runtime.installed", VersionIn{t.Lang, t.Version}.Object(), core.Data{"language": t.Lang, "version": t.Version, "size": t.Size})
		}
		return t, nil
	})
	core.Handle(k, core.Action{Name: "runtimes.trash.empty", Feature: "RUN-06", Timeout: long}, func(c *core.Ctx, in TrashIn) (run.RemoveOut, error) {
		out, err := core.Call[run.RemoveOut](c, c.Worker(), "run.trash-empty", run.TrashIn{ID: in.ID})
		if err == nil {
			c.Note("size", out.Freed)
		}
		return out, err
	})
}

// discard moves one thing to the trash. The worker looks once more whether it
// is used, now with the programs that run at this moment.
func (m *Module) discard(c *core.Ctx, x ItemIn) (run.Trashed, error) {
	in, err := m.owners(c, c.Person.Account)
	if err != nil {
		return run.Trashed{}, err
	}
	t, err := core.Call[run.Trashed](c, c.Worker(), "run.discard", run.DiscardIn{UsageIn: in, Kind: x.Kind, ID: x.ID})
	if err != nil {
		return t, err
	}
	if t.Until != "" {
		_, err = m.k.Records.Exec(context.WithoutCancel(c), `INSERT INTO run_trash VALUES (?,?) ON CONFLICT DO UPDATE SET until=max(until, excluded.until)`, c.Person.Account, t.Until)
	}
	if t.Kind == run.KindVersion {
		c.EmitFor("runtime.removed", VersionIn{t.Lang, t.Version}.Object(), core.Data{"language": t.Lang, "version": t.Version, "size": t.Size})
	}
	return t, err
}

// sweep deletes what has been in the trash for a week, in the folders of all
// accounts that have put something there.
func (m *Module) sweep(c *core.Ctx) {
	rows, err := m.k.DB().QueryContext(c, `SELECT account, until FROM run_trash`)
	if err != nil {
		return
	}
	todo := map[string]string{}
	for rows.Next() {
		var a, u string
		if rows.Scan(&a, &u) == nil {
			todo[a] = u
		}
	}
	rows.Close()
	now := time.Now().UTC().Format(time.RFC3339)
	for a, until := range todo {
		if _, err := core.Call[run.RemoveOut](c, c.WorkerOf(a), "run.trash-empty", run.TrashIn{Old: true}); err != nil {
			m.k.Log.Info("the trash of versions could not be emptied", "account", a, "err", err)
			continue
		}
		if until <= now {
			_, _ = m.k.Records.Exec(c, `DELETE FROM run_trash WHERE account=? AND until=?`, a, until)
		}
	}
}
