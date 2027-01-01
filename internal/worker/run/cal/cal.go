// Package cal is the calendar of the languages: until when each line gets
// corrections, and what usually has to change for the next one. It ships with
// NOVA apart from the list of downloads, says from which day it is, and can be
// brought up to date without a new NOVA.
package cal

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

//go:embed calendar.json
var built []byte

// Line is 24 of Node.js or 3.14 of Python.
type Line struct {
	Line  string `json:"line"`
	Name  string `json:"name,omitempty"`
	Start string `json:"start,omitempty"`
	LTS   string `json:"lts,omitempty"`   // from here on with long support
	Fixes string `json:"fixes,omitempty"` // from here on only important corrections
	End   string `json:"end"`
	// Changes is what usually has to change when a project comes to this line.
	Changes []string `json:"changes,omitempty"`
	Link    string   `json:"link,omitempty"`
}

type Language struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Source  string `json:"source"`
	Checked string `json:"checked"` // day of these data
	Lines   []Line `json:"lines"`   // the newest first
}

type Calendar struct {
	Languages []Language `json:"languages"`
}

// Built is the calendar that ships with NOVA.
func Built() Calendar {
	var c Calendar
	if err := json.Unmarshal(built, &c); err != nil {
		panic(err)
	}
	return c
}

// Checked is the day of the oldest part.
func (c Calendar) Checked() string {
	d := ""
	for _, l := range c.Languages {
		if d == "" || l.Checked < d {
			d = l.Checked
		}
	}
	return d
}

func (c Calendar) Language(id string) (Language, bool) {
	for _, l := range c.Languages {
		if l.ID == id {
			return l, true
		}
	}
	return Language{}, false
}

// LineOf names the line of a version: 24 for 24.1.0 of Node.js, 3.14 for
// 3.14.2 of Python.
func LineOf(lang, version string) string {
	p := strings.SplitN(version, ".", 3)
	if lang == "node" {
		return p[0]
	}
	if len(p) < 2 {
		return version
	}
	return p[0] + "." + p[1]
}

// Find returns a line of a language.
func (l Language) Find(line string) (Line, bool) {
	for _, x := range l.Lines {
		if x.Line == line {
			return x, true
		}
	}
	return Line{}, false
}

var lineRule = map[string]*regexp.Regexp{"node": regexp.MustCompile(`^[1-9]\d{0,2}$`), "python": regexp.MustCompile(`^3\.\d{1,2}$`)}

// Order compares two lines by their numbers.
func Order(a, b string) int {
	x, y := strings.Split(a, "."), strings.Split(b, ".")
	for i := range min(len(x), len(y)) {
		n, _ := strconv.Atoi(x[i])
		m, _ := strconv.Atoi(y[i])
		if n != m {
			return n - m
		}
	}
	return len(x) - len(y)
}

// Day reports whether s is a day that a calendar may hold.
func Day(s string) bool {
	t, err := time.Parse(time.DateOnly, s)
	return err == nil && t.Year() >= 2008 && t.Year() <= 2060
}

// ErrForm: this is no calendar.
var ErrForm = errors.New("this is no calendar of the languages")

func (l *Language) check() error {
	rule := lineRule[l.ID]
	if rule == nil || !Day(l.Checked) || len(l.Lines) < 3 || len(l.Lines) > 100 || len(l.Name) > 50 || len(l.Source) > 200 {
		return ErrForm
	}
	seen := map[string]bool{}
	for _, x := range l.Lines {
		if !rule.MatchString(x.Line) || seen[x.Line] || !Day(x.End) || len(x.Name) > 50 || len(x.Changes) > 20 || x.Link != "" && !strings.HasPrefix(x.Link, "https://") || len(x.Link) > 300 {
			return ErrForm
		}
		seen[x.Line] = true
		for _, d := range []string{x.Start, x.LTS, x.Fixes} {
			if d != "" && !Day(d) {
				return ErrForm
			}
		}
		for _, s := range x.Changes {
			if len(s) > 500 {
				return ErrForm
			}
		}
	}
	slices.SortFunc(l.Lines, func(a, b Line) int { return Order(b.Line, a.Line) })
	return nil
}

// Check reports whether a calendar can be used.
func (c *Calendar) Check() error {
	if len(c.Languages) == 0 || len(c.Languages) > len(lineRule) {
		return ErrForm
	}
	seen := map[string]bool{}
	for i := range c.Languages {
		if seen[c.Languages[i].ID] {
			return ErrForm
		}
		seen[c.Languages[i].ID] = true
		if err := c.Languages[i].check(); err != nil {
			return err
		}
	}
	return nil
}

