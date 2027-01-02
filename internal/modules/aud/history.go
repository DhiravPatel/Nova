package aud

import (
	"cmp"
	"context"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// Known is what a module knows about one of its things beside the identity. It
// offers it as "history.<kind>", a value of the type Knower.
type Known struct {
	// IDs are other identities of the same thing: a container has a new one
	// after each update.
	IDs []string
	// Names find entries about the thing under its name, and entries about
	// several things in Within that name it.
	Names  []string
	Within []core.Object
	// Born is the time of its creation, if somebody knows it.
	Born time.Time
}

type Knower func(ctx context.Context, id string) (Known, bool)

// Happening is an event behind which stands no entry of a person.
type Happening struct {
	At     string      `json:"at"`
	Name   string      `json:"name"`
	Text   string      `json:"text"`
	Object core.Object `json:"object"`
	Detail string      `json:"detail,omitempty"`
	// Elsewhere: something was changed, and nothing in NOVA did it.
	Elsewhere bool `json:"elsewhere,omitempty"`

	By   string `json:"-"`
	Need string `json:"-"` // the permission for seeing it
}

// Happenings is offered by the module that keeps the events, as
// "history.events". Without it, only entries are shown.
type Happenings func(ctx context.Context, kind string, ids []string, project, from, to string, limit int) ([]Happening, error)

type HistoryIn struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	// Show is "changes" or "all", which adds the looks that are recorded.
	Show   string `json:"show"`
	Before int64  `json:"before"`
}

func (i HistoryIn) Object() core.Object { return core.Object{Kind: i.Kind, ID: i.ID} }

type HistoryOut struct {
	Entries []Entry     `json:"entries"`
	Events  []Happening `json:"events"`
	Names   []string    `json:"names"` // all names, the newest first
	Next    int64       `json:"next"`
	// Since is the time of the first thing that is known, on the last page.
	Since  string       `json:"since,omitempty"`
	Notice *fault.Fault `json:"notice,omitempty"`
}

// needs is the permission for looking at a kind of thing. Who may look at it
// may also know what happened to it. Kinds that are not named need audit.read.
var needs = map[string]string{
	"project": "projects.read", "app": "apps.read", "release": "apps.read", "run": "apps.read",
	"container": "containers.read", "image": "containers.read", "volume": "containers.read", "network": "containers.read", "engine": "containers.read", "stack": "containers.read", "registry": "containers.read",
	"file": "files.read", "folder": "files.read", "repository": "files.read", "service": "services.read",
	"database": "databases.read", "query": "databases.read", "table": "databases.read", "address": "domains.read", "secret": "secrets.read", "schedule": "automation.read",
	"backup-plan": "backups.read", "backup-copy": "backups.read", "backup-target": "backups.read", "alert": "alerts.read", "alert-rule": "alerts.read", "check": "metrics.read",
	"log-source": "logs.read", "log-view": "logs.read", "error-group": "logs.read", "disk": "storage.read", "packages": "packages.read", "package-source": "packages.read",
	"firewall": "security.read", "ssh-key": "security.read", "ssh": "security.read", "person": "people.manage", "invitation": "people.manage",
}

const historyPage = 100

