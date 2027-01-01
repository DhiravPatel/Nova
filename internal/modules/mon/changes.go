package mon

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// Change is one thing that happened on the server (MON-14).
type Change struct {
	At string `json:"at"`
	// Until and Count are set when equal ones of one minute stand together.
	Until  string      `json:"until,omitempty"`
	Count  int         `json:"count"`
	Kind   string      `json:"kind"`
	Name   string      `json:"name"`
	Title  string      `json:"title"`
	Object core.Object `json:"object"`
	// More are the names of the others that stand together.
	More   []string `json:"more,omitempty"`
	By     string   `json:"by,omitempty"`
	Detail string   `json:"detail,omitempty"`
	// Source is nova, audit or outside: for changes in a terminal only the
	// trace is known.
	Source string `json:"source"`
	Small  bool   `json:"small"`
	// Near: it happened shortly before, in the same project or on the whole
	// server. NOVA never says that it was the cause.
	Near bool `json:"near"`
}

// Changes is the time line around a moment.
type Changes struct {
	Around string   `json:"around"`
	From   string   `json:"from"`
	Until  string   `json:"until"`
	List   []Change `json:"list"` // newest first
	Small  int      `json:"small"`
	// Hidden areas are not covered by the rights of this person.
	Hidden bool         `json:"hidden"`
	Notice *fault.Fault `json:"notice,omitempty"`
}

type changesIn struct {
	Around  string   `json:"around"`
	Hours   int      `json:"hours"`
	Show    []string `json:"show"` // kinds; empty for all
	All     bool     `json:"all"`  // small ones too
	Project string   `json:"project"`
}

const mostChanges = 300

// Lines lets another module put its own things on the time line.
type Lines func(c *core.Ctx, from, until time.Time) []Change

func (m *Module) registerChanges() {
	core.Handle(m.k, core.Action{Name: "mon.changes", Feature: "MON-14"}, func(c *core.Ctx, in changesIn) (Changes, error) {
		at := m.now()
		if in.Around != "" {
			t, err := time.Parse(time.RFC3339, in.Around)
			if err != nil || t.After(at.Add(time.Hour)) || t.Before(at.Add(-longest)) {
				return Changes{}, fault.Invalid("around", "Choose a moment within the last year.")
			}
			at = t
		}
		if in.Hours == 0 {
			in.Hours = 1
		}
		if in.Hours < 1 || in.Hours > 7*24 {
			return Changes{}, fault.Invalid("hours", "Choose between 1 hour and 7 days.")
		}
		for _, k := range in.Show {
			if !slices.Contains(changeKinds, k) {
				return Changes{}, fault.Invalid("show", "There is no such kind of event.")
			}
		}
		if in.Project != "" && !c.MayIn("projects.read", in.Project) {
			return Changes{}, fault.NotFound()
		}
		return m.around(c, at, time.Duration(in.Hours)*time.Hour, in.Project, in.Show, in.All)
	})
}

// ChangesAround is what an alert shows: the hour before its beginning.
func (m *Module) ChangesAround(c *core.Ctx, at time.Time, project string) (Changes, error) {
	return m.around(c, at, time.Hour, project, nil, false)
}

