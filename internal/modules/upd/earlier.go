package upd

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	helper "github.com/nova-desktop/nova/internal/helper/upd"
	"github.com/nova-desktop/nova/internal/repair"
	"github.com/nova-desktop/nova/internal/updater"
)

// Going back to an earlier version (UPD-07).

// Hole is a known one in an earlier version.
type Hole struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Severity string `json:"severity"`
}

// Earlier is a stored version.
type Earlier struct {
	Version string    `json:"version"`
	Until   time.Time `json:"until"`
	At      time.Time `json:"at"` // age of its records
	Newer   bool      `json:"newer,omitempty"`
	Holes   []Hole    `json:"holes"`
	// Attacked is UPD-07-E2: it needs another yes and limits NOVA to the
	// tunnel.
	Attacked bool `json:"attacked,omitempty"`
}

func (m *module) earlier(st updater.Status) []Earlier {
	out := []Earlier{}
	for _, p := range st.All() {
		if !m.now().Before(p.Until) {
			continue
		}
		e := Earlier{Version: p.Version, Until: p.Until, At: p.At, Newer: updater.Compare(p.Version, m.k.Version) > 0, Holes: Holes(st, p.Version)}
		if e.At.IsZero() {
			e.At = p.Until.Add(-30 * 24 * time.Hour)
		}
		e.Attacked = slices.ContainsFunc(e.Holes, func(h Hole) bool { return h.Severity == "critical" })
		out = append(out, e)
	}
	return out
}

// Holes lists what the signed warnings know about a version, whatever the
// settings of this server are: those of the earlier version are not known.
func Holes(st updater.Status, version string) []Hole {
	out := []Hole{}
	if st.Notices == nil {
		return out
	}
	for _, n := range st.Notices.Notices {
		if (n.Before == "" || updater.Compare(version, n.Before) < 0) && (n.Since == "" || updater.Compare(version, n.Since) >= 0) {
			out = append(out, Hole{n.ID, n.Title, n.Severity})
		}
	}
	return out
}

func (m *module) paused(ctx context.Context) bool {
	if s, err := updater.LoadState(m.k.Dirs); err == nil && s.Back && !s.Over() {
		return true // it is still being watched
	}
	return m.fact(ctx, "paused") != ""
}

// wentBack is asked once for every finished exchange.
func (m *module) wentBack(ctx context.Context, s updater.State) {
	if s.Phase != updater.Kept {
		return
	}
	older := s.Back && updater.Compare(s.To, s.From) < 0
	value := ""
	if older {
		value = s.ID
	}
	if err := m.setFact(ctx, "paused", value); err != nil {
		m.k.Log.Error("the pause of updates was not stored", "err", err)
	}
	if !older {
		return
	}
	d := core.Data{"from": s.From, "to": s.To, "reason": s.Why}
	o := core.Object{Kind: "version", ID: s.To, Name: s.To}
	m.k.Emit("nova.downgraded", o, d)
	if s.Lost != nil {
		d["lostDays"], d["lostPeople"], d["lostProjects"], d["lostEntries"] = s.Lost.Days, s.Lost.People, s.Lost.Projects, s.Lost.Entries
	}
	// The audit log itself may be the one of that time now, so the whole
	// story is told again.
	if err := m.k.Audit.System(ctx, "upd.back", "UPD-07", o, d); err != nil {
		m.k.Log.Error("going back was not recorded", "err", err)
	}
}

var errNoWayBack = fault.New(409, "UPD-NO-WAY-BACK", "This version is not stored any more.", "The last three versions are kept for 30 days each.")

func (m *module) find(version string) (*Earlier, error) {
	st, err := updater.LoadStatus(m.k.Dirs)
	if err != nil {
		return nil, err
	}
	for _, e := range m.earlier(st) {
		if e.Version == version {
			return &e, nil
		}
	}
	return nil, errNoWayBack
}

// BackIn asks for an earlier version.
type BackIn struct {
	Version string `json:"version"`
	Records string `json:"records,omitempty"` // translated, of-then, or "" for translated where possible
	Reason  string `json:"reason,omitempty"`
	// Hole is the yes to a version with a hole that is being attacked.
	Hole bool `json:"hole,omitempty"`
}

func (b BackIn) Object() core.Object { return versionIn{b.Version}.Object() }

// LookOut is what a way back would cost.
type LookOut struct {
	updater.Look
	Message string `json:"message,omitempty"` // UPD-07-E1
}

