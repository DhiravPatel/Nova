package dsk

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	noteLife = 90 * 24 * time.Hour
	noteMax  = 5000 // for each person
	longJob  = 10 * time.Second
)

// Severities, weakest first.
const (
	Info     = "info"
	Success  = "success"
	Warning  = "warning"
	Error    = "error"
	Critical = "critical"
)

// Kinds of a notification.
const (
	KindJob     = "job"
	KindRequest = "request"
	KindAlert   = "alert"
	KindNews    = "news"
)

var noteSteps = []string{`
CREATE TABLE dsk_note (
  id TEXT PRIMARY KEY, person TEXT NOT NULL, cause TEXT NOT NULL, need TEXT NOT NULL,
  at TEXT NOT NULL, severity TEXT NOT NULL, kind TEXT NOT NULL, module TEXT NOT NULL,
  title TEXT NOT NULL, body TEXT NOT NULL, object TEXT NOT NULL, project TEXT NOT NULL, actions TEXT NOT NULL,
  count INTEGER NOT NULL, read INTEGER NOT NULL, settled_at TEXT NOT NULL, settled_by TEXT NOT NULL, event INTEGER NOT NULL
) STRICT;
CREATE INDEX dsk_note_person ON dsk_note(person, at);
CREATE UNIQUE INDEX dsk_note_cause ON dsk_note(person, cause) WHERE settled_at = '' AND cause <> '';
`, pictureSteps}

type Project struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type NoteAction struct {
	Label  string `json:"label"`
	Action string `json:"action"`
	Input  any    `json:"input"`
}

// Note is a message for people. Modules give it to the Desk:
//
//	if d, ok := core.Use[*dsk.Desk](k, "desk"); ok { d.TellAll(ctx, dsk.Note{...}) }
type Note struct {
	// Cause combines equal messages: the same open cause counts up instead of
	// creating a second message. Empty: never combined.
	Cause string
	// Need is the permission without which nobody gets or sees the message.
	Need     string
	Severity string
	Kind     string
	Module   string
	Title    string
	Body     string
	Object   core.Object
	Project  Project
	Actions  []NoteAction
	// Event is the number of the event behind it; a repeated event changes
	// nothing.
	Event int64
	// Same replaces the text without counting or interrupting again.
	Same bool
}

// Notification is what the browser receives.
type Notification struct {
	ID        string       `json:"id"`
	At        string       `json:"at"`
	Severity  string       `json:"severity"`
	Kind      string       `json:"kind"`
	Module    string       `json:"module"`
	Title     string       `json:"title"`
	Body      string       `json:"body,omitempty"`
	Object    *core.Object `json:"object,omitempty"`
	Project   *Project     `json:"project,omitempty"`
	Count     int          `json:"count"`
	Read      bool         `json:"read"`
	SettledAt string       `json:"settledAt,omitempty"`
	SettledBy string       `json:"settledBy,omitempty"`
	Actions   []NoteAction `json:"actions,omitempty"`

	person, need string
}

// Desk creates, combines and settles notifications.
type Desk struct {
	k  *core.Kernel
	mu sync.Mutex // one change at a time, so that combining is exact
	wm sync.Mutex
	w  map[chan Notification]string // open desktops and their person
	n  int64

	server string // its mark in links
	pages  pages
}

func newDesk(k *core.Kernel) (*Desk, error) {
	if err := k.MigrateVolatile("DSK", noteSteps); err != nil {
		return nil, err
	}
	d := &Desk{k: k, w: map[chan Notification]string{}, pages: pages{m: map[string]*livePages{}}}
	core.Handle(k, core.Action{Name: "notifications.list", Feature: "DSK-07", Permission: core.SignedIn, Risk: core.View}, d.list)
	core.Handle(k, core.Action{Name: "notifications.read", Feature: "DSK-07", Permission: core.SignedIn, Risk: core.Change, Quiet: true}, d.read)
	core.Stream(k, core.Action{Name: "notifications", Feature: "DSK-07", Permission: core.SignedIn, Risk: core.View}, d.stream)
	d.registerLayout()
	d.registerLinks()
	d.registerPicture()
	k.Jobs.OnEnd(d.jobEnded)
	d.listen()
	k.OnStart(func(ctx context.Context) error {
		if err := d.loadServer(ctx); err != nil {
			return err
		}
		d.clean(ctx)
		k.Every(6*time.Hour, d.clean)
		return nil
	})
	return d, nil
}

