package weak

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Severities, the least first. Unknown is never left out of a report.
var Severities = []string{"low", "moderate", "high", "critical"}

const Unknown = "unknown"

// Rank is the place of a severity; unknown counts as moderate.
func Rank(s string) int {
	if i := slices.Index(Severities, s); i >= 0 {
		return i
	}
	return 1
}

// Source asks OSV (osv.dev) about exact versions, and CISA for the list of
// weaknesses that are being used for attacks. OSV learns the names and
// versions of packages from public registries and nothing else.
type Source struct {
	OSV   string // address, replaced by tests
	KEV   string
	Cache string // folder
	// Client is replaced by tests.
	Client *http.Client
	Now    func() time.Time

	mu sync.Mutex // one check at a time; the next one finds a full cache
}

const (
	osvAddress = "https://api.osv.dev"
	kevAddress = "https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json"

	batch     = 1000 // the most that OSV takes at once
	parallel  = 24
	answerMax = 64 << 20
	detailMax = 8 << 20
	keep      = 90 * 24 * time.Hour
	attacks   = 20 * time.Hour // the list of attacks is loaded once a day
	deadline  = 90 * time.Second
)

func New(cache string) *Source {
	return &Source{OSV: osvAddress, KEV: kevAddress, Cache: cache, Now: time.Now,
		Client: &http.Client{Timeout: 60 * time.Second, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 15 * time.Second, ResponseHeaderTimeout: 30 * time.Second, MaxIdleConnsPerHost: parallel, ForceAttemptHTTP2: true}}}
}

// Finding is one weakness in one package of the project.
type Finding struct {
	ID       string   `json:"id"`
	Names    []string `json:"names"` // other names of it, such as CVE-2021-23337
	Title    string   `json:"title"`
	Severity string   `json:"severity"`
	Link     string   `json:"link"`
	// Attacked: it is being used for attacks (since this day, by CISA).
	Attacked string `json:"attacked,omitempty"`
	// Malicious: the package itself is the attack.
	Malicious bool `json:"malicious,omitempty"`
	Package
	// Fixed is the first version without it; To the smallest one without all
	// that is known for this package. Empty: there is none.
	Fixed string `json:"fixed,omitempty"`
	To    string `json:"to,omitempty"`
}

// Result is the comparison of a list with what is known.
type Result struct {
	At       time.Time `json:"at"` // age of the oldest answer that was used
	Findings []Finding `json:"findings"`
	// Asked were compared, Private left out, Unknown could not be compared.
	Asked   int `json:"asked"`
	Private int `json:"private"`
	Unknown int `json:"unknown"`
	// Offline: why no new data could be loaded.
	Offline string `json:"offline,omitempty"`
	Attacks string `json:"attacks,omitempty"` // day of the list of attacks
}

type mark struct {
	ID       string `json:"id"`
	Modified string `json:"modified"`
}

type answer struct {
	At    time.Time `json:"at"`
	Marks []mark    `json:"marks,omitempty"`
}

type matches struct {
	Answers map[string]answer `json:"answers"`
}

type attackList struct {
	At   time.Time         `json:"at"`
	Date string            `json:"date"`
	Days map[string]string `json:"days"` // CVE to the day it was added
}

type event struct {
	Introduced   string `json:"introduced,omitempty"`
	Fixed        string `json:"fixed,omitempty"`
	LastAffected string `json:"last_affected,omitempty"`
}

type rangeOf struct {
	Type   string  `json:"type"`
	Events []event `json:"events"`
}

type affected struct {
	Package struct {
		Name string `json:"name"`
		Eco  string `json:"ecosystem"`
	} `json:"package"`
	Ranges   []rangeOf `json:"ranges,omitempty"`
	Versions []string  `json:"versions,omitempty"`
	Specific struct {
		Severity string `json:"severity,omitempty"`
	} `json:"database_specific,omitzero"`
}