func (m *module) earlierActions() {
	k := m.k
	core.Handle(k, core.Action{Name: "upd.look-back", Feature: "UPD-07", Risk: core.View, Fresh: core.No, Timeout: 3 * time.Minute}, func(c *core.Ctx, in versionIn) (LookOut, error) {
		if _, err := m.find(in.Version); err != nil {
			return LookOut{}, err
		}
		m.looks.Lock()
		defer m.looks.Unlock()
		begun := m.now().Add(-time.Second)
		if _, err := core.Call[struct{}](c, c.Helper(), helper.OpExchange, updater.Task{Do: updater.DoLook, Version: in.Version}); err != nil {
			return LookOut{}, err
		}
		for {
			if l, err := updater.LoadLook(k.Dirs); err == nil && l.Version == in.Version && l.At.After(begun) {
				if l.Error != "" {
					return LookOut{}, fault.New(409, "UPD-NO-LOOK", "The earlier version could not be tried.", "Look at the details and try again.").WithDetail(l.Error)
				}
				out := LookOut{Look: l}
				if out.Unknown == nil {
					out.Unknown = []string{}
				}
				if !l.Translated {
					f := fault.Spec("UPD-07-E1")
					out.Message = f.Message + " " + f.Next
				}
				return out, nil
			}
			select {
			case <-c.Done():
				return LookOut{}, fault.New(504, "UPD-NO-ANSWER", "The Updater does not answer.", "Look at it on the server: sudo journalctl -u nova-updater")
			case <-time.After(300 * time.Millisecond):
			}
		}
	})
	core.Handle(k, core.Action{Name: "upd.back", Feature: "UPD-07"}, func(c *core.Ctx, in BackIn) (core.JobInfo, error) {
		in.Reason = strings.TrimSpace(in.Reason)
		t := updater.Task{Do: updater.DoBack, Version: in.Version, WatchMin: k.Settings.Int(keyWatch), Records: in.Records, Why: in.Reason}
		if err := t.Check(); err != nil {
			return core.JobInfo{}, err
		}
		e, err := m.find(in.Version)
		if err != nil {
			return core.JobInfo{}, err
		}
		if e.Attacked {
			if !in.Hole {
				return core.JobInfo{}, fault.Spec("UPD-07-E2")
			}
			if err := m.onlyTunnel(c); err != nil {
				return core.JobInfo{}, err
			}
			t.Tunnel = true // the records of that time may have an open address
			c.Note("hole", e.Holes)
		}
		c.Note("from", k.Version)
		c.Note("to", in.Version)
		c.Note("reason", in.Reason)
		c.Note("records", in.Records)
		return m.start(c, t)
	})
	// The console goes back without Core and asks it only for this.
	core.Handle(k, core.Action{Name: "upd.console-tunnel-only", Feature: "UPD-07", Permission: core.Local, Risk: core.Change, Fresh: core.No}, func(c *core.Ctx, _ struct{}) (struct{}, error) {
		return struct{}{}, m.onlyTunnel(c)
	})
	core.Handle(k, core.Action{Name: "upd.go-on", Feature: "UPD-07", Risk: core.Change, Fresh: core.No}, func(c *core.Ctx, _ struct{}) (Status, error) {
		if err := m.setFact(c, "paused", ""); err != nil {
			return Status{}, err
		}
		return m.status(c)
	})
	core.Handle(k, core.Action{Name: "upd.repair-check", Feature: "INS-15", Permission: "server.settings", Risk: core.View, Fresh: core.No, Timeout: 90 * time.Second}, func(c *core.Ctx, _ struct{}) (repair.Report, error) {
		return core.Call[repair.Report](c, c.Helper(), "ins.repair-check", struct{}{})
	})
}

// onlyTunnel closes every public or private way before a version with a hole
// is used. If it cannot, the way back is refused.
func (m *module) onlyTunnel(c *core.Ctx) error {
	if shut, ok := core.Use[func(context.Context) error](m.k, "ins.tunnel-only"); ok {
		if err := shut(c); err != nil {
			return err
		}
		c.Note("tunnelOnly", true)
		return nil
	}
	if public, ok := core.Use[func() bool](m.k, "ins.public"); ok && public() {
		f := fault.Spec("UPD-07-E2")
		f.Next = "NOVA can be reached from outside. Limit it to the tunnel first."
		return f
	}
	return nil
}

// repaired announces a repair from the console exactly once (INS-15).
func (m *module) repaired(ctx context.Context) {
	d, err := repair.Last(m.k.Dirs)
	if err != nil || d.ID == "" || !m.once(ctx, "repaired:"+d.ID) {
		return
	}
	names := func(l []repair.Finding) []string {
		out := []string{}
		for _, f := range l {
			out = append(out, f.Name)
		}
		return out
	}
	o := core.Object{Kind: "server", ID: "server"}
	data := core.Data{"found": names(d.Found), "putBack": names(d.PutBack), "left": names(d.Left), "records": d.Records, "kept": d.Kept, "problem": d.Problems}
	if err := m.k.Audit.System(ctx, "install.repaired", "INS-15", o, data); err != nil {
		m.k.Log.Error("the repair was not recorded", "err", err)
	}
	m.k.Emit("install.repaired", o, data)
}