// With takes over the languages of o. What o does not say about a line, such
// as the usual changes, stays.
func (c Calendar) With(o Calendar) Calendar {
	out := Calendar{Languages: slices.Clone(c.Languages)}
	for _, n := range o.Languages {
		i := slices.IndexFunc(out.Languages, func(l Language) bool { return l.ID == n.ID })
		if i < 0 {
			continue
		}
		old := out.Languages[i]
		n.Lines = slices.Clone(n.Lines)
		for j, x := range n.Lines {
			was, ok := old.Find(x.Line)
			if !ok {
				continue
			}
			if x.Changes == nil {
				n.Lines[j].Changes = was.Changes
			}
			if x.Link == "" {
				n.Lines[j].Link = was.Link
			}
			if x.Name == "" {
				n.Lines[j].Name = was.Name
			}
		}
		if n.Name == "" {
			n.Name = old.Name
		}
		out.Languages[i] = n
	}
	return out
}

// Official reads one of the two lists that the projects themselves publish.
func Official(b []byte, day string) (Calendar, error) {
	var raw map[string]struct {
		Start       string `json:"start"`
		LTS         string `json:"lts"`
		Maintenance string `json:"maintenance"`
		End         string `json:"end"`
		Codename    string `json:"codename"`
		First       string `json:"first_release"`
		Over        string `json:"end_of_life"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return Calendar{}, ErrForm
	}
	l := Language{ID: "node", Name: "Node.js", Source: "github.com/nodejs/Release", Checked: day}
	if _, ok := raw["3.12"]; ok {
		l = Language{ID: "python", Name: "Python", Source: "peps.python.org", Checked: day}
	}
	for k, v := range raw {
		x := Line{Line: strings.TrimPrefix(k, "v"), Name: v.Codename, Start: v.Start, LTS: v.LTS, Fixes: v.Maintenance, End: v.End}
		if l.ID == "python" {
			x.Start, x.End = month(v.First), month(v.Over)
		}
		if !lineRule[l.ID].MatchString(x.Line) { // 0.12 and 2.7 are long over
			continue
		}
		l.Lines = append(l.Lines, x)
	}
	c := Calendar{Languages: []Language{l}}
	return c, c.Check()
}

// month completes 2027-10 to its last day.
func month(s string) string {
	t, err := time.Parse("2006-01", s)
	if err != nil {
		return s
	}
	return t.AddDate(0, 1, -1).Format(time.DateOnly)
}

// Newer refuses an official list that knows less than the calendar here.
func (c Calendar) Newer(o Calendar) bool {
	for _, n := range o.Languages {
		old, ok := c.Language(n.ID)
		if !ok {
			continue
		}
		if n.Checked < old.Checked {
			return false
		}
		for _, x := range old.Lines {
			if _, ok := n.Find(x.Line); !ok {
				return false
			}
		}
	}
	return true
}

// ---- Loading -----------------------------------------------------------------

// Source loads the official lists.
type Source struct {
	Node, Python string // addresses, replaced by tests
	Client       *http.Client
}

func NewSource() *Source {
	return &Source{Node: "https://raw.githubusercontent.com/nodejs/Release/main/schedule.json", Python: "https://peps.python.org/api/release-cycle.json",
		Client: &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 10 * time.Second}}}
}

// Load returns both lists as they were published.
func (s *Source) Load(ctx context.Context) (out []json.RawMessage, err error) {
	for _, a := range []string{s.Node, s.Python} {
		r, err := http.NewRequestWithContext(ctx, http.MethodGet, a, nil)
		if err != nil {
			return nil, err
		}
		r.Header.Set("User-Agent", "nova-desktop")
		c := *s.Client
		c.CheckRedirect = func(n *http.Request, via []*http.Request) error {
			if len(via) > 3 || n.URL.Host != r.URL.Host || n.URL.Scheme != r.URL.Scheme {
				return errors.New("sent to another address")
			}
			return nil
		}
		x, err := c.Do(r)
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(x.Body, 1<<20))
		x.Body.Close()
		if err == nil && (x.StatusCode != http.StatusOK || !json.Valid(b)) {
			err = fmt.Errorf("%s answered %s", r.URL.Host, x.Status)
		}
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}
