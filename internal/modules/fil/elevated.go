package fil

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/fil/protapi"
)

type protectedFile struct {
	protapi.File
	// ReasonNeeded: this is a production server.
	ReasonNeeded bool `json:"reasonNeeded"`
}

type protectedIn struct {
	Path    Name   `json:"path"`
	Version string `json:"version"` // on which the text is based; empty for a new file
	Content []byte `json:"content"`
	// Unchecked leaves out the test before saving.
	Unchecked bool   `json:"unchecked,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

func (i protectedIn) Object() core.Object { return ref(i.Path) }

type protectedBackIn struct {
	Path    Name   `json:"path"`
	ID      string `json:"id"`
	Version string `json:"version"`
	Reason  string `json:"reason,omitempty"`
}

func (i protectedBackIn) Object() core.Object { return ref(i.Path) }

func (m *module) production() bool {
	look, ok := core.Use[func() core.Data](m.k, "server.look")
	if !ok {
		return false
	}
	is, _ := look()["production"].(bool)
	return is
}

func (m *module) reason(s string) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > 300 || strings.ContainsFunc(s, unicode.IsControl) {
		return "", fault.Invalid("reason", "Write the reason as one line of at most 300 characters.")
	}
	if s == "" && m.production() {
		return "", fault.Invalid("reason", "This is a production server. Write why the file is changed.")
	}
	return s, nil
}

// elevated registers FIL-13: one protected file at a time, through the helper.
func (m *module) elevated() {
	k := m.k
	core.Handle(k, core.Action{Name: "files.elevated.read", Feature: "FIL-13", Risk: core.View, Fresh: core.Yes, Sensitive: true, Secret: true}, func(c *core.Ctx, in pathIn) (*protectedFile, error) {
		c.Note("path", in.Path)
		f, err := core.Call[protapi.File](c, c.Helper(), protapi.OpRead, protapi.ReadIn{Path: string(in.Path)})
		if err != nil {
			return nil, err
		}
		if f.Path != string(in.Path) {
			c.Note("real", Name(f.Path))
		}
		return &protectedFile{File: f, ReasonNeeded: m.production()}, nil
	})
	core.Handle(k, core.Action{Name: "files.elevated.versions", Feature: "FIL-13", Risk: core.View, Fresh: core.No}, func(c *core.Ctx, in pathIn) ([]protapi.Kept, error) {
		return core.Call[[]protapi.Kept](c, c.Helper(), protapi.OpVersions, protapi.ReadIn{Path: string(in.Path)})
	})
	core.Handle(k, core.Action{Name: "files.elevated.save", Feature: "FIL-13", Timeout: long}, func(c *core.Ctx, in protectedIn) (*protapi.Written, error) {
		why, err := m.reason(in.Reason)
		if err != nil {
			return nil, err
		}
		c.Note("path", in.Path)
		c.Note("reason", why)
		if in.Unchecked {
			c.Note("unchecked", true)
		}
		out, err := core.Call[protapi.Written](c, c.Helper(), protapi.OpWrite, protapi.WriteIn{
			Path: string(in.Path), Version: in.Version, Content: in.Content, Unchecked: in.Unchecked, Reason: why, By: c.Person.Name, Keep: int(k.Settings.Int("fil.versions-kept"))})
		return m.saved(c, out, why, err)
	})
	core.Handle(k, core.Action{Name: "files.elevated.restore", Feature: "FIL-13", Timeout: long}, func(c *core.Ctx, in protectedBackIn) (*protapi.Written, error) {
		why, err := m.reason(in.Reason)
		if err != nil {
			return nil, err
		}
		c.Note("path", in.Path)
		c.Note("reason", why)
		c.Note("from", in.ID)
		out, err := core.Call[protapi.Written](c, c.Helper(), protapi.OpRestore, protapi.RestoreIn{
			Path: string(in.Path), ID: in.ID, Version: in.Version, Reason: why, By: c.Person.Name, Keep: int(k.Settings.Int("fil.versions-kept"))})
		return m.saved(c, out, why, err)
	})
}

func (m *module) saved(c *core.Ctx, out protapi.Written, why string, err error) (*protapi.Written, error) {
	if err != nil {
		return nil, err
	}
	c.Note("difference", out.Diff)
	if out.Checked != "" {
		c.Note("checked", out.Checked)
	}
	if !out.Same {
		emit(c, "file.elevated-saved", ref(Name(out.Path)), core.Data{"path": Name(out.Path), "version": out.Version, "reason": why, "service": out.Service})
	}
	out.Diff = ""
	return &out, nil
}
