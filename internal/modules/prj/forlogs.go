package prj

import (
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/rpc"
)

// forLogs is offered as "logs.programs": the output of the parts of projects
// for the Log Center (LOG-01). An identity is project/part.
type forLogs struct{ m *Module }

func (f forLogs) LogItems() (out []logs.Item) {
	for _, p := range f.m.list(func(*Project) bool { return true }) {
		for _, a := range p.Parts {
			name := p.Name
			if len(p.Parts) > 1 {
				name += ": " + a.Name
			}
			out = append(out, logs.Item{Kind: "program", ID: p.ID + "/" + a.ID, Name: name, At: p.object(), Running: a.Now != nil && a.Now.Running(), Needs: []string{"projects.read"}})
		}
	}
	return out
}

func (f forLogs) program(c *core.Ctx, id string) (logs.Program, error) {
	project, part, _ := strings.Cut(id, "/")
	p := f.m.get(project)
	if p == nil || p.part(part) == nil {
		return logs.Program{}, fault.NotFound()
	}
	return logs.Program{Object: p.object(), Name: p.Name + ": " + p.part(part).Name, Part: c.WorkerOf(p.Account), ID: project + "-" + part}, nil
}

func (f forLogs) LogSource(c *core.Ctx, id string) (logs.Source, error) {
	p, err := f.program(c, id)
	return p.Source(c), err
}

func (f forLogs) LogSearch(c *core.Ctx, id string, in logs.SearchAsk) (*rpc.Call, error) {
	p, err := f.program(c, id)
	if err != nil {
		return nil, err
	}
	return p.Search(c, in)
}

func (f forLogs) LogAround(c *core.Ctx, id string, in logapi.AroundIn) (logapi.AroundOut, error) {
	p, err := f.program(c, id)
	if err != nil {
		return logapi.AroundOut{}, err
	}
	return p.Around(c, in)
}
