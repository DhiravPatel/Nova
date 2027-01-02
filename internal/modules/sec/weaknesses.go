package sec

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/run"
	"github.com/nova-desktop/nova/internal/modules/sec/weak"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Known weaknesses in software (SEC-08). Packages of the system come from the
// system's own list of security updates and, after a person has agreed, from
// the notices of the distribution at osv.dev, which the sender fetches.
// Packages of projects come from their own check (RUN-08).

const (
	stateWeakSet  = "weak-settings"
	stateWeak     = "weak-result"
	stateAttacks  = "weak-attacks"
	stateWeakTold = "weak-told"
	stateWeakBusy = "weak-tried"

	weakEvery = 24 * time.Hour
	weakOld   = 7 * 24 * time.Hour
	// Details that are fetched in one run. The rest follows in the next one,
	// and the page says so.
	mostFetched = 8000
	mostEntries = 1000
)

// Choices for “urgent if”.
const (
	ifAttacked  = "attacked"
	ifReachable = "reachable"
	ifSevere    = "severe"
)

const (
	layerSystem  = "system"
	layerProject = "project"
	layerRestart = "restart"

	urgentNow   = "now"
	urgentSoon  = "soon"
	urgentLater = "later"
)

type weakSettings struct {
	// Outside: names and versions of packages may be compared at osv.dev.
	Outside bool     `json:"outside"`
	Urgent  []string `json:"urgent"`
}

// Entry is one piece of software with everything that is open in it.
type Entry struct {
	Key   string `json:"key"`
	Layer string `json:"layer"`
	Name  string `json:"name"`
	// Project is set for dependencies of a project.
	Project *core.Object `json:"project,omitempty"`
	Version string       `json:"version"`
	To      string       `json:"to"`
	// Fix: update (can be installed now), waiting (a correction exists and is
	// not offered to this server), none or restart.
	Fix string `json:"fix"`
	// Packages to update for it.
	Packages []string `json:"packages"`
	Count    int      `json:"count"`
	// Holes are the worst ones by name.
	Holes    []string `json:"holes"`
	Title    string   `json:"title"`
	Severity string   `json:"severity"`
	Attacked []string `json:"attacked"` // names of holes that are used for attacks
	// Running and World: yes, no or unknown.
	Running string `json:"running"`
	World   string `json:"world"`
	// Users are the services that use it; for a restart, the one to restart.
	Users    []string `json:"users"`
	Programs []string `json:"programs"`

	Urgency string   `json:"urgency"`
	Reasons []string `json:"reasons"` // attacked, reachable, severe, as far as they are true
	Aside   *aside   `json:"aside,omitempty"`
}

type aside struct {
	Until  string `json:"until"`
	Reason string `json:"reason"`
	By     string `json:"by"`
	At     string `json:"at"`
}

type weakResult struct {
	At     string `json:"at"`
	System string `json:"system"` // as the source calls it; empty if it has no notices
	// Compared packages, and details that are still missing.
	Compared int    `json:"compared"`
	Left     int    `json:"left"`
	DataAt   string `json:"dataAt"` // the last complete answer of the source
	Attacks  string `json:"attacks"`
	// ListsAt is the age of the system's own list of updates.
	ListsAt string  `json:"listsAt"`
	Trouble string  `json:"trouble"`
	Entries []Entry `json:"entries"`
}

type Weak struct {
	weakResult
	Settings weakSettings `json:"settings"`
	// Supported: the source has notices for this system.
	Supported bool `json:"supported"`
	// Problem is SEC-08-E1.
	Problem *fault.Fault `json:"problem,omitempty"`
	// Projects that were never checked.
	Unchecked []core.Object `json:"unchecked"`
}

func (m *Module) weakSettings(ctx context.Context) weakSettings {
	s := weakSettings{Urgent: []string{ifAttacked, ifReachable, ifSevere}}
	if v := m.state(ctx, stateWeakSet); v != "" {
		_ = json.Unmarshal([]byte(v), &s)
	}
	return s
}

