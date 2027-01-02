// Package hlp is the module for help and learning (HLP). Everything that it
// says is part of the program: it fits the installed version and needs no
// internet. Nothing is ever sent from here.
package hlp

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

const (
	learning  = "hlp.learning-mode"
	viewKey   = "hlp.view"
	newsAfter = "hlp.news-after-updates"
)

var steps = []string{`
CREATE TABLE hlp_view (person TEXT NOT NULL, window TEXT NOT NULL, view TEXT NOT NULL, PRIMARY KEY (person, window)) STRICT, WITHOUT ROWID;
CREATE TABLE hlp_seen (person TEXT PRIMARY KEY, version TEXT NOT NULL, at TEXT NOT NULL) STRICT, WITHOUT ROWID;
`}

type module struct {
	k        *core.Kernel
	features map[string]string // of every action
	articles map[string]*Article
	index    *index
	lib      *library
	news     []Point
	now      func() time.Time
	system   string // as in "Ubuntu 24.04"
}

// Short is an article without its text.
type Short struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	App    string `json:"app,omitempty"`
	Module string `json:"module,omitempty"`
}

type idIn struct {
	ID string `json:"id"`
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := register(k)
	return err
}

func register(k *core.Kernel) (*module, error) {
	m := &module{k: k, features: map[string]string{}, now: time.Now, system: systemName()}
	if err := k.Migrate("HLP", steps); err != nil {
		return nil, err
	}
	for _, d := range []core.SettingDef{
		{Key: learning, Kind: core.Bool, Default: false, Personal: true},
		{Key: viewKey, Kind: core.Choice, Default: normal, Options: views, Personal: true},
		{Key: newsAfter, Kind: core.Choice, Default: "for me", Options: []string{"for me", "all", "never"}, Personal: true},
	} {
		if err := k.Setting(d); err != nil {
			return nil, err
		}
	}
	var err error
	if m.articles, err = articles(); err != nil {
		return nil, err
	}
	if m.lib, err = loadLibrary(); err != nil {
		return nil, err
	}
	if m.news, err = loadNews(); err != nil {
		return nil, err
	}
	if err = m.buildIndex(); err != nil {
		return nil, err
	}

	view := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: core.SignedIn, Risk: core.View}
	}
	core.Handle(k, view("hlp.state", "HLP-07"), m.state)
	core.Handle(k, view("hlp.command", "HLP-01"), m.command)
	core.Handle(k, view("hlp.search", "HLP-05"), m.search)
	core.Handle(k, view("hlp.contents", "HLP-05"), func(*core.Ctx, struct{}) ([]Short, error) {
		out := make([]Short, 0, len(m.articles))
		for _, a := range sorted(m.articles) {
			out = append(out, Short{a.ID, a.Title, a.App, a.Module})
		}
		return out, nil
	})
	core.Handle(k, view("hlp.article", "HLP-05"), m.article)
	core.Handle(k, view("hlp.error", "HLP-06"), m.lookUp)
	core.Handle(k, core.Action{Name: "hlp.view.set", Feature: "HLP-07", Permission: core.SignedIn, Risk: core.Change}, m.setView)
	core.Handle(k, view("hlp.news", "HLP-09"), m.newsFor)
	core.Handle(k, core.Action{Name: "hlp.news.seen", Feature: "HLP-09", Permission: core.SignedIn, Risk: core.Change, Quiet: true}, m.seen)
	core.Handle(k, view("hlp.report.prepare", "HLP-08"), m.prepare)
	core.Handle(k, core.Action{Name: "hlp.report.attach", Feature: "HLP-08", Permission: "server.settings", Risk: core.Change}, m.attach)

	// Settings and actions of modules that start later belong to help as well.
	k.OnStart(func(context.Context) error {
		for _, a := range k.Actions() {
			m.features[a.Name] = a.Feature
		}
		if s, ok := core.Use[*dsk.Search](k, "search"); ok {
			s.Add(dsk.Finder{Name: "HLP", Kinds: []string{"article"}, Permission: core.SignedIn, Find: m.find})
		}
		return m.buildIndex()
	})
	return m, nil
}

func (m *module) find(_ *core.Ctx, q dsk.Query) ([]dsk.Found, error) {
	out := []dsk.Found{}
	for _, a := range sorted(m.articles) {
		if q.Text == "" || strings.Contains(strings.ToLower(a.Title), q.Text) || fuzzy(strings.ToLower(a.Title), q.Text) {
			out = append(out, dsk.Found{Kind: "article", ID: a.ID, Name: a.Title})
		}
	}
	return out[:min(len(out), max(q.Limit, 1))], nil
}

// fuzzy tells whether every word begins somewhere in the title.
func fuzzy(title, text string) bool {
	words := split(title)
	return !slices.ContainsFunc(split(text), func(w string) bool {
		return !slices.ContainsFunc(words, func(t string) bool { return strings.HasPrefix(t, w) })
	})
}

// fill puts the present values of settings into a sentence.
func (m *module) fill(c *core.Ctx, l []Span) []Span {
	l = slices.Clone(l)
	for i, s := range l {
		if s.Kind == "value" {
			l[i].To, l[i].Text = s.Text, m.present(c, s.Text)
		}
	}
	return l
}

// article gives a page with the present values of the settings in it. Values
// of the server are only for those who may see them.
func (m *module) article(c *core.Ctx, in idIn) (Article, error) {
	a := m.articles[in.ID]
	if a == nil {
		return Article{}, fault.NotFound()
	}
	out := *a
	out.Blocks = slices.Clone(a.Blocks)
	fill := func(l []Span) []Span { return m.fill(c, l) }
	for i, b := range out.Blocks {
		out.Blocks[i].Parts = fill(b.Parts)
		if b.Items != nil {
			items := make([][]Span, len(b.Items))
			for j, l := range b.Items {
				items[j] = fill(l)
			}
			out.Blocks[i].Items = items
		}
	}
	return out, nil
}

func none(err error) bool { return errors.Is(err, sql.ErrNoRows) }
