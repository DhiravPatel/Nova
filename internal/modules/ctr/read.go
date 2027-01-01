package ctr

import (
	"encoding/json"
	"fmt"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/rpc"
)

type InspectIn struct {
	api.Ref
	View string `json:"view,omitempty"` // explained, raw
}

type InspectOut struct {
	api.Details
	State      string     `json:"state"`
	Reason     string     `json:"reason,omitempty"`
	Crashes    int        `json:"crashes,omitempty"`
	Use        string     `json:"use"` // of the engine
	Exception  *Exception `json:"exception,omitempty"`
	Dependents []string   `json:"dependents"`
	// Application as in Row.
	Application string `json:"application,omitempty"`
}

func (m *Module) known(kind string) (*engine, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.engines[kind]; e != nil {
		return e, nil
	}
	return nil, fault.New(409, "CTR-NOT-CONNECTED", "This container engine is not connected to NOVA.", "An administrator can connect it in the settings of Containers.")
}

func (m *Module) inspect(c *core.Ctx, in InspectIn) (out InspectOut, err error) {
	if in.View != "" && in.View != "explained" && in.View != "raw" {
		return out, fault.Invalid("view", "Choose the explained or the raw view.")
	}
	e, err := m.known(in.Engine)
	if err != nil {
		return out, err
	}
	out.Dependents = []string{}
	out.Details, err = core.Call[api.Details](c, c.Broker(), api.OpInspect, api.InspectIn{Ref: in.Ref, Rules: m.facts(c), Raw: in.View == "raw"})
	if err != nil {
		if fault.From(err).Code == "CTR-06-E1" {
			return out, m.vanished(c, in.Ref)
		}
		return out, err
	}
	m.apply(e, []api.Container{out.Container}, []string{in.ID})
	if r, _, ok := m.row(in.Engine, in.ID); ok {
		out.State, out.Reason, out.Crashes, out.Application = r.State, r.Reason, r.Crashes, r.Application
		for _, d := range m.dependents([]Row{r}) {
			out.Dependents = append(out.Dependents, d.Name)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out.Use = e.use
	if x, ok := m.rules.exceptions[in.ID]; ok && x.mark == out.Mark {
		out.Exception = &x
	}
	return out, nil
}

func (m *Module) changes(c *core.Ctx, in api.Ref) (api.ChangesOut, error) {
	if _, err := m.known(in.Engine); err != nil {
		return api.ChangesOut{}, err
	}
	return core.Call[api.ChangesOut](c, c.Broker(), api.OpChanges, in)
}

// Moment is one entry in the history of a container.
type Moment struct {
	At       string `json:"at"`
	Before   string `json:"before,omitempty"`
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
	ExitCode int    `json:"exitCode,omitempty"`
	By       string `json:"by,omitempty"`
}

func (m *Module) history(c *core.Ctx, in api.Ref) ([]Moment, error) {
	rows, err := m.k.Volatile.Read().QueryContext(c, `SELECT at,before,state,reason,code,person FROM ctr_history WHERE container=? AND engine=? ORDER BY n DESC LIMIT 200`, in.ID, in.Engine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Moment{}
	for rows.Next() {
		var x Moment
		if err := rows.Scan(&x.At, &x.Before, &x.State, &x.Reason, &x.ExitCode, &x.By); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

type RevealIn struct {
	api.Ref
	Variable string `json:"variable"`
}

func (i RevealIn) Object() core.Object {
	return core.Object{Kind: "container", ID: i.ID, Name: i.Name}
}

// reveal shows one covered value. The kernel has checked the identity freshly
// and writes the record, which has the name and never the value.
func (m *Module) reveal(c *core.Ctx, in RevealIn) (api.RevealOut, error) {
	if _, err := m.known(in.Engine); err != nil {
		return api.RevealOut{}, err
	}
	c.Note("variable", in.Variable)
	return core.Call[api.RevealOut](c, c.Broker(), api.OpReveal, api.RevealIn{Ref: in.Ref, Variable: in.Variable})
}

// ---- Logs (CTR-07) ---------------------------------------------------------

type LogsIn struct {
	Targets []api.Ref `json:"targets"`
	From    string    `json:"from,omitempty"` // lines, time, start
	Show    string    `json:"show,omitempty"` // all, output, errors
	logs.Ask
}

func (m *Module) source(c *core.Ctx, r api.Ref, show string) logs.Source {
	return logs.Source{Object: core.Object{Kind: "container", ID: r.ID, Name: r.Name}, Name: r.Name,
		Open: func(p logapi.Place) (*rpc.Call, error) {
			return core.Open(c, c.Broker(), api.OpLogs, api.LogsIn{Ref: r, Lines: p.Lines, Since: p.Since, Limit: p.Limit, Show: show, Follow: p.Limit == 0})
		},
		Head: func(raw json.RawMessage) (*redact.Prints, error) {
			var h api.LogsHead
			if err := json.Unmarshal(raw, &h); err != nil {
				return nil, fmt.Errorf("head of a log: %w", err)
			}
			return &h.Secrets, nil
		}}
}

func (m *Module) logs(c *core.Ctx, in LogsIn, s *rpc.Stream) error {
	if len(in.Targets) == 0 || len(in.Targets) > 20 {
		return fault.Invalid("targets", "Choose 1 to 20 containers.")
	}
	switch in.Show {
	case "", "all", "output", "errors":
	default:
		return fault.Invalid("show", "Choose everything, the output or the errors.")
	}
	switch in.From {
	case "", "lines", "start":
		in.Since = ""
	case "time":
		if in.Since == "" {
			return fault.Invalid("since", "Choose a time.")
		}
	default:
		return fault.Invalid("from", "Choose the last lines, a time or the last start.")
	}
	l, err := m.logCenter()
	if err != nil {
		return err
	}
	var src []logs.Source
	var names []string
	for _, t := range in.Targets {
		if _, err := m.known(t.Engine); err != nil {
			return err
		}
		x := m.source(c, t, in.Show)
		if in.From == "start" { // everything since then, up to the limit of the Log Center
			x.Begin = func(p logapi.Place) logapi.Place {
				if r, _, ok := m.row(t.Engine, t.ID); ok && r.StartedAt != "" {
					p.Since, p.Lines = core.ParseTime(r.StartedAt).UnixNano(), 0
				}
				return p
			}
		}
		src, names = append(src, x), append(names, t.Name)
	}
	if m.server().Production {
		if err := c.Record("done", core.Data{"containers": names}); err != nil {
			return err
		}
	}
	return l.Follow(c, s, in.Ask, src)
}
