package dsk

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	layoutMax   = 256 << 10
	layoutsKept = 5
	// So often an earlier layout is kept while the same page changes it.
	layoutEvery = 30 * time.Minute
	pagesMax    = 20 // living pages of one person
)

// Layout is one opaque object for each person. An older page sends only the
// layout itself.
type Layout struct {
	Layout json.RawMessage `json:"layout"`
	// Page is the mark of one browser tab. Only the page that owns the layout
	// may store it (DSK-06).
	Page string `json:"page,omitempty"`
	// Keep puts the one that is replaced among the earlier ones in any case.
	Keep bool `json:"keep,omitempty"`
}

type LayoutOut struct {
	Layout  json.RawMessage `json:"layout"`
	SavedAt string          `json:"savedAt,omitempty"`
	// Damaged says that something is stored that cannot be read (DSK-06-E2).
	Damaged bool `json:"damaged,omitempty"`
	// Server is the mark of this server in links (DSK-16). It says nothing.
	Server string `json:"server"`
}

// Earlier is a layout of the past.
type Earlier struct {
	ID      int64  `json:"id"`
	At      string `json:"at"`
	Windows int    `json:"windows"`
	Spaces  int    `json:"spaces"`
}

type EarlierIn struct {
	ID int64 `json:"id"`
}

// PageIn names a browser tab and the device it runs on, as the page calls it.
type PageIn struct {
	Page   string `json:"page"`
	Device string `json:"device,omitempty"`
}

// Owner says which page stores the layout now.
type Owner struct {
	Mine   bool   `json:"mine"`
	Device string `json:"device,omitempty"`
	Since  string `json:"since,omitempty"`
}

// pages knows the living pages of every person. After a restart they come
// back by themselves.
type pages struct {
	mu sync.Mutex
	m  map[string]*livePages
}
type livePages struct {
	owner string
	since time.Time
	all   map[string]*page
}
type page struct {
	device string
	say    chan struct{}
}

func (p *pages) of(person string) *livePages {
	l := p.m[person]
	if l == nil {
		l = &livePages{all: map[string]*page{}}
		p.m[person] = l
	}
	return l
}

func (l *livePages) tell() {
	for _, x := range l.all {
		select {
		case x.say <- struct{}{}:
		default:
		}
	}
}

func (p *pages) state(person, id string) Owner {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.of(person)
	o := Owner{Mine: l.owner == id || l.owner == ""}
	if x := l.all[l.owner]; x != nil && !o.Mine {
		o.Device, o.Since = x.device, core.FormatTime(l.since)
	}
	return o
}

func (p *pages) take(person, id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.of(person)
	if l.owner != id {
		l.owner, l.since = id, time.Now()
		l.tell()
	}
}

// elsewhere is true if another living page owns the layout. Without an owner,
// the living page that stores first becomes it.
func (p *pages) elsewhere(person, id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.m[person]
	if l == nil {
		return false
	}
	if l.owner == "" && l.all[id] != nil {
		l.owner, l.since = id, time.Now()
		l.tell()
	}
	return l.owner != "" && l.owner != id
}

func (p *pages) join(person string, in PageIn) (*page, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.of(person)
	if l.all[in.Page] == nil && len(l.all) >= pagesMax {
		return nil, fault.New(429, "TOO-MANY", "NOVA is open in too many tabs.", "Close some of them.")
	}
	x := &page{device: in.Device, say: make(chan struct{}, 1)}
	l.all[in.Page] = x // a page that comes back replaces its old connection
	if l.owner == "" {
		l.owner, l.since = in.Page, time.Now()
	}
	return x, nil
}

func (p *pages) leave(person, id string, x *page) {
	p.mu.Lock()
	defer p.mu.Unlock()
	l := p.m[person]
	if l == nil || l.all[id] != x {
		return
	}
	delete(l.all, id)
	if l.owner == id {
		l.owner = ""
		l.tell()
	}
	if len(l.all) == 0 {
		delete(p.m, person)
	}
}

func pageOf(in PageIn) error {
	if len(in.Page) < 8 || len(in.Page) > 64 {
		return fault.Invalid("page", "This mark of a page is not valid.")
	}
	if utf8.RuneCountInString(in.Device) > 60 || strings.ContainsFunc(in.Device, func(r rune) bool { return r < ' ' }) {
		return fault.Invalid("device", "Enter at most 60 characters.")
	}
	return nil
}

func (d *Desk) registerLayout() {
	k := d.k
	signed := func(name, feature string, r core.Risk) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: core.SignedIn, Risk: r, Quiet: r == core.Change}
	}
	core.Handle(k, signed("desktop.layout.get", "DSK-01", core.View), d.getLayout)
	// Quiet: moving a window is no act that anybody wants to find in the
	// audit log.
	core.Handle(k, signed("desktop.layout.set", "DSK-01", core.Change), d.setLayout)
	core.Handle(k, signed("desktop.layouts", "DSK-06", core.View), d.layouts)
	core.Handle(k, signed("desktop.layouts.get", "DSK-06", core.View), func(c *core.Ctx, in EarlierIn) (LayoutOut, error) {
		var s string
		err := k.DB().QueryRowContext(c, `SELECT layout FROM dsk_layout_past WHERE id=? AND person=?`, in.ID, c.Person.ID).Scan(&s)
		if errors.Is(err, sql.ErrNoRows) {
			return LayoutOut{}, fault.NotFound()
		}
		return LayoutOut{Layout: json.RawMessage(s), Server: d.server}, err
	})
	core.Handle(k, signed("desktop.take", "DSK-06", core.Change), func(c *core.Ctx, in PageIn) (Owner, error) {
		if err := pageOf(in); err != nil {
			return Owner{}, err
		}
		d.pages.take(c.Person.ID, in.Page)
		return Owner{Mine: true}, nil
	})
	core.Stream(k, signed("desktop.continue", "DSK-06", core.View), func(c *core.Ctx, in PageIn, s *rpc.Stream) error {
		if err := pageOf(in); err != nil {
			return err
		}
		x, err := d.pages.join(c.Person.ID, in)
		if err != nil {
			return err
		}
		defer d.pages.leave(c.Person.ID, in.Page, x)
		for {
			if err := s.Send(d.pages.state(c.Person.ID, in.Page)); err != nil {
				return err
			}
			select {
			case <-x.say:
			case <-c.Done():
				return nil
			}
		}
	})
}

