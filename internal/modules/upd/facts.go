package upd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/repair"
	"github.com/nova-desktop/nova/internal/updater"
)

// Facts for support (UPD-10). A package is only text. It is shown completely
// before it is stored as a file, and NOVA never sends it anywhere.

var contents = []string{"versions", "states", "settings", "errors"}

const (
	maxFacts  = 5 * mb
	maxPart   = 1 * mb
	openFacts = 5 // packages that wait for a decision
	factsFor  = time.Hour
)

// FactsIn chooses what is collected.
type FactsIn struct {
	Contains []string `json:"contains"` // empty: versions, states and errors
	Hours    int      `json:"hours"`    // 0: 24
}

// FactPart is one removable part of a package.
type FactPart struct {
	ID   string `json:"id"`
	Text string `json:"text"`
	// Missing is UPD-10-E1: the part could not be collected.
	Missing string `json:"missing,omitempty"`
}

// Facts is a package before it is stored.
type Facts struct {
	ID    string     `json:"id"`
	At    time.Time  `json:"at"`
	Hours int        `json:"hours"`
	Parts []FactPart `json:"parts"`
}

// StoreIn stores a package that a person has read.
type StoreIn struct {
	ID    string   `json:"id"`
	Parts []string `json:"parts"` // the parts that stay
	// Without removes every line with one of these words.
	Without []string `json:"without,omitempty"`
}

// FactFile is a stored package.
type FactFile struct {
	Name string    `json:"name"`
	At   time.Time `json:"at"`
	Size int64     `json:"size"`
}

// FactText is a stored package with its content.
type FactText struct {
	FactFile
	Text string `json:"text"`
}

// SupportFacts lets another module attach a stored package to a report:
// core.Use[upd.SupportFacts](k, "upd.facts"). It only reaches packages that a
// person has read and stored.
type SupportFacts interface {
	StoredFacts(ctx context.Context) ([]FactFile, error)
	FactsText(ctx context.Context, name string) (FactText, error)
}

type waiting struct {
	Facts
	person string
}

type facts struct {
	mu   sync.Mutex
	open []waiting
}

var factName = regexp.MustCompile(`^nova-facts-\d{8}-\d{6}\.txt$`)

func (m *module) factsDir() string { return filepath.Join(m.k.Dirs.Core(), "support") }

// StoredFacts lists the stored packages, newest first.
func (m *module) StoredFacts(context.Context) ([]FactFile, error) {
	out := []FactFile{}
	l, err := os.ReadDir(m.factsDir())
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	for _, e := range l {
		if i, err := e.Info(); err == nil && i.Mode().IsRegular() && factName.MatchString(e.Name()) {
			out = append(out, FactFile{Name: e.Name(), At: i.ModTime().UTC(), Size: i.Size()})
		}
	}
	slices.Reverse(out)
	return out, err
}

// FactsText reads a stored package.
func (m *module) FactsText(_ context.Context, name string) (FactText, error) {
	if !factName.MatchString(name) {
		return FactText{}, fault.NotFound()
	}
	p := filepath.Join(m.factsDir(), name)
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return FactText{}, fault.NotFound()
	}
	if err != nil {
		return FactText{}, err
	}
	out := FactText{FactFile: FactFile{Name: name, Size: int64(len(b))}, Text: string(b)}
	if i, err := os.Stat(p); err == nil {
		out.At = i.ModTime().UTC()
	}
	return out, nil
}

// marker knows every name on this server that must not leave it.
func (m *module) marker(ctx context.Context) (*marks, error) {
	keep := map[string]bool{}
	for _, a := range m.k.Actions() {
		keep[a.Name] = true
	}
	for _, d := range m.k.Settings.Defs() {
		keep[d.Key] = true
	}
	x := newMarks(keep)
	if h, err := os.Hostname(); err == nil {
		short, _, _ := strings.Cut(h, ".")
		x.same("server", h, short)
	}
	if look, ok := core.Use[func() core.Data](m.k, "server.look"); ok {
		if s, ok := look()["name"].(string); ok {
			x.same("server", s)
		}
	}
	add := func(kind, query string) error {
		rows, err := m.k.DB().QueryContext(ctx, query)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var a, b, c string
			if err := rows.Scan(&a, &b, &c); err != nil {
				return err
			}
			x.same(kind, a, b, c)
		}
		return rows.Err()
	}
	for _, q := range []struct{ table, kind, query string }{
		{"iam_identity", "person", `SELECT name, login, account FROM iam_identity ORDER BY created_at, id`},
		{"prj_projects", "project", `SELECT name, '', '' FROM prj_projects ORDER BY id`},
	} {
		var n int
		if err := m.k.DB().QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, q.table).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			continue
		}
		if err := add(q.kind, q.query); err != nil {
			return nil, err // without the names nothing may be shown as clean
		}
	}
	return x, nil
}