// weigh says how soon something should be done. A hole that is used for
// attacks is for today if the program runs. Otherwise it takes both, a door to
// the internet and a severe hole.
func weigh(e *Entry, by []string) {
	on := func(s string) bool { return slices.Contains(by, s) }
	severe := e.Severity == Critical || e.Severity == High
	e.Reasons = []string{}
	if len(e.Attacked) > 0 {
		e.Reasons = append(e.Reasons, ifAttacked)
	}
	if e.World == "yes" {
		e.Reasons = append(e.Reasons, ifReachable)
	}
	if severe {
		e.Reasons = append(e.Reasons, ifSevere)
	}
	reach := on(ifReachable) && e.World == "yes"
	hard := on(ifSevere) && severe
	e.Urgency = urgentLater
	switch {
	case on(ifAttacked) && len(e.Attacked) > 0 && e.Running != "no",
		reach && hard, reach && !on(ifSevere), hard && !on(ifReachable):
		e.Urgency = urgentNow
	case on(ifAttacked) && len(e.Attacked) > 0, hard, reach && e.Fix != "none", e.Layer == layerRestart:
		e.Urgency = urgentSoon
	}
	if e.Urgency == urgentSoon && e.Fix == "none" && len(e.Attacked) == 0 {
		e.Urgency = urgentLater // nobody can do anything about it yet
	}
}

var severityOrder = []string{"unknown", Low, Medium, High, Critical}

func severity(s string) string {
	switch strings.ToLower(s) {
	case "critical":
		return Critical
	case "high", "important":
		return High
	case "medium", "moderate":
		return Medium
	case "low", "negligible":
		return Low
	}
	return "unknown"
}

func worst(a, b string) string {
	if slices.Index(severityOrder, b) > slices.Index(severityOrder, a) {
		return b
	}
	return a
}

// source is a package of the distribution from which several are built.
type source struct {
	version  string
	binaries []string
}

// osvSystem is how the source calls this system; empty if it has no notices.
func osvSystem(release []byte) string {
	v := map[string]string{}
	for l := range strings.Lines(string(release)) {
		if k, x, ok := strings.Cut(strings.TrimSpace(l), "="); ok {
			v[k] = strings.Trim(x, `"'`)
		}
	}
	s := ""
	switch v["ID"] {
	case "ubuntu":
		s = "Ubuntu:" + v["VERSION_ID"]
		if strings.Contains(v["VERSION"], "LTS") {
			s += ":LTS"
		}
	case "debian":
		s = "Debian:" + v["VERSION_ID"]
	}
	if !weak.KnownSystem(s) {
		return ""
	}
	return s
}

// sources reads the list of installed packages by their source. Kernels are
// left out: several are installed at once, and their notices are judged by the
// system's own list of updates.
func sources(status []byte) map[string][]source {
	out := map[string][]source{}
	var name, state, version, src string
	end := func() {
		defer func() { name, state, version, src = "", "", "", "" }()
		if name == "" || version == "" || !strings.HasSuffix(state, " installed") {
			return
		}
		from, v := name, version
		if src != "" {
			from = src
			if a, b, ok := strings.Cut(src, " ("); ok {
				from, v = a, strings.TrimSuffix(b, ")")
			}
		}
		if from == "linux" || strings.HasPrefix(from, "linux-") && from != "linux-atm" && from != "linux-base" && from != "linux-firmware" {
			return
		}
		for i := range out[from] {
			if out[from][i].version == v {
				out[from][i].binaries = append(out[from][i].binaries, name)
				return
			}
		}
		out[from] = append(out[from], source{v, []string{name}})
	}
	sc := bufio.NewScanner(bytes.NewReader(status))
	sc.Buffer(nil, 4<<20)
	for sc.Scan() {
		l := sc.Text()
		if l == "" {
			end()
			continue
		}
		k, v, ok := strings.Cut(l, ": ")
		if !ok || l[0] == ' ' {
			continue
		}
		switch k {
		case "Package":
			name = v
		case "Status":
			state = v
		case "Version":
			version = v
		case "Source":
			src = v
		}
	}
	end()
	return out
}

// toSender asks the sender, the only part that may reach the source.
func toSender[Out any](ctx context.Context, m *Module, op string, in any) (out Out, err error) {
	b, err := json.Marshal(in)
	if err != nil {
		return out, err
	}
	r, err := rpc.Do(ctx, m.dial, rpc.Request{Op: op, Params: b})
	if err == nil {
		err = json.Unmarshal(r, &out)
	}
	if f := new(fault.Fault); err != nil && ctx.Err() == nil && !errors.As(err, &f) {
		err = fault.Unavailable("The sender")
	}
	return out, err
}