func (d *Desk) getLayout(c *core.Ctx, _ struct{}) (LayoutOut, error) {
	out := LayoutOut{Layout: json.RawMessage("null"), Server: d.server}
	var s string
	err := c.K.DB().QueryRowContext(c, `SELECT layout,saved_at FROM dsk_layout WHERE person=?`, c.Person.ID).Scan(&s, &out.SavedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	// Half a layout must never keep anybody from the desktop.
	if !json.Valid([]byte(s)) {
		out.Damaged = true
		return out, nil
	}
	out.Layout = json.RawMessage(s)
	return out, nil
}

func (d *Desk) setLayout(c *core.Ctx, in Layout) (struct{}, error) {
	none := struct{}{}
	if len(in.Layout) > layoutMax {
		return none, fault.New(413, "TOO-LARGE", "This desktop is too large to be stored.", "Close some windows.")
	}
	if len(in.Layout) == 0 || in.Layout[0] != '{' {
		return none, fault.Invalid("layout", "The layout has to be an object.")
	}
	if in.Page != "" {
		if err := pageOf(PageIn{Page: in.Page}); err != nil {
			return none, err
		}
		if d.pages.elsewhere(c.Person.ID, in.Page) {
			return none, fault.New(409, "DSK-ELSEWHERE", "This desktop is now used on another device.", "Continue here to take it back.")
		}
	}
	return none, c.K.Tx(c, func(tx *sql.Tx) error {
		if err := keepEarlier(tx, c.Person.ID, in); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO dsk_layout (person,layout,saved_at,page) VALUES (?,?,?,?) ON CONFLICT DO UPDATE SET layout=excluded.layout, saved_at=excluded.saved_at, page=excluded.page`,
			c.Person.ID, string(in.Layout), core.Now(), in.Page)
		return err
	})
}

// keepEarlier copies the stored layout before it is replaced: when another
// page does so, and now and then.
func keepEarlier(tx *sql.Tx, person string, in Layout) error {
	var old, at, by, last string
	err := tx.QueryRow(`SELECT layout,saved_at,page,coalesce((SELECT max(at) FROM dsk_layout_past WHERE person=l.person),'') FROM dsk_layout l WHERE person=?`, person).Scan(&old, &at, &by, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	due := in.Keep || by != in.Page || last == "" || time.Since(core.ParseTime(last)) > layoutEvery
	if !due || bytes.Equal([]byte(old), in.Layout) || !json.Valid([]byte(old)) {
		return nil
	}
	windows, spaces := countOf(old)
	if windows == 0 {
		return nil // an empty desktop is nothing to return to
	}
	if _, err := tx.Exec(`INSERT INTO dsk_layout_past (person,at,windows,spaces,layout) VALUES (?,?,?,?,?)`, person, at, windows, spaces, old); err != nil {
		return err
	}
	_, err = tx.Exec(`DELETE FROM dsk_layout_past WHERE person=? AND id NOT IN (SELECT id FROM dsk_layout_past WHERE person=? ORDER BY id DESC LIMIT ?)`, person, person, layoutsKept)
	return err
}

func countOf(layout string) (windows, spaces int) {
	var l struct {
		Desk struct {
			Windows []json.RawMessage `json:"windows"`
			Spaces  []json.RawMessage `json:"spaces"`
		} `json:"desk"`
	}
	_ = json.Unmarshal([]byte(layout), &l) // what does not fit counts as nothing
	return len(l.Desk.Windows), max(1, len(l.Desk.Spaces))
}

func (d *Desk) layouts(c *core.Ctx, _ struct{}) (out struct {
	Layouts []Earlier `json:"layouts"`
}, err error) {
	out.Layouts = []Earlier{}
	rows, err := d.k.DB().QueryContext(c, `SELECT id,at,windows,spaces FROM dsk_layout_past WHERE person=? ORDER BY id DESC`, c.Person.ID)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var e Earlier
		if err := rows.Scan(&e.ID, &e.At, &e.Windows, &e.Spaces); err != nil {
			return out, err
		}
		out.Layouts = append(out.Layouts, e)
	}
	return out, rows.Err()
}

// loadServer reads the mark of this server, or makes one.
func (d *Desk) loadServer(ctx context.Context) error {
	err := d.k.DB().QueryRowContext(ctx, `SELECT value FROM dsk_fact WHERE key='server'`).Scan(&d.server)
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	d.server = core.NewID()
	_, err = d.k.Records.Exec(ctx, `INSERT INTO dsk_fact VALUES ('server',?)`, d.server)
	return err
}