func missing(what string) string {
	return strings.Replace(fault.Spec("UPD-10-E1").Message, "the container access", what, 1)
}

func (m *module) collect(c *core.Ctx, in FactsIn) (Facts, error) {
	if len(in.Contains) == 0 {
		in.Contains = []string{"versions", "states", "errors"}
	}
	if in.Hours == 0 {
		in.Hours = 24
	}
	if in.Hours < 1 || in.Hours > 168 {
		return Facts{}, fault.Invalid("hours", "Enter 1 to 168 hours.")
	}
	for _, x := range in.Contains {
		if !slices.Contains(contents, x) {
			return Facts{}, fault.Invalid("contains", "Choose versions, states, settings or errors.")
		}
	}
	x, err := m.marker(c)
	if err != nil {
		return Facts{}, err
	}
	now := m.now().UTC()
	out := Facts{ID: core.NewID(), At: now, Hours: in.Hours, Parts: []FactPart{}}
	since := now.Add(-time.Duration(in.Hours) * time.Hour)
	for _, id := range contents {
		if !slices.Contains(in.Contains, id) {
			continue
		}
		for _, p := range map[string]func(*core.Ctx, *marks, time.Time) []FactPart{
			"versions": m.factVersions, "states": m.factStates, "settings": m.factSettings, "errors": m.factErrors,
		}[id](c, x, since) {
			if len(p.Text) > maxPart {
				p.Text = strings.ToValidUTF8(p.Text[:maxPart], "") + "\n(shortened)\n"
			}
			out.Parts = append(out.Parts, p)
		}
	}
	return out, nil
}

func systemName() string {
	b, _ := os.ReadFile("/etc/os-release")
	for l := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "PRETTY_NAME="); ok {
			return strings.Trim(v, `"`)
		}
	}
	return runtime.GOOS
}

func (m *module) factVersions(_ *core.Ctx, x *marks, _ time.Time) []FactPart {
	var b strings.Builder
	fmt.Fprintf(&b, "NOVA: %s\nChannel: %s\nSystem: %s\n", m.k.Version, m.channel(), x.clean(systemName()))
	if k, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		fmt.Fprintf(&b, "Kernel: %s\n", strings.TrimSpace(string(k)))
	}
	fmt.Fprintf(&b, "Processor: %s, %d cores\n", runtime.GOARCH, runtime.NumCPU())
	if s, err := updater.LoadState(m.k.Dirs); err == nil && s.ID != "" {
		fmt.Fprintf(&b, "Last update: %s to %s, %s, %s\n", s.From, s.To, s.Phase, s.Changed.Format(time.DateTime))
		if s.Reason != "" {
			fmt.Fprintln(&b, "  "+x.clean(s.Reason))
		}
	}
	if r, err := install.LoadRecord(m.k.Dirs); err == nil && r != nil {
		fmt.Fprintf(&b, "Installed: %s\n", r.At.Format(time.DateOnly))
		for _, h := range r.History {
			fmt.Fprintf(&b, "  %s since %s\n", h.Version, h.At.Format(time.DateOnly))
		}
	}
	return []FactPart{{ID: "versions", Text: b.String()}}
}

