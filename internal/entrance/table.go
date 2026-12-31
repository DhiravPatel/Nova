package entrance

import (
	"cmp"
	"errors"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
)

var errStar = errors.New("A rule for redirects can have one *, at its end.")

// entry is a Redirect that was understood.
type entry struct {
	from      rule
	to        goal
	permanent bool
	text      string // Redirect.From as it was written
}

// table finds the redirect for a path in the same time for ten and for fifty
// thousand of them: an exact one first, then the longest pattern.
type table struct {
	all   []entry
	exact map[string]int
	stars map[string]int // by the text before *
	sizes []int          // lengths of those texts, longest first
}

// readTable refuses entries that are not understood or that exist twice.
func readTable(rs []Redirect) (*table, error) {
	t := &table{all: make([]entry, 0, len(rs)), exact: make(map[string]int, len(rs)), stars: map[string]int{}}
	size := map[int]bool{}
	for i, r := range rs {
		from, err := readPath(r.From)
		if err == nil && from.pattern && (!from.star || strings.Contains(from.path, "*")) {
			err = errStar
		}
		if err != nil {
			return nil, wrong("from", err.Error()).With("from", clip(r.From, 200)).With("index", i)
		}
		to, err := readGoal(r.To, orNone(from))
		if err != nil {
			return nil, wrong("to", err.Error()).With("from", clip(r.From, 200)).With("index", i)
		}
		m := t.exact
		if from.pattern {
			m = t.stars
			size[len(from.path)] = true
		}
		if old, ok := m[from.path]; ok {
			return nil, wrong("from", "This address is redirected twice.").With("from", clip(r.From, 200)).With("index", i).With("first", old)
		}
		m[from.path] = i
		t.all = append(t.all, entry{from, to, r.Permanent, r.From})
	}
	for n := range size {
		t.sizes = append(t.sizes, n)
	}
	slices.SortFunc(t.sizes, func(a, b int) int { return cmp.Compare(b, a) })
	return t, nil
}

// orNone: an exact redirect leaves nothing open, unlike a route.
func orNone(r rule) rule {
	if r.pattern {
		return r
	}
	return rule{}
}

func (t *table) find(p string) (int, bool) {
	if i, ok := t.exact[p]; ok {
		return i, true
	}
	for _, n := range t.sizes {
		if len(p) >= n {
			if i, ok := t.stars[p[:n]]; ok {
				return i, true
			}
		}
	}
	return 0, false
}

// patterns are the entries with *, longest first.
func (t *table) patterns() []entry {
	var out []entry
	for _, e := range t.all {
		if e.from.pattern {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b entry) int {
		return cmp.Or(cmp.Compare(len(b.from.path), len(a.from.path)), strings.Compare(a.from.path, b.from.path))
	})
	return out
}

func (t *table) exacts() []entry {
	var out []entry
	for _, e := range t.all {
		if !e.from.pattern {
			out = append(out, e)
		}
	}
	slices.SortFunc(out, func(a, b entry) int { return strings.Compare(a.from.path, b.from.path) })
	return out
}

// lane is a Route that was understood.
type lane struct {
	rule
	route Route
	to    goal // of a redirect
}

// lanes are the routes in the order in which they are tested: whichever names
// the most characters is first; if it is the same number, beginnings come
// before patterns.
func lanes(rs []Route) ([]lane, error) {
	out := make([]lane, 0, len(rs))
	for _, r := range rs {
		at, err := routeOf(r.Path)
		if err != nil {
			return nil, wrong("path", err.Error()).With("route", r.ID)
		}
		l := lane{rule: at, route: r}
		if r.Target.Kind == Leads {
			if l.to, err = readGoal(r.Target.To, at); err != nil {
				return nil, wrong("to", err.Error()).With("route", r.ID)
			}
		}
		out = append(out, l)
	}
	slices.SortStableFunc(out, func(a, b lane) int {
		return cmp.Or(cmp.Compare(b.weight(), a.weight()), compareBool(a.pattern, b.pattern), strings.Compare(a.String(), b.String()))
	})
	return out, nil
}

func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case b:
		return -1
	}
	return 1
}

// Order returns the routes in the order in which they are tested.
func Order(rs []Route) ([]Route, error) {
	ls, err := lanes(rs)
	if err != nil {
		return nil, err
	}
	out := make([]Route, len(ls))
	for i, l := range ls {
		out[i] = l.route
	}
	return out, nil
}

// Clash are two routes that match the same addresses (DOM-02-E2).
type Clash struct {
	Wins  string `json:"wins"` // id
	Loses string `json:"loses"`
}

// Same finds routes that contradict each other. The first one in the list
// wins, but Check accepts no such list.
func Same(rs []Route) []Clash {
	var out []Clash
	seen := map[string]string{}
	for _, r := range rs {
		at, err := routeOf(r.Path)
		if err != nil {
			continue
		}
		if first, ok := seen[at.String()]; ok {
			out = append(out, Clash{first, r.ID})
		} else {
			seen[at.String()] = r.ID
		}
	}
	return out
}

func wrong(field, message string) *fault.Fault { return fault.Invalid(field, message) }