const noteColumns = `id,person,need,at,severity,kind,module,title,body,object,project,actions,count,read,settled_at,settled_by`

func scanNote(r interface{ Scan(...any) error }) (n Notification, err error) {
	var o, p, a string
	if err = r.Scan(&n.ID, &n.person, &n.need, &n.At, &n.Severity, &n.Kind, &n.Module, &n.Title, &n.Body, &o, &p, &a, &n.Count, &n.Read, &n.SettledAt, &n.SettledBy); err != nil {
		return n, err
	}
	if o != "" {
		err = json.Unmarshal([]byte(o), &n.Object)
	}
	if p != "" && err == nil {
		err = json.Unmarshal([]byte(p), &n.Project)
	}
	if a != "" && err == nil {
		err = json.Unmarshal([]byte(a), &n.Actions)
	}
	return n, err
}

// may tells whether a person may know: the right has to cover what the message
// is about (PRM-05).
func (d *Desk) may(p *core.Person, need string, about *core.Object, project *Project) bool {
	if need == "" {
		return true
	}
	var at core.Object
	if about != nil {
		at = *about
	}
	if at.Project == "" && project != nil {
		at.Project = project.ID
	}
	return d.k.Decide(p, need, at).Allowed
}

func (d *Desk) mayRead(p *core.Person, n *Notification) bool {
	return d.may(p, n.need, n.Object, n.Project)
}

// Tell gives a message to one person, if their role allows it.
func (d *Desk) Tell(ctx context.Context, person string, n Note) error {
	p, err := d.k.IDs.Person(ctx, person)
	if err != nil {
		return err
	}
	if p.State != "active" || !d.may(p, n.Need, &n.Object, &n.Project) {
		return nil
	}
	return d.put(ctx, p.ID, n)
}

// TellAll gives a message to everybody who may know. Need must be set.
func (d *Desk) TellAll(ctx context.Context, n Note) error {
	if n.Need == "" {
		return fmt.Errorf("dsk: a message to everybody needs a permission")
	}
	l, err := People(ctx, d.k)
	if err != nil {
		return err
	}
	for _, p := range l {
		if d.may(p, n.Need, &n.Object, &n.Project) {
			if err := d.put(ctx, p.ID, n); err != nil {
				return err
			}
		}
	}
	return nil
}

