package ctr

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Removing containers (CTR-11). Volumes stay unless each is named. The
// settings stay for 30 days, without values that look like secrets.

const (
	removedLife = 30 * 24 * time.Hour
	maxRemove   = 100
)

// leads is what the module for domains says about names.
type leads interface {
	NamesOf(project, part string) []string
}

type HoldsOut struct {
	api.HoldsOut
	// Addresses lead to the project of this container.
	Addresses []string `json:"addresses"`
	// Kept are earlier containers that go as well.
	Kept int `json:"kept"`
}

func (m *Module) holds(c *core.Ctx, in api.Ref) (out HoldsOut, err error) {
	r, err := m.rowFor(c, in)
	if err != nil {
		return out, err
	}
	out.Addresses = []string{}
	if out.HoldsOut, err = core.Call[api.HoldsOut](c, c.Broker(), api.OpHolds, in); err != nil {
		return out, err
	}
	// Names of containers that the person may not see stay hidden.
	for i := range out.Volumes {
		out.Volumes[i].Users = m.seen(c, r.Engine, out.Volumes[i].Users)
	}
	out.Sharing = m.seen(c, r.Engine, out.Sharing)
	if d, ok := core.Use[leads](m.k, "dom.names"); ok {
		if p := m.place(&r).Project; p != "" && c.MayIn("domains.read", p) {
			out.Addresses = append(out.Addresses, d.NamesOf(p, r.Service)...)
		}
	}
	l, err := m.trials(c, `WHERE now_id=?`, r.ID)
	out.Kept = len(l)
	return out, err
}

func (m *Module) seen(c *core.Ctx, engine string, names []string) []string {
	out := make([]string, 0, len(names))
	if c.MayAll("containers.read") {
		return append(out, names...)
	}
	for _, n := range names {
		shown := "…"
		m.every(func(r *Row) {
			if r.Engine == engine && r.Name == n && m.may(c, "containers.read", r) {
				shown = n
			}
		})
		out = append(out, shown)
	}
	return out
}

// RemoveIn names up to 100 containers.
type RemoveIn struct {
	Targets []api.Ref `json:"targets"`
	// Volumes that go too, each by its name.
	Volumes []string `json:"volumes,omitempty"`
	// Stop: running ones may be stopped.
	Stop bool `json:"stop,omitempty"`
	// Lose: what exists only inside may be lost.
	Lose bool `json:"lose,omitempty"`
}

func (i RemoveIn) Object() core.Object {
	if len(i.Targets) == 1 {
		return core.Object{Kind: "container", ID: i.Targets[0].ID, Name: i.Targets[0].Name}
	}
	return core.Object{Kind: "container", Name: count(len(i.Targets), "container")}
}

type Gone struct {
	Name    string            `json:"name"`
	Removed []string          `json:"removed"`
	Kept    []string          `json:"kept"`
	Failed  map[string]string `json:"failed,omitempty"`
}

func (m *Module) remove(c *core.Ctx, in RemoveIn) (job core.JobInfo, err error) {
	if n := len(in.Targets); n == 0 || n > maxRemove {
		return job, fault.Invalid("targets", "Choose 1 to 100 containers.")
	}
	var rows []Row
	for _, t := range in.Targets {
		r, err := m.rowFor(c, t)
		if err != nil {
			return job, err
		}
		if c.Person != nil && !m.may(c, "containers.delete", &r) {
			return job, fault.NotFound()
		}
		if r.Release != nil || r.Tool != "" {
			return job, m.ours(&r)
		}
		if !slices.ContainsFunc(rows, func(x Row) bool { return x.ID == r.ID }) {
			rows = append(rows, r)
		}
	}
	rows = inOrder(rows, true)
	used := map[string]bool{}
	for i := range rows {
		r := &rows[i]
		if !in.Stop && (r.Status == "running" || r.Status == "paused" || r.Status == "restarting") {
			return job, fault.New(409, "CTR-RUNS", "The container "+r.Name+" is running.", "Confirm that it is stopped first.").With("name", r.Name)
		}
		h, err := core.Call[api.HoldsOut](c, c.Broker(), api.OpHolds, r.ref())
		if err != nil {
			return job, err
		}
		if out := slices.DeleteFunc(h.Sharing, func(n string) bool { return slices.ContainsFunc(rows, func(x Row) bool { return x.Name == n }) }); len(out) > 0 {
			f := fault.Spec("CTR-11-E2").With("containers", m.seen(c, r.Engine, out)).With("name", r.Name)
			f.Message = fmt.Sprintf("%q shares the network of this container.", m.seen(c, r.Engine, out)[0])
			return job, f
		}
		if h.Files > 0 && !in.Lose {
			f := fault.Spec("CTR-11-E1").With("name", r.Name).With("bytes", h.Inside).With("files", h.Files).With("some", h.Some)
			f.Message = "This container holds " + bytesOf(h.Inside) + " that exist nowhere else."
			return job, f
		}
		for _, v := range h.Volumes {
			used[v.Name] = true
		}
	}
	for _, v := range in.Volumes {
		if !used[v] {
			return job, fault.Invalid("volumes", "The volume "+v+" does not belong to these containers.")
		}
	}
	names, locks := []string{}, []string{}
	for _, r := range rows {
		names, locks = append(names, r.Name), append(locks, "container:"+r.ID)
	}
	c.Note("containers", names)
	c.Note("volumes", in.Volumes)
	by := c.Person.Name
	return m.job(c, core.JobSpec{Kind: "containers.remove", Title: "Remove " + in.Object().Name, Object: c.Target, Locks: locks}, func(j *core.Job, note core.Data) (any, error) {
		out := []Gone{}
		left := slices.Clone(in.Volumes)
		for i, r := range rows {
			j.Step(r.Name)
			j.Progress(int64(i), int64(len(rows)), "steps")
			g, err := m.removeOne(j.Ctx, r, rows[i+1:], left, by)
			if err != nil {
				return out, err
			}
			left = slices.DeleteFunc(left, func(v string) bool { return slices.Contains(g.Removed, v) })
			out = append(out, g)
			note["containers"] = out
		}
		j.Progress(int64(len(rows)), int64(len(rows)), "steps")
		return out, nil
	})
}

