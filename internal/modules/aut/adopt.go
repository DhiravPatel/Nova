package aut

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/modules/iam"
	worker "github.com/nova-desktop/nova/internal/worker/aut"
	"github.com/nova-desktop/nova/internal/worker/aut/cron"
	scan "github.com/nova-desktop/nova/internal/worker/ins"
)

// Job is one line of a classic table (AUT-02).
type Job struct {
	Line    int    `json:"line"`
	Text    string `json:"text"` // without secrets
	When    string `json:"when,omitempty"`
	Words   string `json:"words,omitempty"`
	Next    string `json:"next,omitempty"`
	Account string `json:"account,omitempty"`
	Command string `json:"command,omitempty"`
	Silent  bool   `json:"silent"`
	// Odd: AUT-02-E1, it is only shown.
	Odd  *fault.Fault `json:"odd,omitempty"`
	Path string       `json:"path,omitempty"` // PATH of the table
	// Left: why its account looks like that of a former colleague: gone,
	// locked or suspended.
	Left string `json:"left,omitempty"`
	// Schedule is what runs it now.
	Schedule string `json:"schedule,omitempty"`
	Ran      string `json:"ran,omitempty"` // the last time, from the log of the system
	RanCount int    `json:"ranCount"`
	Adopt    bool   `json:"adopt"`
	// Found: somebody adopted it under "What I found" (INS-13), alone or
	// together with a project. It only marks the line; the system still runs it.
	Found       bool   `json:"found,omitempty"`
	Project     string `json:"project,omitempty"`
	ProjectName string `json:"projectName,omitempty"`
}

// place marks a line that was adopted. A project that the person may not see
// is not named, and its mark neither.
func (m *Module) place(c *core.Ctx, t worker.Table, e cron.Entry, j *Job) {
	f, ok := core.Use[interface {
		Placed(kind, location string) (core.Object, bool)
	}](m.k, "ins.found")
	if !ok || t.Kind == "folder" {
		return
	}
	file := t.Path
	if t.Kind == "own" {
		file = "crontab"
	}
	key := scan.KeyOf(file, e.Text, t.Kind != "own")
	if key == "" {
		return
	}
	if o, ok := f.Placed("schedules", key); ok && (o.ID == "" || c.Sees(o)) {
		j.Found, j.Project, j.ProjectName = true, o.ID, o.Name
	}
}

type Table struct {
	Kind    string `json:"kind"`
	Path    string `json:"path"`
	Account string `json:"account,omitempty"`
	Print   string `json:"print,omitempty"`
	Trouble string `json:"trouble,omitempty"`
	Jobs    []Job  `json:"jobs"`
}

type TablesOut struct {
	Tables []Table `json:"tables"`
	// Watched is the beginning of the log that was read; nothing means that
	// the system keeps no log of these jobs or it cannot be read.
	Watched string `json:"watched,omitempty"`
}

func odd() *fault.Fault { return fault.Spec("AUT-02-E1") }

func (m *Module) tables(c *core.Ctx, _ struct{}) (TablesOut, error) {
	out := TablesOut{Tables: []Table{}}
	type got struct {
		ran   map[string][]time.Time
		since time.Time
	}
	logs := make(chan got, 1)
	go func() {
		ran, since := m.ran(c)
		logs <- got{ran, since}
	}()
	l, err := core.Call[[]worker.Table](c, c.Worker(), "aut.tables", struct{}{})
	if err != nil {
		return out, err
	}
	g := <-logs
	if !g.since.IsZero() {
		out.Watched = at(g.since)
	}
	left := m.former(c)
	_, zone, err := times("@daily", serverZone())
	if err != nil {
		return out, err
	}
	for _, t := range l {
		v := Table{Kind: t.Kind, Path: t.Path, Account: t.Account, Print: t.Print, Trouble: t.Trouble, Jobs: []Job{}}
		for _, e := range t.Entries {
			j := Job{Line: e.Line, Text: finder.Text(e.Text), When: e.When, Account: e.Account, Command: finder.Text(e.Command), Silent: e.Silent, Path: e.Env["PATH"], Schedule: e.Taken}
			if j.Account == "" {
				j.Account = t.Account
			}
			if rule, _, err := times(e.When, "UTC"); e.Odd || err != nil {
				j.Odd = odd()
			} else {
				if j.Words = rule.Words(); !rule.Start && e.Taken == "" {
					j.Next = at(rule.Next(m.now(), zone))
				}
			}
			if t.Kind != "own" {
				j.Left = left(j.Account)
			}
			r := g.ran[j.Account+"\x00"+squeeze(e.Command)]
			if j.RanCount = len(r); len(r) > 0 {
				j.Ran = at(r[len(r)-1])
			}
			if e.Taken != "" {
				if _, known := m.get(e.Taken); !known {
					j.Schedule = "" // of another NOVA, or removed long ago
				}
			}
			j.Adopt = t.Kind == "own" && j.Odd == nil && e.Taken == "" && c.Can(shell)
			m.place(c, t, e, &j)
			v.Jobs = append(v.Jobs, j)
		}
		out.Tables = append(out.Tables, v)
	}
	return out, nil
}