func text(v any, empty bool) string {
	if empty {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func (d *Desk) put(ctx context.Context, person string, n Note) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	o, p, a := text(n.Object, n.Object == core.Object{}), text(n.Project, n.Project.ID == ""), text(n.Actions, len(n.Actions) == 0)
	now := core.Now()
	id, fresh := "", false
	err := d.k.Volatile.Tx(ctx, func(tx *sql.Tx) error {
		if n.Cause != "" {
			var event int64
			err := tx.QueryRow(`SELECT id,event FROM dsk_note WHERE person=? AND cause=? AND settled_at=''`, person, n.Cause).Scan(&id, &event)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil {
				if n.Event != 0 && n.Event <= event {
					id = ""
					return nil // this event has arrived before
				}
				if n.Same {
					_, err = tx.Exec(`UPDATE dsk_note SET severity=?,title=?,body=?,object=?,project=?,actions=?,event=? WHERE id=?`, n.Severity, n.Title, n.Body, o, p, a, n.Event, id)
					return err
				}
				_, err = tx.Exec(`UPDATE dsk_note SET at=?,severity=?,kind=?,title=?,body=?,object=?,project=?,actions=?,event=?,count=count+1,read=0 WHERE id=?`,
					now, n.Severity, n.Kind, n.Title, n.Body, o, p, a, n.Event, id)
				return err
			}
		}
		id, fresh = core.NewID(), true
		_, err := tx.Exec(`INSERT INTO dsk_note VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,1,0,'','',?)`, id, person, n.Cause, n.Need, now, n.Severity, n.Kind, n.Module, n.Title, n.Body, o, p, a, n.Event)
		return err
	})
	if err != nil || id == "" {
		return err
	}
	d.push(ctx, id)
	if fresh {
		d.k.EmitTo(person, "notification.created", core.Object{Kind: "notification", ID: id}, core.Data{"severity": n.Severity, "module": n.Module, "kind": n.Kind})
	}
	return nil
}

// Settle marks a cause as gone for everybody. by is the person who handled
// it, or empty if it ended by itself.
func (d *Desk) Settle(ctx context.Context, cause, by string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	ctx = context.WithoutCancel(ctx)
	rows, err := d.k.Volatile.Read().QueryContext(ctx, `SELECT id FROM dsk_note WHERE cause=? AND settled_at=''`, cause)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err := d.k.Volatile.Exec(ctx, `UPDATE dsk_note SET settled_at=?, settled_by=?, actions='' WHERE id=?`, core.Now(), by, id); err != nil {
			return err
		}
		d.push(ctx, id)
	}
	return nil
}

func (d *Desk) push(ctx context.Context, id string) {
	n, err := scanNote(d.k.Volatile.Read().QueryRowContext(ctx, `SELECT `+noteColumns+` FROM dsk_note WHERE id=?`, id))
	if err != nil {
		d.k.Log.Warn("notification cannot be read", "err", err)
		return
	}
	d.wm.Lock()
	defer d.wm.Unlock()
	for ch, p := range d.w {
		if p == n.person {
			select {
			case ch <- n:
			default: // a slow browser gets a gap and reads the list again
				close(ch)
				delete(d.w, ch)
			}
		}
	}
}

type numbered struct {
	Seq int64 `json:"seq"`
	Notification
}

func (d *Desk) stream(c *core.Ctx, _ struct{}, s *rpc.Stream) error {
	remember(c)
	var ch chan Notification
	enter := func() {
		ch = make(chan Notification, 64)
		d.wm.Lock()
		d.w[ch] = c.Person.ID
		d.wm.Unlock()
	}
	enter()
	defer func() { d.wm.Lock(); delete(d.w, ch); d.wm.Unlock() }()
	if c.After != nil {
		// What was missed is in the list.
		if err := s.Send(core.Gap{Gap: true}); err != nil {
			return err
		}
	}
	for {
		select {
		case <-c.Done():
			return c.Err()
		case n, ok := <-ch:
			if !ok {
				enter()
				if err := s.Send(core.Gap{Gap: true}); err != nil {
					return err
				}
				continue
			}
			p, err := d.k.IDs.Person(c, c.Person.ID)
			if err != nil {
				return err
			}
			if !d.mayRead(p, &n) {
				continue
			}
			d.wm.Lock()
			d.n = max(d.n+1, time.Now().UnixMilli())
			seq := d.n
			d.wm.Unlock()
			if err := s.Send(numbered{seq, n}); err != nil {
				return err
			}
		}
	}
}

type listIn struct {
	Before string `json:"before"`
	Limit  int    `json:"limit"`
}

type NoteList struct {
	Items  []Notification `json:"items"`
	Unread int            `json:"unread"`
	More   bool           `json:"more"`
}

