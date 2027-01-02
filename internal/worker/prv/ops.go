// Package prv holds the operations of the Session Worker for previews, and the
// list of the services in a person's own area.
package prv

import (
	"os"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/mon/procs"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/ops"
)

// List is what one account sees.
type List struct {
	UID     uint32        `json:"uid"`
	Entries []ports.Entry `json:"entries"`
}

// Release names the program that shall give a port back.
type Release struct {
	Port int `json:"port"`
	procs.Key
	Force bool `json:"force"`
}

type Released struct {
	State string `json:"state"` // of the program: ended, asked, waiting-for-disk
	// Port is free, waiting (for late packets of the network) or held.
	Port string `json:"port"`
	// Again is true if something has taken the port at once, for example a
	// supervisor that starts the program again.
	Again bool `json:"again"`
}

// Register adds the operations.
func Register(r *ops.Registry) {
	ops.Handle(r, "prv.ports", func(*ops.Call, struct{}) (List, error) {
		l, err := ports.Scan()
		return List{uint32(os.Getuid()), l}, err
	})
	ops.Handle(r, "prv.release", release)
	registerPersonal(r)
	registerPeek(r)
}

func holds(l []ports.Entry, in Release) bool {
	for _, e := range l {
		// Only a program that is known for sure, and only an own one: with a
		// guess the wrong one could end.
		if e.Port == in.Port && e.ID == in.ID && e.Start == in.Start && e.Certain && e.UID == uint32(os.Getuid()) {
			return true
		}
	}
	return false
}

func release(c *ops.Call, in Release) (out Released, err error) {
	l, err := ports.Scan()
	if err != nil {
		return out, err
	}
	if !holds(l, in) {
		return out, fault.New(409, "PRV-HOLDER-CHANGED", "The port is no longer held by this program.", "Look again who holds it now.")
	}
	how := procs.Ask
	if in.Force {
		how = procs.Force
	}
	res, err := procs.Do(c, procs.Act{Key: in.Key, UID: uint32(os.Getuid()), How: how})
	if err != nil {
		return out, err
	}
	out.State = res.State
	// A supervisor needs a moment to start it again, so the port is watched
	// a little longer than it takes to become free.
	for end := time.Now().Add(1500 * time.Millisecond); ; {
		if l, err = ports.Scan(); err != nil {
			return out, err
		}
		out.Port = "free"
		for _, e := range l {
			if e.Port == in.Port {
				out.Port, out.Again = "held", e.ID != in.ID || e.Start != in.Start
			}
		}
		if out.Port == "free" && ports.Leaving(in.Port) {
			out.Port = "waiting"
		}
		if out.Again || time.Now().After(end) {
			return out, nil
		}
		select {
		case <-c.Done():
			return out, c.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
}
