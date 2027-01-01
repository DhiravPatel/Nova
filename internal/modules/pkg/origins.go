package pkg

import (
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
)

// Source is an origin with advice.
type Source struct {
	pkgapi.Source
	// Problem is PKG-08-E1 or PKG-08-E2.
	Problem *fault.Fault `json:"problem,omitempty"`
	// Others are packages of it that an own module of NOVA offers as well.
	Others []Other `json:"others"`
	Silent string  `json:"silent,omitempty"` // why it did not answer last time
}

type Other struct {
	Name  string `json:"name"`
	Newer string `json:"newer"`
}

// Sources is the list with the size of the risk.
type Sources struct {
	List   []Source `json:"list"`
	Family string   `json:"family"`
	System string   `json:"system"`
	Unsafe int      `json:"unsafe"`
}

var unsafe = []string{"no-key", "key-for-everything", "key-expired", "key-revoked", "key-unreadable", "trusted", "old", "other-system"}

func (m *Module) shown(s pkgapi.Source, silent []pkgapi.Silent) Source {
	out := Source{Source: s, Others: []Other{}}
	lists(&out.Suites, &out.Parts, &out.Names, &out.Only, &out.Warnings)
	if out.Keys == nil {
		out.Keys = []pkgapi.Key{}
	}
	switch {
	case slices.Contains(s.Warnings, "key-expired"):
		out.Problem = fault.Spec("PKG-08-E1")
		out.Problem.Message = "The key of “" + s.Name + "” has expired."
	case slices.Contains(s.Warnings, "other-system"):
		out.Problem = fault.Spec("PKG-08-E2")
	}
	for _, n := range s.Names {
		if w := newer(n); w != "" && !s.Own && len(out.Others) < 10 {
			out.Others = append(out.Others, Other{n, w})
		}
	}
	for _, x := range silent {
		a, suite, _ := strings.Cut(x.Address, " ")
		if x.Address != "" && (a == s.Address && slices.Contains(s.Suites, suite) || slices.Contains(s.Suites, x.Address)) {
			out.Silent = x.Why
		}
	}
	return out
}

func (m *Module) listSources(c *core.Ctx, _ struct{}) (Sources, error) {
	out := Sources{List: []Source{}}
	l, err := look(c, pkgapi.LookIn{What: pkgapi.LookSources})
	if err != nil {
		return out, err
	}
	st, err := look(c, pkgapi.LookIn{What: pkgapi.LookState})
	if err != nil {
		return out, err
	}
	out.Family, out.System = st.State.Family, st.State.System
	silent := m.silent(c)
	for _, s := range l.Sources {
		x := m.shown(s, silent)
		if s.On && slices.ContainsFunc(s.Warnings, func(w string) bool { return slices.Contains(unsafe, w) }) {
			out.Unsafe++
		}
		out.List = append(out.List, x)
	}
	return out, nil
}

// addIn adds a source. It is confirmed with its name.
type addIn struct {
	Name    string   `json:"name"`
	Address string   `json:"address"`
	Suites  []string `json:"suites,omitempty"`
	Parts   []string `json:"parts,omitempty"`
	Key     string   `json:"key,omitempty"`
	Print   string   `json:"print,omitempty"`
	// Replace is own (from the start) or everything.
	Replace string   `json:"replace,omitempty"`
	Only    []string `json:"only,omitempty"`
	Instead []string `json:"instead,omitempty"`
}

func (in addIn) Object() core.Object {
	return core.Object{Kind: "package-source", Name: orNobody(in.Name)}
}

type sourceIn struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (in sourceIn) Object() core.Object {
	return core.Object{Kind: "package-source", ID: in.ID, Name: orNobody(in.Name)}
}

// KeyInfo lets a person compare the fingerprint before anything is added.
type keyIn struct {
	Key string `json:"key"`
}

