package trm

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/seal"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/trm"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
	"github.com/nova-desktop/nova/internal/worker/trm/marks"
	"github.com/nova-desktop/nova/internal/worker/trm/past"
)

// Elevated shells (TRM-09): a fresh identity, a reason, an end, and if wanted
// a recording that nobody can change or read beside NOVA. The shell belongs to
// the browser session that opened it.

const (
	elevated   = "terminal.elevated"
	tapeMost   = 64 << 20 // of one recording
	tapeKept   = 90 * 24 * time.Hour
	tapeChunk  = 64 << 10
	setWhy     = "prm.reason-for-raised-rights" // belongs to PRM
	raisedName = "root"
)

type ElevateIn struct {
	Minutes int    `json:"minutes"`
	Reason  string `json:"reason,omitempty"`
	Record  *bool  `json:"record,omitempty"` // nil: as the server says
	Cols    int    `json:"cols,omitempty"`
	Rows    int    `json:"rows,omitempty"`
}

// Object is what has to be typed.
func (ElevateIn) Object() core.Object {
	return core.Object{Kind: "rights", ID: raisedName, Name: raisedName}
}

type ElevateAgainIn struct {
	ID      string `json:"id"`
	Minutes int    `json:"minutes,omitempty"`
}

func (in ElevateAgainIn) Object() core.Object {
	return core.Object{Kind: "shell", ID: in.ID, Name: raisedName}
}

type ElevateLook struct {
	ReasonNeeded bool `json:"reasonNeeded"`
	Production   bool `json:"production"`
	// Record is how the choice starts; Fixed that it cannot be changed.
	Record bool `json:"record"`
	Fixed  bool `json:"fixed"`
	// Until is the end of raised rights, if they are the only reason why this
	// person may open such a shell.
	Until string `json:"until,omitempty"`
	// Open is the identity of the elevated shell that is open already.
	Open string `json:"open,omitempty"`
}

type Tape struct {
	ID        string `json:"id"`
	Person    string `json:"person"`
	Account   string `json:"account"`
	Reason    string `json:"reason"`
	StartedAt string `json:"startedAt"`
	EndedAt   string `json:"endedAt,omitempty"`
	Size      int64  `json:"size"`
	// Cut: a part is missing, because the recording became too long or NOVA
	// did not run.
	Cut bool `json:"cut"`
}

func (m *module) registerRaised() {
	k := m.k
	core.Handle(k, core.Action{Name: "terminal.elevate.look", Feature: "TRM-09", Risk: core.View, Fresh: core.No}, m.elevateLook)
	core.Handle(k, core.Action{Name: "terminal.elevate", Feature: "TRM-09"}, m.elevate)
	core.Handle(k, core.Action{Name: "terminal.elevate.extend", Feature: "TRM-09"}, m.extend)
	core.Handle(k, core.Action{Name: "terminal.elevate.continue", Feature: "TRM-09"}, m.carryOn)
	core.Handle(k, core.Action{Name: "terminal.recordings", Feature: "TRM-09", Risk: core.View, Fresh: core.No}, m.tapes)
	core.Stream(k, core.Action{Name: "terminal.recording", Feature: "TRM-09", Risk: core.View, Fresh: core.No, Sensitive: true}, m.playTape)
	k.OnSessionEnd(func(session string) { m.endRaised("session=?", session) })
	k.On("grant.expired", func(_ context.Context, e core.Event) { m.endRaised("borrowed<>'' AND person=?", e.Object.ID) })
	for _, n := range []string{"person.role-changed", "person.removed"} {
		k.On(n, func(ctx context.Context, _ core.Event) { m.checkRaised(ctx) })
	}
}

func (m *module) production() bool {
	if look, ok := core.Use[func() core.Data](m.k, "server.look"); ok {
		p, _ := look()["production"].(bool)
		return p
	}
	return false
}