func (d *Desk) list(c *core.Ctx, in listIn) (NoteList, error) {
	remember(c)
	out := NoteList{Items: []Notification{}}
	if in.Limit <= 0 || in.Limit > 500 {
		in.Limit = 100
	}
	before := "9"
	if in.Before != "" {
		t, err := time.Parse(time.RFC3339, in.Before)
		if err != nil {
			return out, fault.Invalid("before", "This is not a time.")
		}
		before = core.FormatTime(t)
	}
	since := core.FormatTime(time.Now().Add(-noteLife))
	rows, err := d.k.Volatile.Read().QueryContext(c, `SELECT `+noteColumns+` FROM dsk_note WHERE person=? AND at<? AND at>=? ORDER BY at DESC, id`, c.Person.ID, before, since)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return out, err
		}
		// A right that was withdrawn since then hides the message as well.
		if !d.mayRead(c.Person, &n) {
			continue
		}
		if len(out.Items) == in.Limit {
			out.More = true
			break
		}
		out.Items = append(out.Items, n)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	rows.Close()
	un, err := d.k.Volatile.Read().QueryContext(c, `SELECT need, count(*) FROM dsk_note WHERE person=? AND read=0 AND at>=? GROUP BY need`, c.Person.ID, since)
	if err != nil {
		return out, err
	}
	defer un.Close()
	var limited []string
	for un.Next() {
		var need string
		var n int
		if err := un.Scan(&need, &n); err != nil {
			return out, err
		}
		if need == "" || d.k.Everywhere(c.Person, need) {
			out.Unread += n
		} else if d.k.Allowed(c.Person, need) {
			limited = append(limited, need)
		}
	}
	if err := un.Err(); err != nil {
		return out, err
	}
	un.Close()
	for _, need := range limited {
		n, err := d.unread(c, need, since)
		if err != nil {
			return out, err
		}
		out.Unread += n
	}
	return out, nil
}

// unread counts one by one what a limited right covers.
func (d *Desk) unread(c *core.Ctx, need, since string) (int, error) {
	rows, err := d.k.Volatile.Read().QueryContext(c, `SELECT `+noteColumns+` FROM dsk_note WHERE person=? AND read=0 AND at>=? AND need=?`, c.Person.ID, since, need)
	if err != nil {
		return 0, err
	}
	var l []Notification
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			rows.Close()
			return 0, err
		}
		l = append(l, n)
	}
	rows.Close()
	count := 0
	for _, n := range l {
		if d.mayRead(c.Person, &n) {
			count++
		}
	}
	return count, rows.Err()
}

type readIn struct {
	IDs []string `json:"ids"`
	All bool     `json:"all"`
}

func (d *Desk) read(c *core.Ctx, in readIn) (struct{}, error) {
	if len(in.IDs) > 1000 || in.All == (len(in.IDs) > 0) {
		return struct{}{}, fault.Invalid("ids", "Name the messages, or choose all.")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	rows, err := d.k.Volatile.Read().QueryContext(c, `SELECT id FROM dsk_note WHERE person=? AND read=0`, c.Person.ID)
	if err != nil {
		return struct{}{}, err
	}
	var hit []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return struct{}{}, err
		}
		if in.All || slices.Contains(in.IDs, id) {
			hit = append(hit, id)
		}
	}
	if err := rows.Close(); err != nil {
		return struct{}{}, err
	}
	err = d.k.Volatile.Tx(c, func(tx *sql.Tx) error {
		for _, id := range hit {
			if _, err := tx.Exec(`UPDATE dsk_note SET read=1 WHERE id=?`, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return struct{}{}, err
	}
	for i, id := range hit {
		if i == 60 {
			break // the other devices read the list again
		}
		d.push(c, id)
	}
	return struct{}{}, nil
}

func (d *Desk) clean(ctx context.Context) {
	_, err := d.k.Volatile.Exec(ctx, `DELETE FROM dsk_note WHERE at < ?`, core.FormatTime(time.Now().Add(-noteLife)))
	if err == nil {
		_, err = d.k.Volatile.Exec(ctx, `DELETE FROM dsk_note WHERE id IN (SELECT id FROM (SELECT id, row_number() OVER (PARTITION BY person ORDER BY at DESC) AS n FROM dsk_note) WHERE n > ?)`, noteMax)
	}
	if err != nil && ctx.Err() == nil {
		d.k.Log.Warn("notifications were not cleaned", "err", err)
	}
}