// entry is a weakness as OSV describes it, as far as NOVA needs it.
type entry struct {
	ID        string   `json:"id"`
	Modified  string   `json:"modified"`
	Withdrawn string   `json:"withdrawn,omitempty"`
	Summary   string   `json:"summary"`
	Details   string   `json:"details,omitempty"`
	Aliases   []string `json:"aliases,omitempty"`
	Severity  []struct {
		Type  string `json:"type"`
		Score string `json:"score"`
	} `json:"severity,omitempty"`
	Affected []affected `json:"affected"`
	Specific struct {
		Severity string `json:"severity,omitempty"`
	} `json:"database_specific,omitzero"`
}

func key(p Package) string { return p.Eco + " " + p.Name + " " + p.Version }

// ErrNever: nothing could be asked and nothing is known from before.
var ErrNever = errors.New("there are no weakness data")

// Compare finds what is known about the packages. Without a connection the
// answers of earlier days are used, and the result says how old they are.
func (s *Source) Compare(ctx context.Context, list []Package, step func(name string, done, total int)) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	now := s.Now().UTC()
	out := Result{At: now, Findings: []Finding{}}
	var ask []Package
	for _, p := range list {
		if p.Private {
			out.Private++
			continue
		}
		ask = append(ask, p)
	}
	known := matches{Answers: map[string]answer{}}
	s.load("answers.json", &known)
	if known.Answers == nil {
		known.Answers = map[string]answer{}
	}
	step("asking", 0, len(ask))
	err := s.match(ctx, ask, known.Answers, now, func(n int) { step("asking", n, len(ask)) })
	if err != nil && ctx.Err() != nil && !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return out, ctx.Err()
	}
	if err != nil {
		out.Offline = err.Error()
	}
	ids := map[string]string{}
	for _, p := range ask {
		a, ok := known.Answers[key(p)]
		if !ok {
			out.Unknown++
			continue
		}
		out.Asked++
		if a.At.Before(out.At) {
			out.At = a.At
		}
		for _, m := range a.Marks {
			ids[m.ID] = m.Modified
		}
	}
	if len(ask) > 0 && out.Asked == 0 {
		return out, fmt.Errorf("%w: %s", ErrNever, out.Offline)
	}
	step("details", 0, len(ids))
	entries, lost, err := s.details(ctx, ids, func(n int) { step("details", n, len(ids)) })
	if err != nil {
		if out.Offline == "" {
			out.Offline = err.Error()
		}
	}
	a := s.attacks(ctx, now, out.Offline == "")
	out.Attacks = a.Date
	for _, p := range ask {
		m := known.Answers[key(p)].Marks
		if slices.ContainsFunc(m, func(x mark) bool { return lost[x.ID] }) {
			out.Unknown++ // what is known about it is incomplete
			out.Asked--
		}
		out.Findings = append(out.Findings, findings(p, m, entries, a.Days)...)
	}
	for k, x := range known.Answers {
		if now.Sub(x.At) > keep {
			delete(known.Answers, k)
		}
	}
	s.save("answers.json", known)
	return out, nil
}

// ---- Asking --------------------------------------------------------------------

func (s *Source) fetch(ctx context.Context, method, address string, body any, limit int64, into any) error {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		r = bytes.NewReader(b)
	}
	q, err := http.NewRequestWithContext(ctx, method, address, r)
	if err != nil {
		return err
	}
	q.Header.Set("User-Agent", "nova-desktop")
	if body != nil {
		q.Header.Set("Content-Type", "application/json")
	}
	c := *s.Client
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 || r.URL.Host != q.URL.Host || r.URL.Scheme != q.URL.Scheme {
			return errors.New("sent to another address")
		}
		return nil
	}
	a, err := c.Do(q)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err
		}
		return fmt.Errorf("%s: %w", q.URL.Host, err)
	}
	defer a.Body.Close()
	if a.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", q.URL.Host, a.Status)
	}
	b, err := io.ReadAll(io.LimitReader(a.Body, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = errors.New("the answer is too long")
	}
	if err == nil {
		err = json.Unmarshal(b, into)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", q.URL.Host, err)
	}
	return nil
}