// taping says how recording starts and whether the person can change it.
func (m *module) taping() (on, fixed bool) {
	switch m.k.Settings.String(setTape) {
	case "always":
		return true, true
	case "never":
		return false, true
	}
	return m.production(), false
}

func (m *module) whyNeeded() bool {
	if _, ok := m.k.Settings.Def(setWhy); !ok {
		return m.production()
	}
	switch m.k.Settings.String(setWhy) {
	case "always":
		return true
	case "never":
		return false
	}
	return m.production()
}

// borrowed returns the raised rights if the person could not open an elevated
// shell without them.
func borrowed(c *core.Ctx) *core.Grant {
	g := c.Person.Raised(time.Now())
	if g == nil {
		return nil
	}
	for _, o := range c.Person.Rights(time.Now()) {
		if o.Session == "" && o.Scope.Kind == core.ScopeEverything && (o.Role == "Owner" || o.Role == "Administrator" || o.Permission == elevated) {
			return nil
		}
	}
	return g
}

func (m *module) elevateLook(c *core.Ctx, _ struct{}) (ElevateLook, error) {
	out := ElevateLook{ReasonNeeded: m.whyNeeded(), Production: m.production()}
	out.Record, out.Fixed = m.taping()
	if g := borrowed(c); g != nil {
		out.Until = core.FormatTime(g.Until)
	}
	err := m.k.DB().QueryRowContext(c, `SELECT id FROM trm_raised WHERE person=? AND ended_at='' ORDER BY started_at DESC LIMIT 1`, c.Person.ID).Scan(&out.Open)
	if err == sql.ErrNoRows {
		err = nil
	}
	return out, err
}

func (m *module) minutes(c *core.Ctx, n int) (int, error) {
	if n < 5 || n > 120 {
		return 0, fault.Invalid("minutes", "Choose from 5 to 120 minutes.")
	}
	if g := borrowed(c); g != nil {
		left := int(time.Until(g.Until).Minutes())
		if left < 1 {
			return 0, fault.New(409, "TRM-09-RIGHTS-END", "Your raised rights end in a moment.", "Raise them again first.")
		}
		n = min(n, left)
	}
	return n, nil
}

func (m *module) elevate(c *core.Ctx, in ElevateIn) (trm.OpenOut, error) {
	none := trm.OpenOut{}
	n, err := m.minutes(c, in.Minutes)
	if err != nil {
		return none, err
	}
	reason := strings.TrimSpace(in.Reason)
	if len([]rune(reason)) > 500 || safefs.Name(reason).Display() != reason {
		return none, fault.Invalid("reason", "Use up to 500 visible characters.")
	}
	// The reason stands in the audit log and beside the recording.
	if net.Text(reason) != reason || past.Secret(reason) {
		return none, fault.Invalid("reason", "This looks like a secret. Write only what you need it for.")
	}
	if len([]rune(reason)) < 3 && (reason != "" || m.whyNeeded()) {
		return none, fault.Invalid("reason", "Write in a few words what you need it for.")
	}
	if c.Session == nil || c.Session.Program {
		return none, fault.New(403, "TRM-09-BROWSER", "An elevated shell needs a person at a browser.", "Sign in and open it there.")
	}
	if i, ok := core.Use[*iam.Module](m.k, "iam"); ok {
		strong, err := i.Strong(c, m.k.DB(), c.Person.ID)
		if err != nil {
			return none, err
		}
		if !strong {
			return none, fault.New(403, "TRM-09-WEAK", "An elevated shell needs a passkey, or a password with an authenticator app.", "Set one up on the page of your account.")
		}
	}
	tape, fixed := m.taping()
	if in.Record != nil && !fixed {
		tape = *in.Record
	}
	m.raising.Lock()
	defer m.raising.Unlock()
	i, err := m.start(c, trm.OpenIn{Cols: in.Cols, Rows: in.Rows, Lines: 100_000, Raised: &trm.RaisedIn{Minutes: n, Recorded: tape}})
	if err != nil {
		return none, err
	}
	g := ""
	if b := borrowed(c); b != nil {
		g = b.ID
	}
	_, err = m.k.Records.Exec(c, `INSERT INTO trm_raised (id,person,account,reason,session,borrowed,started_at,recorded) VALUES (?,?,?,?,?,?,?,?)`,
		i.ID, c.Person.ID, i.Account, reason, c.Session.ID, g, core.Now(), tape)
	if err == nil && tape {
		err = m.tape(i.ID, c.Person, 0)
	}
	if err != nil {
		// Root without its record is not what was promised.
		_, _ = core.Call[keep.Info](c, c.Worker(), "term.end", trm.EndIn{ID: i.ID, Reason: keep.ByRights})
		return none, err
	}
	c.Note("minutes", n)
	c.Note("reason", reason)
	c.Note("recorded", tape)
	p := core.Object{Kind: "person", ID: c.Person.ID, Name: c.Person.Name}
	d := func() core.Data {
		return core.Data{"person": p.ID, "minutes": n, "reason": reason, "recorded": tape, "shell": i.ID}
	}
	m.k.Emit(elevated, p, d())
	m.k.EmitTo(p.ID, elevated, p, d())
	return i, nil
}

