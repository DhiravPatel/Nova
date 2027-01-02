package upd

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/diag"
	"github.com/nova-desktop/nova/internal/fault"
	helper "github.com/nova-desktop/nova/internal/helper/upd"
	"github.com/nova-desktop/nova/internal/modules/bkp/copies"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Health of NOVA itself (UPD-05).

// States of a part.
const (
	answers = "ok"
	asleep  = "asleep" // works on demand and has nothing to do
	silent  = "silent"
	unknown = "unknown"
)

// Part is one part of NOVA and its answer.
type Part struct {
	ID        string     `json:"id"`
	State     string     `json:"state"`
	Ms        float64    `json:"ms"`
	Since     *time.Time `json:"since,omitempty"` // silent from this moment on
	Restarted *time.Time `json:"restarted,omitempty"`
	Message   string     `json:"message,omitempty"`
	Detail    string     `json:"detail,omitempty"`
	Memory    int64      `json:"memory"`
	CanStart  bool       `json:"canStart"` // can be started again from the page
}

// names in the sentence of UPD-05-E1.
var partNames = map[string]string{
	"records": "NOVA's own records", "helper": "actions with raised rights", "broker": "container access", "sender": "messages",
	"data": "databases", "names": "certificates and name servers", "web": "the desktop page", "preview": "previews",
}

// order of the parts on the page. The first two never sleep.
var order = []string{"records", "web", "preview", "helper", "broker", "sender", "data", "names"}

// Self is the state of NOVA.
type Self struct {
	OK      bool       `json:"ok"`
	At      time.Time  `json:"at"`
	Version string     `json:"version"`
	Parts   []Part     `json:"parts"`
	Memory  Memory     `json:"memory"`
	Waiting int        `json:"waiting"` // jobs
	Running int        `json:"running"`
	Records RecordsNow `json:"records"`
	Errors  []Problem  `json:"errors"` // only with details
}

// Memory compares the use with the promise of chapter 8.1.
type Memory struct {
	Used     int64  `json:"used"`
	Promised int64  `json:"promised"`
	People   int    `json:"people"`
	Shells   int    `json:"shells"`
	Over     bool   `json:"over"`
	Cause    string `json:"cause,omitempty"` // history, shells or a part
	Known    bool   `json:"known"`
}

type RecordsNow struct {
	Size   int64      `json:"size"`
	Copy   *time.Time `json:"copy,omitempty"` // the newest sound copy
	TooOld bool       `json:"tooOld"`
}

const (
	mb        = 1 << 20
	promise   = 110 * mb // NOVA in normal mode, nobody signed in
	perPerson = 25 * mb
	perShell  = 3 * mb
	// In low-memory mode: 60 MB alone and 120 MB with one person.
	smallPromise = 60 * mb
	smallPerson  = 60 * mb
	history      = 200 * mb
	askLimit     = 5 * time.Second
	restEvery    = 30 * time.Minute // parts that sleep are woken and asked
	pageFresh    = 10 * time.Second
	copyTooOld   = 50 * time.Hour
)

type self struct {
	m *module
	// ask puts a real small question to a part. Tests replace it.
	ask   func(ctx context.Context, part string) error
	awake func(part string) bool
	proc  string

	mu     sync.Mutex // one round at a time
	state  map[string]*Part
	at     time.Time
	rested time.Time
}

func newSelf(m *module) *self {
	s := &self{m: m, state: map[string]*Part{}, proc: "/proc", rested: m.now()}
	s.ask, s.awake = s.question, s.runs
	return s
}

// question asks a part something that only works if it really works: Core
// writes and reads a record, the parts with rights refuse a forged ticket, and the
// others a question that does not exist.
func (s *self) question(ctx context.Context, part string) error {
	k := s.m.k
	sockets := map[string]string{"helper": k.Dirs.HelperSocket(), "broker": k.Dirs.BrokerSocket()}
	for _, n := range []string{"sender", "data", "names"} {
		sockets[n] = filepath.Join(k.Dirs.Run, n+".sock")
	}
	switch part {
	case "records":
		mark := core.Now()
		if err := s.m.setFact(ctx, "health", mark); err != nil {
			return err
		}
		if s.m.fact(ctx, "health") != mark {
			return fault.New(500, "RECORDS", "What was written could not be read again.", "")
		}
		return nil
	case "web", "preview":
		port := diag.Port()
		if part == "preview" {
			port = diag.PreviewPort()
		}
		l, err := ports.Table()
		if err != nil {
			return nil //nolint:nilerr // the system does not tell; the question came in through it
		}
		if !slices.ContainsFunc(l, func(x ports.Listener) bool { return x.Port == port }) {
			return fault.New(503, "PORT", "Nothing listens on port "+strconv.Itoa(port)+".", "")
		}
		return nil
	}
	_, err := rpc.Do(ctx, rpc.Unix(sockets[part]), rpc.Request{Op: "nova.health", Ticket: "forged.ticket", Params: []byte(`{}`)})
	if err == nil {
		return fault.New(500, "FORGED", "A forged ticket was accepted.", "")
	}
	// The other three take no tickets: the kernel shows them that Core asks.
	// What they do not know they refuse, and that is an answer as well.
	said := "TICKET"
	if part == "sender" || part == "data" || part == "names" {
		said = "NOT-FOUND"
	}
	if fault.From(err).Code == said {
		return nil
	}
	return err
}

