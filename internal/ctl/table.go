package ctl

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"os"

	"github.com/nova-desktop/nova/internal/companion"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Command is one word behind `nova`. Every module adds its own in a file of
// its own:
//
//	func init() { add("status", Command{Help: "...", Run: status}) }
type Command struct {
	Help string // one line
	Run  func(e *Env, args []string) error
}

var commands = map[string]Command{}

func add(name string, c Command) {
	if _, dup := commands[name]; dup {
		panic("command registered twice: " + name)
	}
	commands[name] = c
}

// Env is what a command may use.
type Env struct {
	context.Context
	Dirs    paths.Dirs
	Version string
	In      io.Reader
	Out     io.Writer
	ErrOut  io.Writer

	// Companion is set in tests only.
	Companion *companion.Env
}

var errAway = errors.New("core does not answer")

// Local sends a wish to an action with the permission core.Local. Core accepts
// it only from root, which the kernel of the system confirms.
func (e *Env) Local(action string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	w, err := json.Marshal(core.Wish{Action: action, Input: b, Meta: core.Meta{IP: netip.IPv4Unspecified(), Agent: "nova " + e.Version}})
	if err != nil {
		return err
	}
	raw, err := rpc.Do(e, rpc.Unix(e.Dirs.CoreSocket()), rpc.Request{Op: core.OpLocal, Params: w})
	if err != nil {
		var f *fault.Fault
		switch {
		case errors.As(err, &f):
			return f
		case errors.Is(err, os.ErrPermission):
			return errRoot
		}
		return errors.Join(errAway, err)
	}
	var r struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return err
	}
	return json.Unmarshal(r.Data, out)
}

var errRoot = fault.New(403, "ROOT-ONLY", "This needs administrator rights on the server.", "Run it again with sudo in front.")

// needRoot refuses early with a clear sentence. Core checks again.
func (e *Env) needRoot() error {
	if os.Geteuid() != 0 && !e.Dirs.Dev {
		return errRoot
	}
	return nil
}