// match asks which weaknesses are known for each version.
func (s *Source) match(ctx context.Context, list []Package, into map[string]answer, now time.Time, done func(int)) error {
	type question struct {
		Package struct {
			Name string `json:"name"`
			Eco  string `json:"ecosystem"`
		} `json:"package"`
		Version string `json:"version"`
		Page    string `json:"page_token,omitempty"`
	}
	type ask struct {
		q   question
		key string
	}
	var todo []ask
	for _, p := range list {
		a := ask{key: key(p)}
		a.q.Package.Name, a.q.Package.Eco, a.q.Version = p.Name, p.Eco, p.Version
		todo = append(todo, a)
	}
	got, n := map[string][]mark{}, 0
	for round := 0; len(todo) > 0; round++ {
		if round > 200 {
			return errors.New("the source does not come to an end")
		}
		now0 := todo[:min(batch, len(todo))]
		rest := todo[len(now0):]
		body := struct {
			Queries []question `json:"queries"`
		}{}
		for _, a := range now0 {
			body.Queries = append(body.Queries, a.q)
		}
		var r struct {
			Results []struct {
				Vulns []mark `json:"vulns"`
				Next  string `json:"next_page_token"`
			} `json:"results"`
		}
		if err := s.fetch(ctx, http.MethodPost, s.OSV+"/v1/querybatch", body, answerMax, &r); err != nil {
			return err
		}
		if len(r.Results) != len(now0) {
			return errors.New("the source answered something else")
		}
		var more []ask
		for i, x := range r.Results {
			a := now0[i]
			got[a.key] = append(got[a.key], x.Vulns...)
			if x.Next != "" {
				a.q.Page = x.Next
				more = append(more, a)
				continue
			}
			into[a.key] = answer{now, got[a.key]}
			n++
		}
		done(n)
		todo = append(more, rest...)
	}
	return nil
}