// runs tells whether a part that works on demand has a process now.
func (s *self) runs(part string) bool {
	b, err := os.ReadFile("/sys/fs/cgroup/nova.slice/nova-" + part + ".service/cgroup.procs")
	return err == nil && len(b) > 0
}

func sleeps(part string) bool { return part != "records" && part != "web" && part != "preview" }

func startable(part string) bool {
	return slices.Contains([]string{"broker", "sender", "data", "names"}, part)
}

// tick asks every minute, but wakes nobody: a sleeping part costs nothing and
// is asked only now and then.
func (s *self) tick(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	all := s.m.now().Sub(s.rested) >= restEvery
	s.round(ctx, all)
}

func (s *self) round(ctx context.Context, all bool) {
	if all {
		s.rested = s.m.now()
	}
	for _, id := range order {
		p := s.state[id]
		if p == nil {
			p = &Part{ID: id, State: unknown, CanStart: startable(id)}
			s.state[id] = p
		}
		if sleeps(id) && !all && p.Since == nil && !s.awake(id) {
			p.State = asleep
			continue
		}
		s.examine(ctx, p)
	}
	s.at = s.m.now()
}

func (s *self) try(ctx context.Context, p *Part) error {
	c, cancel := context.WithTimeout(ctx, askLimit)
	defer cancel()
	begin := time.Now()
	err := s.ask(c, p.ID)
	p.Ms = float64(time.Since(begin).Microseconds()) / 1000
	return err
}

// examine asks twice before a part counts as silent, starts it again if that
// is allowed, and tells it once.
func (s *self) examine(ctx context.Context, p *Part) {
	err := s.try(ctx, p)
	if err != nil {
		err = s.try(ctx, p)
	}
	if ctx.Err() != nil {
		return
	}
	now := s.m.now().UTC()
	if err == nil {
		p.State, p.Since, p.Message, p.Detail = answers, nil, "", ""
		return
	}
	first := p.Since == nil
	if first {
		p.Since = &now
	}
	f := fault.Spec("UPD-05-E1")
	p.State, p.Detail = silent, fault.From(err).Message
	p.Message = strings.Replace(f.Message, "container access", partNames[p.ID], 1)
	if !first {
		return
	}
	restarted := false
	if p.CanStart {
		if err := s.restart(ctx, p.ID); err != nil {
			s.m.k.Log.Error("a part that does not answer could not be started again", "name", p.ID, "err", err)
		} else {
			restarted, p.Restarted = true, &now
		}
	}
	o := core.Object{Kind: "part", ID: p.ID, Name: p.ID}
	d := core.Data{"part": p.ID, "reason": p.Detail, "message": p.Message, "restarted": restarted}
	if err := s.m.k.Audit.System(ctx, "upd.part-silent", "UPD-05", o, d); err != nil {
		s.m.k.Log.Error("a silent part was not recorded", "err", err)
	}
	s.m.k.Emit("nova.unhealthy", o, d)
	if restarted && s.try(ctx, p) == nil {
		p.State, p.Since = answers, nil // the message stays until the next round
	}
}

func (s *self) restart(ctx context.Context, part string) error {
	c := s.m.k.System(ctx, "upd.restart-part", "UPD-05")
	_, err := core.Call[struct{}](c, c.Helper(), helper.OpRestart, helper.RestartIn{Part: part})
	return err
}

// used adds up the own memory of NOVA's processes. What people start in their
// shells is not part of it.
func (s *self) used() (by map[string]int64, shells int) {
	by = map[string]int64{}
	l, _ := os.ReadDir(s.proc)
	for _, e := range l {
		if _, err := strconv.Atoi(e.Name()); err != nil {
			continue
		}
		dir := filepath.Join(s.proc, e.Name())
		comm, _ := os.ReadFile(filepath.Join(dir, "comm"))
		part := ""
		switch strings.TrimSpace(string(comm)) {
		case "nova":
			b, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
			if f := strings.Split(string(b), "\x00"); len(f) > 1 {
				part = f[1]
			}
		case "nova-keeper":
			part = "shells"
			shells++
		}
		if part == "" {
			continue
		}
		b, _ := os.ReadFile(filepath.Join(dir, "status"))
		for line := range strings.Lines(string(b)) {
			if v, ok := strings.CutPrefix(line, "RssAnon:"); ok {
				n, _ := strconv.ParseInt(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(v), "kB")), 10, 64)
				by[part] += n << 10
			}
		}
	}
	return by, shells
}

