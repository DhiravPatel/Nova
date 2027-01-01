// Package edt is the EDT module of Core: opening and saving through the
// Session Worker, and the drafts, which are kept here.
package edt

import (
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/edt"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type Name = safefs.Name

const (
	setSaving = "edt.automatic-saving"
	setTidy   = "edt.format-when-saving"
	setLarge  = "edt.largest-file-for-full-editing"
)

type module struct {
	k *core.Kernel
	d *drafts

	styleMu  sync.Mutex
	mu       sync.Mutex
	accounts map[string]time.Time // accounts with helpers, and when one was asked for
	told     map[string]time.Time
}

func file(p Name) core.Object {
	return core.Object{Kind: "file", ID: p.Wire(), Name: p.Base().Display()}
}

type OpenIn struct {
	Path     Name   `json:"path"`
	Encoding string `json:"encoding,omitempty"`
	Raw      bool   `json:"raw,omitempty"`
}

type TextIn struct {
	Path     Name   `json:"path"`
	Encoding string `json:"encoding"`
	Raw      bool   `json:"raw,omitempty"`
	Version  string `json:"version"`
}

type SaveIn struct {
	Path Name   `json:"path"`
	Base string `json:"base"`
	edt.Form
	Size int64 `json:"size"`
	// Draft is deleted when the file was saved.
	Draft string `json:"draft,omitempty"`
}

func (in SaveIn) Object() core.Object { return file(in.Path) }

type spliceIn struct{ edt.SpliceIn }

func (in spliceIn) Object() core.Object { return file(in.Path) }

type WatchIn struct {
	Files []edt.Watched `json:"files"`
}

type Prefs struct {
	// AutomaticSaving: off, after-pause or when-leaving.
	AutomaticSaving *string `json:"automaticSaving,omitempty"`
	// Tidy: on, off or project.
	Tidy *string `json:"tidy,omitempty"`
}

type PrefsOut struct {
	Prefs
	// Largest is the size in bytes up to which files open for full editing.
	Largest int64 `json:"largest"`
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	err := errors.Join(
		k.Migrate("EDT", steps),
		k.Setting(core.SettingDef{Key: setSaving, Kind: core.Choice, Default: "off", Options: []string{"off", "after-pause", "when-leaving"}, Personal: true}),
		k.Setting(core.SettingDef{Key: setTidy, Kind: core.Choice, Default: "project", Options: []string{"on", "off", "project"}, Personal: true}),
		k.Setting(core.SettingDef{Key: setLarge, Kind: core.Int, Default: 20, Min: 1, Max: 200, Unit: "MB"}),
		k.Setting(core.SettingDef{Key: setHelpers, Kind: core.Choice, Default: "auto", Options: []string{"auto", "always", "ask", "never"}}),
		k.Setting(core.SettingDef{Key: setMemory, Kind: core.Int, Default: 0, Min: 0, Max: 16384, Unit: "MB"}),
		k.Setting(core.SettingDef{Key: setIdle, Kind: core.Int, Default: 15, Min: 5, Max: 60, Unit: "min"}),
		k.Setting(core.SettingDef{Key: setTrust, Kind: core.Choice, Default: "ask", Options: []string{"ask", "never"}}),
	)
	if err != nil {
		return err
	}
	d, err := newDrafts(k)
	if err != nil {
		return err
	}
	m := &module{k: k, d: d}
	k.OnStart(d.begin)

	view := func(name string) core.Action {
		return core.Action{Name: name, Feature: "EDT-01", Permission: "files.read", Risk: core.View}
	}
	core.Handle(k, view("editor.open"), m.open)
	core.Stream(k, view("editor.text"), func(c *core.Ctx, in TextIn, s *rpc.Stream) error {
		return m.pipe(c, "edit.text", edt.TextIn{Path: in.Path, Encoding: in.Encoding, Raw: in.Raw, Version: in.Version, Limit: m.limit()}, s)
	})
	core.Handle(k, view("editor.tree"), func(c *core.Ctx, in edt.TreeIn) (edt.TreeOut, error) {
		return core.Call[edt.TreeOut](c, c.Worker(), "edit.tree", in)
	})
	core.Handle(k, view("editor.files"), func(c *core.Ctx, in edt.FilesIn) (edt.FilesOut, error) {
		return core.Call[edt.FilesOut](c, c.Worker(), "edit.files", in)
	})
	core.Handle(k, view("editor.slice"), func(c *core.Ctx, in edt.SliceIn) (edt.SliceOut, error) {
		return core.Call[edt.SliceOut](c, c.Worker(), "edit.slice", in)
	})
	core.Handle(k, view("editor.find"), func(c *core.Ctx, in edt.FindIn) (edt.FindOut, error) {
		return core.Call[edt.FindOut](c, c.Worker(), "edit.find", in)
	})
	core.Stream(k, view("editor.watch"), func(c *core.Ctx, in WatchIn, s *rpc.Stream) error {
		return m.pipe(c, "edit.watch", edt.WatchIn{Files: in.Files, Limit: m.limit()}, s)
	})
	core.Handle(k, view("editor.prefs"), func(c *core.Ctx, _ struct{}) (PrefsOut, error) { return m.prefs(c), nil })
	core.Handle(k, core.Action{Name: "editor.setPrefs", Feature: "EDT-02", Quiet: true}, m.setPrefs)
	core.Stream(k, core.Action{Name: "editor.save", Feature: "EDT-02"}, m.save)
	core.Stream(k, core.Action{Name: "editor.splice", Feature: "EDT-02"}, m.splice)

	own := func(name string) core.Action {
		return core.Action{Name: name, Feature: "EDT-03", Permission: core.SignedIn, Risk: core.View}
	}
	core.Handle(k, own("editor.drafts"), d.list)
	core.Stream(k, own("editor.draft.store"), d.store)
	core.Stream(k, own("editor.draft.text"), d.text)
	core.Handle(k, own("editor.draft.discard"), d.discard)
	core.Handle(k, own("editor.draft.restore"), d.restore)

	m.registerPlaces()
	m.registerSearch()
	m.registerTasks()
	m.registerHelp()
	m.registerConfig()
	m.registerStyle()
	m.registerDesktop()
	return nil
}

func (m *module) limit() int64 { return int64(m.k.Settings.Int(setLarge)) << 20 }

func (m *module) open(c *core.Ctx, in OpenIn) (edt.File, error) {
	return core.Call[edt.File](c, c.Worker(), "edit.open", edt.OpenIn{Path: in.Path, Encoding: in.Encoding, Raw: in.Raw, Limit: m.limit()})
}

func (m *module) pipe(c *core.Ctx, op string, in any, s *rpc.Stream) error {
	call, err := core.Open(c, c.Worker(), op, in)
	if err != nil {
		return err
	}
	return core.Pipe(call, s)
}

func (m *module) prefs(c *core.Ctx) PrefsOut {
	a, _ := m.k.Settings.Get(c.Person.ID, setSaving)
	t, _ := m.k.Settings.Get(c.Person.ID, setTidy)
	as, ts := a.(string), t.(string)
	return PrefsOut{Prefs{&as, &ts}, m.limit()}
}

func (m *module) setPrefs(c *core.Ctx, in Prefs) (PrefsOut, error) {
	var errs []error
	if in.AutomaticSaving != nil {
		_, err := m.k.Settings.Set(c, c.Person.ID, c.Person.ID, setSaving, *in.AutomaticSaving)
		errs = append(errs, err)
	}
	if in.Tidy != nil {
		_, err := m.k.Settings.Set(c, c.Person.ID, c.Person.ID, setTidy, *in.Tidy)
		errs = append(errs, err)
	}
	return m.prefs(c), errors.Join(errs...)
}

// send passes the body of an upload on, completely or not at all, and returns
// the answer.
func send(c *core.Ctx, op string, in any, s *rpc.Stream) (out edt.Saved, err error) {
	call, err := core.Open(c, c.Worker(), op, in)
	if err != nil {
		return out, err
	}
	defer call.Close()
	go func() {
		for {
			f, err := s.Recv()
			if errors.Is(err, io.EOF) {
				_ = call.CloseSend()
				return
			}
			if err != nil {
				call.Close()
				return
			}
			if _, err := call.Write(f.Data); err != nil {
				return // the worker has answered already
			}
		}
	}()
	f, err := call.Recv()
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(f.Message, &out)
}

func (m *module) saved(c *core.Ctx, o edt.Saved) {
	c.Note("path", o.Path.Display())
	c.Note("size", o.Size)
	if o.Same {
		return
	}
	m.k.EmitTo(c.Person.ID, "file.saved", file(o.Path), core.Data{"path": o.Path.Wire(), "size": o.Size, "version": o.Version, "by": c.Person.Name})
}

func (m *module) save(c *core.Ctx, in SaveIn, s *rpc.Stream) error {
	c.Note("path", in.Path.Display())
	out, err := send(c, "edit.save", edt.SaveIn{Path: in.Path, Base: in.Base, Form: in.Form, Size: in.Size, Limit: m.limit()}, s)
	if err != nil {
		return err
	}
	m.saved(c, out)
	if in.Draft != "" {
		m.d.saved(c, c.Person.ID, in.Draft)
	}
	return s.Send(out)
}

func (m *module) splice(c *core.Ctx, in spliceIn, s *rpc.Stream) error {
	c.Note("path", in.Path.Display())
	out, err := send(c, "edit.splice", in.SpliceIn, s)
	if err != nil {
		return err
	}
	m.saved(c, out)
	return s.Send(out)
}

const day = 24 * time.Hour
