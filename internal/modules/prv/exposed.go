package prv

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/cld"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/modules/sec"
)

// Ports that are open to the world by accident (PRV-08). NOVA looks at the
// kernel's table every few seconds, and after a change it judges what listens:
// the kind of program, the firewall of the server (SEC) and the one of the
// provider (CLD). It tells, and the Security Center closes.

const (
	setWarn      = "prv.warn-about-open-ports"
	warnDelicate = "databases-and-tools"
	warnAll      = "everything"
	ruleDoor     = "door-open-to-the-internet" // of ALR; SEC reports databases and engines there

	lookAgain   = time.Minute // firewalls change without a new port
	reasonMost  = 300
	exposedMost = 200
)

// States of an exposed port.
const (
	worldOpen   = "open"   // the internet gets there
	worldUnsure = "unsure" // the server lets everybody through, the provider's firewall is not known (PRV-08-E1)
)

// Exposed is a door that somebody in the internet may reach.
type Exposed struct {
	Port
	State string `json:"state"`
	// Delicate: a database or a tool that nobody outside should reach.
	Delicate bool   `json:"delicate"`
	Since    string `json:"since"`
	// Expected tells who wants it open, and why. Nobody is warned about it.
	Expected *Expected `json:"expected,omitempty"`
}

type Expected struct {
	Reason string `json:"reason"`
	By     string `json:"by"`
	At     string `json:"at"`
}

// found is what the watcher remembers.
type found struct {
	e     ports.Entry
	state string
	since time.Time
	mark  *Expected
}

type exposure struct {
	look  sync.Mutex // one look at a time
	print uint64
	at    time.Time
	again bool
	known bool // the first look is over, so what comes later is new
	doors map[string]found
	// new are doors that opened a moment ago and are closed by themselves, if
	// somebody has agreed to it.
	new map[string]time.Time
	// shut are doors that were closed in this way. Nobody has confirmed those
	// that are open again, so they are only reported.
	shut map[string]time.Time
}

func markKey(e ports.Entry) string {
	return strconv.Itoa(e.Port) + "/" + strconv.Itoa(int(e.UID)) + "/" + e.Program
}

func kindOf(e ports.Entry) ports.Kind {
	// Behind the door of a container, the inner port says what it is.
	return ports.KindOf(e.Program, cmp.Or(e.Forwards, e.Port))
}

// judged tells whether a program is one to warn about.
func judged(e ports.Entry, mode string) bool {
	k := kindOf(e)
	if ports.Delicate(k) {
		return true
	}
	switch {
	case mode != warnAll, k.ID == "ssh": // the Security Center looks after SSH
		return false
	case e.Port == 80 || e.Port == 443:
		return false // visitors are expected there
	}
	return true
}

// reach combines both firewalls: "" if nobody from outside gets there.
func (m *Module) reach(ctx context.Context, e ports.Entry) (string, error) {
	d, ok := core.Use[sec.Doors](m.k, "sec.doors")
	if !ok {
		return "", nil // nothing can be said without the firewall of the server
	}
	r, err := d.Reach(ctx, "tcp", e.Port)
	if err != nil {
		return "", err
	}
	if r.World == "no" || r.Inside {
		return "", nil
	}
	state := worldOpen
	if r.World != "yes" {
		state = worldUnsure
	}
	if c, ok := core.Use[interface {
		Reach(ctx context.Context, proto string, port int) string
		Facts() (cld.Facts, bool)
	}](m.k, "cld"); ok {
		switch c.Reach(ctx, "tcp", e.Port) {
		case "nobody", "list":
			return "", nil
		case "everyone":
		default:
			// Without a provider there is no firewall of one. An address that is
			// only private has somebody in front of it, too.
			if f, _ := c.Facts(); f.Provider != "" || e.Reach != ports.Public {
				state = worldUnsure
			}
		}
	} else if e.Reach != ports.Public {
		state = worldUnsure
	}
	return state, nil
}

