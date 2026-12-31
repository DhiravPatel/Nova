package dom

import (
	"fmt"
	"io"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	tableLife  = 30 * time.Minute
	tablesMax  = 4        // imported ones that wait in memory
	tableBytes = 16 << 20 // of a file
	problems   = 100      // that are shown
	oddPass    = 200      // entries that only the whole table shows to be wrong
	pageMax    = 1000
)

// table is an imported list that a person looks at before it counts.
type table struct {
	person, address string
	list            []Redirect
	until           time.Time
}

type findIn struct {
	ID    string `json:"id"`
	Text  string `json:"text,omitempty"`
	After string `json:"after,omitempty"`
	Limit int    `json:"limit,omitempty"`
}
type redirectPage struct {
	Redirects []Redirect `json:"redirects"`
	Total     int        `json:"total"`
}
type redirectsIn struct {
	namedIn
	Add    []Redirect  `json:"add"`
	Remove []string    `json:"remove"`
	All    *[]Redirect `json:"all,omitempty"`
	Token  string      `json:"token,omitempty"`
}
type redirectsOut struct {
	Count  int `json:"count"`
	Chains int `json:"chains"`
}
type Line struct {
	Line int    `json:"line"`
	Text string `json:"text"`
}
type tableRead struct {
	Redirects int        `json:"redirects"`
	Problems  []Line     `json:"problems"`
	Loops     []string   `json:"loops"`
	Sample    []Redirect `json:"sample"`
	Token     string     `json:"token"`
}

func (m *Module) redirectActions() {
	core.Handle(m.k, core.Action{Name: "domains.redirects.find", Feature: "DOM-06", Permission: "domains.read", Risk: core.View}, func(c *core.Ctx, in findIn) (redirectPage, error) {
		r, err := m.reach(c, in.ID)
		if err != nil {
			return redirectPage{Redirects: []Redirect{}}, err
		}
		return m.findRedirects(c, r, in.Text, in.After, in.Limit)
	})
	core.Handle(m.k, core.Action{Name: "domains.redirects.set", Feature: "DOM-06", Timeout: time.Minute}, m.setRedirects)
	// It changes nothing: the table waits for domains.redirects.set, which asks
	// for the confirmation. An upload cannot ask.
	core.Stream(m.k, core.Action{Name: "domains.redirects.read", Feature: "DOM-06", Risk: core.View}, m.readTable)
}

