package sec

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// The security score (SEC-01): the findings of all checks, ordered by danger.
// What could not be checked is named and never counts as good. The number is
// only a summary; the list is the result.

const (
	setLevel = "sec.check-level"

	levelPersonal = "personal"
	levelPublic   = "public"
	levelStrict   = "strict"

	stateScore  = "score"
	scoreEvery  = 6 * time.Hour
	scoreSoon   = 2 * time.Minute
	fallMatters = 10
)

// counts says from which level on a finding counts. Everything that is not
// named here counts for everybody.
var counts = map[string]string{
	"outside": levelPublic, "blocks-off": levelPublic, "firewall-basis": levelPublic, "person-weak-sign-in": levelPublic, "sudo-hidden-root": levelPublic,
	"ssh-methods": levelStrict, "ssh-root-key": levelStrict, "firewall-unread": levelStrict, "sudo-free": levelStrict, "sudo-dangling": levelStrict,
	"admin-without-person": levelStrict, "identity-wide": levelStrict, "updates-by-hand": levelStrict, "runtime-soon-over": levelStrict,
}

// runsFrom: below this level a check is not part of the score at all, so
// nobody is told that it could not run.
var runsFrom = map[string]string{"outside": levelPublic}

func countsAt(check, level string) bool {
	order := []string{levelPersonal, levelPublic, levelStrict}
	return slices.Index(order, cmp.Or(counts[check], levelPersonal)) <= slices.Index(order, level)
}

// costs of one point, and the highest score while one of the kind is open.
var costs = map[string]struct{ points, top int }{Critical: {30, 40}, High: {12, 75}, Medium: {5, 95}, Low: {2, 99}}

// Point is a finding in the list of the score.
type Point struct {
	Finding
	Key     string `json:"key"`
	Feature string `json:"feature"`
	// Old: the check could not run this time, so this is what it said before.
	Old   bool   `json:"old,omitempty"`
	Aside *aside `json:"aside,omitempty"`
}

func (f Finding) key() string { return f.Check + "|" + f.Object.Kind + ":" + f.Object.ID }

type Score struct {
	// At is empty before the first run.
	At    string `json:"at"`
	Level string `json:"level"`
	// Own: the level was chosen and does not follow the connection mode.
	Own bool `json:"own"`
	// Score is missing if less than half of the checks could run.
	Score *int    `json:"score,omitempty"`
	Open  []Point `json:"open"` // the worst first
	// Aside are exceptions with a reason and an end, Lower the points that do
	// not count at this level.
	Aside []Point `json:"aside"`
	Lower []Point `json:"lower"`
	// Checks are all of them; Missing those that could not run.
	Checks  int       `json:"checks"`
	Fine    []string  `json:"fine"` // checks without a finding
	Missing []Checked `json:"missing"`
	// Problem is SEC-01-E1.
	Problem *fault.Fault `json:"problem,omitempty"`
	Past    []PastScore  `json:"past"`
}

// PastScore says why the score has changed.
type PastScore struct {
	At       string `json:"at"`
	Score    int    `json:"score"`
	Complete bool   `json:"complete"`
	Level    string `json:"level"`
	Why      why    `json:"why"`
}

type why struct {
	New    []brief `json:"new"`
	Solved []brief `json:"solved"`
	// Level: another level was chosen. Aside: exceptions began or ended.
	Level bool `json:"level"`
	Aside bool `json:"aside"`
}

type brief struct {
	Check    string    `json:"check"`
	Severity string    `json:"severity"`
	Name     string    `json:"name"`
	Data     core.Data `json:"data"`
}

type lastRun struct {
	At     string    `json:"at"`
	Checks []Checked `json:"checks"`
}

func (m *Module) level() (level string, own bool) {
	v, changed := m.k.Settings.Get("", setLevel)
	if s, ok := v.(string); ok && changed {
		return s, true
	}
	if public, ok := core.Use[func() bool](m.k, "ins.public"); ok && public() {
		return levelPublic, false
	}
	return levelPersonal, false
}

