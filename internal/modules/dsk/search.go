package dsk

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

const (
	searchTime = 80 * time.Millisecond // of the promised 100
	searchMax  = 200
)

// Found is one object that a person can open.
type Found struct {
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Place   string `json:"place,omitempty"`
	State   string `json:"state,omitempty"`
	Project string `json:"project,omitempty"`
}

// Query is what a Finder is asked. An empty Text asks for any objects; the
// answer is used to suggest a similar name.
type Query struct {
	Text    string // in small letters
	Project string
	Limit   int
}

// Finder searches the objects of one module. It returns only what the person
// behind c may see. It need not sort: the search ranks the names itself. It is
// left out for people without the permission, and ignored if it takes longer
// than 80 milliseconds.
type Finder struct {
	Name       string // the module, for example "SVC"
	Kinds      []string
	Permission string
	Find       func(c *core.Ctx, q Query) ([]Found, error)
}

// Search is the registry of finders: core.Use[*dsk.Search](k, "search").
type Search struct {
	k  *core.Kernel
	mu sync.RWMutex
	f  []Finder
}

// Add registers a finder. It may happen at any time.
func (s *Search) Add(f Finder) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.Name == "" || f.Find == nil || f.Permission == "" {
		panic("dsk: a finder needs a name, a permission and a function")
	}
	s.f = append(s.f, f)
}

func newSearch(k *core.Kernel) *Search {
	s := &Search{k: k}
	core.Handle(k, core.Action{Name: "search.query", Feature: "DSK-04", Permission: core.SignedIn, Risk: core.View}, s.query)
	return s
}

type searchIn struct {
	Text    string `json:"text"`
	Limit   int    `json:"limit"`
	Project string `json:"project"`
}

type searchOut struct {
	Results    []Found `json:"results"`
	Rebuilding bool    `json:"rebuilding,omitempty"`
	Suggestion string  `json:"suggestion,omitempty"`
}