func (m *Module) around(c *core.Ctx, at time.Time, window time.Duration, project string, show []string, all bool) (Changes, error) {
	from, until := at.Add(-window), at.Add(10*time.Minute)
	if now := m.now().Add(time.Second); until.After(now) {
		until = now
	}
	out := Changes{Around: core.FormatTime(at), From: core.FormatTime(from), Until: core.FormatTime(until), List: []Change{}}
	marks, err := m.marks(c, from, until, 5000)
	if err != nil {
		return out, err
	}
	list := make([]Change, 0, len(marks))
	for _, x := range marks {
		k := marked[x.Name]
		list = append(list, Change{At: x.At, Count: 1, Kind: k.kind, Name: x.Name, Title: k.text, Object: x.Object, By: x.By, Detail: x.Detail, Source: "nova", Small: k.small})
	}
	whole := c.MayAll("metrics.read")
	out.Hidden = !whole
	if c.MayAll("audit.read") {
		l, err := m.audited(c, from, until)
		if err != nil {
			return out, err
		}
		list = merge(list, l)
	} else {
		out.Hidden = true
	}
	if fn, ok := core.Use[Lines](m.k, "changes.alerts"); ok {
		list = append(list, fn(c, from, until)...)
	}
	if whole {
		list = append(list, m.booted(from, until)...)
		if c.MayAll("packages.read") {
			list = append(list, beside(list, m.outside.packages(from, until))...)
		}
		if c.MayAll("files.read") {
			list = append(list, beside(list, m.outside.files(from, until))...)
		}
	}
	slices.SortStableFunc(list, func(a, b Change) int { return strings.Compare(b.At, a.At) })
	list = slices.DeleteFunc(list, func(x Change) bool { return len(show) > 0 && !slices.Contains(show, x.Kind) })
	if !all {
		n := len(list)
		list = slices.DeleteFunc(list, func(x Change) bool { return x.Small })
		out.Small = n - len(list)
	}
	list = sum(list)
	if project != "" { // what touches the same project comes first
		slices.SortStableFunc(list, func(a, b Change) int {
			w := func(x Change) int {
				if x.Object.Project == project || x.Object.Kind == "project" && x.Object.ID == project {
					return 0
				}
				return 1
			}
			return w(a) - w(b)
		})
	}
	before := 0
	for i, x := range list {
		t := core.ParseTime(x.At)
		if t.After(at) {
			continue
		}
		before++
		other := project != "" && x.Object.Project != "" && x.Object.Project != project
		list[i].Near = at.Sub(t) <= 15*time.Minute && !other && x.Kind != kindAlert && !x.Small
	}
	if len(list) > mostChanges {
		list = list[:mostChanges]
	}
	if before == 0 {
		f := fault.Spec("MON-14-E1")
		if window > time.Hour {
			f.Message = fmt.Sprintf("Nothing was changed in the %d hours before.", int(window.Hours()))
		}
		out.Notice = f
	}
	out.List = list
	return out, nil
}