// number turns open points into the score. Ten equal points weigh more than
// one, and never as much as ten different ones.
func number(l []Point) int {
	type sum struct{ n, points int }
	by := map[string]sum{}
	top := 100
	for _, p := range l {
		c := costs[p.Severity]
		s := by[p.Check]
		s.n, s.points = s.n+1, max(s.points, c.points)
		by[p.Check] = s
		top = min(top, c.top)
	}
	lost := 0
	for _, s := range by {
		lost += s.points + min(s.points, (s.n-1)*max(1, s.points/5))
	}
	return max(0, min(top, 100-lost))
}

func (m *Module) points(ctx context.Context) (map[string]*aside, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT key, until, reason, by_name, at FROM sec_aside WHERE kind = 'point' AND until > ?`, core.FormatTime(m.now()))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*aside{}
	for rows.Next() {
		var k string
		a := new(aside)
		if err := rows.Scan(&k, &a.Until, &a.Reason, &a.By, &a.At); err != nil {
			return nil, err
		}
		out[k] = a
	}
	return out, rows.Err()
}

// sum makes the page from the last run of the checks.
func (m *Module) sum(ctx context.Context) (out Score, err error) {
	out = Score{Open: []Point{}, Aside: []Point{}, Lower: []Point{}, Fine: []string{}, Missing: []Checked{}, Past: []PastScore{}}
	out.Level, out.Own = m.level()
	s := m.state(ctx, stateScore)
	if s == "" {
		return out, nil
	}
	var run lastRun
	if err := json.Unmarshal([]byte(s), &run); err != nil {
		return out, err
	}
	off, err := m.points(ctx)
	if err != nil {
		return out, err
	}
	out.At = run.At
	for _, c := range run.Checks {
		if runsFrom[c.Name] != "" && out.Level == levelPersonal {
			continue
		}
		out.Checks++
		switch {
		case !c.Known:
			x := c
			x.Findings = []Finding{}
			out.Missing = append(out.Missing, x)
		case len(c.Findings) == 0:
			out.Fine = append(out.Fine, c.Name)
		}
		for _, f := range c.Findings {
			p := Point{Finding: f, Key: f.key(), Feature: c.Feature, Old: !c.Known}
			if p.Data == nil {
				p.Data = core.Data{}
			}
			switch p.Aside = off[p.Key]; {
			case p.Aside != nil:
				out.Aside = append(out.Aside, p)
			case !countsAt(f.Check, out.Level):
				out.Lower = append(out.Lower, p)
			default:
				out.Open = append(out.Open, p)
			}
		}
	}
	slices.SortStableFunc(out.Open, func(a, b Point) int {
		return slices.Index(severityOrder, b.Severity) - slices.Index(severityOrder, a.Severity)
	})
	if n := len(out.Missing); n > 0 {
		out.Problem = fault.Spec("SEC-01-E1").With("missing", n).With("checks", out.Checks)
		out.Problem.Message = fmt.Sprintf("%d of %d checks could not run.", n, out.Checks)
	}
	if 2*len(out.Missing) < out.Checks {
		n := number(out.Open)
		if len(out.Missing) > 0 {
			n = min(n, 99) // full marks would claim something that nobody has seen
		}
		out.Score = &n
	}
	return out, nil
}

func (m *Module) score(c *core.Ctx, _ empty) (Score, error) {
	out, err := m.sum(c)
	if err != nil {
		return out, err
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT at, score, complete, level, why FROM sec_score ORDER BY at DESC LIMIT 30`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var p PastScore
		var w string
		if err := rows.Scan(&p.At, &p.Score, &p.Complete, &p.Level, &w); err != nil {
			return out, err
		}
		if err := json.Unmarshal([]byte(w), &p.Why); err != nil {
			return out, err
		}
		out.Past = append(out.Past, p)
	}
	return out, rows.Err()
}

// runChecks runs everything and keeps the result.
func (m *Module) runChecks(ctx context.Context) error {
	m.scoring.Lock()
	defer m.scoring.Unlock()
	l := m.Checks(ctx)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// A check that could not run this time has solved nothing.
	var was lastRun
	if s := m.state(ctx, stateScore); s != "" {
		_ = json.Unmarshal([]byte(s), &was)
	}
	for i, x := range l {
		if x.Known {
			continue
		}
		for _, y := range was.Checks {
			if y.Name == x.Name {
				l[i].Findings = y.Findings
			}
		}
	}
	b, err := json.Marshal(lastRun{At: core.FormatTime(m.now()), Checks: l})
	if err != nil {
		return err
	}
	if err := m.setState(ctx, stateScore, string(b)); err != nil {
		return err
	}
	return m.compare(ctx)
}