var idRule = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{2,80}$`)

// details reads the description of each weakness, from the cache if it has
// not changed since. lost are those that nothing is known about.
func (s *Source) details(ctx context.Context, ids map[string]string, done func(int)) (map[string]entry, map[string]bool, error) {
	out, lost := map[string]entry{}, map[string]bool{}
	var mu sync.Mutex
	var first error
	var wg sync.WaitGroup
	n := 0
	gate := make(chan struct{}, parallel)
	for id, modified := range ids {
		if !idRule.MatchString(id) {
			lost[id] = true
			continue
		}
		wg.Add(1)
		gate <- struct{}{}
		go func() {
			defer func() { <-gate; wg.Done() }()
			var old, e entry
			name := "osv-" + strings.ReplaceAll(id, ":", "_") + ".json"
			s.load(name, &old)
			e = old
			var err error
			if old.ID == "" || old.Modified != modified {
				if err = s.fetch(ctx, http.MethodGet, s.OSV+"/v1/vulns/"+url.PathEscape(id), nil, detailMax, &e); err == nil && e.ID != id {
					err = errors.New("the source answered something else")
				}
				if err != nil {
					e = old
				} else {
					e.Modified = modified // as the list of answers writes it
					if e.Summary == "" {
						e.Summary = e.Details
					}
					e.Details = ""
					s.save(name, e)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if n++; n%50 == 0 {
				done(n)
			}
			if err != nil && first == nil {
				first = err
			}
			if e.ID == "" {
				lost[id] = true
				return
			}
			out[id] = e
		}()
	}
	wg.Wait()
	return out, lost, first
}

func (s *Source) attacks(ctx context.Context, now time.Time, online bool) (l attackList) {
	s.load("attacks.json", &l)
	if !online || l.Days != nil && now.Sub(l.At) < attacks && !l.At.After(now) {
		return l
	}
	var r struct {
		Date string `json:"dateReleased"`
		List []struct {
			ID    string `json:"cveID"`
			Added string `json:"dateAdded"`
		} `json:"vulnerabilities"`
	}
	if err := s.fetch(ctx, http.MethodGet, s.KEV, nil, answerMax, &r); err != nil || len(r.List) == 0 {
		return l // the date of the earlier one is shown
	}
	l = attackList{At: now, Date: r.Date, Days: make(map[string]string, len(r.List))}
	for _, x := range r.List {
		l.Days[x.ID] = x.Added
	}
	s.save("attacks.json", l)
	return l
}

// ---- Cache -----------------------------------------------------------------------

func (s *Source) load(name string, into any) {
	b, err := os.ReadFile(filepath.Join(s.Cache, name))
	if err == nil {
		_ = json.Unmarshal(b, into)
	}
}

func (s *Source) save(name string, v any) {
	b, err := json.Marshal(v)
	if err != nil || os.MkdirAll(s.Cache, 0o700) != nil {
		return
	}
	f, err := os.CreateTemp(s.Cache, ".new-*")
	if err != nil {
		return
	}
	_, err = f.Write(b)
	if errors.Join(err, f.Close()) != nil || os.Rename(f.Name(), filepath.Join(s.Cache, name)) != nil {
		_ = os.Remove(f.Name())
	}
}

// ---- Judging ---------------------------------------------------------------------

func same(eco, a, b string) bool {
	if eco == PyPI {
		return normal(a) == normal(b)
	}
	return a == b
}

// fix tells whether a version is concerned, and the first later one that is
// not.
func (e entry) fix(eco, name, version string) (concerned bool, fixed string) {
	better := func(v string) {
		if Compare(eco, v, version) > 0 && (fixed == "" || Compare(eco, v, fixed) < 0) {
			fixed = v
		}
	}
	for _, a := range e.Affected {
		base, _, _ := strings.Cut(a.Package.Eco, ":")
		if base != eco || !same(eco, a.Package.Name, name) {
			continue
		}
		listed := slices.ContainsFunc(a.Versions, func(v string) bool { return v == version || Compare(eco, v, version) == 0 })
		concerned = concerned || listed
		for _, r := range a.Ranges {
			if r.Type == "GIT" {
				continue
			}
			in := false
			for _, v := range r.sorted(eco) {
				switch {
				case v.Introduced != "":
					if v.Introduced == "0" || Compare(eco, v.Introduced, version) <= 0 {
						in = true
					}
				case v.Fixed != "":
					if Compare(eco, v.Fixed, version) <= 0 {
						in = false
					} else if in {
						concerned = true
						better(v.Fixed)
						in = false
					}
				case v.LastAffected != "":
					if in && Compare(eco, v.LastAffected, version) >= 0 {
						concerned = true
					}
					in = false
				}
			}
			concerned = concerned || in
		}
	}
	return concerned, fixed
}

func (r *rangeOf) sorted(eco string) []event {
	l := slices.Clone(r.Events)
	at := func(e event) string { return e.Introduced + e.Fixed + e.LastAffected }
	slices.SortStableFunc(l, func(a, b event) int {
		x, y := at(a), at(b)
		switch {
		case x == y:
			return 0
		case x == "0":
			return -1
		case y == "0":
			return 1
		}
		return Compare(eco, x, y)
	})
	return l
}

func (e entry) severity(eco, name string) string {
	word := func(s string) string {
		switch s = strings.ToLower(s); s {
		case "medium":
			return "moderate"
		case "low", "moderate", "high", "critical":
			return s
		}
		return ""
	}
	if w := word(e.Specific.Severity); w != "" {
		return w
	}
	for _, a := range e.Affected {
		if w := word(a.Specific.Severity); w != "" && same(eco, a.Package.Name, name) {
			return w
		}
	}
	for _, x := range e.Severity {
		if f, ok := score(x.Score); ok && x.Type == "CVSS_V3" {
			switch {
			case f >= 9:
				return "critical"
			case f >= 7:
				return "high"
			case f >= 4:
				return "moderate"
			}
			return "low"
		}
	}
	return Unknown
}

// score is the base value of CVSS 3.
func score(vector string) (float64, bool) {
	if !strings.HasPrefix(vector, "CVSS:3.") {
		return 0, false
	}
	m := map[string]string{}
	for p := range strings.SplitSeq(vector, "/") {
		k, v, _ := strings.Cut(p, ":")
		m[k] = v
	}
	ok := true
	get := func(k string, t map[string]float64) float64 {
		v, has := t[m[k]]
		ok = ok && has
		return v
	}
	loss := map[string]float64{"H": 0.56, "L": 0.22, "N": 0}
	wide := m["S"] == "C"
	pr := map[string]float64{"N": 0.85, "L": 0.62, "H": 0.27}
	if wide {
		pr = map[string]float64{"N": 0.85, "L": 0.68, "H": 0.5}
	}
	iss := 1 - (1-get("C", loss))*(1-get("I", loss))*(1-get("A", loss))
	impact := 6.42 * iss
	if wide {
		impact = 7.52*(iss-0.029) - 3.25*math.Pow(iss-0.02, 15)
	}
	ease := 8.22 * get("AV", map[string]float64{"N": 0.85, "A": 0.62, "L": 0.55, "P": 0.2}) * get("AC", map[string]float64{"L": 0.77, "H": 0.44}) *
		get("PR", pr) * get("UI", map[string]float64{"N": 0.85, "R": 0.62})
	if !ok {
		return 0, false
	}
	if impact <= 0 {
		return 0, true
	}
	all := impact + ease
	if wide {
		all *= 1.08
	}
	return math.Ceil(math.Round(min(all, 10)*1e5)/1e4) / 10, true
}

// findings turns what is known about one version into the list for the
// person. Entries of several databases about the same weakness are one.
func findings(p Package, marks []mark, entries map[string]entry, attacked map[string]string) []Finding {
	var groups [][]entry
	for _, m := range marks {
		e, ok := entries[m.ID]
		if !ok || e.Withdrawn != "" {
			continue
		}
		names := append([]string{e.ID}, e.Aliases...)
		hit := -1
		for i := 0; i < len(groups); i++ {
			if !slices.ContainsFunc(groups[i], func(o entry) bool {
				return slices.ContainsFunc(names, func(n string) bool { return n == o.ID || slices.Contains(o.Aliases, n) })
			}) {
				continue
			}
			if hit < 0 {
				groups[i], hit = append(groups[i], e), i
				continue
			}
			groups[hit] = append(groups[hit], groups[i]...)
			groups = slices.Delete(groups, i, i+1)
			i--
		}
		if hit < 0 {
			groups = append(groups, []entry{e})
		}
	}
	out := []Finding{}
	for _, g := range groups {
		// GitHub's entries are written for the packages themselves.
		slices.SortStableFunc(g, func(a, b entry) int {
			x, y := strings.HasPrefix(a.ID, "GHSA-"), strings.HasPrefix(b.ID, "GHSA-")
			return b2i(y) - b2i(x)
		})
		f := Finding{ID: g[0].ID, Package: p, Severity: Unknown, Link: "https://osv.dev/vulnerability/" + g[0].ID}
		all := map[string]bool{}
		for _, e := range g {
			all[e.ID] = true
			for _, a := range e.Aliases {
				all[a] = true
			}
			if f.Title == "" {
				f.Title = title(e.Summary)
			}
			if f.Severity == Unknown {
				f.Severity = e.severity(p.Eco, p.Name)
			}
			if _, x := e.fix(p.Eco, p.Name, p.Version); f.Fixed == "" {
				f.Fixed = x
			}
			f.Malicious = f.Malicious || strings.HasPrefix(e.ID, "MAL-")
		}
		delete(all, f.ID)
		f.Names = slices.Sorted(maps.Keys(all))
		f.Names = f.Names[:min(len(f.Names), 10)]
		for n := range all {
			if d := attacked[n]; d != "" && (f.Attacked == "" || d < f.Attacked) {
				f.Attacked = d
			}
		}
		if d := attacked[f.ID]; d != "" {
			f.Attacked = d
		}
		if f.Malicious {
			f.Severity = "critical"
		}
		out = append(out, f)
	}
	to := smallest(p, groups)
	for i := range out {
		out[i].To = to
	}
	return out
}

func title(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > 200 {
		r = append(r[:199], '…')
	}
	return string(r)
}

// smallest is the lowest version that none of the known weaknesses concerns.
func smallest(p Package, groups [][]entry) string {
	to := p.Version
	for range 50 {
		next := to
		for _, g := range groups {
			for _, e := range g {
				hit, fixed := e.fix(p.Eco, p.Name, to)
				if !hit {
					continue
				}
				if fixed == "" {
					return ""
				}
				if Compare(p.Eco, fixed, next) > 0 {
					next = fixed
				}
			}
		}
		if next == to {
			break
		}
		to = next
	}
	if to == p.Version {
		return "" // the source knows it only by a list of versions
	}
	return to
}