func (m *module) history(c *core.Ctx, in HistoryIn) (HistoryOut, error) {
	out := HistoryOut{Entries: []Entry{}, Events: []Happening{}, Names: []string{}}
	if in.Kind == "" || in.ID == "" || len(in.Kind) > 40 || len(in.ID) > 4096 {
		return out, fault.Invalid("id", "Choose a thing whose history you want to see.")
	}
	if in.Show != "" && in.Show != "changes" && in.Show != "all" {
		return out, fault.Invalid("show", "Choose changes, or also looks.")
	}
	r := newReader(c)
	need, o := needs[in.Kind], core.Object{Kind: in.Kind, ID: in.ID}
	if need == "" {
		need = read
	}
	// The kernel finds the real place of a path; links are followed here.
	if !(c.May(need, o) || in.Kind == "project" && r.may(need, o) || r.sees(o)) {
		return out, fault.NotFound()
	}

	ids, known := []string{in.ID}, Known{}
	if fn, ok := core.Use[Knower](m.k, "history."+in.Kind); ok {
		if k, ok := fn(c, in.ID); ok {
			known = k
			ids = slices.Compact(slices.Sorted(slices.Values(append(ids, known.IDs...))))
		}
	}
	about, args := `a.object_kind=? AND a.object_id IN (`+marks(len(ids))+`)`, append([]any{in.Kind}, anys(ids)...)
	if in.Kind == "project" { // and its parts
		about, args = `(`+about+` OR a.project=? AND a.project<>'')`, append(args, in.ID)
	}
	for _, n := range known.Names {
		about += ` OR a.object_kind=? AND a.object_id<>'' AND a.object_name=?`
		args = append(args, in.Kind, n)
		for _, w := range known.Within {
			about += ` OR a.object_kind=? AND a.object_id=? AND EXISTS (SELECT 1 FROM audit b WHERE b.id=a.id AND b.detail LIKE ? ESCAPE '\')`
			args = append(args, w.Kind, w.ID, like(`"`+n+`"`))
		}
	}
	// The first row stands for its action. What is made gets its identity only
	// while it is made, so there the first row that knows it stands for all.
	earlier := `b.object_id<>''`
	if in.Kind == "project" {
		earlier, args = `(`+earlier+` OR b.project=?)`, append(args, in.ID)
	}
	where := `(` + about + `) AND NOT EXISTS (SELECT 1 FROM audit b WHERE b.id=a.id AND b.seq<a.seq AND ` + earlier + `)`
	if in.Show != "all" {
		where += ` AND a.risk<>'View'`
	}
	if in.Before > 0 {
		where += ` AND a.seq < ?`
		args = append(args, in.Before)
	}
	// What other people were refused is no history of the thing.
	if !r.sees(o) {
		where += ` AND a.phase<>'refused'`
	}

	allowed := func(x core.Object) bool {
		if r.sees(x) {
			return true
		}
		if x.Kind == in.Kind && slices.Contains(ids, x.ID) {
			return true // the thing itself, decided above
		}
		n := needs[x.Kind]
		return n != "" && r.may(n, x)
	}
	rows, err := m.k.Audit.Query(c, `a WHERE `+where+` ORDER BY a.seq DESC LIMIT ?`, append(slices.Clone(args), 5*historyPage)...)
	if err != nil {
		return out, err
	}
	shown := []string{}
	for _, e := range rows {
		if !allowed(e.Object) {
			continue
		}
		if len(shown) == historyPage {
			break
		}
		shown, out.Next = append(shown, e.ID), e.Seq
	}
	if len(rows) < 5*historyPage && len(shown) < historyPage {
		out.Next = 0
	} else if len(shown) < historyPage {
		out.Next = rows[len(rows)-1].Seq
	}
	steps, err := m.k.Audit.Query(c, `WHERE id IN (`+marks(len(shown))+`) ORDER BY seq`, anys(shown)...)
	if err != nil {
		return out, err
	}
	by := map[string][]core.AuditEntry{}
	for _, e := range steps {
		by[e.ID] = append(by[e.ID], e)
	}
	full := c.MayAll(read)
	for _, id := range shown {
		if len(by[id]) == 0 {
			continue
		}
		e := m.join(by[id])
		if !full {
			e = (&reader{}).show(e)
			if e.Object.Project != "" && e.Object.Project != in.ID && !r.may("projects.read", core.Object{Kind: "project", ID: e.Object.Project}) {
				e.Object.Project = "" // it belonged to another project before
			}
		}
		out.Entries = append(out.Entries, e)
		if e.Object.Kind == in.Kind && slices.Contains(ids, e.Object.ID) && e.Object.Name != "" && !slices.Contains(out.Names, e.Object.Name) && len(out.Names) < 50 {
			out.Names = append(out.Names, e.Object.Name)
		}
	}
	if err := m.happened(c, in, ids, allowed, &out); err != nil {
		return out, err
	}
	if out.Next == 0 {
		out.Notice, err = m.beginning(c, in, known, &out)
	}
	return out, err
}

