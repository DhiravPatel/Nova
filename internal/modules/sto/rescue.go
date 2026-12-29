package sto

import (
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

type rescueIn struct {
	Mount Name `json:"mount,omitempty"` // empty: the fullest disk
}

type rescueOut struct {
	Disk Disk `json:"disk"`
	// Open: the disk is, or was a moment ago, at least 98 percent full.
	Open    bool           `json:"open"`
	Reserve stoapi.Reserve `json:"reserve"`
	// ReserveHere: the reserve lies on this disk.
	ReserveHere bool            `json:"reserveHere"`
	Gains       []stoapi.Gain   `json:"gains"`
	Writers     []stoapi.Writer `json:"writers"`
}

type cleanIn struct {
	Mount Name     `json:"mount"`
	IDs   []string `json:"ids"`
}

func (i cleanIn) Object() core.Object {
	return core.Object{Kind: "disk", ID: i.Mount.Wire(), Name: i.Mount.Display()}
}

type holdIn struct{ stoapi.HoldIn }

func (i holdIn) Object() core.Object { return core.Object{Kind: "program", Name: i.Name} }

type releaseIn struct{}

func (releaseIn) Object() core.Object { return core.Object{Kind: "disk", Name: "emergency reserve"} }

// rescuing registers STO-04. Nothing here is a job, and nothing depends on a
// record, because on a full disk no record can be written.
func (m *module) rescuing() {
	k := m.k
	core.Handle(k, core.Action{Name: "disks.rescue", Feature: "STO-04", Risk: core.View, Fresh: core.No}, func(c *core.Ctx, in rescueIn) (*rescueOut, error) {
		d, f, err := m.disk(c, in.Mount)
		if err != nil {
			return nil, err
		}
		out := &rescueOut{Disk: d, Open: m.open(d), Reserve: f.Reserve, Gains: []stoapi.Gain{}, Writers: []stoapi.Writer{}}
		if r, ok := holds(m.of(c, f, 30), Name(k.Dirs.State)); ok {
			out.ReserveHere = r.ID == d.ID
		}
		type res[T any] struct {
			l   []T
			err error
		}
		gains, writers := make(chan res[stoapi.Gain], 1), make(chan res[stoapi.Writer], 1)
		go func() {
			l, err := core.Call[[]stoapi.Gain](c, c.Worker(), "sto.gains", stoapi.GainsIn{Mount: d.Mount})
			gains <- res[stoapi.Gain]{l, err}
		}()
		go func() {
			l, err := core.Call[[]stoapi.Writer](c, c.Worker(), "sto.writers", struct{}{})
			writers <- res[stoapi.Writer]{l, err}
		}()
		g, w := <-gains, <-writers
		if g.err != nil {
			return nil, g.err
		}
		out.Gains = g.l
		if w.err == nil {
			out.Writers = w.l
		}
		return out, nil
	})
	// A step of the rescue that loses nothing: it must also work while no
	// record can be written, which the kernel demands for stronger actions.
	core.Handle(k, core.Action{Name: "disks.reserve.release", Feature: "STO-04", Risk: core.Change, Fresh: core.No}, func(c *core.Ctx, _ releaseIn) (stoapi.Reserve, error) {
		f, err := m.read(c)
		if err != nil {
			return stoapi.Reserve{}, err
		}
		d, ok := holds(m.of(c, f, 30), Name(k.Dirs.State))
		if !ok || !m.open(d) {
			return stoapi.Reserve{}, fault.New(409, "STO-NOT-FULL", "The reserve is only for a disk that is at least 98 percent full.", "Look at what takes the space instead.")
		}
		if f.Reserve.Size == 0 {
			return stoapi.Reserve{}, fault.New(409, "STO-NO-RESERVE", "The reserve is already released.", "Free space with the steps below.")
		}
		r, err := core.Call[stoapi.Reserve](c, c.Helper(), "sto.reserve-release", struct{}{})
		if err != nil {
			return r, err
		}
		c.Note("freed", f.Reserve.Size)
		m.stale()
		return r, nil
	})
	core.Handle(k, core.Action{Name: "disks.clean", Feature: "STO-04", Timeout: 15 * time.Minute}, func(c *core.Ctx, in cleanIn) (*stoapi.Cleaned, error) {
		d, _, err := m.disk(c, in.Mount)
		if err != nil {
			return nil, err
		}
		if !m.open(d) {
			return nil, fault.New(409, "STO-NOT-FULL", "The rescue is only for a disk that is at least 98 percent full.", "Look at what takes the space instead.")
		}
		out, err := core.Call[*stoapi.Cleaned](c, c.Worker(), "sto.clean", stoapi.CleanIn{Mount: in.Mount, IDs: in.IDs})
		if err != nil {
			return nil, err
		}
		steps := []core.Data{}
		for _, g := range out.Done {
			steps = append(steps, core.Data{"kind": g.Kind, "path": g.Path, "freed": g.Size})
		}
		c.Note("steps", steps)
		c.Note("freed", out.Freed)
		m.stale()
		return out, nil
	})
	core.Handle(k, core.Action{Name: "disks.hold", Feature: "STO-04", Risk: core.Disrupt, Fresh: core.No}, func(c *core.Ctx, in holdIn) (struct{}, error) {
		c.Note("hold", in.Hold)
		return core.Call[struct{}](c, c.Worker(), "sto.hold", in.HoldIn)
	})
}

func (m *module) open(d Disk) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d.Emergency {
		m.rescue[d.ID] = true
	} else if d.Percent < calm {
		delete(m.rescue, d.ID)
	}
	return m.rescue[d.ID]
}

// stale makes the next question read again.
func (m *module) stale() {
	m.mu.Lock()
	m.at = time.Time{}
	m.mu.Unlock()
}

// rebuild makes the reserve again by itself when there is room.
func (m *module) rebuild(c *core.Ctx, f *stoapi.Facts) {
	if !f.Reserve.Possible || f.Reserve.Size >= f.Reserve.Want/10*9 || m.now().Sub(m.built) < 10*time.Minute {
		return
	}
	d, ok := holds(m.of(c, f, 30), safefs.Name(m.k.Dirs.State))
	if !ok || d.Percent >= calm || d.Free < 3*f.Reserve.Want {
		return
	}
	m.built = m.now()
	r, err := core.Call[stoapi.Reserve](c, c.Helper(), "sto.reserve-build", struct{}{})
	if err != nil {
		m.k.Log.Warn("the emergency reserve was not built", "err", err)
		return
	}
	_ = m.k.Audit.System(c, "disks.reserve.build", "STO-04", releaseIn{}.Object(), core.Data{"size": r.Size})
	m.stale()
}