func (m *Module) findRedirects(c *core.Ctx, r *record, text, after string, limit int) (redirectPage, error) {
	out := redirectPage{Redirects: []Redirect{}, Total: r.Redirects}
	if limit <= 0 || limit > pageMax {
		limit = redirectsShown
	}
	if r.Redirects == 0 {
		return out, nil
	}
	if len(text) > 500 || len(after) > 2000 {
		return out, fault.Invalid("text", "This text is too long.")
	}
	like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(strings.TrimSpace(text)) + "%"
	if err := m.k.DB().QueryRowContext(c, `SELECT count(*) FROM dom_redirect WHERE address=?1 AND (source LIKE ?2 ESCAPE '\' OR target LIKE ?2 ESCAPE '\')`, r.ID, like).Scan(&out.Total); err != nil {
		return out, err
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT source, target, permanent FROM dom_redirect WHERE address=?1 AND source>?3 AND (source LIKE ?2 ESCAPE '\' OR target LIKE ?2 ESCAPE '\') ORDER BY source LIMIT ?4`, r.ID, like, after, limit)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var x Redirect
		if err := rows.Scan(&x.From, &x.To, &x.Permanent); err != nil {
			return out, err
		}
		out.Redirects = append(out.Redirects, x)
	}
	return out, rows.Err()
}

func (m *Module) setRedirects(c *core.Ctx, in redirectsIn) (out redirectsOut, err error) {
	r, err := m.live(c, in.ID, in.Name)
	if err != nil {
		return out, err
	}
	var all []Redirect
	switch {
	case in.Token != "":
		t := m.takeTable(in.Token, false)
		if t == nil || t.person != c.Person.ID || t.address != r.ID {
			return out, fault.New(410, "DOM-TABLE-GONE", "This table is no longer kept.", "Choose the file again.")
		}
		all = t.list
	case in.All != nil:
		all = *in.All
	case len(in.Add)+len(in.Remove) == 0:
		return out, fault.Invalid("add", "There is nothing to change.")
	}
	whole := all != nil
	var before, after []Redirect
	var chains []entrance.Chain
	err = m.exchange(c, func(d *draft) error {
		x, err := d.edit(r.ID)
		if err != nil {
			return err
		}
		if before, err = d.redirectsOf(c, r.ID); err != nil {
			return err
		}
		l := all
		if !whole {
			l = merge(before, in.Add, in.Remove)
		}
		if len(l) > entrance.MaxRedirects {
			return fault.Invalid("redirects", fmt.Sprintf("An address can have at most %d redirects.", entrance.MaxRedirects))
		}
		l = slices.Clone(l)
		for i := range l {
			l[i].From, l[i].To = strings.TrimSpace(l[i].From), strings.TrimSpace(l[i].To)
		}
		site := &entrance.Site{ID: r.ID, Names: x.Names, Redirects: l, Routes: forWeb(x.Routes)}
		loops, err := entrance.Loops(site)
		if err != nil {
			return err
		}
		if len(loops) > 0 {
			return fault.Spec("DOM-06-E1").With("from", loops[:min(len(loops), 50)])
		}
		if after, chains, err = entrance.Direct(site); err != nil {
			return err
		}
		d.redirects[r.ID] = after
		d.versions[r.ID] = changeWords(before, after)
		return nil
	})
	if err != nil {
		return out, err
	}
	if in.Token != "" {
		m.takeTable(in.Token, true)
	}
	added, removed, changed, permanent := countChanges(before, after)
	c.Note("added", added)
	c.Note("removed", removed)
	c.Note("changed", changed)
	c.Note("permanent", permanent)
	c.Note("count", len(after))
	c.EmitFor("route.changed", r.object(), core.Data{"name": r.name(), "path": "/", "target": mainLabel(m, r), "redirects": len(after)})
	return redirectsOut{len(after), len(chains)}, nil
}

func merge(before, add []Redirect, remove []string) []Redirect {
	gone := make(map[string]bool, len(add)+len(remove))
	for _, s := range remove {
		gone[strings.TrimSpace(s)] = true
	}
	for _, x := range add {
		gone[strings.TrimSpace(x.From)] = true
	}
	out := make([]Redirect, 0, len(before)+len(add))
	for _, x := range before {
		if !gone[x.From] {
			out = append(out, x)
		}
	}
	return append(out, add...)
}

func countChanges(before, after []Redirect) (added, removed, changed, permanent int) {
	old := make(map[string]Redirect, len(before))
	for _, x := range before {
		old[x.From] = x
	}
	for _, x := range after {
		if x.Permanent {
			permanent++
		}
		o, had := old[x.From]
		delete(old, x.From)
		if !had {
			added++
		} else if o != x {
			changed++
		}
	}
	return added, len(old), changed, permanent
}

func changeWords(before, after []Redirect) string {
	added, removed, changed, _ := countChanges(before, after)
	var l []string
	for _, x := range []struct {
		n    int
		what string
	}{{added, "added"}, {changed, "changed"}, {removed, "removed"}} {
		if x.n > 0 {
			l = append(l, plural(x.n, "redirect")+" "+x.what)
		}
	}
	if l == nil {
		return "Redirects unchanged"
	}
	return strings.Join(l, ", ")
}

// ---- import ------------------------------------------------------------------------

func (m *Module) takeTable(token string, away bool) *table {
	m.tmu.Lock()
	defer m.tmu.Unlock()
	t := m.tables[token]
	if t != nil && t.until.Before(m.now()) {
		t, away = nil, true
	}
	if away {
		delete(m.tables, token)
	}
	return t
}

func (m *Module) keepTable(t *table) string {
	m.tmu.Lock()
	defer m.tmu.Unlock()
	for k, x := range m.tables {
		if x.until.Before(m.now()) || x.person == t.person && x.address == t.address {
			delete(m.tables, k)
		}
	}
	for len(m.tables) >= tablesMax {
		first := ""
		for k, x := range m.tables {
			if first == "" || x.until.Before(m.tables[first].until) {
				first = k
			}
		}
		delete(m.tables, first)
	}
	k := newToken()
	m.tables[k] = t
	return k
}

func (m *Module) readTable(c *core.Ctx, in idIn, s *rpc.Stream) error {
	r, err := m.reach(c, in.ID)
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(s.Reader(), tableBytes+1))
	if err != nil {
		return err
	}
	if len(raw) > tableBytes {
		return fault.New(413, "DOM-TABLE-TOO-LARGE", "This file is larger than 16 MB.", "Leave out other columns, or use a pattern with * for many addresses.")
	}
	l, out, err := parseTable(raw, r)
	if err != nil {
		return err
	}
	out.Token = m.keepTable(&table{c.Person.ID, r.ID, l, m.now().Add(tableLife)})
	return s.Send(out)
}

