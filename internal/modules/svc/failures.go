package svc

import (
	"context"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Cause is why a service failed, as far as it is known.
type Cause struct {
	ID   string `json:"id"` // port, right, missing, memory, settings, other, disk, slow, crash, unknown, ...
	Text string `json:"text"`
	Next string `json:"next"`
	// Port and Path are what the log names.
	Port int    `json:"port,omitempty"`
	Path string `json:"path,omitempty"`
	// Line is the one of the log that tells it.
	Line string `json:"line,omitempty"`
}

var (
	portForm = regexp.MustCompile(`(?::|port[ =:]+)(\d{2,5})\b`)
	pathForm = regexp.MustCompile(`(/[A-Za-z0-9._@+-]+(?:/[A-Za-z0-9._@+-]+)+)`)
)

type pattern struct {
	id   string
	text *regexp.Regexp
	says string
	next string
}

var patterns = []pattern{
	{"port", regexp.MustCompile(`(?i)address already in use|eaddrinuse|port .{0,20}(already|in use)|could not bind`), "The port that it needs was taken by another program.", "Stop the other program, or give one of them another port."},
	{"disk", regexp.MustCompile(`(?i)no space left on device|enospc|disk quota exceeded`), "The disk was full.", "Free some space, then start it again."},
	{"memory", regexp.MustCompile(`(?i)out of memory|cannot allocate memory|heap out of memory|enomem`), "It ran out of memory.", "Give it more memory, or less work at once."},
	{"settings", regexp.MustCompile(`(?i)syntax error|unknown directive|parse error|invalid (configuration|option|argument|value|parameter)|configuration (file )?.{0,40}(failed|error|invalid)|unrecognized (option|argument)|bad configuration|unexpected token|yaml:|toml:`), "Its settings contain a mistake.", "Correct the line that the log names, then start it again."},
	{"right", regexp.MustCompile(`(?i)permission denied|eacces|operation not permitted|eperm|access denied`), "It lacks a right.", "Give its account access to what the log names."},
	{"missing", regexp.MustCompile(`(?i)no such file or directory|enoent|cannot find module|module ?not ?found|no module named|file not found|does not exist|cannot open shared object`), "Something that it needs does not exist.", "Put back what the log names, or install it."},
	{"other", regexp.MustCompile(`(?i)connection refused|econnrefused|could not connect|can't connect|connection timed out|temporary failure in name resolution|host not found|getaddrinfo|no route to host|the database system is starting up`), "Another service that it needs did not answer.", "Start the other service first. If it was only slow, start this one again."},
}

// diagnose reads the result of systemd first, then the last lines.
func diagnose(u *units.Unit, lines []string) Cause {
	if u.Result == "oom-kill" {
		return Cause{ID: "memory", Text: "The system stopped it, because memory was used up.", Next: "Give it more memory, or less work at once."}
	}
	if u.Result == "dependency" {
		return Cause{ID: "other", Text: "A service that it needs did not start.", Next: "Solve that one first."}
	}
	if !u.ExitSignal {
		known := func(id, next string) Cause { return Cause{ID: id, Text: cause(u), Next: next} }
		switch u.ExitCode {
		case 200:
			return known("missing", "Create the folder, or change it in the settings of the service.")
		case 203:
			return known("missing", "Install the program, or correct its path in the definition.")
		case 208, 209:
			return known("right", "Correct the place in its definition.")
		case 216, 217:
			return known("missing", "Create the account, or choose another one in the settings.")
		case 226:
			return known("missing", "Create the folder that its definition names.")
		}
	}
	for _, l := range slices.Backward(lines) {
		for _, p := range patterns {
			if !p.text.MatchString(l) {
				continue
			}
			c := Cause{ID: p.id, Text: p.says, Next: p.next, Line: l}
			if f := portForm.FindStringSubmatch(l); p.id == "port" && f != nil {
				if n, err := strconv.Atoi(f[1]); err == nil && n < 65536 {
					c.Port = n
					c.Text = "Port " + f[1] + " was taken by another program."
				}
			}
			if f := pathForm.FindString(l); f != "" && (p.id == "missing" || p.id == "right" || p.id == "settings") {
				c.Path = f
				switch p.id {
				case "missing":
					c.Text = f + " does not exist."
				case "right":
					c.Text = "It may not use " + f + "."
				}
			}
			return c
		}
	}
	if !u.ExitSignal && (u.ExitCode == 126 || u.ExitCode == 127) {
		return Cause{ID: "missing", Text: cause(u), Next: "Write the complete path of the program, or install it."}
	}
	switch {
	case u.Result == "timeout":
		return Cause{ID: "slow", Text: "It was not ready in time.", Next: "Give it more time in its settings, or look what it waited for."}
	case u.Result == "watchdog":
		return Cause{ID: "slow", Text: "It no longer gave a sign of life.", Next: "Start it again. If it happens often, look what it does at that time."}
	case u.ExitSignal && slices.Contains([]int{4, 6, 7, 8, 11}, u.ExitCode):
		return Cause{ID: "crash", Text: "The program crashed.", Next: "Start it again. If it happens often, look for a newer version."}
	}
	return Cause{ID: "unknown", Text: ended(u), Next: "Look at the last lines of its log."}
}

// harmless failures of the system never affect anyone. The reason is said.
var harmless = map[string]string{
	"systemd-networkd-wait-online": "It only waits during the start until every network card is connected. One without a cable is enough for this failure; the network itself works.",
	"NetworkManager-wait-online":   "It only waits during the start until the network is there. The network itself works.",
	"fwupd-refresh":                "It fetches the list of new firmware. Many rented servers have no firmware of their own.",
	"motd-news":                    "It only fetches the news that are shown at the sign-in.",
	"apt-news":                     "It only fetches news of the distributor.",
	"esm-cache":                    "It only prepares a message about longer support.",
	"ua-timer":                     "It only looks after a paid subscription of the distributor.",
	"ubuntu-advantage":             "It only looks after a paid subscription of the distributor.",
	"apport-autoreport":            "It only sends reports about crashes to the distributor.",
	"man-db":                       "It only sorts the help pages. It tries again tomorrow.",
	"cloud-init":                   "It prepares a rented server at its first start, and has nothing to do on one that works.",
	"cloud-final":                  "It prepares a rented server at its first start, and has nothing to do on one that works.",
	"cloud-config":                 "It prepares a rented server at its first start, and has nothing to do on one that works.",
	"e2scrub_reap":                 "It only removes left-overs of a check of disks.",
	"plymouth-quit-wait":           "It only belongs to the picture that a screen shows during the start.",
	"update-notifier-download":     "It only fetches data for messages about updates.",
}

// Failure is one failed service.
type Failure struct {
	Service
	Cause Cause `json:"cause"`
	// Harmless says why it does not matter; empty if it does.
	Harmless string `json:"harmless,omitempty"`
	Times    int    `json:"times"` // within 30 days
	// Others failed because of this one.
	Others []string `json:"others"`
	// Note is SVC-07-E1, with the last lines.
	Note  *fault.Fault `json:"note,omitempty"`
	Lines []string     `json:"lines"`
}

type failuresIn struct {
	// Days back; nothing means the ones of this moment.
	Days int `json:"days,omitempty"`
}

// Gone is a service that failed and runs again.
type Gone struct {
	Unit  string `json:"unit"`
	Name  string `json:"name"`
	Times int    `json:"times"`
	Last  string `json:"last"`
	Cause string `json:"cause"`
}

type failuresOut struct {
	Failures []Failure `json:"failures"`
	Past     []Gone    `json:"past"`
}

// reader is what LOG offers.
type reader interface {
	Tail(c *core.Ctx, src logs.Source, p logapi.Place) ([]logs.Entry, error)
}

// lastLines reads the end of the log of a unit, for somebody who may see it.
func (m *Module) lastLines(c *core.Ctx, u *units.Unit, n int) []string {
	out := []string{}
	o := m.object(u)
	l, ok := core.Use[reader](m.k, "log")
	if !ok || !c.MayAt("logs.read", o) {
		return out
	}
	ctx, cancel := context.WithTimeout(c, 1500*time.Millisecond)
	defer cancel()
	x := c.With(ctx)
	e, err := l.Tail(x, logs.Source{Object: o, Name: u.Name, Open: func(p logapi.Place) (*rpc.Call, error) {
		return core.Open(x, x.Helper(), logapi.OpFollow, logapi.FollowIn{Kind: logapi.Service, Name: u.Name, Place: p})
	}}, logapi.Place{Lines: n})
	if err != nil {
		m.k.Log.Debug("the log of a failed service could not be read", "err", err)
		return out
	}
	for _, x := range e {
		if x.Text != "" {
			out = append(out, x.Text)
		}
	}
	return out[max(0, len(out)-n):]
}

// roots sorts failures under the one that caused them.
func roots(l map[string]*units.Unit) map[string]string {
	out := map[string]string{}
	for n, u := range l {
		for _, x := range slices.Concat(u.Requires, u.BindsTo) {
			if o := l[x]; o != nil && o.Name != n && (u.Result == "dependency" || !o.Ended.After(u.Ended)) {
				out[n] = o.Name
			}
		}
	}
	top := map[string]string{}
	for n := range out {
		at, seen := n, map[string]bool{}
		for out[at] != "" && !seen[at] {
			seen[at] = true
			at = out[at]
		}
		if at != n {
			top[n] = at
		}
	}
	return top
}

func (m *Module) failuresNow(c *core.Ctx, in failuresIn) (failuresOut, error) {
	out := failuresOut{Failures: []Failure{}, Past: []Gone{}}
	if in.Days < 0 || in.Days > 30 {
		return out, fault.Invalid("days", "Choose failures of this moment, or of the last 1 to 30 days.")
	}
	l, err := m.present(c)
	if err != nil {
		return out, err
	}
	failed := map[string]*units.Unit{}
	for n, u := range l.units {
		if l.state(u) == units.Failed && !units.TellsItself(n) && c.MayAt("services.read", m.object(u)) {
			failed[n] = u
		}
	}
	under := roots(failed)
	for n, u := range failed {
		if under[n] != "" {
			continue
		}
		f := Failure{Service: m.view(l, u), Harmless: harmless[strings.TrimSuffix(path.Base(n), ".service")], Times: max(1, m.times(n)), Others: []string{}, Lines: []string{}}
		for o, top := range under {
			if top == n {
				f.Others = append(f.Others, o)
			}
		}
		slices.Sort(f.Others)
		out.Failures = append(out.Failures, f)
	}
	slices.SortFunc(out.Failures, func(a, b Failure) int {
		rank := func(f Failure) int {
			switch {
			case f.Seen:
				return 2
			case f.Harmless != "":
				return 1
			}
			return 0
		}
		if d := rank(a) - rank(b); d != 0 {
			return d
		}
		return strings.Compare(b.Since, a.Since)
	})
	// The logs together may take as long as one.
	end := time.Now().Add(1500 * time.Millisecond)
	for i := range out.Failures {
		f := &out.Failures[i]
		u := failed[f.Unit]
		if time.Now().Before(end) && !f.Seen {
			f.Lines = m.lastLines(c, u, 30)
		}
		f.Cause = diagnose(u, f.Lines)
		if f.Cause.ID == "port" && f.Cause.Port > 0 {
			m.taken(c, &f.Cause)
		}
		if f.Cause.ID == "unknown" {
			f.Note = fault.Spec("SVC-07-E1")
			f.Note.Next = f.Cause.Next
		} else {
			f.Lines = []string{} // the cause names the one that counts
		}
	}
	if in.Days > 0 {
		out.Past, err = m.pastFailures(c, in.Days, failed, l)
	}
	return out, err
}

// taken names the program that holds a port.
func (m *Module) taken(c *core.Ctx, x *Cause) {
	if !c.Can("ports.read") {
		return
	}
	l, err := core.Call[[]ports.Entry](c, c.Helper(), "prv.ports", struct{}{})
	if err != nil {
		return
	}
	for _, e := range l {
		if e.Port == x.Port && c.MayAll("ports.read") && e.Unit.Name != "" {
			x.Text = "Port " + strconv.Itoa(x.Port) + " was taken. At the moment it belongs to " + e.Unit.Name + "."
			return
		}
	}
}

func (m *Module) pastFailures(c *core.Ctx, days int, now map[string]*units.Unit, l *look) ([]Gone, error) {
	out := []Gone{}
	rows, err := m.k.DB().QueryContext(c, `SELECT unit, count(*), max(at), reason FROM svc_past WHERE kind='failed' AND at>? GROUP BY unit ORDER BY 3 DESC LIMIT 200`, core.FormatTime(time.Now().AddDate(0, 0, -days)))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var g Gone
		if err := rows.Scan(&g.Unit, &g.Times, &g.Last, &g.Cause); err != nil {
			return out, err
		}
		o := core.Object{Kind: "service", ID: g.Unit, Name: short(g.Unit)}
		if u := l.units[g.Unit]; u != nil {
			o = m.object(u)
		}
		if now[g.Unit] == nil && c.MayAt("services.read", o) {
			g.Name = o.Name
			out = append(out, g)
		}
	}
	return out, rows.Err()
}