// audited are the actions of people from the audit log.
func (m *Module) audited(ctx context.Context, from, until time.Time) ([]Change, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT at,person_name,action,feature,risk,phase,object_kind,object_id,object_name,project FROM audit
		WHERE at >= ? AND at < ? AND phase IN ('done','failed') AND risk <> 'view' ORDER BY seq DESC LIMIT 2000`, core.FormatTime(from), core.FormatTime(until))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Change{}
	for rows.Next() {
		var x Change
		var feature, risk, phase string
		if err := rows.Scan(&x.At, &x.By, &x.Name, &feature, &risk, &phase, &x.Object.Kind, &x.Object.ID, &x.Object.Name, &x.Object.Project); err != nil {
			return nil, err
		}
		x.Count, x.Source, x.Title = 1, "audit", x.Name
		if f, ok := catalog.Features[feature]; ok {
			x.Title = f.Title
		}
		if phase == "failed" {
			x.Detail = "failed"
		}
		module, _, _ := strings.Cut(feature, "-")
		x.Kind = map[string]string{"DEP": kindRelease, "PKG": kindPackage, "RUN": kindPackage, "UPD": kindPackage, "APP": kindPackage, "SET": kindSetting, "EDT": kindSetting, "SVC": kindRun, "CTR": kindRun, "PRJ": kindRun, "AUT": kindRun, "IAM": kindAccess, "PRM": kindAccess, "SEC": kindAccess, "SCR": kindSetting,
			"DOM": kindNetwork, "NET": kindNetwork, "PRV": kindNetwork, "DBS": kindData, "BKP": kindData, "STO": kindData, "FIL": kindFile}[module]
		if x.Kind == "" {
			x.Kind = kindOther
		}
		// Looking after alerts, the desktop and own work changes nothing on the
		// server.
		x.Small = slices.Contains([]string{"ALR", "DSK", "MON", "TRM", "GIT", "COL", "AUD", "LOG", "HLP"}, module) || feature == "IAM-01" || feature == "IAM-02" || feature == "IAM-06" || module == "FIL" && !strings.HasPrefix(x.Object.ID, "/etc/")
		out = append(out, x)
	}
	return out, rows.Err()
}

// merge joins an event and the action of a person behind it: the event says
// what happened, the audit log who did it.
func merge(events, acts []Change) []Change {
	by := map[string][]int{}
	for i, e := range events {
		by[e.Object.Kind+"\x00"+e.Object.ID] = append(by[e.Object.Kind+"\x00"+e.Object.ID], i)
	}
	for _, a := range acts {
		joined := false
		for _, i := range by[a.Object.Kind+"\x00"+a.Object.ID] {
			if d := core.ParseTime(events[i].At).Sub(core.ParseTime(a.At)); a.Object.ID != "" && d.Abs() < 15*time.Second {
				joined = true
				if events[i].By == "" {
					events[i].By = a.By
				}
			}
		}
		if !joined {
			events = append(events, a)
		}
	}
	return events
}

// beside leaves out traces from outside that NOVA has recorded itself.
func beside(known, traces []Change) []Change {
	return slices.DeleteFunc(traces, func(t Change) bool {
		return slices.ContainsFunc(known, func(k Change) bool {
			// Only what really writes files of the system. A release or a start
			// in the same minute must not hide a change in a terminal.
			if k.Kind != kindPackage && !(t.Kind == kindFile && slices.Contains([]string{kindSetting, kindNetwork, kindAccess, kindFile}, k.Kind)) {
				return false
			}
			d := core.ParseTime(t.At).Sub(core.ParseTime(k.At))
			return d.Abs() < 90*time.Second
		})
	})
}

// sum joins equal events of one minute.
func sum(list []Change) []Change {
	type group struct{ kind, name, minute, project string }
	at := map[group]int{}
	out := list[:0:0]
	for _, x := range list {
		g := group{x.Kind, x.Name, x.At[:min(16, len(x.At))], x.Object.Project}
		i, ok := at[g]
		if !ok || x.Source == "outside" {
			at[g] = len(out)
			out = append(out, x)
			continue
		}
		o := &out[i]
		if o.Until == "" {
			o.Until = o.At
		}
		o.At = x.At
		o.Count += x.Count
		if x.Object.Name != "" && x.Object.Name != o.Object.Name && !slices.Contains(o.More, x.Object.Name) && len(o.More) < 10 {
			o.More = append(o.More, x.Object.Name)
		}
		if o.By != x.By {
			o.By = ""
		}
	}
	return out
}

// booted is the start of the machine.
func (m *Module) booted(from, until time.Time) []Change {
	r, ok := m.Now()
	if !ok {
		return nil
	}
	t := r.Sample.At.Add(-r.Sample.Clock)
	if t.Before(from) || t.After(until) {
		return nil
	}
	return []Change{{At: core.FormatTime(t), Count: 1, Kind: kindRun, Name: "server.started", Title: marked["server.started"].text, Object: core.Object{Kind: "server", ID: "server"}, Source: "outside"}}
}

// outside reads the traces that the system itself leaves.
type outside struct {
	root string // for tests
	mu   sync.Mutex
	at   time.Time
	etc  []trace
}

type trace struct {
	path string
	at   time.Time
}

const readBack = 2 << 20

// packages reads the history of the package manager. It knows who asked, but
// the command is not shown, because people write all kinds of things there.
func (o *outside) packages(from, until time.Time) []Change {
	out := []Change{}
	for _, name := range []string{"history.log.1", "history.log"} { // the older one is there between two turns of the log
		f, err := os.Open(filepath.Join(o.root, "/var/log/apt", name))
		if err != nil {
			continue
		}
		if s, err := f.Stat(); err == nil && s.Size() > readBack {
			_, _ = f.Seek(-readBack, io.SeekEnd)
		}
		out = append(out, aptHistory(f, from, until)...)
		f.Close()
	}
	return out
}

func aptHistory(r io.Reader, from, until time.Time) []Change {
	out := []Change{}
	var at time.Time
	var by string
	what := map[string][]string{}
	end := func() {
		if at.IsZero() || at.Before(from) || at.After(until) {
			return
		}
		for _, k := range []struct{ key, name, title string }{{"Install", "package.installed", "Packages were installed"}, {"Upgrade", "update.finished", "Packages were updated"}, {"Downgrade", "update.finished", "Packages went back to an earlier version"}, {"Remove", "package.removed", "Packages were removed"}, {"Purge", "package.removed", "Packages were removed"}} {
			l := what[k.key]
			if len(l) == 0 {
				continue
			}
			out = append(out, Change{At: core.FormatTime(at), Count: len(l), Kind: kindPackage, Name: k.name, Title: k.title, Object: core.Object{Kind: "package", ID: l[0], Name: l[0]}, More: l[1:min(len(l), 11)], By: by, Source: "outside"})
		}
	}
	s := bufio.NewScanner(r)
	s.Buffer(make([]byte, 64<<10), 4<<20) // one line names all packages of an upgrade
	for s.Scan() {
		k, v, ok := strings.Cut(s.Text(), ": ")
		if !ok {
			continue
		}
		switch k {
		case "Start-Date":
			at, _ = time.ParseInLocation("2006-01-02  15:04:05", v, time.Local)
			by = ""
			clear(what)
		case "Requested-By":
			by, _, _ = strings.Cut(v, " ")
		case "End-Date":
			end()
			at = time.Time{}
		case "Install", "Upgrade", "Downgrade", "Remove", "Purge":
			for _, p := range strings.Split(v, "), ") {
				n, _, _ := strings.Cut(p, " ")
				n, _, _ = strings.Cut(n, ":")
				// What came along is not what somebody wanted.
				if n != "" && (!strings.Contains(p, "automatic") || k != "Install") {
					what[k] = append(what[k], n)
				}
			}
		}
	}
	return out
}

// Files that the system writes by itself say nothing.
var restless = []string{"/etc/resolv.conf", "/etc/mtab", "/etc/adjtime", "/etc/ld.so.cache", "/etc/nova", "/etc/letsencrypt", "/etc/.updated", "/etc/machine-id", "/etc/cups", "/etc/hostname", "/etc/.pwd.lock", "/etc/systemd/system/nova"}

// files finds what was changed below /etc. Nobody knows by whom.
func (o *outside) files(from, until time.Time) []Change {
	o.mu.Lock()
	defer o.mu.Unlock()
	if time.Since(o.at) > 20*time.Second || o.etc == nil {
		o.at, o.etc = time.Now(), []trace{}
		root, n := filepath.Join(o.root, "/etc"), 0
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if n++; n > 20_000 {
				return filepath.SkipAll
			}
			shown := strings.TrimPrefix(path, strings.TrimSuffix(o.root, "/"))
			if err != nil || slices.ContainsFunc(restless, func(s string) bool { return strings.HasPrefix(shown, s) }) {
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() || !d.Type().IsRegular() || strings.HasSuffix(shown, "-") || strings.HasSuffix(shown, "~") || strings.HasSuffix(shown, ".swp") {
				return nil
			}
			if i, err := d.Info(); err == nil && time.Since(i.ModTime()) < 8*24*time.Hour {
				o.etc = append(o.etc, trace{shown, i.ModTime()})
			}
			return nil
		})
	}
	by := map[string][]trace{}
	for _, t := range o.etc {
		if !t.at.Before(from) && !t.at.After(until) {
			k := t.at.Format("200601021504")
			by[k] = append(by[k], t)
		}
	}
	out := []Change{}
	for _, l := range by {
		slices.SortFunc(l, func(a, b trace) int { return strings.Compare(a.path, b.path) })
		c := Change{At: core.FormatTime(l[0].at), Count: len(l), Kind: kindFile, Name: "file.outside", Title: "A file of the system was changed outside of NOVA", Object: core.Object{Kind: "file", ID: l[0].path, Name: l[0].path}, Source: "outside"}
		if len(l) > 1 {
			c.Title = "Files of the system were changed outside of NOVA"
			for _, t := range l[1:min(len(l), 11)] {
				c.More = append(c.More, t.path)
			}
		}
		out = append(out, c)
	}
	return out
}
