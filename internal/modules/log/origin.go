package logs

import (
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Item is a log that another module knows. Its identity stays the same when
// the thing behind it is replaced, so that views keep their meaning.
type Item struct {
	Kind string // container, program
	ID   string
	Name string
	// At is the thing as rights know it, with its project.
	At      core.Object
	Running bool
	// Since is when it began to run, if that is known (RFC 3339).
	Since string
	// Needs are the rights besides logs.read.
	Needs []string
}

// Origin is offered as "logs.containers", "logs.programs" and "logs.releases".
// The Log Center judges the rights; an origin only knows and reads.
type Origin interface {
	LogItems() []Item
	// LogSource follows, LogSearch streams scan.Part and LogAround returns
	// the entries beside a hit.
	LogSource(c *core.Ctx, id string) (Source, error)
	LogSearch(c *core.Ctx, id string, in SearchAsk) (*rpc.Call, error)
	LogAround(c *core.Ctx, id string, in logapi.AroundIn) (logapi.AroundOut, error)
}

// SearchAsk is one source of a search.
type SearchAsk struct {
	Source  int
	Query   scan.Query
	Hide    scan.Hide
	Format  string
	Own     string
	After   string
	Seconds int
}

// Target for a part that searches by logapi.SearchIn. Secrets of the server
// never go to a worker, so hide is left out there.
func (a SearchAsk) Target(t logapi.Target) logapi.SearchIn {
	t.Format, t.Own, t.After = a.Format, a.Own, a.After
	return logapi.SearchIn{Targets: []logapi.Target{t}, Query: a.Query, Seconds: a.Seconds}
}

// Program is an Origin's answer for the output that a worker keeps.
type Program struct {
	Object core.Object
	Name   string
	Part   core.Part
	ID     string // name of the folder
}

func (p Program) Source(c *core.Ctx) Source {
	return Source{Object: p.Object, Name: p.Name, Open: func(at logapi.Place) (*rpc.Call, error) {
		return core.Open(c, p.Part, logapi.OpFollow, logapi.FileIn{Program: p.ID, Place: at})
	}}
}

func (p Program) Search(c *core.Ctx, in SearchAsk) (*rpc.Call, error) {
	return core.Open(c, p.Part, logapi.OpSearch, in.Target(logapi.Target{Kind: logapi.Program, Name: p.ID}))
}

func (p Program) Around(c *core.Ctx, in logapi.AroundIn) (logapi.AroundOut, error) {
	in.Target, in.Hide = logapi.Target{Kind: logapi.Program, Name: p.ID}, scan.Hide{}
	return core.Call[logapi.AroundOut](c, p.Part, logapi.OpAround, in)
}

// Release went live shortly before something happened.
type Release struct {
	ID    string `json:"id"`
	App   string `json:"app"`
	Env   string `json:"env"`
	Title string `json:"title"`
	At    string `json:"at"`
}