// raisedRow is the record of an open elevated shell.
func (m *module) raisedRow(ctx context.Context, id string) (session string, ok bool, err error) {
	err = m.k.DB().QueryRowContext(ctx, `SELECT session FROM trm_raised WHERE id=? AND ended_at=''`, id).Scan(&session)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	return session, err == nil, err
}

// mayTouch keeps an elevated shell in the session that opened it. In another
// one the identity is confirmed first.
func (m *module) mayTouch(c *core.Ctx, id string) error {
	s, ok, err := m.raisedRow(c, id)
	if err != nil || !ok {
		return err
	}
	if !c.Can(elevated) {
		return fault.New(403, "TRM-09-RIGHTS", "You may no longer use an elevated shell.", "Raise your rights, or ask an administrator.")
	}
	if c.Session == nil || c.Session.ID != s {
		return elsewhere()
	}
	return nil
}

func elsewhere() *fault.Fault {
	return fault.New(409, "TRM-09-ELSEWHERE", "This elevated shell was opened in another browser.", "Confirm your identity to go on here. The other window is closed.")
}

// view is an open stream of an elevated shell.
type view struct {
	c        *core.Ctx
	id, sess string
	moved    bool // guarded by module.mu
	end      context.CancelFunc
	over     func()
}

// view begins a stream of a shell. That of an elevated one ends as soon as the
// right is gone or the shell has moved to another session.
func (m *module) view(c *core.Ctx, id string) (o *view, moved func() bool, err error) {
	if err := m.mayTouch(c, id); err != nil {
		return nil, nil, err
	}
	o = &view{c: c, id: id, over: func() {}}
	moved = func() bool { m.mu.Lock(); defer m.mu.Unlock(); return o.moved }
	if _, raised, err := m.raisedRow(c, id); err != nil || !raised {
		return o, moved, err
	}
	if !c.While(elevated, core.Object{Kind: "rights", ID: raisedName}) {
		return nil, nil, fault.New(403, "TRM-09-RIGHTS", "You may no longer use an elevated shell.", "Raise your rights, or ask an administrator.")
	}
	ctx, end := context.WithCancel(c)
	o.c, o.sess, o.end = c.With(ctx), c.Session.ID, end
	o.over = func() {
		end()
		m.mu.Lock()
		delete(m.views, o)
		m.mu.Unlock()
	}
	m.mu.Lock()
	m.views[o] = struct{}{}
	m.mu.Unlock()
	// It may have moved between the first look and the entry above.
	if err := m.mayTouch(c, id); err != nil {
		o.over()
		return nil, nil, err
	}
	return o, moved, nil
}

// closeOthers ends the views of an elevated shell in every other session.
func (m *module) closeOthers(id, session string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for o := range m.views {
		if o.id == id && o.sess != session {
			o.moved = true
			o.end()
		}
	}
}

