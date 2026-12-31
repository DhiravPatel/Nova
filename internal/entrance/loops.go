package entrance

import (
	"slices"
	"sort"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
)

// maxGrowth ends the search where patterns make a path longer with each step.
const maxGrowth = 50

// web follows visitors through the redirects of several sites.
type web struct {
	sites []*Site
	names map[string]int
	table []*table
	lanes [][]lane
	known map[string]int8 // site and path: 1 on the way, 2 ends well, 3 goes in a circle
}

func newWeb(sites ...*Site) (*web, error) {
	w := &web{names: map[string]int{}, known: map[string]int8{}}
	for i, s := range sites {
		t, err := readTable(s.Redirects)
		if err != nil {
			return nil, faultOf(err).With("site", s.ID)
		}
		l, err := lanes(s.Routes)
		if err != nil {
			return nil, faultOf(err).With("site", s.ID)
		}
		for _, n := range s.Names {
			w.names[n] = i
		}
		w.sites, w.table, w.lanes = append(w.sites, s), append(w.table, t), append(w.lanes, l)
	}
	return w, nil
}

func faultOf(err error) *fault.Fault { return fault.From(err) }

// next is where a visitor is sent from a path (as it is sent), and by which
// rule. No rule: the visitor has arrived.
func (w *web) next(site int, raw string) (to string, rule string, grows bool) {
	p, ok := canon(raw)
	if !ok {
		return "", "", false
	}
	_, query, _ := strings.Cut(raw, "?")
	if i, ok := w.table[site].find(p); ok {
		e := w.table[site].all[i]
		return e.to.at(e.from.rest(raw), query), e.text, e.to.rest
	}
	for _, l := range w.lanes[site] {
		if l.matches(p) {
			if l.route.Target.Kind != Leads {
				return "", "", false
			}
			return l.to.at(l.rest(raw), query), l.route.Path, l.to.rest
		}
	}
	return "", "", false
}

// stay finds the site to which an address belongs.
func (w *web) stay(site int, to string) (int, string, bool) {
	if strings.HasPrefix(to, "/") {
		return site, to, true
	}
	_, rest, _ := strings.Cut(to, "://")
	i := strings.IndexByte(rest, '/')
	if i < 0 {
		return 0, "", false
	}
	host, port, _ := strings.Cut(rest[:i], ":")
	n, ok := w.names[host]
	return n, rest[i:], ok && (port == "" || port == "443" || port == "80")
}

// circle returns the rules that send a visitor in a circle.
func (w *web) circle(site int, raw string) []string {
	type step struct {
		key, rule string
	}
	var way []step
	verdict, grown := int8(2), 0
	var found, marks []string
	for {
		path, _, _ := strings.Cut(raw, "?")
		p, ok := canon(path)
		if !ok {
			break
		}
		key := w.sites[site].ID + " " + p
		if v := w.known[key]; v == 2 || v == 3 {
			verdict = v
			break
		} else if v == 1 {
			verdict = 3
			for i := range way {
				if way[i].key == key {
					way = way[i:]
					break
				}
			}
			for _, s := range way {
				found = append(found, s.rule)
			}
			break
		}
		to, rule, grows := w.next(site, path)
		if rule == "" {
			break
		}
		w.known[key] = 1
		marks = append(marks, key)
		way = append(way, step{key, rule})
		if grows {
			if grown++; grown > maxGrowth {
				verdict = 3
				seen := map[string]bool{}
				for _, s := range way[len(way)/2:] {
					if !seen[s.rule] {
						seen[s.rule] = true
						found = append(found, s.rule)
					}
				}
				break
			}
		}
		if site, raw, ok = w.stay(site, to); !ok {
			break
		}
	}
	for _, k := range marks {
		w.known[k] = verdict
	}
	return found
}

