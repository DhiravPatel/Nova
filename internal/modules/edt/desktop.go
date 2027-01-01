package edt

import (
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/sec"
	"github.com/nova-desktop/nova/internal/worker/edt"
)

// Desktop is what an editor on the computer of the person needs to connect by
// itself (EDT-17). NOVA is not part of that connection.
type Desktop struct {
	Account string `json:"account"`
	// Host is empty if NOVA does not know how the person reaches the server.
	Host string `json:"host,omitempty"`
	Port int    `json:"port"`
	Path Name   `json:"path"`
	// Name of the project or folder, for the entry in the settings of SSH.
	Name string `json:"name"`
	// SSH: open, private (only some get there), closed or unknown.
	SSH string `json:"ssh"`
}

func (m *module) desktop(c *core.Ctx, in PathIn) (Desktop, error) {
	x, err := m.place(c, in.Path)
	if err != nil {
		return Desktop{}, err
	}
	out := Desktop{Account: c.Person.Account, Port: 22, Path: in.Path, Name: x.Name, SSH: "unknown"}
	if out.Name == "" {
		out.Name = in.Path.Base().Display()
	}
	if at, ok := core.Use[func(*core.Ctx) (string, int)](m.k, "ins.address"); ok {
		out.Host, out.Port = at(c)
	}
	if d, ok := core.Use[sec.Doors](m.k, "sec.doors"); ok {
		if r, err := d.Reach(c, "tcp", out.Port); err == nil {
			switch {
			case r.Inside, r.Who == "nobody":
				out.SSH = "closed"
			case r.World == "yes":
				out.SSH = "open"
			case r.Who == "private", r.Who == "list":
				out.SSH = "private"
			}
			if !r.Listens && out.SSH != "unknown" {
				out.SSH = "closed"
			}
		}
	}
	return out, nil
}

type PictureIn struct {
	URL string `json:"url"`
}

func (m *module) picture(c *core.Ctx, in PictureIn) (edt.PictureOut, error) {
	return core.Call[edt.PictureOut](c, c.Worker(), "edit.picture", edt.PictureIn{URL: in.URL})
}

func (m *module) registerDesktop() {
	core.Handle(m.k, core.Action{Name: "editor.desktop", Feature: "EDT-17", Permission: "projects.read", Risk: core.View}, m.desktop)
	// A picture from the internet in a document, after the person allowed it.
	core.Handle(m.k, core.Action{Name: "editor.picture", Feature: "EDT-14", Permission: "files.read", Risk: core.View}, m.picture)
}