func (m *module) extend(c *core.Ctx, in ElevateAgainIn) (keep.Info, error) {
	if err := m.mayTouch(c, in.ID); err != nil {
		return keep.Info{}, err
	}
	n, err := m.minutes(c, in.Minutes)
	if err != nil {
		return keep.Info{}, err
	}
	c.Note("minutes", n)
	return core.Call[keep.Info](c, c.Worker(), "term.extend", trm.ExtendIn{ID: in.ID, Minutes: n})
}

// carryOn moves an elevated shell into this session.
func (m *module) carryOn(c *core.Ctx, in ElevateAgainIn) (struct{}, error) {
	r, err := m.k.Records.Exec(c, `UPDATE trm_raised SET session=? WHERE id=? AND person=? AND ended_at=''`, c.Session.ID, in.ID, c.Person.ID)
	if err == nil {
		if n, _ := r.RowsAffected(); n == 0 {
			err = fault.Spec("TRM-04-E1").WithStatus(409)
		}
	}
	if err == nil {
		m.closeOthers(in.ID, c.Session.ID)
	}
	return struct{}{}, err
}

// endRaised ends elevated shells whose reason to exist is gone.
func (m *module) endRaised(where string, arg any) {
	m.k.Go(func(ctx context.Context) {
		rows, err := m.k.DB().QueryContext(ctx, `SELECT id, person FROM trm_raised WHERE ended_at='' AND `+where, arg)
		if err != nil {
			return
		}
		var l [][2]string
		for rows.Next() {
			var x [2]string
			if rows.Scan(&x[0], &x[1]) == nil {
				l = append(l, x)
			}
		}
		rows.Close()
		for _, x := range l {
			m.finishRaised(ctx, x[0], x[1])
		}
	})
}

func (m *module) finishRaised(ctx context.Context, id, person string) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	c, err := m.as(ctx, person, "terminal.ended", "TRM-09")
	if err != nil {
		return
	}
	i, err := core.Call[keep.Info](c, c.Worker(), "term.end", trm.EndIn{ID: id, Reason: keep.ByRights})
	if err != nil {
		m.k.Log.Error("an elevated shell could not be ended", "err", err)
		return
	}
	if i.State == keep.Ended {
		m.ended(ctx, person, i)
	}
}