// happened adds the events of the same time that no person caused.
func (m *module) happened(c *core.Ctx, in HistoryIn, ids []string, allowed func(core.Object) bool, out *HistoryOut) error {
	fn, ok := core.Use[Happenings](m.k, "history.events")
	if !ok {
		return nil
	}
	from, to, project := "", "9999", ""
	if in.Kind == "project" {
		project = in.ID
	}
	if out.Next > 0 && len(out.Entries) > 0 {
		from = out.Entries[len(out.Entries)-1].At
	}
	if in.Before > 0 {
		if err := m.k.DB().QueryRowContext(c, `SELECT at FROM audit WHERE seq=?`, in.Before).Scan(&to); err != nil {
			return nil //nolint:nilerr // the entry was just removed; then there is nothing before it
		}
	}
	l, err := fn(c, in.Kind, ids, project, from, to, 300)
	if err != nil {
		return err
	}
	for _, h := range l {
		if !allowed(h.Object) || h.Need != "" && !c.MayAt(h.Need, h.Object) || h.By != "" {
			continue // what a person did stands there as an entry
		}
		at := core.ParseTime(h.At)
		// An action of NOVA that ran at this time explains the event.
		mine := slices.ContainsFunc(out.Entries, func(e Entry) bool {
			if e.Risk == core.View.String() {
				return false
			}
			end := cmp.Or(e.EndedAt, e.At)
			return !at.Before(core.ParseTime(e.At).Add(-2*time.Second)) && !at.After(core.ParseTime(end).Add(2*time.Minute))
		})
		h.Elsewhere = !mine && changing.MatchString(h.Name)
		out.Events = append(out.Events, h)
	}
	return nil
}

// changing are events behind which always stands somebody's action. A state
// can also change by itself.
var changing = regexp.MustCompile(`^(container\.(created|recreated|removed|updated|limits-changed)|stack\.changed|service\.(created|settings-changed)|engine\.settings-changed|config\.changed|firewall\.changed|ssh\.(settings|key)-changed|database\.structure-changed|network\.settings-changed|package\.(installed|removed|source-added))$`)

// creating are actions with which a thing begins to be known.
var creating = regexp.MustCompile(`\.(create|clone|import|make|install|add|connect|admit|adopt|save|store|own\.save|found\.adopt|accept|upload\.begin)$`)

// beginning says what is not known about the time before the first entry
// (AUD-03-E1). A wrong conclusion is worse than an honest gap.
func (m *module) beginning(c *core.Ctx, in HistoryIn, known Known, out *HistoryOut) (*fault.Fault, error) {
	n := len(out.Entries)
	if n > 0 {
		out.Since = out.Entries[n-1].At
	}
	for _, h := range out.Events {
		if out.Since == "" || h.At < out.Since {
			out.Since = h.At
		}
	}
	if n > 0 {
		if e := out.Entries[n-1]; e.Result == Done && e.Object.Kind == in.Kind && creating.MatchString(e.Action) {
			return nil, nil
		}
	}
	if slices.ContainsFunc(out.Events, func(h Happening) bool { return h.At == out.Since && strings.HasSuffix(h.Name, ".created") }) {
		return nil, nil
	}
	if out.Since != "" && known.Born.After(core.ParseTime(out.Since)) {
		known.Born = time.Time{} // the present one is a successor; the first is not known
	}
	// The first record of all tells when NOVA began.
	var began string
	if err := m.k.DB().QueryRowContext(c, `SELECT coalesce((SELECT first_at FROM audit_anchor ORDER BY id DESC LIMIT 1),(SELECT at FROM audit ORDER BY seq LIMIT 1),'')`).Scan(&began); err != nil {
		return nil, err
	}
	removed, err := m.k.Audit.RemovedTo(c)
	if err != nil {
		return nil, err
	}
	switch {
	case !known.Born.IsZero() && began != "" && known.Born.Before(core.ParseTime(began)):
		return fault.Spec("AUD-03-E1").With("born", core.FormatTime(known.Born)), nil
	case removed != "" && (known.Born.IsZero() || !known.Born.After(core.ParseTime(removed))):
		f := fault.Spec("AUD-02-E1").With("before", removed)
		f.Message = "Entries before " + core.ParseTime(removed).Format("2 January 2006") + " were removed by the rule."
		return f, nil
	case known.Born.IsZero():
		return fault.New(200, "AUD-NOT-SEEN", "NOVA did not see how this was created.", "It was there before NOVA, or it was made outside of it.").With("began", began), nil
	}
	return fault.New(200, "AUD-MADE-ELSEWHERE", "This was not created with NOVA.", "It was made outside of it, for example in a terminal.").With("born", core.FormatTime(known.Born)), nil
}