func (m *module) factStates(c *core.Ctx, x *marks, _ time.Time) []FactPart {
	out := []FactPart{}
	s, err := m.self.report(c, true)
	if err != nil {
		out = append(out, FactPart{ID: "states", Missing: missing("NOVA’s health")})
	} else {
		var b strings.Builder
		for _, p := range s.Parts {
			fmt.Fprintf(&b, "%s: %s, %.1f ms, %d MB %s\n", p.ID, p.State, p.Ms, p.Memory/mb, x.clean(p.Detail))
		}
		fmt.Fprintf(&b, "memory: %d of %d MB promised, %d people, %d shells %s\n", s.Memory.Used/mb, s.Memory.Promised/mb, s.Memory.People, s.Memory.Shells, s.Memory.Cause)
		fmt.Fprintf(&b, "jobs: %d running, %d waiting\nrecords: %d KB", s.Running, s.Waiting, s.Records.Size/1024)
		if s.Records.Copy != nil {
			fmt.Fprintf(&b, ", last copy %s", s.Records.Copy.Format(time.DateTime))
		}
		b.WriteString("\n")
		if z := m.safeState(c); z.Active || len(z.Off)+len(z.Broken) > 0 {
			fmt.Fprintf(&b, "safe mode: %v, left out: %s\n", z.Active, strings.Join(z.Left, " "))
			for _, n := range z.Broken {
				fmt.Fprintf(&b, "  does not start: %s: %s\n", n.Module, x.clean(n.Reason))
			}
			for _, n := range z.Off {
				fmt.Fprintf(&b, "  switched off: %s: %s\n", n.Module, x.clean(n.Note))
			}
		}
		out = append(out, FactPart{ID: "states", Text: b.String()})
		for _, p := range s.Parts {
			if p.State == silent {
				out = append(out, FactPart{ID: "part-" + p.ID, Missing: missing(partNames[p.ID])})
			}
		}
	}
	r, err := core.Call[repair.Report](c, c.Helper(), "ins.repair-check", struct{}{})
	if err != nil {
		return append(out, FactPart{ID: "files", Missing: missing("the installed files")})
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d files compared, %d differences\n", r.Files, len(r.Findings))
	for _, f := range r.Findings {
		fmt.Fprintf(&b, "%s %s %s\n", f.Kind, x.clean(f.Name), f.Problem)
	}
	if r.Disk != "" {
		fmt.Fprintln(&b, "disk: "+x.clean(r.Disk))
	}
	return append(out, FactPart{ID: "files", Text: b.String()})
}

func (m *module) factSettings(_ *core.Ctx, x *marks, _ time.Time) []FactPart {
	var b strings.Builder
	for _, d := range m.k.Settings.Defs() {
		if d.Personal {
			continue
		}
		v, changed := m.k.Settings.Get("", d.Key)
		if !changed {
			continue
		}
		if d.Kind == core.Text {
			fmt.Fprintf(&b, "%s = (own text)\n", d.Key) // it can say anything
			continue
		}
		fmt.Fprintf(&b, "%s = %s\n", d.Key, x.clean(fmt.Sprint(v)))
	}
	if b.Len() == 0 {
		b.WriteString("All settings have their starting values.\n")
	}
	return []FactPart{{ID: "settings", Text: b.String()}}
}

func (m *module) factErrors(c *core.Ctx, x *marks, since time.Time) []FactPart {
	var b strings.Builder
	for _, p := range m.errs.since(since, ringSize) {
		fmt.Fprintf(&b, "%s %s %s\n", p.At.Format(time.DateTime), p.Level, x.clean(p.Text))
	}
	if b.Len() == 0 {
		b.WriteString("No errors since the last start of NOVA.\n")
	}
	out := []FactPart{{ID: "errors", Text: b.String()}}
	l, err := m.k.Jobs.List(c, `WHERE ended_at>? AND state='failed' ORDER BY ended_at DESC LIMIT 200`, core.FormatTime(since))
	if err != nil {
		return append(out, FactPart{ID: "jobs", Missing: missing("the failed jobs")})
	}
	b.Reset()
	for _, j := range l {
		// Titles name files and projects, so only the kind is told.
		line := j.EndedAt + " " + j.Kind
		if j.Error != nil {
			line += " " + j.Error.Code + " " + x.clean(j.Error.Message+" "+j.Error.Detail)
		}
		b.WriteString(strings.Join(strings.Fields(line), " ") + "\n")
	}
	if b.Len() == 0 {
		b.WriteString("No failed jobs.\n")
	}
	return append(out, FactPart{ID: "jobs", Text: b.String()})
}

// factsText is the same text that the page shows.
func factsText(f Facts, in StoreIn) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Facts about an installation of NOVA, %s UTC, the last %d hours\n", f.At.Format(time.DateTime), f.Hours)
	for _, p := range f.Parts {
		if !slices.Contains(in.Parts, p.ID) {
			continue
		}
		fmt.Fprintf(&b, "\n== %s ==\n", p.ID)
		if p.Missing != "" {
			fmt.Fprintln(&b, p.Missing)
		}
		for l := range strings.Lines(p.Text) {
			if !slices.ContainsFunc(in.Without, func(w string) bool { return strings.Contains(strings.ToLower(l), strings.ToLower(w)) }) {
				b.WriteString(l)
			}
		}
	}
	return b.String()
}

