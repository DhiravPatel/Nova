package hlp

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/updater"
)

// What is new (HLP-09): once after an update, at most three points that
// concern this person.

// Point is one thing that is different since a version.
type Point struct {
	Version string `json:"version"`
	Kind    string `json:"kind"` // removed, changed, security, new, fixed
	Module  string `json:"module,omitempty"`
	// Permission is needed for what the point is about.
	Permission string `json:"permission,omitempty"`
	Text       string `json:"text"`
	// Instead is what replaces something removed. It is told first.
	Instead string `json:"instead,omitempty"`
	// Open is the place where it appears: an application, and words after a
	// question mark.
	Open string `json:"open,omitempty"`
}

type NewsIn struct {
	// Modules are those of the applications that were opened in this browser.
	Modules []string `json:"modules,omitempty"`
}

type News struct {
	Version string `json:"version"`
	// Points are for the notice, at most three. Without one there is none.
	Points []Point `json:"points"`
	// Says is HLP-09-E1.
	Says string `json:"says,omitempty"`
	Next string `json:"next,omitempty"`
	// All is everything that is known, the newest version first.
	All []Point `json:"all"`
}

const mostPoints = 3

var order = []string{"removed", "changed", "security", "new", "fixed"}

func loadNews() (l []Point, err error) {
	b, err := files.ReadFile("data/news.json")
	if err == nil {
		err = json.Unmarshal(b, &l)
	}
	return l, err
}

// points are those of this version's own list, and for other versions those of
// the signed list of updates.
func (m *module) points() []Point {
	out := slices.Clone(m.news)
	have := map[string]bool{}
	for _, p := range out {
		have[p.Version] = true
	}
	if s, err := updater.LoadStatus(m.k.Dirs); err == nil && s.List != nil {
		for _, v := range s.List.Versions {
			if have[v.Version] || v.Channel == "nightly" {
				continue
			}
			for _, t := range v.Notes {
				if slices.Contains(order, t.Kind) {
					out = append(out, Point{Version: v.Version, Kind: t.Kind, Module: t.Module, Text: t.Text})
				}
			}
		}
	}
	// Nothing of a version that is not installed yet.
	out = slices.DeleteFunc(out, func(p Point) bool { return updater.Compare(p.Version, m.k.Version) > 0 })
	slices.SortStableFunc(out, func(a, b Point) int {
		if d := updater.Compare(b.Version, a.Version); d != 0 {
			return d
		}
		return slices.Index(order, a.Kind) - slices.Index(order, b.Kind)
	})
	return out
}

func (m *module) newsFor(c *core.Ctx, in NewsIn) (News, error) {
	out := News{Version: m.k.Version, Points: []Point{}, All: []Point{}}
	if len(in.Modules) > 100 {
		return out, fault.Invalid("modules", "These are too many modules.")
	}
	for _, p := range m.points() {
		if p.Permission == "" || c.Can(p.Permission) {
			out.All = append(out.All, p)
		}
	}
	how, _ := m.k.Settings.Get(c.Person.ID, newsAfter)
	seen := ""
	err := m.k.DB().QueryRowContext(c, `SELECT version FROM hlp_seen WHERE person=?`, c.Person.ID).Scan(&seen)
	if none(err) {
		// Whoever is here for the first time misses nothing.
		_, err := m.seen(c, struct{}{})
		return out, err
	}
	if err != nil || how == "never" || updater.Compare(seen, m.k.Version) >= 0 {
		return out, err
	}
	used, err := m.used(c, in.Modules)
	if err != nil {
		return out, err
	}
	versions := map[string]bool{}
	for _, p := range out.All {
		if updater.Compare(p.Version, seen) <= 0 {
			continue
		}
		versions[p.Version] = true
		if how == "all" || p.Module == "" || used[p.Module] {
			out.Points = append(out.Points, p)
		}
	}
	slices.SortStableFunc(out.Points, func(a, b Point) int { return slices.Index(order, a.Kind) - slices.Index(order, b.Kind) })
	out.Points = out.Points[:min(len(out.Points), mostPoints)]
	if len(versions) > 1 && len(out.Points) > 0 {
		f := fault.Spec("HLP-09-E1")
		out.Says, out.Next = strings.Replace(f.Message, "Six", word(len(versions)), 1), f.Next
	}
	return out, nil
}

// used are the modules that this person worked with in the last month.
func (m *module) used(c *core.Ctx, more []string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, x := range more {
		out[x] = true
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT DISTINCT substr(feature,1,3) FROM audit WHERE person=? AND at>=?`, c.Person.ID, core.FormatTime(m.now().AddDate(0, 0, -30)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var x string
		if err := rows.Scan(&x); err != nil {
			return nil, err
		}
		out[x] = true
	}
	return out, rows.Err()
}

func (m *module) seen(c *core.Ctx, _ struct{}) (struct{}, error) {
	_, err := m.k.Records.Exec(c, `INSERT INTO hlp_seen(person,version,at) VALUES(?,?,?) ON CONFLICT DO UPDATE SET version=excluded.version, at=excluded.at`, c.Person.ID, m.k.Version, core.FormatTime(m.now()))
	return struct{}{}, err
}

func word(n int) string {
	w := []string{"No", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten", "Eleven", "Twelve"}
	if n < len(w) {
		return w[n]
	}
	return fmt.Sprint(n)
}
