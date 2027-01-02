package nets

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/mon"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/names/wire"
	"github.com/nova-desktop/nova/internal/rpc"
	worker "github.com/nova-desktop/nova/internal/worker/net"
)

const (
	refresh    = 2 * time.Second // NET-03-T07
	groupsMost = 100
	rowsMost   = 50   // of the group that is open
	rowsFirst  = 3    // of the others
	many       = 5000 // from here on single ones are only found by a search
	forgotten  = 20   // connections that a program should have closed
)

type talksIn struct {
	Group string `json:"group"` // project (start), program, target or door
	Show  string `json:"show"`  // in, out or both (start)
	// Inner also shows connections inside of this server.
	Inner bool `json:"inner"`
	// Open is the key of the group whose connections are wanted.
	Open string `json:"open,omitempty"`
	// Search finds single ones by address, port, program or account.
	Search string `json:"search,omitempty"`
}

func (in *talksIn) check() error {
	in.Group, in.Show = cmp.Or(in.Group, "project"), cmp.Or(in.Show, "both")
	if !slices.Contains([]string{"project", "program", "target", "door"}, in.Group) {
		return fault.Invalid("group", "Choose project, program, target or door.")
	}
	if !slices.Contains([]string{"in", "out", "both"}, in.Show) {
		return fault.Invalid("show", "Choose incoming, outgoing or both.")
	}
	if in.Search = strings.TrimSpace(in.Search); len(in.Search) > 100 || len(in.Open) > 300 {
		return fault.Invalid("search", "This search is too long.")
	}
	return nil
}

// Row is a program with one other side.
type Row struct {
	ports.Stream
	Title   string `json:"title"`             // what people call the program
	Project string `json:"project,omitempty"` // its name
	// Name is how the other side calls itself, and Owner who stands in front of
	// it, such as a protective service.
	Name  string `json:"name,omitempty"`
	Owner string `json:"owner,omitempty"`
	// World: the address belongs to the open internet, so it can be blocked.
	World bool `json:"world"`
}

// Group is one line of the page.
type Group struct {
	Key   string `json:"key"`
	Title string `json:"title"` // empty: what belongs to nothing known
	Kind  string `json:"kind,omitempty"`
	Door  int    `json:"door,omitempty"`

	Count    int    `json:"count"`
	Incoming int    `json:"incoming"`
	Outgoing int    `json:"outgoing"`
	Closing  int    `json:"closing"`
	Left     int    `json:"left"`
	Others   int    `json:"others"` // different addresses on the other side
	Received uint64 `json:"received"`
	Sent     uint64 `json:"sent"`
	SinceMs  int64  `json:"sinceMs"`
	// Forgets: a program does not close its own side (NET-03-T03).
	Forgets bool  `json:"forgets"`
	Rows    []Row `json:"rows"` // the largest
	More    int   `json:"more"` // rows that are left out
}

// Talks is the page Open connections.
type Talks struct {
	Seq     int64   `json:"seq"`
	Total   int     `json:"total"`
	Inner   int     `json:"inner"`   // folded
	Closing int     `json:"closing"` // wait to be closed, which is normal
	Left    int     `json:"left"`    // a program has forgotten them
	Groups  []Group `json:"groups"`
	More    int     `json:"more"`
	// Shields are protective services whose addresses stand for their visitors
	// (NET-03-T04).
	Shields []string     `json:"shields"`
	Singles []Single     `json:"singles"`
	Found   int          `json:"found"`            // by the search, also those beyond the list
	Notice  *fault.Fault `json:"notice,omitempty"` // NET-03-E1
}

// Single is one connection of a search.
type Single struct {
	Row
	Local string `json:"local"`
	Port  int    `json:"port"`
	State string `json:"state"`
}

func (m *Module) registerTalks() {
	core.Handle(m.k, core.Action{Name: "network.talks", Feature: "NET-03"}, m.talks)
	core.Stream(m.k, core.Action{Name: "network.talks.watch", Feature: "NET-03"}, func(c *core.Ctx, in talksIn, s *rpc.Stream) error {
		if err := in.check(); err != nil {
			return err
		}
		t := time.NewTicker(refresh)
		defer t.Stop()
		for seq := int64(1); ; seq++ {
			ctx, cancel := context.WithTimeout(c, 20*time.Second)
			out, err := m.talks(c.With(ctx), in)
			cancel()
			if err != nil {
				return err
			}
			out.Seq = seq
			if err := s.Send(out); err != nil {
				return err
			}
			select {
			case <-c.Done():
				return c.Err()
			case <-t.C:
			}
		}
	})
}

// label asks the modules that know their units.
func (m *Module) label(s ports.Stream) (title, project, name string) {
	if s.Direction == ports.In {
		// The port of a project says it even if its program is not known.
		if p, ok := core.Use[interface {
			PortOf(port int) (project, name string, ok bool)
		}](m.k, "prj.ports"); ok {
			if id, n, ok := p.PortOf(s.Door); ok {
				project, name = id, n
			}
		}
	}
	for _, n := range []string{"ctr.labels", "svc.labels", "prj.labels", "dep.labels"} {
		if l, ok := core.Use[mon.Labeller](m.k, n); ok {
			if t, id, title2, ok := l.Label(s.Unit); ok {
				title = cmp.Or(title, t)
				if id != "" {
					project, name = id, title2
				}
			}
		}
	}
	if title == "" {
		title = cmp.Or(s.Program, strings.TrimSuffix(s.Unit.Name, ".service"))
	}
	return title, project, name
}