func (m *Module) removeOne(c *core.Ctx, r Row, later []Row, volumes []string, by string) (g Gone, err error) {
	old, err := m.trials(c, `WHERE now_id=?`, r.ID)
	if err != nil {
		return g, err
	}
	for _, t := range old { // nobody can go back to what has no successor
		if err := m.dropOld(c, t); err != nil {
			return g, err
		}
	}
	h, err := core.Call[api.HoldsOut](c, c.Broker(), api.OpHolds, r.ref())
	if err != nil {
		return g, err
	}
	mine := []string{}
	for _, v := range h.Volumes {
		// The last of them that uses a volume takes it along.
		more := slices.ContainsFunc(later, func(x Row) bool { return slices.Contains(v.Users, x.Name) })
		if slices.Contains(volumes, v.Name) && !more {
			mine = append(mine, v.Name)
		}
	}
	m.planned(r.ID, by)
	m.mu.Lock()
	fate := core.Data{"by": by}
	m.fate[r.ID] = fate
	m.mu.Unlock()
	out, err := core.Call[api.RemoveOut](c, c.Broker(), api.OpRemove, api.RemoveIn{Ref: r.ref(), Stop: true, Volumes: mine})
	if err != nil {
		return g, err
	}
	m.mu.Lock()
	fate["volumesRemoved"], fate["volumesKept"] = out.Removed, out.Kept
	m.mu.Unlock()
	g = Gone{Name: r.Name, Removed: out.Removed, Kept: out.Kept, Failed: out.Failed}
	plan, _ := json.Marshal(out.Plan)
	removed, _ := json.Marshal(out.Removed)
	kept, _ := json.Marshal(out.Kept)
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		if !r.Kept {
			if _, err := tx.Exec(`INSERT INTO ctr_removed VALUES (?,?,?,?,?,?,?,?,?)`, core.NewID(), r.Engine, r.Name, m.place(&r).Project, string(plan), string(removed), string(kept), core.Now(), by); err != nil {
				return err
			}
		}
		for _, q := range []string{`DELETE FROM ctr_own WHERE container=?`, `DELETE FROM ctr_exception WHERE container=?`, `DELETE FROM ctr_limit WHERE container=?`, `DELETE FROM ctr_kept WHERE old_id=?`} {
			if _, err := tx.Exec(q, r.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return g, err
	}
	m.mu.Lock()
	delete(m.own, r.ID)
	delete(m.rules.exceptions, r.ID)
	m.mu.Unlock()
	if !r.Kept {
		if err := m.dropRule(c, r.Engine, r.Name); err != nil {
			return g, err
		}
	}
	m.refresh()
	return g, nil
}

// RemovedView is a container that can be made again.
type RemovedView struct {
	ID      string   `json:"id"`
	Engine  string   `json:"engine"`
	Name    string   `json:"name"`
	Project string   `json:"project,omitempty"`
	Plan    api.Plan `json:"plan"`
	Removed []string `json:"removed"`
	Kept    []string `json:"kept"`
	At      string   `json:"at"`
	By      string   `json:"by"`
}

func (m *Module) removedList(c *core.Ctx, _ struct{}) ([]RemovedView, error) {
	out := []RemovedView{}
	rows, err := m.k.DB().QueryContext(c, `SELECT id,engine,name,project,plan,removed,kept,at,person FROM ctr_removed WHERE at >= ? ORDER BY at DESC LIMIT 500`, core.FormatTime(time.Now().Add(-removedLife)))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var x RemovedView
		var plan, removed, kept string
		if err := rows.Scan(&x.ID, &x.Engine, &x.Name, &x.Project, &plan, &removed, &kept, &x.At, &x.By); err != nil {
			return out, err
		}
		if c.Person != nil && !c.MayAt("containers.read", core.Object{Kind: "container", ID: x.Engine + "/" + x.Name, Name: x.Name, Project: x.Project}) {
			continue
		}
		for raw, to := range map[string]any{plan: &x.Plan, removed: &x.Removed, kept: &x.Kept} {
			if err := json.Unmarshal([]byte(raw), to); err != nil {
				return out, err
			}
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// saveInside hands out what exists only inside, as an archive (CTR-11-E1).
func (m *Module) saveInside(c *core.Ctx, in api.Ref, s *rpc.Stream) error {
	if _, err := m.rowFor(c, in); err != nil {
		return err
	}
	if err := c.Record("done", core.Data{"container": in.Name}); err != nil {
		return err
	}
	call, err := core.Open(c, c.Broker(), api.OpSave, in)
	if err != nil {
		return err
	}
	defer call.Close()
	_, err = io.Copy(s, call.Reader())
	return err
}

func bytesOf(n int64) string {
	switch {
	case n < 0:
		return "data"
	case n < 1000:
		return count(int(n), "byte")
	case n < 1_000_000:
		return fmt.Sprintf("%d KB", n/1000)
	case n < 1_000_000_000:
		return fmt.Sprintf("%d MB", n/1_000_000)
	}
	return strings.Replace(fmt.Sprintf("%.1f GB", float64(n)/1e9), ".0 ", " ", 1)
}