// compare notes a change of the score with its reasons, and announces it.
func (m *Module) compare(ctx context.Context) error {
	s, err := m.sum(ctx)
	if err != nil || s.Score == nil {
		return err
	}
	var was PastScore
	var text string
	err = m.k.DB().QueryRowContext(ctx, `SELECT score, complete, level, open FROM sec_score ORDER BY at DESC LIMIT 1`).Scan(&was.Score, &was.Complete, &was.Level, &text)
	first := none(err)
	if err != nil && !first {
		return err
	}
	before, now := map[string]brief{}, map[string]brief{}
	if !first {
		if err := json.Unmarshal([]byte(text), &before); err != nil {
			return err
		}
	}
	off := map[string]bool{}
	for _, p := range s.Open {
		now[p.Key] = brief{p.Check, p.Severity, p.Object.Name, p.Data}
	}
	for _, p := range slices.Concat(s.Aside, s.Lower) {
		off[p.Key] = true
	}
	w := why{New: []brief{}, Solved: []brief{}, Level: !first && was.Level != s.Level}
	for k, b := range now {
		if _, ok := before[k]; !ok && !first {
			w.New = append(w.New, b)
		}
	}
	for k, b := range before {
		if _, ok := now[k]; ok {
			continue
		}
		if off[k] {
			w.Aside = true
			continue
		}
		w.Solved = append(w.Solved, b)
	}
	worstFirst := func(a, b brief) int {
		return cmp.Or(slices.Index(severityOrder, b.Severity)-slices.Index(severityOrder, a.Severity), strings.Compare(a.Check+a.Name, b.Check+b.Name))
	}
	slices.SortFunc(w.New, worstFirst)
	slices.SortFunc(w.Solved, worstFirst)
	if !first && *s.Score == was.Score && len(w.New)+len(w.Solved) == 0 && !w.Level {
		return nil
	}
	open, err := json.Marshal(now)
	if err != nil {
		return err
	}
	w.New, w.Solved = w.New[:min(len(w.New), 20)], w.Solved[:min(len(w.Solved), 20)]
	reasons, err := json.Marshal(w)
	if err != nil {
		return err
	}
	if _, err := m.k.Records.Exec(ctx, `INSERT INTO sec_score VALUES (?,?,?,?,?,?) ON CONFLICT DO UPDATE SET score = excluded.score, complete = excluded.complete, level = excluded.level, open = excluded.open, why = excluded.why`,
		core.FormatTime(m.now()), *s.Score, len(s.Missing) == 0, s.Level, string(open), string(reasons)); err != nil {
		return err
	}
	if _, err := m.k.Records.Exec(ctx, `DELETE FROM sec_score WHERE at NOT IN (SELECT at FROM sec_score ORDER BY at DESC LIMIT 400)`); err != nil {
		return err
	}
	if first || *s.Score == was.Score {
		return nil
	}
	m.k.Emit("security.score-changed", core.Object{Kind: "security-score", ID: "score", Name: "Security score"}, core.Data{"from": was.Score, "to": *s.Score, "new": w.New, "solved": w.Solved, "level": s.Level, "complete": len(s.Missing) == 0})
	m.tellFall(ctx, was.Score, *s.Score, w)
	return nil
}

// tellFall tells about a clear fall with its cause (ALR). Small changes and
// changes of the level wake nobody.
func (m *Module) tellFall(ctx context.Context, from, to int, w why) {
	d, ok := core.Use[*dsk.Desk](m.k, "desk")
	if !ok || w.Level || from-to < fallMatters || len(w.New) == 0 {
		return
	}
	body := fmt.Sprintf("It was %d. %d new open points.", from, len(w.New))
	if len(w.New) == 1 {
		body = fmt.Sprintf("It was %d. There is one new open point.", from)
	}
	if err := d.TellAll(ctx, dsk.Note{Cause: "sec.score", Need: "security.read", Severity: dsk.Warning, Kind: dsk.KindNews, Module: "SEC", Title: fmt.Sprintf("The security score has fallen to %d", to), Body: body + " The Security Center names them.",
		Object: core.Object{Kind: "security-score", ID: "score", Name: "Security score"}}); err != nil {
		m.k.Log.Warn("nobody was told about the score", "err", err)
	}
}