func squeeze(s string) string { return strings.Join(strings.Fields(s), " ") }

// former tells of an account whether the person behind it has left.
func (m *Module) former(ctx context.Context) func(string) string {
	sys := accounts.Here()
	all, err := sys.All()
	if err != nil {
		return func(string) string { return "" }
	}
	people := map[string]string{} // account: state
	if x, ok := core.Use[interface {
		People(ctx context.Context) ([]iam.PersonInfo, error)
	}](m.k, "iam"); ok {
		if l, err := x.People(ctx); err == nil {
			for _, p := range l {
				people[p.Account] = p.State
			}
		}
	}
	return func(name string) string {
		if !slices.ContainsFunc(all, func(a accounts.Account) bool { return a.Name == name }) {
			return "gone"
		}
		if s := people[name]; s != "" && s != "active" {
			return "suspended"
		}
		return ""
	}
}

// ran reads from the log of the system which lines ran and when. The system
// writes "(account) CMD (command)".
func (m *Module) ran(ctx context.Context) (map[string][]time.Time, time.Time) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out := map[string][]time.Time{}
	var since time.Time
	sys := m.k.System(ctx, "automation.tables", "AUT-02")
	for _, unit := range []string{"cron.service", "crond.service"} {
		call, err := core.Open(sys, sys.Helper(), logapi.OpFollow, logapi.FollowIn{Kind: logapi.Service, Name: unit, Place: logapi.Place{Lines: 20_000}})
		if err != nil {
			continue
		}
		for {
			f, err := call.Recv()
			if err != nil {
				if !errors.Is(err, io.EOF) {
					m.k.Log.Debug("the log of repeated jobs could not be read", "unit", unit, "err", err)
				}
				break
			}
			var b logline.Batch
			if f.Message == nil || json.Unmarshal(f.Message, &b) != nil {
				continue
			}
			for _, l := range b.Lines {
				t := time.Unix(0, l.At)
				if since.IsZero() || t.Before(since) {
					since = t
				}
				if account, cmd, ok := started(l.Text); ok {
					k := account + "\x00" + squeeze(cmd)
					out[k] = append(out[k], t)
				}
			}
			if b.Live {
				break
			}
		}
		call.Close()
		if !since.IsZero() {
			break
		}
	}
	return out, since
}

func started(s string) (account, cmd string, ok bool) {
	i := strings.Index(s, "(")
	if i < 0 {
		return "", "", false
	}
	account, rest, ok := strings.Cut(s[i+1:], ") CMD (")
	if !ok || !strings.HasSuffix(rest, ")") || strings.ContainsAny(account, " ()") {
		return "", "", false
	}
	return account, rest[:len(rest)-1], true
}

type AdoptIn struct {
	Print string `json:"print"`
	Line  int    `json:"line"`
	Name  string `json:"name,omitempty"`
	// Collect keeps the output that the line throws away.
	Collect bool   `json:"collect"`
	Project string `json:"project,omitempty"`
}

func (i AdoptIn) Object() core.Object {
	return core.Object{Kind: "schedule", Name: i.Name, Project: i.Project}
}

