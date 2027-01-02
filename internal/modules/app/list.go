package app

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/modules/app/shelf"
	"github.com/nova-desktop/nova/internal/modules/mon"
	"github.com/nova-desktop/nova/internal/modules/mon/meter"
	listen "github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/updater"
	work "github.com/nova-desktop/nova/internal/worker/app"
)

const (
	oldDays = 14      // APP-01-E1
	listMax = 4 << 20 // of a file that somebody brings in
	spare   = 512 << 20
)

func itoa(n int) string { return strconv.Itoa(n) }

func sorted[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func compareNames(a, b, x, y string) int {
	return cmp.Or(strings.Compare(strings.ToLower(a), strings.ToLower(b)), strings.Compare(x, y))
}

func matches(text string, words ...string) bool {
	return slices.ContainsFunc(words, func(w string) bool { return strings.Contains(strings.ToLower(w), text) })
}

func machine() string { return runtime.GOARCH }

func listening() map[int]bool {
	out := map[int]bool{}
	l, _ := listen.Scan()
	for _, x := range l {
		out[x.Port] = true
	}
	return out
}

// shown is the list in use.
type shown struct {
	shelf.List
	Origin string // nova, fetched, file
	at     string // mark of the stored one
}

// shelf returns the list of NOVA, or a newer signed one that was brought in.
// The signature is looked at again at every start: the records are not the
// place that decides what is genuine.
func (m *Module) shelf(ctx context.Context) (*shown, error) {
	var raw, origin, at string
	err := m.k.DB().QueryRowContext(ctx, `SELECT raw, origin, at FROM app_list WHERE id=1`).Scan(&raw, &origin, &at)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.list != nil && m.list.at == at {
		return m.list, nil
	}
	own, err := shelf.Built()
	if err != nil {
		return nil, err
	}
	x := &shown{own, "nova", at}
	if raw != "" {
		l, err := m.open([]byte(raw))
		if err != nil {
			m.k.Log.Warn("the stored list of applications is not used", "err", err)
		} else if l.Serial > own.Serial {
			x.List, x.Origin = l, origin
		}
	}
	m.list = x
	return x, nil
}

func (m *Module) noticesKey() (string, error) {
	rel, err := install.LoadRelease(m.k.Dirs)
	return rel.NoticesKey, err
}

// open checks the signature first, then every description.
func (m *Module) open(raw []byte) (l shelf.List, err error) {
	s, err := m.key()
	if err != nil {
		return l, fault.New(409, "APP-LIST-KEY", "This installation has no key for signed lists.", "The list that came with NOVA stays in use.").WithDetail(err.Error())
	}
	key, err := updater.ParseKey(s)
	if err != nil {
		return l, fault.New(409, "APP-LIST-KEY", "This installation has no key for signed lists.", "The list that came with NOVA stays in use.").WithDetail(err.Error())
	}
	if err := updater.OpenStore(raw, key, &l); err != nil {
		return l, fault.New(409, "APP-LIST-SIGNATURE", "The signature of this list is not right.", "Nothing was taken over. Fetch the file again from the page of NOVA.").WithDetail(err.Error())
	}
	if err := l.Check(); err != nil {
		return l, fault.New(409, "APP-LIST", "This list has descriptions that NOVA does not accept.", "Nothing was taken over. A newer NOVA may be needed for it.").WithDetail(err.Error())
	}
	if l.Day > m.now().AddDate(0, 0, 1).Format(time.DateOnly) {
		return l, fault.New(409, "APP-LIST", "This list comes from the future.", "Look at the clock of the server.")
	}
	return l, nil
}

// take replaces the list. An older one is refused, so that nobody brings back
// versions with known holes.
func (m *Module) take(c *core.Ctx, raw []byte, origin string) (ListHead, error) {
	l, err := m.open(raw)
	if err != nil {
		return ListHead{}, err
	}
	now, err := m.shelf(c)
	if err != nil {
		return ListHead{}, err
	}
	if l.Serial < now.Serial || l.Day < now.Day {
		return ListHead{}, fault.New(409, "APP-LIST-OLD", "This list is older than the one here.", "The present list stays in use.")
	}
	c.Note("origin", origin)
	c.Note("day", l.Day)
	c.Note("entries", len(l.Entries))
	if l.Serial > now.Serial {
		if _, err := m.k.Records.Exec(c, `INSERT INTO app_list VALUES (1,?,?,?,?) ON CONFLICT(id) DO UPDATE SET raw=excluded.raw, origin=excluded.origin, at=excluded.at, person=excluded.person`, string(raw), origin, core.Now(), c.Person.ID); err != nil {
			return ListHead{}, err
		}
		if now, err = m.shelf(c); err != nil {
			return ListHead{}, err
		}
	}
	return m.head(now), nil
}

// ListHead tells where the list comes from (APP-R4).
type ListHead struct {
	Day    string `json:"day"`
	Origin string `json:"origin"`
	// Signed: with the key of NOVA. The list that came with the package is
	// covered by the signature of the package.
	Count   int          `json:"count"`
	Warning *fault.Fault `json:"warning,omitempty"`
}

func (m *Module) head(x *shown) ListHead {
	h := ListHead{Day: x.Day, Origin: x.Origin, Count: len(x.Entries)}
	if t, err := time.Parse(time.DateOnly, x.Day); err == nil {
		if n := int(m.now().Sub(t).Hours() / 24); n > oldDays {
			h.Warning = fault.Spec("APP-01-E1").With("days", n)
			h.Warning.Message = "The list is " + itoa(n) + " days old."
			h.Warning.Next = "Refresh it, so that new versions are known."
		}
	}
	return h
}

// Card is an entry without its files.
type Card struct {
	shelf.Entry
	Version string `json:"version"`
	Date    string `json:"date"`
	// Days since the last version; Limit is the most memory its parts may take.
	Days  int      `json:"days"`
	Limit int64    `json:"limit"`
	Parts []string `json:"parts"`
	Data  bool     `json:"data"`  // it keeps data
	Fits  bool     `json:"fits"`  // on this server
	Why   []Short  `json:"why"`   // why not
	Here  []Here   `json:"here"`  // already installed
	Score int      `json:"score"` // how well it fits the search
}

// Short is one reason against this server.
type Short struct {
	What string `json:"what"` // processor, memory, space, rights
	Need int64  `json:"need,omitempty"`
	Have int64  `json:"have,omitempty"`
}

type Here struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// room is what the server has left at the moment; -1 if nobody knows.
type room struct{ memory, space int64 }

func (m *Module) room() room {
	r := room{-1, -1}
	x, ok := core.Use[*mon.Module](m.k, "mon")
	if !ok {
		return r
	}
	now, ok := x.Now()
	if !ok {
		return r
	}
	if used := now.Sample.Get(meter.MemUsed); used > 0 && now.Machine.Memory > 0 {
		r.memory = max(0, int64(float64(now.Machine.Memory)-used))
	}
	best := -1
	for _, f := range now.FileSystems {
		for _, p := range []string{"/var/lib/docker", "/var/lib", "/var", "/"} {
			if f.Mount == p && len(p) > best {
				best, r.space = len(p), int64(min(f.Free, 1<<62)) //nolint:gosec // limited
			}
		}
	}
	return r
}

func (m *Module) reasons(e *shelf.Entry, limit int64, r room) []Short {
	out := []Short{}
	if len(e.Wants) > 0 {
		out = append(out, Short{What: "rights"})
	}
	if !slices.Contains(e.Arch, m.arch) {
		out = append(out, Short{What: "processor"})
	}
	// What was measured counts more than the limit, which is only a fence.
	need := limit
	if e.Checked != nil {
		need = int64(e.Checked.Most) << 20
	}
	if r.memory >= 0 && need > r.memory {
		out = append(out, Short{"memory", need, r.memory})
	}
	if e.Checked != nil && r.space >= 0 && int64(e.Checked.Space)<<20+spare > r.space {
		out = append(out, Short{"space", int64(e.Checked.Space) << 20, r.space})
	}
	return out
}

func (m *Module) card(c *core.Ctx, e *shelf.Entry, r room, l []*record) Card {
	v := e.Versions[0]
	out := Card{Entry: *e, Version: v.Version, Date: v.Date, Parts: []string{}, Why: []Short{}, Here: []Here{}}
	out.Versions = []shelf.Version{}
	if t, err := time.Parse(time.DateOnly, v.Date); err == nil {
		out.Days = max(0, int(m.now().Sub(t).Hours()/24))
	}
	if s, err := e.Look(v.Compose); err == nil {
		out.Limit, out.Data = shelf.Memory(s), len(s.Volumes) > 0
		for _, x := range s.Services {
			out.Parts = append(out.Parts, x.Name)
		}
	}
	out.Why = m.reasons(e, out.Limit, r)
	out.Fits = len(out.Why) == 0
	for _, x := range l {
		if x.Entry.ID == e.ID && x.State != kept && c.MayAt("store.browse", x.object()) {
			out.Here = append(out.Here, Here{x.ID, x.Name})
		}
	}
	return out
}

// score tells how well an entry answers a question such as "something for
// passwords". 0: not at all.
func score(e *shelf.Entry, text string) int {
	n := 0
	for _, w := range strings.Fields(strings.ToLower(text)) {
		if slices.Contains([]string{"a", "an", "the", "for", "to", "something", "my", "our", "of", "and", "with", "app", "application"}, w) {
			continue
		}
		stem := strings.TrimSuffix(w, "s")
		best := 0
		switch {
		case strings.HasPrefix(strings.ToLower(e.Name), w):
			best = 8
		case slices.ContainsFunc(e.Words, func(x string) bool {
			return strings.TrimSuffix(strings.ToLower(x), "s") == stem
		}):
			best = 6
		case matches(stem, strings.Fields(e.Purpose)...):
			best = 4
		case matches(stem, e.Words...):
			best = 3
		case matches(w, e.Name):
			best = 2
		}
		if best == 0 {
			return 0 // every word has to mean something
		}
		n += best
	}
	return max(n, 1)
}

type SearchIn struct {
	Text string `json:"text,omitempty"`
	// All shows also what does not fit this server.
	All bool `json:"all,omitempty"`
}

type StoreOut struct {
	ListHead
	Cards []Card `json:"cards"`
	// Hidden do not fit, and are not in Cards.
	Hidden int `json:"hidden"`
}

func (m *Module) browse(c *core.Ctx, in SearchIn) (StoreOut, error) {
	out := StoreOut{Cards: []Card{}}
	if len(in.Text) > 200 {
		return out, fault.Invalid("text", "This text is too long.")
	}
	x, err := m.shelf(c)
	if err != nil {
		return out, err
	}
	l, err := m.all(c)
	if err != nil {
		return out, err
	}
	out.ListHead = m.head(x)
	r := m.room()
	for i := range x.Entries {
		n := score(&x.Entries[i], in.Text)
		if n == 0 {
			continue
		}
		k := m.card(c, &x.Entries[i], r, l)
		if k.Score = n; !k.Fits && !in.All {
			out.Hidden++
			continue
		}
		out.Cards = append(out.Cards, k)
	}
	slices.SortFunc(out.Cards, func(a, b Card) int {
		end := func(k Card) int {
			if k.Ended {
				return 1
			}
			return 0
		}
		return cmp.Or(end(a)-end(b), b.Score-a.Score, compareNames(a.Name, b.Name, a.ID, b.ID))
	})
	return out, nil
}

type EntryIn struct {
	Entry   string `json:"entry"`
	Version string `json:"version,omitempty"`
}

type EntryOut struct {
	Card
	ListHead `json:"list"`
	// File is the Compose file, and Images what is in it.
	File    string   `json:"file"`
	Images  []string `json:"images"`
	Volumes []string `json:"volumes"`
	History []Past   `json:"history"`
	// Name is a free one for installing it.
	Free string `json:"free"`
}

type Past struct {
	Version string         `json:"version"`
	Date    string         `json:"date"`
	Changes []shelf.Change `json:"changes"`
}

func (m *Module) entry(ctx context.Context, id string) (*shelf.Entry, *shown, error) {
	x, err := m.shelf(ctx)
	if err != nil {
		return nil, nil, err
	}
	i := slices.IndexFunc(x.Entries, func(e shelf.Entry) bool { return e.ID == id })
	if i < 0 {
		return nil, x, fault.NotFound()
	}
	return &x.Entries[i], x, nil
}

func (m *Module) look(c *core.Ctx, in EntryIn) (out EntryOut, err error) {
	e, x, err := m.entry(c, in.Entry)
	if err != nil {
		return out, err
	}
	l, err := m.all(c)
	if err != nil {
		return out, err
	}
	out.Card, out.ListHead = m.card(c, e, m.room(), l), m.head(x)
	out.File, out.Images, out.Volumes, out.History, out.Free = e.Versions[0].Compose, []string{}, []string{}, []Past{}, e.ID
	if s, err := e.Look(out.File); err == nil {
		for _, v := range s.Services {
			out.Images = append(out.Images, v.Image)
		}
		for _, v := range s.Volumes {
			out.Volumes = append(out.Volumes, v.Key)
		}
	}
	for _, v := range e.Versions {
		out.History = append(out.History, Past{v.Version, v.Date, append([]shelf.Change{}, v.Changes...)})
	}
	for i := 2; slices.ContainsFunc(l, func(r *record) bool { return r.Stack == out.Free || r.Name == out.Free }); i++ {
		out.Free = e.ID + "-" + itoa(i)
	}
	return out, nil
}

type ImportIn struct {
	Text string `json:"text"`
}

func (m *Module) listActions() {
	k := m.k
	core.Handle(k, core.Action{Name: "store.list", Feature: "APP-01"}, m.browse)
	core.Handle(k, core.Action{Name: "store.entry", Feature: "APP-01"}, m.look)
	// The list counts for everybody here.
	core.Handle(k, core.Action{Name: "store.list.update", Feature: "APP-01", Permission: "server.settings", Risk: core.Change, Timeout: 2 * time.Minute}, func(c *core.Ctx, _ struct{}) (ListHead, error) {
		x, err := core.Call[work.Fetched](c, c.Worker(), "store.list", work.In{Version: k.Version})
		if err != nil {
			return ListHead{}, err
		}
		return m.take(c, x.List, "fetched")
	})
	core.Handle(k, core.Action{Name: "store.list.import", Feature: "APP-01", Permission: "server.settings", Risk: core.Change}, func(c *core.Ctx, in ImportIn) (ListHead, error) {
		if len(in.Text) > listMax {
			return ListHead{}, fault.Invalid("text", "This file is too large for a list.")
		}
		return m.take(c, []byte(in.Text), "file")
	})
}
