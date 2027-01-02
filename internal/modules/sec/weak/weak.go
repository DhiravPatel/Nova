// Package weak asks two public sources about known weaknesses in the packages
// of the system (SEC-08): OSV (osv.dev), which holds the notices of the
// distributions, and the list of CISA of weaknesses that are being used for
// attacks. It runs in the sender, because Core has no contact with the
// network.
//
// OSV learns the names and versions of installed packages and nothing about
// the server. What both answer is foreign text: it is limited, checked and
// cut down to a few fields here.
package weak

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	osv "github.com/nova-desktop/nova/internal/worker/run/weak"
)

// Operations of the sender.
const (
	OpMatch   = "weak.match"
	OpDetails = "weak.details"
	OpAttacks = "weak.attacks"
)

const (
	osvAddress = "https://api.osv.dev"
	kevAddress = "https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json"

	MostPackages = 1000 // the most that OSV takes at once
	MostDetails  = 200
	mostRounds   = 60
	parallel     = 16
	answerMost   = 48 << 20
	detailMost   = 8 << 20
)

// Package is a source package with its version, as the distribution names it.
type Package struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type MatchIn struct {
	// System is the distribution as OSV names it, for example
	// Ubuntu:24.04:LTS or Debian:12.
	System   string    `json:"system"`
	Packages []Package `json:"packages"`
}

type Mark struct {
	ID       string `json:"id"`
	Modified string `json:"modified"`
}

// Matched has the weaknesses of each package of the question, in its order.
type Matched struct {
	Marks [][]Mark `json:"marks"`
}

type DetailsIn struct {
	System string   `json:"system"`
	IDs    []string `json:"ids"`
}

// Detail is a weakness, as far as NOVA needs it.
type Detail struct {
	ID    string   `json:"id"`
	Names []string `json:"names"` // CVE numbers
	Title string   `json:"title"`
	// Severity: critical, high, moderate, low or unknown.
	Severity string `json:"severity"`
	// Fixed is the first version without it, by source package. A package that
	// is not in it has no correction.
	Fixed map[string]string `json:"fixed"`
	// Gone: the notice was taken back.
	Gone bool `json:"gone"`
}

type Details struct {
	Details []Detail `json:"details"`
	Lost    []string `json:"lost"` // nothing could be learned about these
}

type Attacks struct {
	Date string            `json:"date"`
	Days map[string]string `json:"days"` // CVE to the day on which it was added
}