// parseTable understands what programs for tables and people write: CSV with
// commas or semicolons, tabs, or two addresses with spaces between them, with
// or without a line of titles.
func parseTable(raw []byte, r *record) ([]Redirect, tableRead, error) {
	out := tableRead{Problems: []Line{}, Loops: []string{}, Sample: []Redirect{}}
	text := plainText(raw)
	bad := func(n int, s string) {
		if len(out.Problems) < problems {
			out.Problems = append(out.Problems, Line{n, s})
		}
	}
	lines := strings.Split(strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n"), "\n")
	sep := separator(lines)
	from, to, kind := 0, 1, 2
	first := true
	var l []Redirect
	var at []int // line of each entry
	seen := map[string]int{}
	rule := entrance.Rules{Folders: []string{"/srv"}}
	check := func(l []Redirect) error {
		return entrance.Check(&entrance.State{Oldest: "1.2", Sites: []entrance.Site{{ID: "x", Names: r.Names, Headers: headers, Redirects: l}}}, rule)
	}
	for i, s := range lines {
		n := i + 1
		if strings.TrimSpace(s) == "" || strings.HasPrefix(strings.TrimSpace(s), "#") {
			continue
		}
		if !utf8.ValidString(s) {
			bad(n, "This line has letters in an unknown encoding. Save the file as UTF-8.")
			first = false
			continue
		}
		f := cut(s, sep)
		if first {
			first = false
			if !addressLike(f[0]) && (len(f) < 2 || !addressLike(f[1])) {
				from, to, kind = titles(f)
				continue
			}
		}
		if len(f) <= max(from, to) || f[from] == "" || f[to] == "" {
			bad(n, "This line does not have two addresses: "+clip(s, 80))
			continue
		}
		x := Redirect{From: f[from], To: f[to]}
		if kind < len(f) {
			switch strings.ToLower(f[kind]) {
			case "301", "308", "permanent", "true", "yes", "1":
				x.Permanent = true
			}
		}
		var why string
		if x.From, why = below(x.From, r.Names); why != "" {
			bad(n, why)
			continue
		}
		if o, twice := seen[x.From]; twice {
			if l[o].To != x.To {
				bad(n, "“"+clip(x.From, 80)+"” is there twice. The first one counts, in line "+fmt.Sprint(at[o])+".")
			}
			continue
		}
		if err := check([]Redirect{x}); err != nil {
			if fault.From(err).Code == "DOM-06-E1" {
				bad(n, "“"+clip(x.From, 80)+"” leads to itself.")
			} else {
				bad(n, clip(x.From, 80)+": "+fault.From(err).Message)
			}
			continue
		}
		if len(l) == entrance.MaxRedirects {
			return nil, out, fault.New(413, "DOM-TABLE-TOO-LARGE", fmt.Sprintf("This table has more than %d redirects.", entrance.MaxRedirects), "Use a pattern with * for many addresses.")
		}
		seen[x.From] = len(l)
		l, at = append(l, x), append(at, n)
	}
	// Some mistakes only show in the whole table, such as the same address
	// written in two ways.
	for try := 0; ; try++ {
		err := check(l)
		f := fault.From(err)
		if err == nil || f.Code == "DOM-06-E1" {
			break
		}
		i, ok := f.Data["index"].(int)
		if !ok || try == oddPass {
			return nil, out, err
		}
		bad(at[i], clip(l[i].From, 80)+": "+f.Message)
		l, at = slices.Delete(l, i, i+1), slices.Delete(at, i, i+1)
	}
	if len(l) == 0 {
		return nil, out, fault.New(422, "DOM-TABLE-EMPTY", "No redirects were found in this file.", "Each line needs the old and the new address, for example: /old,/new").With("problems", out.Problems)
	}
	loops, err := entrance.Loops(&entrance.Site{ID: r.ID, Names: r.Names, Redirects: l, Routes: forWeb(r.Routes)})
	if err != nil {
		return nil, out, err
	}
	out.Loops = append(out.Loops, loops[:min(len(loops), problems)]...)
	out.Redirects = len(l)
	out.Sample = append(out.Sample, l[:min(len(l), 20)]...)
	return l, out, nil
}

// plainText removes the mark at the beginning, and reads the UTF-16 of some
// programs for tables.
func plainText(b []byte) string {
	if len(b) >= 2 && (b[0] == 0xff && b[1] == 0xfe || b[0] == 0xfe && b[1] == 0xff) {
		hi, lo := 1, 0
		if b[0] == 0xfe {
			hi, lo = 0, 1
		}
		u := make([]uint16, 0, len(b)/2)
		for i := 2; i+1 < len(b); i += 2 {
			u = append(u, uint16(b[i+hi])<<8|uint16(b[i+lo]))
		}
		return string(utf16.Decode(u))
	}
	return strings.TrimPrefix(string(b), "\ufeff")
}

// separator is the one that splits most of the first lines.
func separator(lines []string) byte {
	n := 0
	count := map[byte]int{}
	for _, s := range lines {
		if s = strings.TrimSpace(s); s == "" || s[0] == '#' {
			continue
		}
		for _, c := range []byte{'\t', ';', ','} {
			if strings.IndexByte(s, c) > 0 {
				count[c]++
			}
		}
		if n++; n == 50 {
			break
		}
	}
	best := byte(' ')
	for _, c := range []byte{'\t', ';', ','} {
		if count[c]*2 > n && (best == ' ' || count[c] > count[best]) {
			best = c
		}
	}
	return best
}

// cut splits a line. A quoted field may hold the separator, and "" stands for
// one quotation mark.
func cut(s string, sep byte) []string {
	if sep == ' ' {
		return strings.Fields(s)
	}
	var out []string
	for {
		s = strings.TrimLeft(s, " ")
		if strings.HasPrefix(s, `"`) {
			var b strings.Builder
			i := 1
			for ; i < len(s); i++ {
				if s[i] == '"' {
					if i+1 < len(s) && s[i+1] == '"' {
						i++
					} else {
						break
					}
				}
				b.WriteByte(s[i])
			}
			out = append(out, strings.TrimSpace(b.String()))
			s = s[min(i+1, len(s)):]
			i = strings.IndexByte(s, sep)
			if i < 0 {
				return out
			}
			s = s[i+1:]
			continue
		}
		f, rest, more := strings.Cut(s, string(sep))
		out = append(out, strings.TrimSpace(f))
		if !more {
			return out
		}
		s = rest
	}
}

func addressLike(s string) bool {
	return strings.HasPrefix(s, "/") || strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

// titles finds the columns by their names. The usual order is the fallback.
func titles(f []string) (from, to, kind int) {
	from, to, kind = -1, -1, -1
	for i, s := range f {
		s = strings.ToLower(s)
		has := func(l ...string) bool {
			return slices.ContainsFunc(l, func(w string) bool { return strings.Contains(s, w) })
		}
		switch {
		case kind < 0 && has("status", "code", "type", "kind", "permanent"):
			kind = i
		case to < 0 && (has("target", "destination", "new", "goal") || s == "to" || strings.HasSuffix(s, " to")):
			to = i
		case from < 0 && (has("from", "source", "old", "origin")):
			from = i
		}
	}
	if from < 0 || to < 0 {
		from, to = 0, 1
	}
	if kind < 0 {
		kind = 1 << 30
		if from+to == 1 {
			kind = 2
		}
	}
	return from, to, kind
}

// below turns a full old address into its path on this site.
func below(s string, own []string) (path, problem string) {
	if strings.HasPrefix(s, "/") {
		return s, ""
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		if strings.Contains(s, "://") || strings.ContainsAny(s, " ") {
			return s, "“" + clip(s, 80) + "” is not an address."
		}
		return "/" + s, "" // some lists leave out the first slash
	}
	n, err := entrance.ASCII(u.Hostname())
	if err != nil || !slices.Contains(own, n) {
		return s, "“" + clip(u.Hostname(), 80) + "” is not a name of this address."
	}
	_, rest, _ := strings.Cut(s, "://")
	i := strings.IndexByte(rest, '/')
	if i < 0 {
		return "/", ""
	}
	return rest[i:], ""
}
