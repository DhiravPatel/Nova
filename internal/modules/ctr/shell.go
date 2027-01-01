package ctr

import (
	"errors"
	"io"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

// A shell inside a container (CTR-08). Opening asks for the name and a fresh
// look at the identity, which a live channel cannot do. So a wish opens a door,
// and the channel goes through it once.

const doorLife = time.Minute

type door struct {
	in      ShellIn
	person  string
	session string
	at      time.Time
	who     api.Who
}

type ShellIn struct {
	api.Ref
	// User inside: own (of the container) or root.
	User string `json:"user,omitempty"`
	// Helper starts a container with tools beside one without a shell.
	Helper bool   `json:"helper,omitempty"`
	Reason string `json:"reason,omitempty"`
}

func (i ShellIn) Object() core.Object {
	return core.Object{Kind: "container", ID: i.ID, Name: i.Name}
}

type shellDoor struct {
	Door string `json:"door"`
}

func (m *Module) openShell(c *core.Ctx, in ShellIn) (out shellDoor, err error) {
	r, err := m.rowFor(c, in.Ref)
	if err != nil {
		return out, err
	}
	if c.Session == nil {
		return out, fault.New(403, "CTR-SHELL-SESSION", "A shell needs a person who is signed in.", "Open it in a browser.")
	}
	if in.User != "" && in.User != "own" && in.User != "root" {
		return out, fault.Invalid("user", "Choose the user of the container, or root.")
	}
	if r.Status != "running" {
		return out, fault.New(409, "CTR-NOT-RUNNING", "A shell needs a running container.", "Start it first.")
	}
	admin := c.MayAll("engine.manage")
	if in.Helper && !admin {
		return out, fault.New(403, "CTR-HELPER-ADMINS", "Only administrators may start a helper container.", "Ask an administrator.")
	}
	if in.Reason != "" {
		if in.Reason, err = reasonOf(in.Reason); err != nil {
			return out, err
		}
		c.Note("reason", in.Reason)
	}
	needs := func(why string) error {
		return fault.New(409, "CTR-SHELL-REASON", why, "Enter why you need this shell.").With("field", "reason")
	}
	if in.Reason == "" && m.server().Production {
		return out, needs("This is a production server, so every shell needs a reason.")
	}
	if in.Reason == "" && in.Helper {
		return out, needs("A helper container sees the programs and the network of another one.")
	}
	// What the guard says about the container counts for a shell in it, too.
	w := m.who(c, in.Reason, true)
	if _, err := api.Ask(r.Findings, r.Mark, api.ActIn{Admin: admin}); err != nil && in.Reason == "" {
		if !admin {
			return out, m.refusedByGuard(c, &r, err)
		}
		return out, needs("This container has rights over the server, so a shell in it needs a reason.")
	} else if err != nil && !admin {
		return out, m.refusedByGuard(c, &r, err)
	}
	if in.Helper {
		if err := m.tools(c, r.Engine); err != nil {
			return out, err
		}
	}
	out.Door = core.NewID()
	c.Note("user", in.User)
	c.Note("helper", in.Helper)
	m.mu.Lock()
	m.doors[out.Door] = door{in: in, person: c.Person.ID, session: c.Session.ID, at: time.Now(), who: w}
	m.mu.Unlock()
	return out, nil
}

// helperImage has the tools; the broker uses exactly this one.
const helperImage = "docker.io/library/busybox:stable"

// tools brings the image for helper containers. It is small.
func (m *Module) tools(c *core.Ctx, engine string) error {
	call, err := core.Open(c, c.Broker(), api.OpFetch, api.DescribeIn{Engine: engine, Image: helperImage, Rules: m.facts(c)})
	if err != nil {
		return err
	}
	defer call.Close()
	_, err = call.Result()
	return err
}

// ShellStream is the beginning of the live channel, in the words of the
// terminal (web/src/shared/terminal).
type ShellStream struct {
	ID      string  `json:"id"` // the door
	Client  string  `json:"client,omitempty"`
	Cols    int     `json:"cols"`
	Rows    int     `json:"rows"`
	Visible bool    `json:"visible,omitempty"`
	From    *uint64 `json:"from,omitempty"`
}

func (m *Module) shell(c *core.Ctx, in ShellStream, s *rpc.Stream) error {
	m.mu.Lock()
	d, ok := m.doors[in.ID]
	delete(m.doors, in.ID)
	m.mu.Unlock()
	// A broken connection ends the shell; there is nothing to come back to.
	if !ok || in.From != nil || c.Session == nil || d.session != c.Session.ID || d.person != c.Person.ID || time.Since(d.at) > doorLife {
		return fault.New(404, "NOT-FOUND", "This shell has ended.", "Open a new one.")
	}
	r, err := m.rowFor(c, d.in.Ref)
	if err != nil {
		return err
	}
	if !m.may(c, "containers.exec", &r) {
		return fault.NotFound()
	}
	call, err := core.Open(c, c.Broker(), api.OpShell, api.ShellIn{Ref: r.ref(), Root: d.in.User == "root", Helper: d.in.Helper, Cols: in.Cols, Rows: in.Rows, Rules: m.facts(c), Who: d.who})
	if err != nil {
		return err
	}
	defer call.Close()
	user := d.in.User
	if user == "" {
		user = "own"
	}
	note := core.Data{"container": r.ID, "name": r.Name, "user": user, "helper": d.in.Helper, "reason": d.in.Reason}
	if err := c.Record("intent", note); err != nil {
		return err
	}
	c.EmitFor("container.shell-opened", m.object(&r), core.Data{"user": user, "helper": d.in.Helper, "reason": d.in.Reason})
	begin := time.Now()
	if err = core.Pipe(call, s); errors.Is(err, io.EOF) {
		err = nil
	}
	over := core.Data{"container": r.ID, "name": r.Name, "user": user, "seconds": int(time.Since(begin).Seconds())}
	return errors.Join(err, c.Record("done", over))
}