var (
	systemRule  = regexp.MustCompile(`^(?:Ubuntu:[0-9]{2}\.[0-9]{2}(?::LTS)?|Debian:[0-9]{1,2})$`)
	nameRule    = regexp.MustCompile(`^[a-z0-9][a-z0-9+.-]{1,100}$`)
	versionRule = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+:~-]{0,100}$`)
	idRule      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{2,80}$`)
	cveRule     = regexp.MustCompile(`^CVE-[0-9]{4}-[0-9]{4,8}$`)
	dayRule     = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}$`)
)

// KnownSystem tells whether the source has notices for a distribution.
func KnownSystem(s string) bool { return systemRule.MatchString(s) }

// Fits tells whether a package can be asked about.
func (p Package) Fits() bool {
	return nameRule.MatchString(p.Name) && versionRule.MatchString(p.Version)
}

type source struct {
	osv, kev string
	client   *http.Client
}

// Handlers are the operations for the sender.
func Handlers() map[string]rpc.Handler {
	return (&source{osv: osvAddress, kev: kevAddress, client: &http.Client{Timeout: 45 * time.Second,
		Transport: &http.Transport{DialContext: sender.Dialer(false).DialContext, TLSHandshakeTimeout: 10 * time.Second, MaxIdleConnsPerHost: parallel, ForceAttemptHTTP2: true},
		// An answer that leads elsewhere is not followed.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}).handlers()
}

func (s *source) handlers() map[string]rpc.Handler {
	return map[string]rpc.Handler{OpMatch: on(s.match), OpDetails: on(s.details), OpAttacks: on(s.attacks)}
}

func on[In, Out any](fn func(context.Context, In) (Out, error)) rpc.Handler {
	return func(ctx context.Context, _ rpc.Peer, r rpc.Request, _ *rpc.Stream) (any, error) {
		var in In
		if err := ops.Decode(r.Params, &in); err != nil {
			return nil, err
		}
		return fn(ctx, in)
	}
}

func silent(why string) error {
	return fault.New(502, "SEC-WEAK-SILENT", "The source of the weakness data did not answer usefully.", "The data of the last time stay. Try again later.").WithDetail(why)
}

func (s *source) fetch(ctx context.Context, method, address string, body any, most int64, into any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	r, err := http.NewRequestWithContext(ctx, method, address, rd)
	if err != nil {
		return err
	}
	r.Header.Set("User-Agent", "nova-desktop")
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	a, err := s.client.Do(r)
	if err != nil {
		if ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) {
			return ctx.Err()
		}
		return silent(r.URL.Host + " does not answer")
	}
	defer a.Body.Close()
	if a.StatusCode != http.StatusOK {
		return silent(fmt.Sprintf("%s answered %d", r.URL.Host, a.StatusCode))
	}
	b, err := io.ReadAll(io.LimitReader(a.Body, most+1))
	if err != nil || int64(len(b)) > most {
		return silent(r.URL.Host + ": the answer is cut off or too long")
	}
	if json.Unmarshal(b, into) != nil {
		return silent(r.URL.Host + ": the answer has another form")
	}
	return nil
}

func (s *source) match(ctx context.Context, in MatchIn) (Matched, error) {
	out := Matched{Marks: make([][]Mark, len(in.Packages))}
	if !KnownSystem(in.System) || len(in.Packages) > MostPackages {
		return out, fault.Invalid("system", "The source knows nothing about this system.")
	}
	type question struct {
		Package struct {
			Name string `json:"name"`
			Eco  string `json:"ecosystem"`
		} `json:"package"`
		Version string `json:"version"`
		Page    string `json:"page_token,omitempty"`
	}
	type ask struct {
		question
		at int
	}
	var todo []ask
	for i, p := range in.Packages {
		if !p.Fits() {
			return out, fault.Invalid("packages", "This is not a package of the system.")
		}
		a := ask{at: i}
		a.Package.Name, a.Package.Eco, a.Version = p.Name, in.System, p.Version
		todo = append(todo, a)
		out.Marks[i] = []Mark{}
	}
	for round := 0; len(todo) > 0; round++ {
		if round >= mostRounds {
			return out, silent("the source does not come to an end")
		}
		q := struct {
			Queries []question `json:"queries"`
		}{}
		for _, a := range todo {
			q.Queries = append(q.Queries, a.question)
		}
		var r struct {
			Results []struct {
				Vulns []Mark `json:"vulns"`
				Next  string `json:"next_page_token"`
			} `json:"results"`
		}
		if err := s.fetch(ctx, http.MethodPost, s.osv+"/v1/querybatch", q, answerMost, &r); err != nil {
			return out, err
		}
		if len(r.Results) != len(todo) {
			return out, silent("the source answered something else")
		}
		var more []ask
		for i, x := range r.Results {
			a := todo[i]
			for _, v := range x.Vulns {
				if idRule.MatchString(v.ID) && len(v.Modified) < 64 && len(out.Marks[a.at]) < 5000 {
					out.Marks[a.at] = append(out.Marks[a.at], v)
				}
			}
			if x.Next != "" {
				a.Page = x.Next
				more = append(more, a)
			}
		}
		todo = more
	}
	return out, nil
}

// entry is a notice as OSV writes it.
type entry struct {
	ID        string   `json:"id"`
	Withdrawn string   `json:"withdrawn"`
	Summary   string   `json:"summary"`
	Details   string   `json:"details"`
	Aliases   []string `json:"aliases"`
	Upstream  []string `json:"upstream"`
	Related   []string `json:"related"`
	Severity  []score  `json:"severity"`
	Affected  []struct {
		Package struct {
			Name string `json:"name"`
			Eco  string `json:"ecosystem"`
		} `json:"package"`
		Severity []score `json:"severity"`
		Ranges   []struct {
			Type   string `json:"type"`
			Events []struct {
				Fixed string `json:"fixed"`
			} `json:"events"`
		} `json:"ranges"`
		Specific struct {
			Urgency string `json:"urgency"`
		} `json:"ecosystem_specific"`
	} `json:"affected"`
}

type score struct {
	Type  string `json:"type"`
	Score string `json:"score"`
}

// Severities, the least first.
var Severities = []string{"unknown", "low", "moderate", "high", "critical"}

func worse(a, b string) string {
	if slices.Index(Severities, b) > slices.Index(Severities, a) {
		return b
	}
	return a
}

// judge: what the distribution itself says counts more than the general score,
// because it knows how the package is built and used.
func judge(l []score) string {
	general, own := "unknown", "unknown"
	for _, x := range l {
		if x.Type == "Ubuntu" || x.Type == "Debian" {
			switch strings.ToLower(x.Score) {
			case "critical":
				own = "critical"
			case "high":
				own = "high"
			case "medium":
				own = "moderate"
			case "low", "negligible", "unimportant":
				own = "low"
			}
			continue
		}
		if f, ok := osv.Score(x.Score); ok {
			switch {
			case f >= 9:
				general = worse(general, "critical")
			case f >= 7:
				general = worse(general, "high")
			case f >= 4:
				general = worse(general, "moderate")
			default:
				general = worse(general, "low")
			}
		}
	}
	if own != "unknown" {
		return own
	}
	return general
}

func (e entry) detail(system string) Detail {
	d := Detail{ID: e.ID, Names: []string{}, Fixed: map[string]string{}, Gone: e.Withdrawn != "", Title: line(e.Summary)}
	if d.Title == "" {
		d.Title = line(e.Details)
	}
	for _, n := range slices.Concat([]string{e.ID}, e.Aliases, e.Upstream, e.Related) {
		for _, c := range []string{n, strings.TrimPrefix(strings.TrimPrefix(n, "UBUNTU-"), "DEBIAN-")} {
			if cveRule.MatchString(c) && !slices.Contains(d.Names, c) && len(d.Names) < 50 {
				d.Names = append(d.Names, c)
			}
		}
	}
	all := slices.Clone(e.Severity)
	for _, a := range e.Affected {
		if a.Package.Eco != system || !nameRule.MatchString(a.Package.Name) {
			continue
		}
		all = append(all, a.Severity...)
		if a.Specific.Urgency != "" {
			all = append(all, score{"Debian", a.Specific.Urgency})
		}
		for _, r := range a.Ranges {
			if r.Type != "ECOSYSTEM" {
				continue
			}
			for _, v := range r.Events {
				if versionRule.MatchString(v.Fixed) && v.Fixed != "0" {
					d.Fixed[a.Package.Name] = v.Fixed // the last one of the list counts
				}
			}
		}
	}
	d.Severity = judge(all)
	return d
}

func line(s string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || r >= 0x80 && r < 0xa0 || r >= 0x200b && r <= 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "?"))), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

func (s *source) details(ctx context.Context, in DetailsIn) (Details, error) {
	out := Details{Details: []Detail{}, Lost: []string{}}
	if !KnownSystem(in.System) || len(in.IDs) > MostDetails || slices.ContainsFunc(in.IDs, func(id string) bool { return !idRule.MatchString(id) }) {
		return out, fault.Invalid("ids", "These are not weaknesses of the source.")
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	gate := make(chan struct{}, parallel)
	for _, id := range in.IDs {
		gate <- struct{}{}
		wg.Go(func() {
			defer func() { <-gate }()
			var e entry
			err := s.fetch(ctx, http.MethodGet, s.osv+"/v1/vulns/"+url.PathEscape(id), nil, detailMost, &e)
			mu.Lock()
			defer mu.Unlock()
			if err != nil || e.ID != id {
				out.Lost = append(out.Lost, id)
				return
			}
			out.Details = append(out.Details, e.detail(in.System))
		})
	}
	wg.Wait()
	return out, ctx.Err()
}

func (s *source) attacks(ctx context.Context, _ struct{}) (Attacks, error) {
	out := Attacks{Days: map[string]string{}}
	var r struct {
		Date string `json:"dateReleased"`
		List []struct {
			ID    string `json:"cveID"`
			Added string `json:"dateAdded"`
		} `json:"vulnerabilities"`
	}
	if err := s.fetch(ctx, http.MethodGet, s.kev, nil, answerMost, &r); err != nil {
		return out, err
	}
	for _, x := range r.List {
		if cveRule.MatchString(x.ID) && dayRule.MatchString(x.Added) {
			out.Days[x.ID] = x.Added
		}
	}
	if len(out.Days) == 0 {
		return out, silent("the list of attacks is empty")
	}
	out.Date = r.Date[:min(len(r.Date), 10)]
	return out, nil
}