type seenIn struct {
	Unit string `json:"unit"`
	On   bool   `json:"on"`
}

func (in seenIn) Object() core.Object {
	return core.Object{Kind: "service", ID: in.Unit, Name: short(in.Unit)}
}

func (m *Module) registerFailures() {
	core.Handle(m.k, core.Action{Name: "services.failures", Feature: "SVC-07"}, m.failuresNow)
	// The mark changes what everybody sees, so looking is not enough for it.
	core.Handle(m.k, core.Action{Name: "services.mark-seen", Feature: "SVC-07", Permission: "services.control", Risk: core.Change}, func(c *core.Ctx, in seenIn) (struct{}, error) {
		var none struct{}
		u, _, err := m.find(c, in.Unit)
		if err != nil {
			return none, err
		}
		if in.On {
			if u.Active != "failed" {
				return none, fault.New(409, "SVC-NOT-FAILED", "This service has not failed.", "Look at the list again.")
			}
			s := Seen{diagnose(u, nil).ID, c.Person.ID, core.Now()}
			if _, err := m.k.Records.Exec(c, `INSERT INTO svc_seen (unit,cause,person,at) VALUES (?,?,?,?) ON CONFLICT (unit) DO UPDATE SET cause=excluded.cause, person=excluded.person, at=excluded.at`, u.Name, s.Cause, s.Person, s.At); err != nil {
				return none, err
			}
			m.mu.Lock()
			m.seen[u.Name] = s
		} else {
			if _, err := m.k.Records.Exec(c, `DELETE FROM svc_seen WHERE unit=?`, u.Name); err != nil {
				return none, err
			}
			m.mu.Lock()
			delete(m.seen, u.Name)
		}
		m.poke()
		m.mu.Unlock()
		c.Note("seen", in.On)
		return none, nil
	})
}