// checkRaised looks whether everybody with an elevated shell still may have
// one. Rights that were raised have their own end.
func (m *module) checkRaised(ctx context.Context) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, person, borrowed FROM trm_raised WHERE ended_at=''`)
	if err != nil {
		return
	}
	var l [][3]string
	for rows.Next() {
		var x [3]string
		if rows.Scan(&x[0], &x[1], &x[2]) == nil {
			l = append(l, x)
		}
	}
	rows.Close()
	for _, x := range l {
		p, err := m.k.IDs.Person(ctx, x[1])
		if err != nil && ctx.Err() == nil && fault.From(err).Status == 404 || err == nil && (p.State != "active" || x[2] == "" && !m.k.Everywhere(p, elevated)) {
			m.finishRaised(ctx, x[0], x[1])
		}
	}
}

// raisedEnded closes the record of an elevated shell, if it is one.
func (m *module) raisedEnded(ctx context.Context, i keep.Info, d core.Data) {
	var reason, started string
	err := m.k.DB().QueryRowContext(ctx, `SELECT reason, started_at FROM trm_raised WHERE id=?`, i.ID).Scan(&reason, &started)
	if err != nil {
		return
	}
	_, _ = m.k.Records.Exec(ctx, `UPDATE trm_raised SET ended_at=? WHERE id=? AND ended_at=''`, core.Now(), i.ID)
	d["elevated"], d["why"] = true, reason
}

// ---- recording -------------------------------------------------------------

func (m *module) tapeFile(id string) string {
	return filepath.Join(m.k.Dirs.Core(), "recordings", id+".rec")
}

func (m *module) tapeBox() (*seal.Box, error) { return seal.Load(m.k.Dirs.MasterKey(), "trm.tape") }

// tape follows the shell of p and seals what it writes, piece by piece. The
// program waits while this is behind.
func (m *module) tape(id string, p *core.Person, from uint64) error {
	box, err := m.tapeBox()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.tapeFile(id)), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(m.tapeFile(id), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	who := *p
	first := make(chan error, 1)
	m.k.Go(func(ctx context.Context) {
		defer f.Close()
		for wait := time.Second; ; wait = min(2*wait, time.Minute) {
			t := &tapeRun{m: m, id: id, f: f, box: box, at: from}
			err := t.run(ctx, &who, first)
			from = t.at
			if ctx.Err() != nil || t.over {
				return
			}
			if _, open, e := m.raisedRow(ctx, id); e == nil && !open {
				return
			}
			m.k.Log.Warn("the recording of an elevated shell was interrupted", "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
	})
	select {
	case err := <-first:
		return err
	case <-time.After(15 * time.Second):
		return fault.New(503, "TRM-09-RECORDING", "The recording could not begin.", "Try again, or open the shell without a recording.")
	}
}

type tapeRun struct {
	m    *module
	id   string
	f    *os.File
	box  *seal.Box
	at   uint64
	buf  []byte
	over bool
}

func (t *tapeRun) run(ctx context.Context, p *core.Person, first chan<- error) error {
	c := t.m.k.System(ctx, "terminal.record", "TRM-09")
	c.Person = p
	tell := func(err error) {
		select {
		case first <- err:
		default:
		}
	}
	call, err := core.Open(c, c.Worker(), "term.attach", trm.AttachIn{ID: t.id, Client: "recording", From: &t.at, Record: true})
	if err != nil {
		tell(err)
		return err
	}
	defer call.Close()
	for {
		f, err := call.Recv()
		if err != nil {
			tell(err)
			return errors.Join(t.put(), err)
		}
		if len(f.Data) == 0 {
			continue
		}
		switch f.Data[0] {
		case keep.KBytes:
			if len(f.Data) < 9 {
				continue
			}
			at := binary.BigEndian.Uint64(f.Data[1:])
			if at > t.at {
				t.cut()
			}
			t.buf = append(t.buf, f.Data[9:]...)
			t.at = at + uint64(len(f.Data)-9)
			if err := t.put(); err != nil {
				return err
			}
			if err := call.Send(keep.Control{Ack: &t.at}); err != nil {
				return err
			}
		case keep.KJSON:
			var g keep.Message
			if json.Unmarshal(f.Data[1:], &g) != nil {
				continue
			}
			if g.Attached != nil {
				if g.Attached.From > t.at {
					t.cut()
				}
				t.at = g.Attached.From
				tell(nil)
			}
			if g.Skipped > 0 {
				t.cut()
			}
			if g.Info != nil && g.Info.State == keep.Ended {
				t.over = true
			}
		}
	}
}

func (t *tapeRun) cut() {
	_, _ = t.m.k.Records.Exec(context.Background(), `UPDATE trm_raised SET cut=1 WHERE id=?`, t.id)
}

// put seals what has arrived. Each piece knows its place, so that pieces can
// neither change places nor shells.
func (t *tapeRun) put() error {
	for len(t.buf) > 0 {
		n := min(len(t.buf), tapeChunk)
		st, err := t.f.Stat()
		if err != nil {
			return err
		}
		if st.Size() > tapeMost {
			t.cut()
			t.buf = nil
			return nil
		}
		s := t.box.Seal(t.buf[:n], t.id, offsetName(st.Size()))
		b := binary.BigEndian.AppendUint32(nil, uint32(len(s)))
		if _, err := t.f.Write(append(b, s...)); err != nil {
			_ = t.f.Truncate(st.Size())
			t.cut()
			t.buf = nil
			return nil //nolint:nilerr // a full disk does not stop the shell, and the recording is marked as cut
		}
		t.buf = t.buf[n:]
		if _, err := t.m.k.Records.Exec(context.Background(), `UPDATE trm_raised SET position=?, size=size+? WHERE id=?`, int64(t.at)-int64(len(t.buf)), n, t.id); err != nil {
			return err
		}
	}
	t.buf = nil
	return nil
}

func offsetName(n int64) string { return string(binary.BigEndian.AppendUint64(nil, uint64(n))) }

// resumeTapes goes on after a restart of Core. The output of the time between
// is still saved.
func (m *module) resumeTapes(ctx context.Context) error {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, person, position FROM trm_raised WHERE ended_at='' AND recorded=1`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type open struct {
		id, person string
		at         int64
	}
	var l []open
	for rows.Next() {
		var o open
		if err := rows.Scan(&o.id, &o.person, &o.at); err != nil {
			return err
		}
		l = append(l, o)
	}
	for _, o := range l {
		m.k.Go(func(ctx context.Context) {
			if p, err := m.k.IDs.Person(ctx, o.person); err == nil {
				_ = m.tape(o.id, p, uint64(o.at))
			}
		})
	}
	return rows.Err()
}