func (s *Search) query(c *core.Ctx, in searchIn) (searchOut, error) {
	out := searchOut{Results: []Found{}}
	q := Query{Text: strings.ToLower(strings.Join(strings.Fields(in.Text), " ")), Project: in.Project, Limit: in.Limit}
	if utf8.RuneCountInString(q.Text) > 200 {
		return out, fault.Invalid("text", "Search for at most 200 characters.")
	}
	if q.Limit <= 0 || q.Limit > searchMax {
		q.Limit = 40
	}
	kind := ""
	s.mu.RLock()
	fs := slices.Clone(s.f)
	s.mu.RUnlock()
	// "service: nginx" limits the kind.
	if k, rest, ok := strings.Cut(q.Text, ":"); ok && slices.ContainsFunc(fs, func(f Finder) bool { return slices.Contains(f.Kinds, k) }) {
		kind, q.Text = k, strings.TrimSpace(rest)
	}
	if q.Text == "" {
		return out, nil
	}
	fs = slices.DeleteFunc(fs, func(f Finder) bool {
		return f.Permission != core.SignedIn && !c.Can(f.Permission) || kind != "" && !slices.Contains(f.Kinds, kind)
	})
	list, late := s.ask(c, fs, q)
	out.Rebuilding = late
	type hit struct {
		Found
		score int
	}
	hits := make([]hit, 0, len(list))
	for _, f := range list {
		if kind != "" && f.Kind != kind {
			continue
		}
		if n := score(strings.ToLower(f.Name), q.Text); n > 0 {
			if q.Project != "" && f.Project == q.Project {
				n += 1000
			}
			hits = append(hits, hit{f, n})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int {
		return cmp.Or(b.score-a.score, len(a.Name)-len(b.Name), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	// Loose matches only help when there is nothing better.
	if len(hits) > 0 && hits[0].score > 10 {
		hits = slices.DeleteFunc(hits, func(h hit) bool { return h.score%1000 <= 10 })
	}
	for _, h := range hits[:min(len(hits), q.Limit)] {
		out.Results = append(out.Results, h.Found)
	}
	if len(hits) == 0 && !late {
		all, _ := s.ask(c, fs, Query{Limit: 5000})
		out.Suggestion = suggest(all, q.Text)
	}
	return out, nil
}

// ask runs all finders side by side. A slow or broken one is left out, which
// the person is told.
func (s *Search) ask(c *core.Ctx, fs []Finder, q Query) (out []Found, late bool) {
	ctx, cancel := context.WithTimeout(c, searchTime)
	defer cancel()
	type answer struct {
		l   []Found
		err error
	}
	ch := make(chan answer, len(fs))
	for _, f := range fs {
		// Its own copy of the context, because it may outlive this wish.
		cc := *c.K.System(ctx, c.Action.Name, c.Action.Feature)
		cc.Person, cc.Session, cc.Meta = c.Person, c.Session, c.Meta
		go func() {
			defer func() {
				if v := recover(); v != nil {
					s.k.Log.Error("finder failed", "module", f.Name, "panic", v)
					ch <- answer{err: context.Canceled}
				}
			}()
			l, err := f.Find(&cc, q)
			ch <- answer{l, err}
		}()
	}
	for range fs {
		select {
		case a := <-ch:
			if a.err != nil {
				late = true
				continue
			}
			out = append(out, a.l...)
		case <-ctx.Done():
			return out, true
		}
	}
	return out, late
}

// score rates a name: the whole name, its beginning, the beginning of a word,
// any part, all words somewhere, and at last the letters in order.
func score(name, text string) int {
	if name == text {
		return 100
	}
	if i := strings.Index(name, text); i == 0 {
		return 80
	} else if i > 0 {
		if r, _ := utf8.DecodeLastRuneInString(name[:i]); !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			return 60
		}
		return 40
	}
	words := strings.Fields(text)
	if len(words) > 1 && !slices.ContainsFunc(words, func(w string) bool { return !strings.Contains(name, w) }) {
		return 30
	}
	if len(text) >= 3 && inOrder(name, text) {
		return 10
	}
	return 0
}

func inOrder(name, text string) bool {
	for _, r := range text {
		i := strings.IndexRune(name, r)
		if i < 0 {
			return false
		}
		name = name[i+utf8.RuneLen(r):]
	}
	return true
}

// suggest finds the name with the fewest differences.
func suggest(all []Found, text string) string {
	best, at := 1+min(2, len(text)/3), ""
	for _, f := range all {
		name := strings.ToLower(f.Name)
		base, _, _ := strings.Cut(name, ".")
		for _, n := range []string{name, base} {
			if d := distance(n, text, best); d < best {
				best, at = d, f.Name
				if n == base {
					at = f.Name[:len(base)]
				}
			}
		}
	}
	return at
}

// distance counts changed, missing, added and exchanged letters.
func distance(a, b string, most int) int {
	x, y := []rune(a), []rune(b)
	if len(x)-len(y) >= most || len(y)-len(x) >= most {
		return most
	}
	before, last, now := make([]int, len(y)+1), make([]int, len(y)+1), make([]int, len(y)+1)
	for j := range last {
		last[j] = j
	}
	for i := 1; i <= len(x); i++ {
		now[0] = i
		for j := 1; j <= len(y); j++ {
			c := 1
			if x[i-1] == y[j-1] {
				c = 0
			}
			now[j] = min(last[j]+1, now[j-1]+1, last[j-1]+c)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				now[j] = min(now[j], before[j-2]+1)
			}
		}
		before, last, now = last, now, before
	}
	return last[len(y)]
}

// Index is a list of names in memory for modules whose objects are not at hand
// at once. It is kept up to date by events. Its Find can be used in a Finder.
type Index struct {
	mu    sync.RWMutex
	at    map[string]int
	items []indexed
	// May decides for one object, if the permission alone is not enough.
	May func(c *core.Ctx, f Found) bool
}

type indexed struct {
	Found
	lower string
}

func NewIndex() *Index { return &Index{at: map[string]int{}} }

func (x *Index) Put(f Found) {
	x.mu.Lock()
	defer x.mu.Unlock()
	e := indexed{f, strings.ToLower(f.Name)}
	if e.lower == f.Name {
		e.lower = f.Name // the same memory
	}
	key := f.Kind + "\x00" + f.ID
	if i, ok := x.at[key]; ok {
		x.items[i] = e
		return
	}
	x.at[key] = len(x.items)
	x.items = append(x.items, e)
}

func (x *Index) Remove(kind, id string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	key := kind + "\x00" + id
	i, ok := x.at[key]
	if !ok {
		return
	}
	last := len(x.items) - 1
	x.items[i] = x.items[last]
	x.at[x.items[i].Kind+"\x00"+x.items[i].ID] = i
	x.items = x.items[:last]
	delete(x.at, key)
}

// Find returns the best matches, at most twice the limit.
func (x *Index) Find(c *core.Ctx, q Query) ([]Found, error) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	var level [4][]Found
	most := 2 * q.Limit
	look := func(rate func(name, text string) int) error {
		for i, e := range x.items {
			if i%4096 == 0 && c.Err() != nil {
				return c.Err()
			}
			n := rate(e.lower, q.Text)
			if n == 0 {
				continue
			}
			b := 3
			switch {
			case n >= 80 || q.Project != "" && e.Project == q.Project:
				b = 0
			case n >= 60:
				b = 1
			case n >= 30:
				b = 2
			}
			if len(level[b]) < most && (x.May == nil || x.May(c, e.Found)) {
				level[b] = append(level[b], e.Found)
			}
		}
		return nil
	}
	// Loose matches cost more and are only looked for if nothing else fits.
	err := look(func(name, text string) int {
		if !strings.Contains(text, " ") && !strings.Contains(name, text) {
			return 0
		}
		return score(name, text)
	})
	if err == nil && len(level[0])+len(level[1])+len(level[2]) == 0 {
		err = look(score)
	}
	if err != nil {
		return nil, err
	}
	out := slices.Concat(level[:]...)
	return out[:min(len(out), most)], nil
}
