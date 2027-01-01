package ctr

import (
	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/rpc"
)

// forLogs is offered as "logs.containers": the Log Center shows the logs of
// containers beside those of services and files (LOG-01). Engine and name
// identify one, because its own identity is new after each update.
type forLogs struct{ m *Module }

func (f forLogs) LogItems() (out []logs.Item) {
	f.m.every(func(r *Row) {
		if r.Kept {
			return
		}
		at := f.m.place(r)
		name := r.Name
		if r.Application != "" {
			name = r.Application
		}
		out = append(out, logs.Item{Kind: "container", ID: at.ID, Name: name, At: at, Running: r.State == "running", Since: r.StartedAt, Needs: []string{"containers.logs"}})
	})
	return out
}

func (f forLogs) ref(id string) (ref api.Ref, ok bool) {
	f.m.every(func(r *Row) {
		if r.Engine+"/"+r.Name == id {
			ref, ok = api.Ref{Engine: r.Engine, ID: r.ID, Name: r.Name}, true
		}
	})
	return ref, ok
}

func (f forLogs) LogSource(c *core.Ctx, id string) (logs.Source, error) {
	r, ok := f.ref(id)
	if !ok {
		return logs.Source{}, fault.NotFound()
	}
	return f.m.source(c, r, ""), nil
}

func (f forLogs) LogSearch(c *core.Ctx, id string, in logs.SearchAsk) (*rpc.Call, error) {
	r, ok := f.ref(id)
	if !ok {
		return nil, fault.NotFound()
	}
	return core.Open(c, c.Broker(), api.OpLogSearch, api.LogSearchIn{Ref: r, Source: in.Source, Query: in.Query, Hide: in.Hide, Format: in.Format, Own: in.Own, After: in.After, Seconds: in.Seconds})
}

func (f forLogs) LogAround(c *core.Ctx, id string, in logapi.AroundIn) (logapi.AroundOut, error) {
	r, ok := f.ref(id)
	if !ok {
		return logapi.AroundOut{}, fault.NotFound()
	}
	return core.Call[logapi.AroundOut](c, c.Broker(), api.OpLogAround, api.LogAroundIn{Ref: r, Pos: in.Pos, Before: in.Before, Behind: in.Behind, Hide: in.Hide})
}