func (m *Module) talks(c *core.Ctx, in talksIn) (out Talks, err error) {
	out = Talks{Groups: []Group{}, Shields: []string{}, Singles: []Single{}}
	if err := in.check(); err != nil {
		return out, err
	}
	raw, err := core.Call[ports.Talks](c, c.Worker(), worker.OpTalks, ports.Search{Text: in.Search})
	if err != nil {
		return out, err
	}
	out.Total, out.Found = raw.Total, raw.Found
	row := func(s ports.Stream) (r Row, project string) {
		r.Stream = s
		r.Title, project, r.Project = m.label(s)
		if a, ok := addr(s.Other); ok {
			r.Owner = wire.Shield(a)
			r.World = !s.Inner && ports.ReachOf(a, nil) == ports.Public
		}
		return r, project
	}
	at := map[string]int{}
	sides := []map[string]bool{}
	for _, s := range raw.Streams {
		out.Closing += s.Closing
		out.Left += s.Left
		if s.Inner && !in.Inner {
			out.Inner += s.Count
			continue
		}
		if in.Show != "both" && in.Show != s.Direction {
			continue
		}
		r, project := row(s)
		if r.Owner != "" && s.Direction == ports.In && !slices.Contains(out.Shields, r.Owner) {
			out.Shields = append(out.Shields, r.Owner)
		}
		g := Group{}
		switch in.Group {
		case "project":
			g.Key, g.Title, g.Kind = project, r.Project, "project"
		case "program":
			g.Key, g.Title, g.Kind = s.Unit.ID+"\x00"+r.Title, r.Title, s.Unit.Kind
		case "target":
			g.Key, g.Title = s.Other, s.Other
			if r.Owner != "" { // its addresses change all the time
				g.Key, g.Title, g.Kind = "shield "+r.Owner, r.Owner, "shield"
			}
		case "door":
			g.Key, g.Title, g.Door, g.Kind = s.Direction+strconv.Itoa(s.Door), strconv.Itoa(s.Door), s.Door, s.Direction
		}
		i, ok := at[g.Key]
		if !ok {
			i = len(out.Groups)
			at[g.Key] = i
			g.Rows = []Row{}
			out.Groups, sides = append(out.Groups, g), append(sides, map[string]bool{})
		}
		p := &out.Groups[i]
		p.Count += s.Count
		if s.Direction == ports.In {
			p.Incoming += s.Count
		} else {
			p.Outgoing += s.Count
		}
		p.Closing, p.Left = p.Closing+s.Closing, p.Left+s.Left
		p.Received, p.Sent = p.Received+s.Received, p.Sent+s.Sent
		p.SinceMs = max(p.SinceMs, s.SinceMs)
		p.Forgets = p.Left >= forgotten
		sides[i][s.Other] = true
		if len(p.Rows) < rowsFirst || g.Key == in.Open && len(p.Rows) < rowsMost { // the largest come first
			p.Rows = append(p.Rows, r)
		} else {
			p.More++
		}
	}
	for i := range out.Groups {
		out.Groups[i].Others = len(sides[i])
	}
	slices.SortStableFunc(out.Groups, func(a, b Group) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Key, b.Key))
	})
	if len(out.Groups) > groupsMost {
		out.More, out.Groups = len(out.Groups)-groupsMost, out.Groups[:groupsMost]
	}
	for _, s := range raw.Singles {
		r, _ := row(s.Stream)
		out.Singles = append(out.Singles, Single{Row: r, Local: s.Local, Port: s.Port, State: s.State})
	}
	m.named(c, &out)
	if raw.Total >= many {
		f := fault.Spec("NET-03-E1").With("count", raw.Total)
		f.Message = thousands(raw.Total) + " connections. They are shown in groups."
		out.Notice = f
	}
	return out, nil
}

func thousands(n int) string {
	if n < 1000 {
		return strconv.Itoa(n)
	}
	return thousands(n/1000) + fmt.Sprintf(",%03d", n%1000)
}

// named looks up the names of the addresses that are shown first. Without an
// answer within a moment they come with the next picture.
func (m *Module) named(c *core.Ctx, out *Talks) {
	if m.k.Settings.String(setAsk) == askOff {
		return // this server asks nobody outside
	}
	var l []string
	see := func(r Row) {
		if r.World && len(l) < 50 && !slices.Contains(l, r.Other) {
			l = append(l, r.Other)
		}
	}
	for _, s := range out.Singles {
		see(s.Row)
	}
	for _, g := range out.Groups {
		for i, r := range g.Rows {
			if i < 10 {
				see(r)
			}
		}
	}
	if len(l) == 0 {
		return
	}
	got, err := core.Call[worker.NamesOut](c, c.Worker(), worker.OpNames, worker.NamesIn{Addresses: l})
	if err != nil {
		return
	}
	for i := range out.Singles {
		out.Singles[i].Name = got.Names[out.Singles[i].Other]
	}
	for i := range out.Groups {
		g := &out.Groups[i]
		for j := range g.Rows {
			g.Rows[j].Name = got.Names[g.Rows[j].Other]
		}
	}
}