func sizeOf(paths ...string) (n int64) {
	for _, p := range paths {
		if i, err := os.Stat(p); err == nil {
			n += i.Size()
		}
	}
	return n
}

func (s *self) memory(ctx context.Context, by map[string]int64, shells int, store int64) Memory {
	m := Memory{Shells: shells, Known: len(by) > 0}
	big := ""
	for id, n := range by {
		m.Used += n
		if n > by[big] {
			big = id
		}
	}
	_ = s.m.k.DB().QueryRowContext(ctx, `SELECT count(DISTINCT person) FROM iam_session WHERE state='active' AND seen_at > ?`, core.FormatTime(s.m.now().Add(-time.Hour))).Scan(&m.People)
	base, each := int64(promise), int64(perPerson)
	if low, ok := core.Use[func() bool](s.m.k, "set.low-memory"); ok && low() {
		base, each = smallPromise, smallPerson
	}
	m.Promised = base + int64(m.People)*each + int64(m.Shells)*perShell
	if m.Over = m.Used > m.Promised; m.Over {
		switch {
		case by["shells"] > int64(shells)*perShell*2 || shells > 50:
			m.Cause = "shells"
		case big == "core" && store > history:
			m.Cause = "history"
		default:
			m.Cause = big
		}
	}
	return m
}

// report is what the page and the console show.
func (s *self) report(ctx context.Context, details bool) (Self, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m.now().Sub(s.at) > pageFresh || s.at.IsZero() {
		s.round(ctx, true)
	}
	k := s.m.k
	out := Self{OK: true, At: s.at, Version: k.Version, Parts: []Part{}, Errors: []Problem{}}
	by, shells := s.used()
	for _, id := range order {
		p := *s.state[id]
		if p.Memory = by[id]; id == "records" {
			p.Memory = by["core"]
		}
		if !details {
			p.Detail = ""
		}
		out.OK = out.OK && p.State != silent
		out.Parts = append(out.Parts, p)
	}
	out.Records.Size = sizeOf(k.Dirs.Records(), k.Dirs.Records()+"-wal", k.Dirs.EventsDB(), k.Dirs.EventsDB()+"-wal")
	if l, err := copies.List(k.Dirs); err == nil {
		for _, c := range l {
			if c.Why != copies.Aside {
				t := core.ParseTime(c.At)
				out.Records.Copy = &t
				break
			}
		}
	}
	// A new server has none before its first night.
	begun := s.m.fact(ctx, "first-start")
	if out.Records.Copy != nil {
		out.Records.TooOld = s.m.now().Sub(*out.Records.Copy) > copyTooOld
	} else if t := core.ParseTime(begun); !t.IsZero() {
		out.Records.TooOld = s.m.now().Sub(t) > copyTooOld
	}
	out.Memory = s.memory(ctx, by, shells, out.Records.Size)
	l, err := k.Jobs.List(ctx, `WHERE ended_at=''`)
	if err != nil {
		return out, err
	}
	for _, j := range l {
		if j.State == "running" {
			out.Running++
		} else {
			out.Waiting++
		}
	}
	if details {
		out.Errors = s.m.errs.since(s.m.now().Add(-24*time.Hour), 50)
	}
	return out, nil
}

// SelfIn chooses between a summary and details.
type SelfIn struct {
	Details bool `json:"details,omitempty"`
}

// PartIn names a part that is started again.
type PartIn struct {
	Part string `json:"part"`
}

func (p PartIn) Object() core.Object { return core.Object{Kind: "part", ID: p.Part, Name: p.Part} }

func (m *module) selfActions() {
	k := m.k
	k.OnStart(func(ctx context.Context) error { m.once(ctx, "first-start"); return nil })
	show := func(c *core.Ctx, in SelfIn) (Self, error) { return m.self.report(c, in.Details) }
	core.Handle(k, core.Action{Name: "upd.self", Feature: "UPD-05", Timeout: 90 * time.Second}, show)
	core.Handle(k, core.Action{Name: "upd.console-self", Feature: "UPD-05", Permission: core.Local, Risk: core.View, Timeout: 90 * time.Second}, show)
	core.Handle(k, core.Action{Name: "upd.restart-part", Feature: "UPD-05", Risk: core.Disrupt, Fresh: core.No, Timeout: 2 * time.Minute}, func(c *core.Ctx, in PartIn) (Self, error) {
		if !startable(in.Part) {
			return Self{}, fault.Invalid("part", "Choose broker, sender, data or names.")
		}
		if _, err := core.Call[struct{}](c, c.Helper(), helper.OpRestart, helper.RestartIn{Part: in.Part}); err != nil {
			return Self{}, err
		}
		m.self.mu.Lock()
		m.self.at = time.Time{}
		m.self.mu.Unlock()
		return m.self.report(c, false)
	})
}