// adopt makes a schedule out of a line of the person's own table. The
// schedule rests until the line is a remark, so at no moment both run, and if
// something fails in between the line is as it was.
func (m *Module) adopt(c *core.Ctx, in AdoptIn) (View, error) {
	l, err := core.Call[[]worker.Table](c, c.Worker(), "aut.tables", struct{}{})
	if err != nil {
		return View{}, err
	}
	i := slices.IndexFunc(l, func(t worker.Table) bool { return t.Kind == "own" })
	if i < 0 || l[i].Print != in.Print {
		return View{}, fault.New(409, "AUT-TABLE-CHANGED", "The table was changed in the meantime.", "Look at the list again. Nothing was changed.")
	}
	n := slices.IndexFunc(l[i].Entries, func(e cron.Entry) bool { return e.Line == in.Line && e.Taken == "" })
	if n < 0 {
		return View{}, fault.NotFound()
	}
	e := l[i].Entries[n]
	if _, _, err := times(e.When, "UTC"); e.Odd || err != nil {
		return View{}, odd()
	}
	s, err := m.taken(e, in)
	if err != nil {
		return View{}, err
	}
	s.Owner = c.Person.ID
	if err := s.check(); err != nil {
		f := fault.From(err)
		if f.Code == "AUT-SECRET" {
			f = f.With("line", in.Line)
			f.Next = "NOVA does not copy it into a schedule that others can read. Store it as a secret first, then make a new schedule."
		}
		return View{}, f
	}
	if err := m.allowed(c, &s); err != nil {
		return View{}, err
	}
	s.ID = core.NewID()
	x := &item{}
	m.mu.Lock()
	err = m.store(c, x, s)
	m.mu.Unlock()
	if err != nil {
		return View{}, err
	}
	if _, err := core.Call[struct{}](c, c.Worker(), "aut.take", worker.TakeIn{Print: in.Print, Line: in.Line, Text: e.Text, Schedule: s.ID}); err != nil {
		// Without an answer nobody knows what happened; finishTaking finds out.
		if f := fault.From(err); f.Code != "UNAVAILABLE" && c.Err() == nil {
			m.forget(c, x)
		}
		return View{}, err
	}
	m.mu.Lock()
	s = x.s
	s.Paused, s.Why = false, ""
	err = m.store(context.WithoutCancel(c), x, s)
	m.mu.Unlock()
	if err != nil {
		return View{}, err
	}
	c.Note("line", in.Line)
	c.Note("when", s.When)
	m.announce(c, &s, "adopted")
	return m.view(c, x, map[string]*core.Person{}), nil
}

// forget deletes a schedule that never was one.
func (m *Module) forget(ctx context.Context, x *item) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.k.Records.Exec(context.WithoutCancel(ctx), `DELETE FROM aut_schedules WHERE id=?`, x.s.ID); err != nil {
		m.k.Log.Error("an unfinished schedule could not be removed", "err", err)
		return
	}
	delete(m.all, x.s.ID)
	m.change()
}

// taken turns a line into a schedule with the surroundings that the table
// gives it: its short search path, its shell and the zone of the server.
func (m *Module) taken(e cron.Entry, in AdoptIn) (Schedule, error) {
	env := maps.Clone(e.Env)
	if env == nil {
		env = map[string]string{}
	}
	zone := serverZone()
	if z := env["CRON_TZ"]; z != "" {
		zone = z
	}
	w := What{Kind: Command, Command: e.Command, Input: e.Input, Shell: env["SHELL"], Vars: []Var{}}
	if in.Collect {
		w.Command = cron.Audible(e.Command)
	}
	if env["PATH"] == "" {
		env["PATH"] = "/usr/bin:/bin"
	}
	if h := env["HOME"]; h != "" {
		w.Dir = filepath.Clean(h)
	}
	for _, n := range []string{"CRON_TZ", "SHELL", "MAILTO", "MAILFROM", "RANDOM_DELAY", "CONTENT_TYPE", "CONTENT_TRANSFER_ENCODING"} {
		delete(env, n) // they speak to cron itself
	}
	for _, n := range slices.Sorted(maps.Keys(env)) {
		w.Vars = append(w.Vars, Var{Name: n, Value: env[n]})
	}
	name := in.Name
	if name == "" {
		f := strings.Fields(finder.Text(e.Command))
		if name = filepath.Base(f[0]); len(f) > 1 {
			name += " " + strings.Join(f[1:min(len(f), 4)], " ")
		}
		if r := []rune(name); len(r) > 60 {
			name = string(r[:60])
		}
	}
	now := at(m.now())
	return Schedule{
		Draft: Draft{Name: name, Project: in.Project, What: w, When: e.When, Zone: zone, Missed: missedNever, // as its table did
			Limits: Limits{Seconds: max(m.k.Settings.Int(setLimit), 24*3600), Overlap: overlapSkip, Priority: "normal", KeepDays: m.k.Settings.Int(setKeep), KeepMB: 50}},
		Paused: true, Why: WhyTaking, Created: now, Changed: now,
		Origin: &Origin{Path: "crontab", Text: e.Text, Where: "taken", At: now},
	}, nil
}