func (m *module) cleanTapes(ctx context.Context) {
	old := core.FormatTime(time.Now().Add(-tapeKept))
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id FROM trm_raised WHERE ended_at<>'' AND ended_at<?`, old)
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if err := os.Remove(m.tapeFile(id)); err == nil || errors.Is(err, os.ErrNotExist) {
			_, _ = m.k.Records.Exec(ctx, `DELETE FROM trm_raised WHERE id=?`, id)
		}
	}
}

func (m *module) tapes(c *core.Ctx, _ struct{}) ([]Tape, error) {
	rows, err := m.k.DB().QueryContext(c, `SELECT id,person,account,reason,started_at,ended_at,size,cut FROM trm_raised WHERE recorded=1 ORDER BY started_at DESC LIMIT 500`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Tape{}
	for rows.Next() {
		var t Tape
		if err := rows.Scan(&t.ID, &t.Person, &t.Account, &t.Reason, &t.StartedAt, &t.EndedAt, &t.Size, &t.Cut); err != nil {
			return nil, err
		}
		if p, err := m.k.IDs.Person(c, t.Person); err == nil {
			t.Person = p.Name
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

var idRule = regexp.MustCompile(`^[a-z2-7]{16}$`)

func (m *module) playTape(c *core.Ctx, in IDIn, s *rpc.Stream) error {
	var n int
	if err := m.k.DB().QueryRowContext(c, `SELECT count(*) FROM trm_raised WHERE id=? AND recorded=1`, in.ID).Scan(&n); err != nil {
		return err
	}
	if n == 0 || !idRule.MatchString(in.ID) {
		return fault.NotFound()
	}
	box, err := m.tapeBox()
	if err != nil {
		return err
	}
	f, err := os.Open(m.tapeFile(in.ID))
	if err != nil {
		return fault.NotFound()
	}
	defer f.Close()
	if err := s.Send(map[string]any{"name": "elevated-shell-" + in.ID + ".txt", "type": "text/plain"}); err != nil {
		return err
	}
	var plain marks.Plain
	for at := int64(0); ; {
		var h [4]byte
		if _, err := io.ReadFull(f, h[:]); err != nil {
			return nil // also while it is still being written
		}
		n := binary.BigEndian.Uint32(h[:])
		if n > 2*tapeChunk {
			return errors.New("trm: damaged recording")
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(f, b); err != nil {
			return nil
		}
		t, err := box.Open(b, in.ID, offsetName(at))
		if err != nil {
			return err
		}
		// What is read here must not act on the terminal of the reader.
		if t = plain.Add(nil, t); len(t) > 0 {
			if _, err := s.Write(t); err != nil {
				return err
			}
		}
		at += int64(4 + n)
	}
}