func (m *Module) origins() {
	core.Handle(m.k, core.Action{Name: "packages.sources", Feature: "PKG-08", Permission: "packages.read", Risk: core.View, Timeout: 90 * time.Second}, m.listSources)
	core.Handle(m.k, core.Action{Name: "packages.read-key", Feature: "PKG-08", Permission: "packages.read", Risk: core.View}, func(_ *core.Ctx, in keyIn) ([]pkgapi.Key, error) {
		if len(in.Key) > pkgapi.MostKey {
			return nil, fault.Invalid("key", "This is too long for a key.")
		}
		l, err := pkgapi.ReadKeys([]byte(in.Key), m.now())
		if l == nil {
			l = []pkgapi.Key{}
		}
		return l, err
	})
	act := func(name string) core.Action {
		return core.Action{Name: name, Feature: "PKG-08", Timeout: 3 * time.Minute}
	}
	core.Handle(m.k, act("packages.source-add"), func(c *core.Ctx, in addIn) (Source, error) {
		if !slices.Contains([]string{"", "own", "everything"}, in.Replace) {
			return Source{}, fault.Invalid("replace", "Choose only its own packages, or everything.")
		}
		c.Note("address", clip(in.Address))
		c.Note("key", in.Print)
		c.Note("replace", map[bool]string{true: "everything", false: "own"}[in.Replace == "everything"])
		c.Note("instead", len(in.Instead))
		o, err := core.Call[pkgapi.SourceOut](c, c.Helper(), pkgapi.OpSourceAdd, pkgapi.SourceIn{Name: in.Name, Address: in.Address, Suites: in.Suites, Parts: in.Parts, Key: in.Key, Print: in.Print, Everything: in.Replace == "everything", Only: in.Only, Instead: in.Instead})
		if err != nil {
			return Source{}, err
		}
		c.Note("source", o.Source.ID)
		c.EmitFor("package.source-added", core.Object{Kind: "package-source", ID: o.Source.ID, Name: o.Source.Name}, core.Data{"address": o.Source.Address, "key": in.Print, "limited": o.Source.Limited, "only": some(in.Only)})
		return m.shown(o.Source, nil), nil
	})
	turn := func(name string, back bool) {
		core.Handle(m.k, act(name), func(c *core.Ctx, in sourceIn) (Source, error) {
			l, err := look(c, pkgapi.LookIn{What: pkgapi.LookSources})
			if err != nil {
				return Source{}, err
			}
			i := slices.IndexFunc(l.Sources, func(s pkgapi.Source) bool { return s.ID == in.ID })
			if i < 0 {
				return Source{}, fault.New(404, "PKG-NO-SOURCE", "This source does not exist any more.", "Look at the list again.")
			}
			s := l.Sources[i]
			if s.Name != in.Name {
				return Source{}, fault.Invalid("name", "This is not the name of the source.")
			}
			c.Note("address", s.Address)
			c.Note("inUse", s.Used)
			var o pkgapi.SourceOut
			if back {
				o, err = core.Call[pkgapi.SourceOut](c, c.Helper(), pkgapi.OpSourceAdd, pkgapi.SourceIn{Back: in.ID})
			} else {
				o, err = core.Call[pkgapi.SourceOut](c, c.Helper(), pkgapi.OpSourceRemove, pkgapi.SourceRef{ID: in.ID})
			}
			if err != nil {
				return Source{}, err
			}
			if back {
				key := ""
				if len(s.Keys) > 0 {
					key = s.Keys[0].Print
				}
				c.EmitFor("package.source-added", core.Object{Kind: "package-source", ID: s.ID, Name: s.Name}, core.Data{"address": s.Address, "key": key, "limited": s.Limited, "only": some(s.Only)})
			}
			o.Source.Used, o.Source.Names = s.Used, s.Names
			return m.shown(o.Source, nil), nil
		})
	}
	turn("packages.source-remove", false)
	turn("packages.source-restore", true)
}

func clip(s string) string {
	if i := strings.LastIndexByte(s, '@'); i >= 0 {
		s = s[i+1:] // an account does not belong into the log
	}
	return s[:min(len(s), 200)]
}