func (m *module) factsActions() {
	k := m.k
	k.Provide("upd.facts", SupportFacts(m))
	core.Handle(k, core.Action{Name: "upd.facts.collect", Feature: "UPD-10", Timeout: 3 * time.Minute}, func(c *core.Ctx, in FactsIn) (Facts, error) {
		f, err := m.collect(c, in)
		if err != nil {
			return f, err
		}
		m.facts.mu.Lock()
		defer m.facts.mu.Unlock()
		m.facts.open = append(slices.DeleteFunc(m.facts.open, func(w waiting) bool { return f.At.Sub(w.At) > factsFor }), waiting{f, c.Person.ID})
		if n := len(m.facts.open); n > openFacts {
			m.facts.open = slices.Clone(m.facts.open[n-openFacts:])
		}
		return f, nil
	})
	core.Handle(k, core.Action{Name: "upd.facts.store", Feature: "UPD-10", Risk: core.Change, Fresh: core.No}, func(c *core.Ctx, in StoreIn) (FactFile, error) {
		if len(in.Without) > 50 || slices.ContainsFunc(in.Without, func(w string) bool { return strings.TrimSpace(w) == "" || len(w) > 200 }) {
			return FactFile{}, fault.Invalid("without", "Enter at most 50 words of up to 200 characters.")
		}
		m.facts.mu.Lock()
		i := slices.IndexFunc(m.facts.open, func(w waiting) bool { return w.ID == in.ID && w.person == c.Person.ID && m.now().Sub(w.At) <= factsFor })
		var f Facts
		if i >= 0 {
			f = m.facts.open[i].Facts
		}
		m.facts.mu.Unlock()
		if i < 0 {
			return FactFile{}, fault.New(409, "UPD-FACTS-GONE", "These facts are no longer at hand.", "Collect them again.")
		}
		kept := []string{}
		for _, p := range f.Parts {
			if slices.Contains(in.Parts, p.ID) {
				kept = append(kept, p.ID)
			}
		}
		if len(kept) == 0 || len(kept) != len(in.Parts) {
			return FactFile{}, fault.Invalid("parts", "Choose at least one of the parts that are shown.")
		}
		text := factsText(f, in)
		if len(text) > maxFacts {
			return FactFile{}, fault.New(422, "UPD-FACTS-LARGE", "These facts are larger than 5 MB.", "Choose a shorter time or fewer parts.")
		}
		name := "nova-facts-" + m.now().UTC().Format("20060102-150405") + ".txt"
		if err := os.MkdirAll(m.factsDir(), 0o700); err != nil {
			return FactFile{}, err
		}
		if err := install.WriteFile(filepath.Join(m.factsDir(), name), []byte(text), 0o600); err != nil {
			return FactFile{}, err
		}
		c.Note("file", name)
		c.Note("parts", kept)
		return FactFile{Name: name, At: m.now().UTC(), Size: int64(len(text))}, nil
	})
	core.Handle(k, core.Action{Name: "upd.facts.list", Feature: "UPD-10"}, func(c *core.Ctx, _ struct{}) ([]FactFile, error) { return m.StoredFacts(c) })
	core.Handle(k, core.Action{Name: "upd.facts.get", Feature: "UPD-10"}, func(c *core.Ctx, in fileIn) (FactText, error) { return m.FactsText(c, in.Name) })
	core.Handle(k, core.Action{Name: "upd.facts.delete", Feature: "UPD-10", Risk: core.Change, Fresh: core.No}, func(c *core.Ctx, in fileIn) ([]FactFile, error) {
		if _, err := m.FactsText(c, in.Name); err != nil {
			return nil, err
		}
		if err := os.Remove(filepath.Join(m.factsDir(), in.Name)); err != nil {
			return nil, err
		}
		c.Note("file", in.Name)
		return m.StoredFacts(c)
	})
}

type fileIn struct {
	Name string `json:"name"`
}

func (f fileIn) Object() core.Object { return core.Object{Kind: "file", ID: f.Name, Name: f.Name} }
