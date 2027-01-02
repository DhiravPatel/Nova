package setmod

import (
	"context"
	"os"
	"slices"
	"strings"
	"unicode"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// Mark is what every window shows about this server (DSK-11).
type Mark struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Colour string `json:"colour"`
}

func (m Mark) Object() core.Object { return core.Object{Kind: "server", Name: m.Name} }

var colours = []string{"graphite", "blue", "teal", "green", "amber", "orange", "red", "magenta"}

// byLabel is the colour that a label starts with.
var byLabel = map[string]string{"production": "red", "staging": "amber", "test": "teal", "personal": "blue"}

func (m *module) loadMark(ctx context.Context) error {
	name, _ := os.Hostname()
	if r := []rune(name); len(r) > 40 {
		name = string(r[:40])
	}
	if name == "" {
		name = "server"
	}
	m.mark = Mark{Name: name, Label: "personal", Colour: byLabel["personal"]}
	_, err := m.fact(ctx, "mark", &m.mark)
	return err
}

func (m *module) look() core.Data {
	m.mu.RLock()
	defer m.mu.RUnlock()
	d := core.Data{"name": m.mark.Name, "label": m.mark.Label, "colour": m.mark.Colour, "production": m.mark.Label == "production", "zone": m.serverZone()}
	off, view := []string{}, []string{}
	for code, s := range m.states() {
		if s == stateOff {
			off = append(off, code)
		} else {
			view = append(view, code)
		}
	}
	slices.Sort(off)
	slices.Sort(view)
	d["off"], d["viewOnly"] = off, view
	if low, known := m.wanted(); known {
		d["lowMemory"] = low
	}
	return d
}

func tidy(field, v string, longest int) (string, error) {
	v = strings.TrimSpace(v)
	n := len([]rune(v))
	if n == 0 || n > longest || strings.ContainsFunc(v, func(r rune) bool { return !unicode.IsPrint(r) }) {
		if longest == 40 {
			return "", fault.Invalid(field, "Enter a name of 1 to 40 characters.")
		}
		return "", fault.Invalid(field, "Enter a label of 1 to 20 characters.")
	}
	return v, nil
}

func (m *module) registerMark() {
	core.Handle(m.k, core.Action{Name: "server.label.set", Feature: "DSK-11"}, func(c *core.Ctx, in Mark) (struct {
		Before Mark `json:"before"`
	}, error) {
		var out struct {
			Before Mark `json:"before"`
		}
		var err error
		if in.Name, err = tidy("name", in.Name, 40); err != nil {
			return out, err
		}
		if in.Label, err = tidy("label", in.Label, 20); err != nil {
			return out, err
		}
		// "Production" typed by hand must protect like the chosen one.
		if low := strings.ToLower(in.Label); byLabel[low] != "" {
			in.Label = low
		}
		if in.Colour == "" {
			if in.Colour = byLabel[in.Label]; in.Colour == "" {
				in.Colour = "graphite"
			}
		}
		if !slices.Contains(colours, in.Colour) {
			return out, fault.Invalid("colour", "Choose one of the offered colours.")
		}
		m.mu.Lock()
		out.Before = m.mark
		if err = m.keep(c, "mark", in); err == nil {
			m.mark = in
		}
		m.mu.Unlock()
		if err != nil {
			return out, err
		}
		c.Note("old", out.Before)
		c.Note("new", in)
		c.EmitFor("server.labelled", core.Object{Kind: "server", Name: in.Name}, core.Data{"name": in.Name, "label": in.Label, "colour": in.Colour})
		return out, nil
	})
}