// loops searches from every redirect.
func (w *web) loops() []string {
	var out []string
	seen := map[string]bool{}
	add := func(site int, raw string) {
		for _, r := range w.circle(site, raw) {
			if !seen[r] {
				seen[r] = true
				out = append(out, r)
			}
		}
	}
	for i := range w.sites {
		for _, e := range w.table[i].all {
			add(i, encode(e.from.path))
			if e.from.pattern {
				add(i, encode(e.from.path)+"x")
				add(i, encode(e.from.path)+"x/y")
			}
		}
		for _, l := range w.lanes[i] {
			if l.route.Target.Kind == Leads {
				p := encode(strings.Replace(l.path, "*", "x", 1))
				add(i, p)
				add(i, strings.TrimSuffix(p, "/")+"/x")
			}
		}
	}
	return out
}

// Loops returns the rules (Redirect.From, or Route.Path of redirects) that
// send visitors in a circle (DOM-06-E1), also over other names of the site.
func Loops(s *Site) ([]string, error) {
	w, err := newWeb(s)
	if err != nil {
		return nil, err
	}
	return w.loops(), nil
}

// Chain are redirects of which one leads to the next.
type Chain struct {
	From []string `json:"from"`
	To   string   `json:"to"` // the end
}

// Direct replaces chains with direct redirects. What cannot be said with one
// rule stays; it works as before, with one step more. A direct one is
// permanent only if the whole way was.
func Direct(s *Site) ([]Redirect, []Chain, error) {
	w, err := newWeb(s)
	if err != nil {
		return nil, nil, err
	}
	t := w.table[0]
	// Beginnings of all rules, to see whether a pattern leads to one way only.
	starts := make([]string, 0, len(t.all))
	for _, e := range t.all {
		starts = append(starts, e.from.path)
	}
	slices.Sort(starts)
	out, chains := append([]Redirect{}, s.Redirects...), []Chain{}
	for i, e := range t.all {
		way, to, permanent := []string{e.text}, e.to, e.permanent
		seen := map[int]bool{i: true}
		for {
			n, joined, ok := w.join(to, starts)
			if !ok || seen[n] {
				break
			}
			seen[n] = true
			way, to, permanent = append(way, t.all[n].text), joined, permanent && t.all[n].permanent
		}
		if len(way) > 1 && len(to.String()) <= maxTo {
			out[i].To, out[i].Permanent = to.String(), permanent
			chains = append(chains, Chain{way, to.String()})
		}
	}
	return out, chains, nil
}

// join finds the redirect that every visitor of to meets next, and puts both together.
func (w *web) join(to goal, starts []string) (int, goal, bool) {
	t := w.table[0]
	raw := to.head
	if to.origin != "" {
		var ok bool
		if _, raw, ok = w.stay(0, to.origin+to.head); !ok {
			return 0, goal{}, false
		}
	}
	path, query, _ := strings.Cut(raw, "?")
	p, ok := canon(path)
	if !ok {
		return 0, goal{}, false
	}
	if !to.rest || strings.Contains(to.head, "?") {
		n, ok := t.find(p)
		if !ok {
			return 0, goal{}, false
		}
		e := t.all[n]
		if to.rest { // it stands in the query, which stays as it is
			next := goal{origin: e.to.origin, head: e.to.at(e.from.rest(path), "")[len(e.to.origin):], rest: true, tail: to.tail}
			next.head += map[bool]string{true: "&", false: "?"}[e.to.asks()] + query
			return n, next, true
		}
		return n, goal{origin: e.to.origin, head: e.to.at(e.from.rest(path), query)[len(e.to.origin):]}, true
	}
	// With {rest}: one pattern has to take everything that begins with p.
	n, ok := t.find(p)
	if !ok || !t.all[n].from.pattern || strings.Contains(to.tail, "?") {
		return 0, goal{}, false
	}
	at := sort.SearchStrings(starts, p)
	for ; at < len(starts) && strings.HasPrefix(starts[at], p); at++ {
		if starts[at] != t.all[n].from.path {
			return 0, goal{}, false
		}
	}
	e := t.all[n]
	if !e.to.rest {
		return n, e.to, true
	}
	return n, goal{origin: e.to.origin, head: e.to.head + e.from.rest(path), rest: true, tail: to.tail + e.to.tail}, true
}