// rescore runs the checks when they are old, or soon after something has
// happened that they look at.
func (m *Module) rescore(ctx context.Context) {
	var last lastRun
	if s := m.state(ctx, stateScore); s != "" {
		_ = json.Unmarshal([]byte(s), &last)
	}
	age := m.now().Sub(core.ParseTime(last.At))
	m.mu.Lock()
	due := age >= scoreEvery || m.scoreAgain && age >= scoreSoon
	if due {
		m.scoreAgain = false
	}
	m.mu.Unlock()
	if !due {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if err := m.runChecks(ctx); err != nil {
		m.k.Log.Warn("the security score was not calculated", "err", err)
	}
}

// Summary is what the readiness list and others may show.
type Summary struct {
	At       string
	Score    int
	Complete bool
	Open     []Point
}

// Summary gives the last result; false before the first run or if too little
// could be checked.
func (m *Module) Summary(ctx context.Context) (Summary, bool) {
	s, err := m.sum(ctx)
	if err != nil || s.Score == nil {
		return Summary{}, false
	}
	return Summary{s.At, *s.Score, len(s.Missing) == 0, s.Open}, true
}

// critical counts the open critical points for the readiness list of a
// release; false if nothing certain is known.
func (m *Module) critical(ctx context.Context) (int, bool) {
	s, ok := m.Summary(ctx)
	n := 0
	for _, p := range s.Open {
		if p.Severity == Critical {
			n++
		}
	}
	// Without all checks only the bad news is certain.
	return n, ok && (s.Complete || n > 0)
}

func (m *Module) registerScore() {
	m.k.Provide("sec.critical", m.critical)
	core.Handle(m.k, core.Action{Name: "security.score.get", Feature: "SEC-01"}, m.score)
	core.Handle(m.k, core.Action{Name: "security.score.check", Feature: "SEC-01", Risk: core.Change}, func(c *core.Ctx, _ empty) (core.JobInfo, error) {
		return m.k.Jobs.Start(c, core.JobSpec{Kind: "security.score", Title: "Check the security of this server", Object: core.Object{Kind: "security-score", ID: "score", Name: "Security score"}, CanStop: true, StopEffect: "The former result stays.", Locks: []string{"sec-score"}}, func(j *core.Job) (any, error) {
			return nil, m.runChecks(j)
		})
	})
	// An exception changes what everybody sees, so reading is not enough.
	core.Handle(m.k, core.Action{Name: "security.score.aside", Feature: "SEC-01", Permission: "security.harden", Risk: core.Change}, func(c *core.Ctx, in asideIn) (empty, error) {
		s, err := m.sum(c)
		if err != nil {
			return empty{}, err
		}
		if !slices.ContainsFunc(slices.Concat(s.Open, s.Aside, s.Lower), func(p Point) bool { return p.Key == in.Key }) {
			return empty{}, fault.NotFound()
		}
		if err := m.putAside(c, "point", in.Key, in.Until, in.Reason); err != nil {
			return empty{}, err
		}
		return empty{}, m.compare(c)
	})
	core.Handle(m.k, core.Action{Name: "security.score.aside-off", Feature: "SEC-01", Permission: "security.harden", Risk: core.Change}, func(c *core.Ctx, in asideIn) (empty, error) {
		if err := m.takeUp(c, "point", in.Key); err != nil {
			return empty{}, err
		}
		return empty{}, m.compare(c)
	})
	for _, n := range []string{"firewall.changed", "ssh.settings-changed", "ssh.key-changed", "account.changed", "secret.exposed", "login.unusual", "protection.reverted", "update.finished", "package.installed", "package.removed",
		"port.opened", "cloud.firewall-changed", "cloud.linked", "person.joined", "person.removed", "person.role-changed", "person.account-linked", "backup.finished", "nova.security-notice"} {
		m.k.On(n, func(context.Context, core.Event) { m.scoreStale() })
	}
}

func (m *Module) scoreStale() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.scoreAgain = true
}