// watch looks if something has changed or the last look is too old.
func (m *Module) watch(ctx context.Context, force bool) {
	o := &m.world
	o.look.Lock()
	defer o.look.Unlock()
	print := m.fingerprint()
	m.mu.Lock()
	same := o.known && !o.again && print == o.print && m.now().Sub(o.at) < lookAgain
	m.mu.Unlock()
	defer m.closeNew(ctx)
	if same && !force {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c := m.k.System(ctx, "ports.exposed", "PRV-08")
	l, err := core.Call[[]ports.Entry](c, c.Helper(), "prv.ports", struct{}{})
	if err == nil {
		err = m.judge(c, l, print)
	}
	if err != nil && ctx.Err() == nil {
		m.k.Log.Warn("the open ports were not judged", "err", err)
	}
}

func (m *Module) judge(c *core.Ctx, l []ports.Entry, print uint64) error {
	m.notice(l)
	marks, err := m.marks(c)
	if err != nil {
		return err
	}
	mode, now := m.k.Settings.String(setWarn), m.now()
	next := map[string]found{}
	for _, e := range l {
		if m.reserved(e.Port) == "nova" || e.Unit.Kind == "nova" || e.Reach == ports.Inside || !judged(e, mode) || len(next) >= exposedMost {
			continue
		}
		state, err := m.reach(c, e)
		if err != nil {
			return err
		}
		if state == "" {
			continue
		}
		f := found{e: e, state: state, since: now}
		if x, ok := marks[markKey(e)]; ok {
			f.mark = &x
		}
		next[markKey(e)] = f
	}
	o := &m.world
	m.mu.Lock()
	var fresh []found
	for k, f := range next {
		old, ok := o.doors[k]
		if ok {
			f.since = old.since
			next[k] = f
		}
		if f.mark == nil && o.known && (!ok || old.state == worldUnsure && f.state == worldOpen) {
			fresh = append(fresh, f)
			if _, again := o.shut[k]; !again {
				if o.new == nil {
					o.new = map[string]time.Time{}
				}
				o.new[k] = now
			}
		}
	}
	// A new port makes the Security Center forget its last look, which takes a
	// moment. So the next look is not skipped.
	o.again = print != o.print
	o.doors, o.print, o.at, o.known = next, print, now, true
	m.mu.Unlock()
	for _, f := range fresh {
		m.announce(f)
	}
	return nil
}

// closeFor is how long a new door is tried to be closed while another change of
// the firewall waits for its confirmation.
const closeFor = 15 * time.Minute

// closeNew closes what has just opened, if somebody has agreed to that in the
// Security Center, which also does it. Only new doors are concerned.
func (m *Module) closeNew(ctx context.Context) {
	o := &m.world
	now := m.now()
	m.mu.Lock()
	for k, at := range o.shut {
		if now.Sub(at) > 24*time.Hour {
			delete(o.shut, k)
		}
	}
	todo := map[string]found{}
	for k, at := range o.new {
		f, there := o.doors[k]
		if !there || f.mark != nil || now.Sub(at) > closeFor {
			delete(o.new, k)
			continue
		}
		todo[k] = f
	}
	m.mu.Unlock()
	if len(todo) == 0 {
		return
	}
	x, ok := core.Use[sec.Closer](m.k, "sec.closer")
	on := ok && x.Agreed(ctx).On
	for k, f := range todo {
		if on {
			// The name of a person's own program is not for everybody.
			name := ""
			if f.e.Unit.Kind == "service" || f.e.Unit.Kind == "container" {
				name = f.e.Program
			}
			_, err := x.CloseNew(ctx, f.e.Port, name)
			if err != nil && fault.From(err).Code == "SAFETY-BUSY" {
				continue
			}
			if err != nil {
				m.k.Log.Warn("a new port was not closed by itself", "port", f.e.Port, "err", err)
			}
		}
		m.mu.Lock()
		delete(o.new, k)
		if on {
			if o.shut == nil {
				o.shut = map[string]time.Time{}
			}
			o.shut[k] = now
		}
		m.mu.Unlock()
	}
}

func (m *Module) announce(f found) {
	reach := map[string]string{worldOpen: "everyone", worldUnsure: "unknown"}[f.state]
	d := core.Data{"port": f.e.Port, "reach": reach, "kind": kindOf(f.e).ID}
	// The name of a person's own program is not for everybody.
	if f.e.Unit.Kind == "service" || f.e.Unit.Kind == "container" {
		d["program"] = f.e.Program
	}
	o := core.Object{Kind: "port", ID: strconv.Itoa(f.e.Port), Name: strconv.Itoa(f.e.Port)}
	if p, ok := core.Use[Projects](m.k, "prj.ports"); ok {
		if id, _, ok := p.PortOf(f.e.Port); ok {
			o.Project = id
		}
	}
	m.k.Emit("port.exposed", o, d)
}

func (m *Module) marks(ctx context.Context) (map[string]Expected, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT port, uid, program, reason, by_name, at FROM prv_expected`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Expected{}
	for rows.Next() {
		var e ports.Entry
		var x Expected
		if err := rows.Scan(&e.Port, &e.UID, &e.Program, &x.Reason, &x.By, &x.At); err != nil {
			return nil, err
		}
		out[markKey(e)] = x
	}
	return out, rows.Err()
}

// Expected tells other modules whether the program that now has a port was
// marked as meant to be open.
func (m *Module) Expected(port int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	any := false
	for _, f := range m.world.doors {
		if f.e.Port == port {
			if f.mark == nil {
				return false
			}
			any = true
		}
	}
	return any
}

// alarms are the doors that SEC does not report itself.
func (m *Module) alarms(context.Context) ([]alr.Condition, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.world.known {
		return nil, fault.New(503, "PRV-NOT-LOOKED", "The open ports are not known at the moment.", "Wait a moment.")
	}
	out := []alr.Condition{}
	for _, f := range m.world.doors {
		if k := kindOf(f.e); f.mark != nil || k.Class == ports.Database || k.Class == ports.Engine {
			continue
		}
		n := strconv.Itoa(f.e.Port)
		detail := "A program answers on port " + n + " and can be reached by everyone."
		if f.state == worldUnsure {
			detail = "A program answers on port " + n + ". " + unsure().Message
		}
		out = append(out, alr.Condition{Rule: ruleDoor, Object: core.Object{Kind: "port", ID: n + "/tcp", Name: n + "/tcp"}, Value: float64(f.e.Port), Since: f.since, Detail: detail})
	}
	return out, nil
}

func unsure() *fault.Fault { return fault.Spec("PRV-08-E1") }

type exposedOut struct {
	Ports []Exposed `json:"ports"`
	Warn  string    `json:"warn"` // the setting
	At    string    `json:"at"`   // of the last look; empty before the first
	// Notice is PRV-08-E1 if the firewall of the provider is not known.
	Notice *fault.Fault `json:"notice,omitempty"`
	// Judged is false if the firewall of the server cannot be asked.
	Judged bool `json:"judged"`
	// Closes tells who has agreed that new ports are closed by themselves.
	Closes *sec.Consent `json:"closes,omitempty"`
}

func (m *Module) exposed(c *core.Ctx, _ struct{}) (exposedOut, error) {
	_, judged := core.Use[sec.Doors](m.k, "sec.doors")
	out := exposedOut{Ports: []Exposed{}, Warn: m.k.Settings.String(setWarn), Judged: judged}
	if x, ok := core.Use[sec.Closer](m.k, "sec.closer"); ok {
		a := x.Agreed(c)
		out.Closes = &a
	}
	m.mu.Lock()
	known := m.world.known
	m.mu.Unlock()
	if !known {
		m.watch(c, true)
	}
	m.mu.Lock()
	l := make([]found, 0, len(m.world.doors))
	for _, f := range m.world.doors {
		l = append(l, f)
	}
	if m.world.known {
		out.At = core.FormatTime(m.world.at)
	}
	m.mu.Unlock()
	uid, err := m.ownUID(c, len(l) > 0)
	if err != nil {
		return out, err
	}
	for _, f := range l {
		x := Exposed{Port: m.view(c, uid, f.e), State: f.state, Delicate: ports.Delicate(kindOf(f.e)), Since: core.FormatTime(f.since), Expected: f.mark}
		if !x.Hidden {
			x.Kind = kindOf(f.e)
		}
		if f.state == worldUnsure && f.mark == nil {
			out.Notice = unsure()
		}
		out.Ports = append(out.Ports, x)
	}
	slices.SortFunc(out.Ports, func(a, b Exposed) int {
		rank := func(x Exposed) int {
			n := 0
			if x.Expected != nil {
				n += 4
			}
			if !x.Delicate {
				n += 2
			}
			if x.State != worldOpen {
				n++
			}
			return n
		}
		return cmp.Or(rank(a)-rank(b), a.Port.Port-b.Port.Port)
	})
	return out, nil
}

// ownUID asks the person's worker which account is theirs.
func (m *Module) ownUID(c *core.Ctx, needed bool) (uint32, error) {
	if !needed {
		return 0, nil
	}
	l, err := core.Call[workerList](c, c.Worker(), "prv.ports", struct{}{})
	return l.UID, err
}

type expectIn struct {
	Port   int    `json:"port"`
	On     bool   `json:"on"`
	Reason string `json:"reason,omitempty"`
}

func (in expectIn) Object() core.Object {
	n := strconv.Itoa(in.Port)
	return core.Object{Kind: "port", ID: n, Name: n}
}

func (m *Module) expect(c *core.Ctx, in expectIn) (out struct{}, err error) {
	if in.Port < 1 || in.Port > 65535 {
		return out, fault.Invalid("port", "Enter a port from 1 to 65535.")
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.On && (in.Reason == "" || len(in.Reason) > reasonMost || !utf8.ValidString(in.Reason) || strings.ContainsFunc(in.Reason, func(r rune) bool { return r < ' ' || r == 0x7f })) {
		return out, fault.Invalid("reason", "Say in one line why this port is open for everybody.")
	}
	if !in.On {
		err = m.k.Tx(c, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(c, `DELETE FROM prv_expected WHERE port = ?`, in.Port)
			return err
		})
	} else {
		m.mu.Lock()
		var l []ports.Entry
		for _, f := range m.world.doors {
			if f.e.Port == in.Port {
				l = append(l, f.e)
			}
		}
		m.mu.Unlock()
		if len(l) == 0 {
			return out, fault.New(409, "PRV-NOT-EXPOSED", fmt.Sprintf("Port %d is not open to the internet at the moment.", in.Port), "Load the list again.")
		}
		// The mark holds for this program only. Another one on the same port is
		// reported again.
		err = m.k.Tx(c, func(tx *sql.Tx) error {
			for _, e := range l {
				if _, err := tx.ExecContext(c, `INSERT INTO prv_expected (port, uid, program, reason, person, by_name, at) VALUES (?, ?, ?, ?, ?, ?, ?)
					ON CONFLICT DO UPDATE SET reason = excluded.reason, person = excluded.person, by_name = excluded.by_name, at = excluded.at`,
					e.Port, e.UID, e.Program, in.Reason, c.Person.ID, c.Person.Name, core.FormatTime(m.now())); err != nil {
					return err
				}
			}
			return nil
		})
	}
	if err != nil {
		return out, err
	}
	c.Note("reason", in.Reason)
	c.Note("expected", in.On)
	m.watch(c, true)
	return out, nil
}

func watchEvery() time.Duration {
	if runtime.GOOS != "linux" {
		return 30 * time.Second // development; the look is expensive there
	}
	return 4 * time.Second // PRV-08-T07 wants ten
}

func (m *Module) registerExposed() error {
	if err := m.k.Setting(core.SettingDef{Key: setWarn, Kind: core.Choice, Default: warnDelicate, Options: []string{warnDelicate, warnAll},
		Changed: func(context.Context) { m.k.Go(func(ctx context.Context) { m.watch(ctx, true) }) }}); err != nil {
		return err
	}
	core.Handle(m.k, core.Action{Name: "ports.exposed", Feature: "PRV-08"}, m.exposed)
	// To silence a warning needs the right to open the door.
	core.Handle(m.k, core.Action{Name: "ports.expected.set", Feature: "PRV-08", Permission: "security.firewall", Risk: core.Change}, m.expect)
	m.k.Every(watchEvery(), func(ctx context.Context) { m.watch(ctx, false) })
	for _, n := range []string{"firewall.changed", "cloud.firewall-changed"} {
		m.k.On(n, func(ctx context.Context, _ core.Event) { m.watch(ctx, true) })
	}
	m.k.OnStart(func(context.Context) error {
		if a, ok := core.Use[*alr.Module](m.k, "alerts"); ok {
			a.AddSource([]string{ruleDoor}, m.alarms)
		}
		return nil
	})
	return nil
}