// finishTaking clears up what an end of Core has cut in two: if the line is a
// remark the schedule begins, otherwise it is removed and the table goes on.
func (m *Module) finishTaking(ctx context.Context) {
	m.mu.Lock()
	var l []*item
	for _, x := range m.all {
		if x.s.Why == WhyTaking && x.s.Removed == "" {
			l = append(l, x)
		}
	}
	m.mu.Unlock()
	for _, x := range l {
		s := m.copyOf(x)
		c, err := m.k.ForPerson(ctx, s.Owner, "automation.adopt", "AUT-02")
		if err != nil {
			continue
		}
		t, err := core.Call[[]worker.Table](c, c.Worker(), "aut.tables", struct{}{})
		if err != nil {
			m.k.Log.Warn("an unfinished adoption waits", "schedule", s.ID, "err", err)
			continue
		}
		if !slices.ContainsFunc(t, func(t worker.Table) bool {
			return t.Kind == "own" && slices.ContainsFunc(t.Entries, func(e cron.Entry) bool { return e.Taken == s.ID })
		}) {
			m.forget(ctx, x)
			continue
		}
		m.mu.Lock()
		s = x.s
		s.Paused, s.Why = false, ""
		err = m.store(ctx, x, s)
		m.mu.Unlock()
		if err != nil {
			m.k.Log.Error("an adoption could not be finished", "err", err)
		}
	}
}

type GiveIn struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

func (i GiveIn) Object() core.Object { return core.Object{Kind: "schedule", ID: i.ID, Name: i.Name} }

type GiveOut struct {
	// Appended: its remark was gone, so the line stands at the end now.
	Appended bool `json:"appended"`
}

// back returns a job to its table exactly as it was. The schedule stops first
// and is kept for thirty days with its runs.
func (m *Module) back(c *core.Ctx, in GiveIn) (GiveOut, error) {
	x, s, err := m.find(c, in.ID, manage) // also a removed one
	if err != nil {
		return GiveOut{}, err
	}
	if s.Origin == nil || s.Origin.Where != "taken" {
		return GiveOut{}, fault.New(409, "AUT-NOT-ADOPTED", "This schedule did not come from a table, or it was given back already.", "Remove it instead.")
	}
	if s.Owner != c.Person.ID {
		return GiveOut{}, fault.New(403, "AUT-OTHER-TABLE", "Only its owner can change the table that it came from.", "Ask "+m.ownerName(c, s.Owner)+".")
	}
	m.mu.Lock()
	before := x.s
	s = x.s
	s.Paused, s.Why = true, WhyGiven
	err = m.store(c, x, s)
	m.mu.Unlock()
	if err != nil {
		return GiveOut{}, err
	}
	out, err := core.Call[worker.GiveOut](c, c.Worker(), "aut.give", worker.GiveIn{Schedule: s.ID, Text: s.Origin.Text})
	ctx := context.WithoutCancel(c)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		if fault.From(err).Code == "UNAVAILABLE" {
			return GiveOut{}, err // it rests, so it cannot run twice
		}
		return GiveOut{}, errors.Join(err, m.store(ctx, x, before))
	}
	s = x.s
	o := *s.Origin
	o.Where, o.At = "given", at(m.now())
	s.Origin, s.Removed = &o, at(m.now())
	if err := m.store(ctx, x, s); err != nil {
		return GiveOut{}, err
	}
	m.announce(c, &s, "given-back")
	return GiveOut{out.Appended}, nil
}

func (m *Module) registerAdopt() {
	core.Handle(m.k, core.Action{Name: "automation.tables", Feature: "AUT-02", Risk: core.View}, m.tables)
	core.Handle(m.k, core.Action{Name: "automation.adopt", Feature: "AUT-02"}, m.adopt)
	core.Handle(m.k, core.Action{Name: "automation.give-back", Feature: "AUT-02"}, m.back)
}