// holesOf fetches what the distribution knows about the sources.
func (m *Module) holesOf(c *core.Ctx, system string, all map[string][]source, step func(string, int, int)) (by map[string][]weak.Detail, left int, err error) {
	type asked struct{ name, version string }
	var ask []asked
	var q []weak.Package
	for n, l := range all {
		for _, s := range l {
			if p := (weak.Package{Name: n, Version: s.version}); p.Fits() {
				ask, q = append(ask, asked{n, s.version}), append(q, p)
			}
		}
	}
	ids := map[string]string{} // with the day of the last change
	of := map[string][]string{}
	for i := 0; i < len(q); i += weak.MostPackages {
		part := q[i:min(len(q), i+weak.MostPackages)]
		r, err := toSender[weak.Matched](c, m, weak.OpMatch, weak.MatchIn{System: system, Packages: part})
		if err != nil {
			return nil, 0, err
		}
		if len(r.Marks) != len(part) {
			return nil, 0, fault.Unavailable("The sender")
		}
		for j, l := range r.Marks {
			for _, x := range l {
				ids[x.ID] = x.Modified
				of[ask[i+j].name] = append(of[ask[i+j].name], x.ID)
			}
		}
	}
	have := map[string]weak.Detail{}
	now := core.FormatTime(m.now())
	rows, err := m.k.DB().QueryContext(c, `SELECT id, modified, detail FROM sec_weak`)
	if err != nil {
		return nil, 0, err
	}
	for rows.Next() {
		var id, mod, text string
		var d weak.Detail
		if err := rows.Scan(&id, &mod, &text); err != nil {
			rows.Close()
			return nil, 0, err
		}
		if x, ok := ids[id]; ok && x == mod && json.Unmarshal([]byte(text), &d) == nil {
			have[id] = d
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	var need []string
	for id := range ids {
		if _, ok := have[id]; !ok {
			need = append(need, id)
		}
	}
	// The newest first, so that a limited run has what matters most.
	slices.SortFunc(need, func(a, b string) int { return cmp.Or(strings.Compare(ids[b], ids[a]), strings.Compare(a, b)) })
	left = max(0, len(need)-mostFetched)
	need = need[:len(need)-left]
	for i := 0; i < len(need); i += weak.MostDetails {
		step("Reading the notices", i, len(need))
		r, err := toSender[weak.Details](c, m, weak.OpDetails, weak.DetailsIn{System: system, IDs: need[i:min(len(need), i+weak.MostDetails)]})
		if err != nil {
			return nil, 0, err
		}
		left += len(r.Lost)
		if err := m.keepDetails(c, r.Details, ids, now); err != nil {
			return nil, 0, err
		}
		for _, d := range r.Details {
			have[d.ID] = d
		}
	}
	// What no package has any more is forgotten.
	if left == 0 {
		rows, err := m.k.DB().QueryContext(c, `SELECT id FROM sec_weak`)
		if err != nil {
			return nil, 0, err
		}
		var old []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil && ids[id] == "" {
				old = append(old, id)
			}
		}
		rows.Close()
		if err := m.forget(c, old); err != nil {
			return nil, 0, err
		}
	}
	by = map[string][]weak.Detail{}
	for n, l := range of {
		for _, id := range l {
			if d, ok := have[id]; ok && !d.Gone {
				by[n] = append(by[n], d)
			}
		}
	}
	return by, left, nil
}

func (m *Module) keepDetails(ctx context.Context, l []weak.Detail, ids map[string]string, now string) error {
	return m.k.Tx(ctx, func(tx *sql.Tx) error {
		for _, d := range l {
			b, err := json.Marshal(d)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO sec_weak VALUES (?,?,?,?) ON CONFLICT DO UPDATE SET modified = excluded.modified, detail = excluded.detail, at = excluded.at`, d.ID, ids[d.ID], string(b), now); err != nil {
				return err
			}
		}
		return nil
	})
}

func (m *Module) forget(ctx context.Context, ids []string) error {
	return m.k.Tx(ctx, func(tx *sql.Tx) error {
		for _, id := range ids {
			if _, err := tx.ExecContext(ctx, `DELETE FROM sec_weak WHERE id = ?`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

// world of the services: who gets to the doors of each from the internet.
func (m *Module) worldOf(c *core.Ctx) (by map[string]string, known bool) {
	f, err := m.recent(c, 10*time.Minute)
	if err != nil {
		return nil, false
	}
	by = map[string]string{}
	for _, d := range f.Doors {
		if !d.Listens || d.Unit == "" {
			continue
		}
		w := world(d.Reach)
		if d.Inside {
			w = "no"
		}
		u := unitName(d.Unit)
		if by[u] == "" || w == "yes" || w == "unknown" && by[u] == "no" {
			by[u] = w
		}
	}
	return by, true
}

func unitName(s string) string { return strings.TrimSuffix(s, ".service") }

// reach fills who uses an entry and whether the internet gets there.
func (e *Entry) reach(users []pkgapi.User, doors map[string]string, known bool) {
	e.Running, e.World = "no", "no"
	for _, u := range users {
		e.Running = "yes"
		if u.Kind != "service" {
			continue
		}
		n := unitName(u.Name)
		if !slices.Contains(e.Users, n) {
			e.Users = append(e.Users, n)
		}
		switch w := doors[n]; {
		case w == "yes" || w == "unknown" && e.World == "no":
			e.World = w
		}
	}
	if !known && e.Running == "yes" {
		e.World = "unknown"
	}
}

func newEntry(layer, name string) Entry {
	return Entry{Key: layer + ":" + name, Layer: layer, Name: name, Fix: "none", Severity: "unknown", Running: "unknown", World: "unknown",
		Packages: []string{}, Holes: []string{}, Attacked: []string{}, Users: []string{}, Programs: []string{}}
}

// lookUp compares everything and keeps the result.
func (m *Module) lookUp(c *core.Ctx, step func(string, int, int)) (weakResult, error) {
	m.weighing.Lock()
	defer m.weighing.Unlock()
	now := core.FormatTime(m.now())
	var old weakResult
	_ = json.Unmarshal([]byte(m.state(c, stateWeak)), &old)
	out := weakResult{At: now, DataAt: old.DataAt, Attacks: old.Attacks, Entries: []Entry{}}
	release, _ := m.read("/etc/os-release")
	out.System = osvSystem(release)
	look := func(in pkgapi.LookIn) (pkgapi.Look, error) {
		return core.Call[pkgapi.Look](c, c.Helper(), pkgapi.OpLook, in)
	}
	step("Reading the updates of the system", 0, 0)
	st, err := look(pkgapi.LookIn{What: pkgapi.LookState})
	if err != nil {
		return out, err
	}
	if st.State != nil && !st.State.ListsAt.IsZero() {
		out.ListsAt = core.FormatTime(st.State.ListsAt)
	}
	ups, err := look(pkgapi.LookIn{What: pkgapi.LookUpdates})
	if err != nil {
		return out, err
	}
	plain := func(s string) string { n, _, _ := strings.Cut(s, ":"); return n }
	entries := map[string]*Entry{}
	owner := map[string]string{} // package to its source
	holes := map[string][]weak.Detail{}
	all := map[string][]source{}
	if set := m.weakSettings(c); set.Outside && out.System != "" {
		status, err := m.read("/var/lib/dpkg/status")
		if err != nil {
			return out, fault.New(503, "SEC-NO-PACKAGES", "The list of installed packages could not be read.", "Look at the details.").WithDetail(err.Error())
		}
		all = sources(status)
		for n, l := range all {
			for _, s := range l {
				for _, b := range s.binaries {
					owner[b] = n
				}
			}
		}
		out.Compared = len(all)
		step("Comparing the packages", 0, 0)
		holes, out.Left, err = m.holesOf(c, out.System, all, step)
		if err != nil {
			if c.Err() != nil {
				return out, c.Err()
			}
			// The system's own notices are still true.
			out.Trouble, out.Compared = fault.From(err).Message, 0
			holes = map[string][]weak.Detail{}
			for _, e := range old.Entries {
				if e.Layer == layerSystem && e.Count > 0 {
					x := e
					entries[e.Name] = &x
				}
			}
		} else {
			out.DataAt = now
		}
		if a, err := toSender[weak.Attacks](c, m, weak.OpAttacks, struct{}{}); err == nil {
			out.Attacks = a.Date
			b, _ := json.Marshal(a.Days)
			if err := m.setState(c, stateAttacks, string(b)); err != nil {
				return out, err
			}
		} else if out.Trouble == "" {
			out.Trouble = fault.From(err).Message
		}
	}
	days := map[string]string{}
	_ = json.Unmarshal([]byte(m.state(c, stateAttacks)), &days)
	for n, l := range holes {
		if len(l) == 0 {
			continue
		}
		e := newEntry(layerSystem, n)
		e.Version = all[n][0].version
		e.fill(n, l, days)
		entries[n] = &e
	}
	for _, u := range ups.Updates {
		n := plain(u.Name)
		if o := owner[n]; o != "" {
			n = o
		}
		e := entries[n]
		if e == nil {
			if u.Kind != pkgapi.Security {
				continue
			}
			x := newEntry(layerSystem, n)
			x.Version, x.Title = u.From, line1(u.Summary)
			entries[n], e = &x, &x
		}
		if u.Kind == pkgapi.Security {
			e.Severity = worst(e.Severity, severity(u.Severity))
		}
		if e.Fix != "update" {
			e.Fix, e.To = "waiting", u.To
		}
		if u.Waits == "" {
			e.Fix, e.To = "update", u.To
		}
		if p := plain(u.Name); !slices.Contains(e.Packages, p) {
			e.Packages = append(e.Packages, p)
		}
	}
	step("Looking at what runs", 0, 0)
	names, binaries := []string{}, map[string][]string{}
	for n, e := range entries {
		l := slices.Clone(e.Packages)
		for _, s := range all[n] {
			l = append(l, s.binaries...)
		}
		slices.Sort(l)
		binaries[n] = slices.Compact(l)
		names = append(names, binaries[n]...)
	}
	run, err := look(pkgapi.LookIn{What: pkgapi.LookRunning, Names: names[:min(len(names), pkgapi.MostNames)]})
	if err != nil {
		return out, err
	}
	doors, known := m.worldOf(c)
	for n, e := range entries {
		if run.Running == nil {
			continue
		}
		var users []pkgapi.User
		for p, l := range run.Running.Users {
			if slices.Contains(binaries[n], plain(p)) {
				users = append(users, l...)
			}
		}
		e.Users = []string{}
		e.reach(users, doors, known)
	}
	for _, e := range entries {
		out.Entries = append(out.Entries, *e)
	}
	if run.Running != nil {
		out.Entries = append(out.Entries, restarts(run.Running, doors, known)...)
	}
	l, err := m.ofProjects(c)
	if err != nil {
		return out, err
	}
	out.Entries = append(out.Entries, l...)
	set := m.weakSettings(c)
	for i := range out.Entries {
		weigh(&out.Entries[i], set.Urgent)
	}
	sortEntries(out.Entries)
	out.Entries = out.Entries[:min(len(out.Entries), mostEntries)]
	b, err := json.Marshal(out)
	if err != nil {
		return out, err
	}
	if err := m.setState(context.WithoutCancel(c), stateWeak, string(b)); err != nil {
		return out, err
	}
	m.tellWeak(c, out.Entries)
	return out, nil
}

// fill takes over the holes of one source. The same hole can have a notice
// under its own name and one of the distribution.
func (e *Entry) fill(name string, l []weak.Detail, days map[string]string) {
	slices.SortFunc(l, func(a, b weak.Detail) int {
		return cmp.Or(slices.Index(severityOrder, severity(b.Severity))-slices.Index(severityOrder, severity(a.Severity)), strings.Compare(b.ID, a.ID))
	})
	seen := map[string]bool{}
	fixed := false
	for _, d := range l {
		e.Severity = worst(e.Severity, severity(d.Severity))
		fixed = fixed || d.Fixed[name] != ""
		names := d.Names
		if len(names) == 0 {
			names = []string{d.ID}
		}
		if e.Title == "" {
			e.Title = d.Title
		}
		for _, n := range names {
			if seen[n] {
				continue
			}
			seen[n] = true
			e.Count++
			if len(e.Holes) < 20 {
				e.Holes = append(e.Holes, n)
			}
			if days[n] != "" {
				e.Attacked = append(e.Attacked, n)
			}
		}
	}
	if fixed {
		e.Fix = "waiting" // until the system itself offers it
	}
}

func line1(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200]) + "…"
	}
	return s
}

// restarts are programs that still run with files that were replaced.
func restarts(r *pkgapi.Running, doors map[string]string, known bool) (out []Entry) {
	for _, s := range r.Stale {
		if s.Kind == "session" || s.Kind == "nova" {
			continue // the next sign-in, and the updater of NOVA, take care of it
		}
		e := newEntry(layerRestart, unitName(s.Name))
		e.Key, e.Fix = layerRestart+":"+s.Kind+":"+s.Name, "restart"
		e.reach([]pkgapi.User{s.User}, doors, known)
		e.Programs = append(e.Programs, s.Programs...)
		out = append(out, e)
	}
	if r.Restart() {
		e := newEntry(layerRestart, "kernel")
		e.Fix, e.Version, e.To, e.Running, e.World = "restart", r.Kernel, r.Installed, "yes", "no"
		out = append(out, e)
	}
	return out
}

// whereabouts are the projects with their places.
type whereabouts interface{ All() []core.Object }

// ofProjects takes over the last results of the projects.
func (m *Module) ofProjects(ctx context.Context) (out []Entry, err error) {
	w, ok := core.Use[run.Weaknesses](m.k, "run.weaknesses")
	p, ok2 := core.Use[whereabouts](m.k, "prj.where")
	if !ok || !ok2 {
		return nil, nil
	}
	for _, o := range p.All() {
		s, checked, err := w.Weaknesses(ctx, o.ID)
		if err != nil {
			return nil, err
		}
		if !checked {
			continue
		}
		by := map[string]*Entry{}
		for _, x := range s.List {
			e := by[x.Name]
			if e == nil {
				n := newEntry(layerProject, x.Name)
				n.Key, n.Project, n.Version, n.Title = layerProject+":"+o.ID+":"+x.Name, &core.Object{Kind: "project", ID: o.ID, Name: o.Name}, x.Version, x.Title
				by[x.Name], e = &n, &n
			}
			e.Count++
			name := x.ID
			for _, n := range x.Names {
				if strings.HasPrefix(n, "CVE-") {
					name = n
					break
				}
			}
			if len(e.Holes) < 20 {
				e.Holes = append(e.Holes, name)
			}
			if x.Attacked != "" {
				e.Attacked = append(e.Attacked, name)
			}
			e.Severity = worst(e.Severity, severity(x.Severity))
			if x.To != "" {
				e.Fix, e.To = "update", x.To
			}
		}
		for _, e := range by {
			out = append(out, *e)
		}
	}
	return out, nil
}

func sortEntries(l []Entry) {
	order := []string{urgentNow, urgentSoon, urgentLater}
	slices.SortFunc(l, func(a, b Entry) int {
		return cmp.Or(slices.Index(order, a.Urgency)-slices.Index(order, b.Urgency), len(b.Reasons)-len(a.Reasons),
			slices.Index(severityOrder, b.Severity)-slices.Index(severityOrder, a.Severity), b.Count-a.Count, strings.Compare(a.Key, b.Key))
	})
}

func (m *Module) weak(c *core.Ctx, _ empty) (Weak, error) {
	out, err := m.weakNow(c)
	if err != nil {
		return out, err
	}
	w, ok := core.Use[run.Weaknesses](m.k, "run.weaknesses")
	if p, ok2 := core.Use[whereabouts](m.k, "prj.where"); ok && ok2 {
		for _, o := range p.All() {
			if _, checked, err := w.Weaknesses(c, o.ID); err == nil && !checked && len(out.Unchecked) < 100 {
				out.Unchecked = append(out.Unchecked, core.Object{Kind: "project", ID: o.ID, Name: o.Name})
			}
		}
	}
	return out, nil
}

func (m *Module) weakNow(ctx context.Context) (out Weak, err error) {
	out.Entries, out.Unchecked = []Entry{}, []core.Object{}
	out.Settings = m.weakSettings(ctx)
	if s := m.state(ctx, stateWeak); s != "" {
		if err := json.Unmarshal([]byte(s), &out.weakResult); err != nil {
			return out, err
		}
	}
	release, _ := m.read("/etc/os-release")
	out.Supported = osvSystem(release) != ""
	l, err := m.asides(ctx)
	if err != nil {
		return out, err
	}
	for i := range out.Entries {
		e := &out.Entries[i]
		e.Aside = l[e.Key]
		weigh(e, out.Settings.Urgent)
	}
	sortEntries(out.Entries)
	at := out.DataAt
	if !out.Settings.Outside || !out.Supported {
		at = out.ListsAt
	}
	if t := core.ParseTime(at); at != "" && m.now().Sub(t) > weakOld {
		out.Problem = fault.Spec("SEC-08-E1").With("at", at)
		out.Problem.Message = fmt.Sprintf("The weakness data are %d days old.", int(m.now().Sub(t).Hours()/24))
	}
	return out, nil
}

func (m *Module) asides(ctx context.Context) (map[string]*aside, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT key, until, reason, by_name, at FROM sec_aside WHERE kind = 'weakness' AND until > ?`, core.FormatTime(m.now()))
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

// tellWeak announces what has become urgent, each once.
func (m *Module) tellWeak(ctx context.Context, l []Entry) {
	off, err := m.asides(ctx)
	if err != nil {
		return
	}
	var told []string
	_ = json.Unmarshal([]byte(m.state(ctx, stateWeakTold)), &told)
	now, fresh := []string{}, []Entry{}
	for _, e := range l {
		if e.Urgency != urgentNow || off[e.Key] != nil {
			continue
		}
		now = append(now, e.Key)
		if !slices.Contains(told, e.Key) {
			fresh = append(fresh, e)
		}
	}
	b, _ := json.Marshal(now)
	if err := m.setState(ctx, stateWeakTold, string(b)); err != nil {
		m.k.Log.Warn("the urgent weaknesses were not noted", "err", err)
		return
	}
	for _, e := range fresh[:min(len(fresh), 20)] {
		m.k.Emit("weakness.urgent", core.Object{Kind: "weakness", ID: e.Key, Name: e.Name}, core.Data{"software": e.Name, "reason": e.Reasons, "fix": e.Fix, "layer": e.Layer})
	}
	d, ok := core.Use[*dsk.Desk](m.k, "desk")
	if !ok {
		return
	}
	cause := "sec.weak"
	switch {
	case len(now) == 0:
		_ = d.Settle(ctx, cause, "NOVA")
	case len(fresh) > 0:
		names := []string{}
		for _, e := range fresh[:min(len(fresh), 3)] {
			names = append(names, e.Name)
		}
		title := "A weakness should be solved today"
		if len(now) > 1 {
			title = itoa(len(now)) + " weaknesses should be solved today"
		}
		if err := d.TellAll(ctx, dsk.Note{Cause: cause, Same: true, Need: "security.scan", Severity: dsk.Warning, Kind: dsk.KindNews, Module: "SEC", Title: title, Body: "New: " + strings.Join(names, ", ") + ".", Object: core.Object{Kind: "weaknesses", ID: "weaknesses", Name: "Weaknesses"}}); err != nil {
			m.k.Log.Warn("nobody was told about urgent weaknesses", "err", err)
		}
	}
}

// attacked are packages of the system with a hole that is used for attacks.
// The list of updates puts them first (PKG-03).
func (m *Module) attacked(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	w, err := m.weakNow(ctx)
	if err != nil {
		return out
	}
	for _, e := range w.Entries {
		if e.Layer == layerSystem && len(e.Attacked) > 0 {
			for _, p := range e.Packages {
				out[p] = true
			}
		}
	}
	return out
}

// daily compares once a day, and again after packages have changed.
func (m *Module) daily(ctx context.Context) {
	last := core.ParseTime(m.state(ctx, stateWeakBusy))
	m.mu.Lock()
	again := m.weakAgain
	m.mu.Unlock()
	if now := m.now(); now.Sub(last) < weakEvery && (!again || now.Sub(last) < 10*time.Minute) {
		return
	}
	m.mu.Lock()
	m.weakAgain = false
	m.mu.Unlock()
	if err := m.setState(ctx, stateWeakBusy, core.FormatTime(m.now())); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	if _, err := m.lookUp(m.k.System(ctx, "security.weak.check", "SEC-08"), func(string, int, int) {}); err != nil {
		m.k.Log.Warn("the weaknesses were not compared", "err", err)
	}
}

type asideIn struct {
	Key    string `json:"key"`
	Until  string `json:"until"` // day
	Reason string `json:"reason"`
}

// end examines the end of an exception: a day within one year.
func (m *Module) end(day string) (string, error) {
	t, err := time.ParseInLocation(time.DateOnly, day, time.Local)
	if err != nil {
		return "", fault.Invalid("until", "Choose a day on which this is looked at again.")
	}
	t = t.AddDate(0, 0, 1)
	if now := m.now(); !t.After(now) || t.After(now.AddDate(1, 0, 2)) {
		return "", fault.Invalid("until", "Choose a day within the next year.")
	}
	return core.FormatTime(t), nil
}

// reason is required for every exception.
func reason(s string) (string, error) {
	if s = strings.TrimSpace(s); len([]rune(s)) < 3 {
		return "", fault.Invalid("reason", "Write a reason, so that others understand it later.")
	}
	return s, noteText("reason", s)
}

func (m *Module) putAside(c *core.Ctx, kind, key, until, why string) error {
	end, err := m.end(until)
	if err != nil {
		return err
	}
	if why, err = reason(why); err != nil {
		return err
	}
	_, by := personOf(c)
	c.Note("what", key)
	c.Note("until", end)
	c.Note("reason", why)
	_, err = m.k.Records.Exec(c, `INSERT INTO sec_aside VALUES (?,?,?,?,?,?) ON CONFLICT DO UPDATE SET until = excluded.until, reason = excluded.reason, by_name = excluded.by_name, at = excluded.at`, kind, key, end, why, by, core.FormatTime(m.now()))
	return err
}

func (m *Module) takeUp(c *core.Ctx, kind, key string) error {
	r, err := m.k.Records.Exec(c, `DELETE FROM sec_aside WHERE kind = ? AND key = ?`, kind, key)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return fault.NotFound()
	}
	c.Note("what", key)
	return nil
}

func (m *Module) checkWeak(c *core.Ctx) ([]Finding, error) {
	w, err := m.weakNow(c)
	if err != nil {
		return nil, err
	}
	if w.At == "" {
		return nil, fault.New(503, "SEC-NOT-COMPARED", "The software was not compared yet.", "Start the comparison under “Weaknesses”.")
	}
	if w.Problem != nil {
		return nil, w.Problem
	}
	var out []Finding
	for _, e := range w.Entries {
		if e.Aside != nil || e.Urgency == urgentLater || len(out) >= 100 {
			continue
		}
		f := Finding{Check: "weakness", Severity: Medium, Object: core.Object{Kind: "weakness", ID: e.Key, Name: e.Name}, Section: "weaknesses", Data: core.Data{"name": e.Name, "reasons": e.Reasons, "fix": e.Fix, "to": e.To, "count": e.Count}}
		if e.Layer == layerRestart {
			f.Check, f.Severity = "restart-due", Medium
		}
		if e.Project != nil {
			f.Data["project"] = e.Project.Name
		}
		if e.Urgency == urgentNow {
			f.Severity = High
			if len(e.Attacked) > 0 && e.World == "yes" {
				f.Severity = Critical
			}
		}
		out = append(out, f)
	}
	return out, nil
}

func (m *Module) registerWeak() {
	core.Handle(m.k, core.Action{Name: "security.weak.get", Feature: "SEC-08"}, m.weak)
	core.Handle(m.k, core.Action{Name: "security.weak.settings", Feature: "SEC-08", Risk: core.Change}, func(c *core.Ctx, in weakSettings) (empty, error) {
		in.Urgent = slices.Clone(in.Urgent)
		slices.Sort(in.Urgent)
		in.Urgent = slices.Compact(in.Urgent)
		if len(in.Urgent) == 0 || slices.ContainsFunc(in.Urgent, func(s string) bool { return s != ifAttacked && s != ifReachable && s != ifSevere }) {
			return empty{}, fault.Invalid("urgent", "Choose at least one of: known attacks, reachable from outside, high severity.")
		}
		b, err := json.Marshal(in)
		if err != nil {
			return empty{}, err
		}
		c.Note("outside", in.Outside)
		c.Note("urgent", in.Urgent)
		return empty{}, m.setState(c, stateWeakSet, string(b))
	})
	core.Handle(m.k, core.Action{Name: "security.weak.check", Feature: "SEC-08", Risk: core.Change}, func(c *core.Ctx, _ empty) (core.JobInfo, error) {
		j, err := m.k.Jobs.Start(c, core.JobSpec{Kind: "security.weak", Title: "Compare the software with known weaknesses", Object: core.Object{Kind: "weaknesses", ID: "weaknesses", Name: "Weaknesses"}, CanStop: true, StopEffect: "The former result stays.", Locks: []string{"sec-weak"}}, func(j *core.Job) (any, error) {
			if err := m.setState(j, stateWeakBusy, core.FormatTime(m.now())); err != nil {
				return nil, err
			}
			r, err := m.lookUp(j.Ctx, func(s string, n, all int) {
				j.Step(s)
				if all > 0 {
					j.Progress(int64(n), int64(all), "notices")
				}
			})
			if err != nil {
				return nil, err
			}
			return map[string]int{"entries": len(r.Entries)}, nil
		})
		if err != nil {
			return core.JobInfo{}, err
		}
		return j, nil
	})
	core.Handle(m.k, core.Action{Name: "security.weak.aside", Feature: "SEC-08", Risk: core.Change}, func(c *core.Ctx, in asideIn) (empty, error) {
		w, err := m.weakNow(c)
		if err != nil {
			return empty{}, err
		}
		if !slices.ContainsFunc(w.Entries, func(e Entry) bool { return e.Key == in.Key }) {
			return empty{}, fault.NotFound()
		}
		return empty{}, m.putAside(c, "weakness", in.Key, in.Until, in.Reason)
	})
	core.Handle(m.k, core.Action{Name: "security.weak.aside-off", Feature: "SEC-08", Risk: core.Change}, func(c *core.Ctx, in asideIn) (empty, error) {
		return empty{}, m.takeUp(c, "weakness", in.Key)
	})
	m.k.Provide("sec.attacked", m.attacked)
	m.AddCheck(Check{Name: "weaknesses", Feature: "SEC-08", Run: m.checkWeak})
	for _, n := range []string{"package.installed", "package.removed", "update.finished", "update.automatic-run", "service.restarted"} {
		m.k.On(n, func(context.Context, core.Event) {
			m.mu.Lock()
			defer m.mu.Unlock()
			m.weakAgain = true
		})
	}
}

// read reads a file that everybody on the server can read.
func readFile(name string) ([]byte, error) { return os.ReadFile(name) }
