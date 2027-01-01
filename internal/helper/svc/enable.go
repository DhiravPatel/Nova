package svc

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/svc/unitfile"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

// Ways in which a unit begins.
const (
	WithServer = "server"
	WhenNeeded = "needed"
	Never      = "never"
)

// Enable chooses how a unit begins. It neither starts nor stops it.
type Enable struct {
	Unit string `json:"unit"`
	Mode string `json:"mode"` // server, needed, never
}

type Enabled struct {
	Unit   string `json:"unit"`
	Before string `json:"before"` // one of the modes
	Mode   string `json:"mode"`
}

// ModeOf reads the way from the state of the file.
func ModeOf(u *units.Unit) string {
	switch {
	case u.Load == "masked" || strings.HasPrefix(u.FileState, "masked"):
		return Never
	case strings.HasPrefix(u.FileState, "enabled") || u.FileState == "alias" || u.FileState == "linked-runtime":
		return WithServer
	}
	return WhenNeeded
}

// Starters name what starts a unit that has no start of its own.
func Starters(u *units.Unit) []string {
	l := slices.Concat(u.TriggeredBy, u.WantedBy, u.RequiredBy)
	slices.Sort(l)
	return slices.Compact(l)
}

// onlyByOthers is SVC-03-E1.
func onlyByOthers(u *units.Unit) *fault.Fault {
	f := fault.Spec("SVC-03-E1").With("starters", Starters(u))
	if l := Starters(u); len(l) > 0 {
		f.Next = "It is started by " + strings.Join(l, ", ") + "."
	} else {
		f.Next = "Its definition names no moment at which it should begin."
	}
	return f
}

// also follows [Install] Also=, because what is switched with a unit counts
// like the unit.
func also(ctx context.Context, b *units.Bus, u *units.Unit) ([]*units.Unit, error) {
	out, seen := []*units.Unit{}, map[string]bool{u.Name: true}
	for q := []*units.Unit{u}; len(q) > 0 && len(out) < 50; q = q[1:] {
		var files []unitfile.File
		for _, p := range append([]string{q[0].File}, q[0].DropIns...) {
			if t, err := os.ReadFile(p); err == nil {
				files = append(files, unitfile.File{Path: p, Text: string(t)})
			}
		}
		for _, v := range unitfile.Values(unitfile.Merge(files), "Install", "Also") {
			for _, n := range strings.Fields(v) {
				if seen[n] {
					continue
				}
				seen[n] = true
				x, err := b.Get(ctx, n, true)
				if units.Missing(err) {
					continue
				}
				if err != nil {
					return nil, err
				}
				out = append(out, x)
				q = append(q, x)
			}
		}
	}
	return out, nil
}

func (a *actor) enable(ctx context.Context, in Enable) (Enabled, error) {
	var none Enabled
	if in.Mode != WithServer && in.Mode != WhenNeeded && in.Mode != Never {
		return none, fault.Invalid("mode", "Choose with the server, when needed, or never.")
	}
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return none, err
	}
	defer b.Close()
	u, err := b.Resolve(ctx, in.Unit)
	if err != nil {
		return none, gone(err)
	}
	if u.Load != "loaded" && u.Load != "masked" {
		return none, fault.New(409, "SVC-NOT-USABLE", "The definition of this service cannot be used: it is "+u.Load+".", "Open its definition and correct it.").With("load", u.Load)
	}
	out := Enabled{Unit: u.Name, Before: ModeOf(u), Mode: in.Mode}
	if out.Before == in.Mode {
		return out, nil
	}
	chosen, err := a.chosen()
	if err != nil {
		return none, err
	}
	l := b.Lookup(ctx)
	judge := units.Judged(l.Unit, func(x *units.Unit) string { return a.class(x, chosen) })
	with, err := also(ctx, b, u)
	if err != nil {
		return none, units.Silent(err)
	}
	for _, x := range append([]*units.Unit{u}, with...) {
		c := judge(x)
		if l.Err != nil {
			return none, units.Silent(l.Err)
		}
		// A firewall or a network service that begins with the server could
		// close every way in, without anybody being there.
		if c != "" && (in.Mode != WithServer || units.Never(c) || c == units.Network) {
			return none, Refused(c, x.Name)
		}
	}
	if u.Load == "masked" {
		if err := b.Unmask(ctx, u.Name); err != nil {
			return none, units.Silent(err)
		}
		if err := b.Reload(ctx); err != nil {
			return none, units.Silent(err)
		}
		if u, err = b.Resolve(ctx, in.Unit); err != nil {
			return none, gone(err)
		}
	}
	if in.Mode == WithServer {
		e := units.EffectOf(u, "start", l.Unit, judge)
		switch {
		case l.Err != nil:
			return none, units.Silent(l.Err)
		case e.Machine:
			return none, fault.New(409, "SVC-MACHINE", "This would stop or restart the whole server.", "Use the actions for the server itself.")
		case e.Class != "" && e.By != u.Name:
			return none, Refused(e.Class, e.By)
		case slices.Contains([]string{"static", "generated", "transient", "indirect"}, u.FileState):
			return none, onlyByOthers(u).With("before", out.Before)
		}
		possible, err := b.Enable(ctx, u.Name)
		if err != nil {
			return none, units.Silent(err)
		}
		if !possible {
			return none, onlyByOthers(u)
		}
	} else {
		if in.Mode == Never && blocked(u) {
			return none, fault.New(409, "SVC-NO-BLOCK", "This service cannot be blocked, because its definition was written on this server.", "Choose “When needed”, or remove the service.")
		}
		if u.FileState != "static" {
			if err := b.Disable(ctx, u.Name); err != nil && !units.Missing(err) {
				return none, units.Silent(err)
			}
		}
		if in.Mode == Never {
			if err := b.Mask(ctx, u.Name); err != nil {
				return none, units.Silent(err)
			}
		}
	}
	return out, units.Silent(b.Reload(ctx))
}

// blocked: the place of the block is taken by the definition itself.
func blocked(u *units.Unit) bool { return filepath.Dir(u.File) == unitFolder }

const unitFolder = "/etc/systemd/system"
