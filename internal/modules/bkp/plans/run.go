package plans

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/bkp/copies"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/vault"
	work "github.com/nova-desktop/nova/internal/worker/bkp"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	lockName = "backups"
	marksMax = 200 // names of changed and unreadable files that are kept
)

// Kinds of parts.
const (
	kindProject = "project"
	kindFolder  = "folder"
	kindRecords = "records"
)

// source is one thing to copy.
type source struct {
	kind, id, name string
	folder         Folder
	project        string // of a database
	bytes          int64  // of a database, -1 if not known
}

// sources lists what a plan covers now, so that new projects are included.
func (m *Module) sources(ctx context.Context, p *Plan) []source {
	var out []source
	if p.Records {
		out = append(out, source{kind: kindRecords, id: kindRecords, name: "NOVA"})
	}
	if pr, ok := m.projects(); ok {
		for _, x := range pr.All(ctx) {
			if p.Everything || slices.Contains(p.Projects, x.ID) {
				out = append(out, projectSource(x))
			}
		}
	}
	out = append(out, m.databaseSources(ctx, p)...)
	for _, f := range p.Folders {
		out = append(out, source{kind: kindFolder, id: f.Account + ":" + string(f.Dir), name: filepath.Base(string(f.Dir)), folder: f})
	}
	return out
}

func projectSource(x Project) source {
	return source{kind: kindProject, id: x.ID, name: x.Name, folder: Folder{Account: x.Account, Dir: x.Dir}}
}

// wish is what somebody wants to have copied.
type wish struct {
	plan    *Plan
	sources []source
	targets []string
	why     string
	note    string
	until   string
	person  string
}

// busy says that a run is active, with its progress.
func (m *Module) busy() error {
	m.mu.Lock()
	a := m.active
	m.mu.Unlock()
	if a == nil {
		return nil
	}
	i := a.Info()
	f := fault.Spec("BKP-05-E1").With("job", i.ID)
	f.Message = "A backup is already running."
	if i.Total > 0 {
		f.Message = fmt.Sprintf("A backup is already running, %d percent done.", min(99, i.Done*100/i.Total))
	}
	return f
}

func (m *Module) start(c *core.Ctx, w wish) (core.JobInfo, error) {
	title, o := "Back up", core.Object{Kind: "backup-plan"}
	if w.plan != nil {
		title, o = "Back up “"+w.plan.Name+"”", w.plan.object()
	} else if len(w.sources) == 1 {
		title += " “" + w.sources[0].name + "”"
	}
	i, err := m.k.Jobs.Start(c, core.JobSpec{Kind: "backups.run", Title: title, Object: o, CanStop: true, StopEffect: "What was sent already stays and is used by the next backup.", Locks: []string{lockName}, Heavy: true},
		func(j *core.Job) (any, error) { return m.run(j, w) })
	if f := fault.From(err); err != nil && f.Code == "BUSY" {
		if b := m.busy(); b != nil {
			return i, b
		}
	}
	return i, err
}

// run makes one copy (BKP-03, BKP-05).
func (m *Module) run(j *core.Job, w wish) (any, error) {
	m.mu.Lock()
	m.active = j
	m.mu.Unlock()
	defer func() { m.mu.Lock(); m.active = nil; m.mu.Unlock() }()
	began := m.now()
	k, key, err := m.open(j.Ctx, "")
	if err != nil {
		return nil, err
	}
	c := &Copy{ID: vault.NewCopyID(began), State: running, At: core.FormatTime(began), Why: w.why, Note: w.note, Until: w.until, Parts: []Part{}, key: key.ID, person: w.person}
	c.Name = c.name()
	span := 60 * 24 * time.Hour
	if w.plan != nil {
		c.Plan, span = w.plan.ID, w.plan.Keep.span()
	}
	if w.until != "" {
		span = max(span, core.ParseTime(w.until).Sub(began))
	}
	if err := m.saveCopy(j.Ctx, c); err != nil {
		return nil, err
	}
	err = m.fill(j, w, c, k, span)
	c.Ended = core.FormatTime(m.now())
	after := context.WithoutCancel(j)
	state := complete
	if err != nil {
		state = damaged
		c.Error = fault.From(explain(err))
		if j.Err() != nil {
			c.Error = fault.New(499, "BKP-STOPPED", "The backup was stopped.", "What was sent already is used by the next one.")
		}
	} else if slices.ContainsFunc(c.Parts, func(p Part) bool { return p.Error != nil }) {
		state = damaged
	}
	if err == nil {
		c.Unusual = m.unusual(after, w.plan, c)
	}
	if e := errors.Join(m.saveCopy(after, c), m.become(after, c, state)); e != nil {
		return nil, errors.Join(err, e)
	}
	m.judge(after, w.plan, c)
	result := "complete"
	if state != complete {
		result = "damaged"
	}
	m.k.Emit("backup.finished", c.object(), core.Data{"plan": c.Plan, "seconds": int(m.now().Sub(began).Seconds()), "bytes": c.Raw, "new": c.New, "result": result})
	if err != nil {
		return nil, c.Error
	}
	if w.plan != nil {
		j.Step("Applying the keeping times")
		if e := m.prune(j.Ctx, w.plan, k); e != nil && j.Err() == nil {
			m.k.Log.Warn("old copies were not removed", "err", e)
		}
	}
	return c, nil
}

// fill reads all sources and stores them.
func (m *Module) fill(j *core.Job, w wish, c *Copy, k *vault.Keys, span time.Duration) error {
	var ts []*Target
	var vs []*vault.Target
	for _, id := range w.targets {
		t, err := m.target(j, id)
		if err != nil {
			continue
		}
		c.Held = append(c.Held, Held{Target: t.ID, State: "absent"})
		v, err := m.vaultOf(j, t, k.ID(), span)
		if err == nil {
			err = m.placeKeys(j, t) // it also shows quickly whether the target answers
		}
		if err != nil {
			if j.Err() != nil {
				return j.Err()
			}
			m.failedAt(j, t, err)
			c.at(t.ID).Error = fault.From(explain(err)).Message
			j.Logf("%s: %s", t.Name, c.at(t.ID).Error)
			continue
		}
		ts, vs = append(ts, t), append(vs, v)
	}
	if len(vs) == 0 && len(w.targets) > 0 && w.why != "schedule" {
		// Somebody waits for this copy: better here than nowhere.
		t, v, err := m.local(j, k, w.sources)
		if err != nil {
			return err
		}
		j.Logf("No target answers. The copy is kept on this server and sent later.")
		c.Held = append(c.Held, Held{Target: t.ID, State: "absent"})
		ts, vs = append(ts, t), append(vs, v)
	}
	if len(vs) == 0 {
		return fault.New(502, "BKP-NO-TARGET", "No target can be reached.", "Look at the targets; NOVA tries again by itself.").With("again", true)
	}
	out, err := k.Write(j, vs...)
	if err != nil {
		return err
	}
	x := vault.Copy{ID: c.ID, At: core.ParseTime(c.At), Server: m.server(), Name: hostName(), Arch: runtime.GOARCH, NOVA: m.k.Version, Plan: c.Plan, Note: c.Note, Why: c.Why}
	done := false
	defer func() {
		if !done {
			out.Abort()
		}
	}()
	expected, last := int64(0), m.lastGood(j, c, k)
	if last != nil {
		for _, p := range last.copy.Parts {
			expected += p.Bytes
		}
		defer last.r.Close()
	}
	read := int64(0)
	step := func(n int64) {
		read += n
		if expected > 0 {
			j.Progress(min(read, expected), expected, "bytes")
		} else {
			j.Progress(read, 0, "bytes")
		}
	}
	for _, s := range w.sources {
		j.Step("Copying " + s.name)
		_, before := out.Counts()
		p, err := m.part(j, s, out, last, step, c)
		if err != nil {
			if j.Err() != nil {
				return j.Err()
			}
			if errors.Is(err, vault.ErrTargets) {
				m.settleTargets(j, c, ts, vs)
				return targetsFault(vs)
			}
			f := fault.From(explain(err))
			j.Logf("%s: %s", s.name, f.Message)
			c.Parts = append(c.Parts, Part{Kind: s.kind, ID: s.id, Name: s.name, Dir: s.folder.Dir, Account: s.folder.Account, Error: f})
			continue
		}
		x.Parts = append(x.Parts, p)
		q := partOf(p)
		_, now := out.Counts()
		q.New = now - before
		c.Parts, c.Files = append(c.Parts, q), c.Files+q.Files
	}
	if len(x.Parts) == 0 {
		if len(c.Parts) > 0 {
			return c.Parts[0].Error
		}
		return fault.New(409, "BKP-EMPTY", "This plan covers nothing at the moment.", "Choose projects or folders.")
	}
	c.Raw, c.New = out.Counts()
	x.Raw, x.New, x.Ended = c.Raw, c.New, m.now()
	j.Step("Waiting for the targets")
	done = true
	err = out.Finish(x)
	m.settleTargets(j, c, ts, vs)
	if err != nil {
		if j.Err() != nil {
			return j.Err()
		}
		return targetsFault(vs)
	}
	j.Step("Checking what arrived")
	for i, t := range ts {
		if h := c.at(t.ID); h.State == "there" {
			if err := m.sample(j, k, t, vs[i], x); err != nil {
				if j.Err() != nil {
					return j.Err()
				}
				h.State, h.Error = "absent", fault.From(explain(err)).Message
				m.failedAt(j, t, err)
				continue
			}
			h.CheckedAt = core.FormatTime(m.now())
		}
	}
	if !slices.ContainsFunc(c.Held, func(h Held) bool { return h.State == "there" }) {
		return fault.Spec("BKP-07-E2")
	}
	return nil
}

func targetsFault(vs []*vault.Target) error {
	for _, v := range vs {
		if v.Err() != nil {
			return explain(v.Err())
		}
	}
	return fault.New(502, "BKP-NO-TARGET", "No target can be reached.", "Look at the targets; NOVA tries again by itself.")
}

// settleTargets notes which targets took part to the end.
func (m *Module) settleTargets(ctx context.Context, c *Copy, ts []*Target, vs []*vault.Target) {
	ctx = context.WithoutCancel(ctx)
	for i, t := range ts {
		h := c.at(t.ID)
		if err := vs[i].Err(); err != nil {
			h.Error = fault.From(explain(err)).Message
			if !errors.Is(err, context.Canceled) {
				m.failedAt(ctx, t, err)
			}
			continue
		}
		h.State, h.Error = "there", ""
		if t.Error != nil {
			t.Error, t.ErrorAt = nil, ""
			if err := m.saveTarget(ctx, t); err != nil {
				m.k.Log.Warn("the state of a target was not recorded", "err", err)
			}
		}
	}
}

// before is the last good copy, whose unchanged files need not be read again.
type before struct {
	copy vault.Copy
	r    *vault.Reader
}

func (m *Module) lastGood(ctx context.Context, c *Copy, k *vault.Keys) *before {
	l, err := m.copies(ctx, `WHERE c.id<>? AND c.state IN ('complete','tested','damaged') AND json_extract(c.body,'$.key')=? ORDER BY c.plan=? DESC, c.at DESC LIMIT 5`, c.ID, k.ID(), c.Plan)
	if err != nil {
		return nil
	}
	for _, o := range l {
		r, _, err := m.reader(ctx, o)
		if err != nil {
			continue
		}
		if x, err := r.Copy(ctx, o.ID); err == nil {
			return &before{x, r}
		}
		r.Close()
	}
	return nil
}

func (b *before) part(s source) []vault.Leaf {
	if b == nil {
		return nil
	}
	for _, p := range b.copy.Parts {
		if p.Kind == s.kind && p.ID == s.id {
			return p.List
		}
	}
	return nil
}

// cursor walks through the list of the last copy beside the present files. If
// the old list cannot be read, everything is simply read again.
type cursor struct {
	next func() (vault.File, error, bool)
	stop func()
	now  vault.File
	ok   bool
}

func (b *before) cursor(ctx context.Context, s source) *cursor {
	l := b.part(s)
	seq := func(yield func(vault.File, error) bool) {
		if len(l) == 0 {
			return
		}
		if err := b.r.Walk(ctx, l, "", func(f vault.File) (bool, error) { return yield(f, nil), nil }); err != nil {
			yield(vault.File{}, err)
		}
	}
	x := &cursor{}
	x.next, x.stop = iter.Pull2(seq)
	x.step()
	return x
}

func (x *cursor) step() {
	f, err, ok := x.next()
	x.now, x.ok = f, ok && err == nil
}

func (x *cursor) find(p vault.Path) (vault.File, bool) {
	for x.ok && x.now.Path.Before(p) {
		x.step()
	}
	return x.now, x.ok && x.now.Path == p
}

func (m *Module) part(j *core.Job, s source, out *vault.Writer, last *before, step func(int64), c *Copy) (vault.Part, error) {
	p := vault.Part{Kind: s.kind, ID: s.id, Name: s.name, Dir: vault.Path(s.folder.Dir), Account: s.folder.Account}
	list := out.List()
	var err error
	if s.kind == kindRecords {
		err = m.recordsPart(j, out, list, &p, step)
	} else if s.kind == kindDatabase {
		err = m.databasePart(j, s, out, list, &p, step)
	} else {
		if s.kind == kindProject {
			if pr, ok := m.projects(); ok {
				if p.Detail, err = pr.Describe(j, s.id); err != nil {
					return p, err
				}
			}
		}
		err = m.files(j, s, out, list, last, &p, step, c)
	}
	if err != nil {
		return p, err
	}
	p.List, err = list.End()
	return p, err
}

// recordsPart takes the newest checked copy of NOVA's own records and the key
// that opens the secrets in them. The key is only here, and only closed with
// the key of the copies (SCR-10).
func (m *Module) recordsPart(j *core.Job, out *vault.Writer, list *vault.List, p *vault.Part, step func(int64)) error {
	name := ""
	if l, err := copies.List(m.k.Dirs); err == nil {
		for _, c := range l {
			if c.Why != copies.Aside && m.now().Sub(core.ParseTime(c.At)) < time.Hour {
				name = c.Name
				break
			}
		}
	}
	if name == "" {
		r, ok := core.Use[interface {
			CopyRecords(ctx context.Context, why string) (copies.Copy, error)
		}](m.k, "bkp.records")
		if !ok {
			return fault.Unavailable("The copy of NOVA's records")
		}
		c, err := r.CopyRecords(j, copies.Nightly)
		if err != nil {
			return err
		}
		name = c.Name
	}
	if err := list.Add(vault.File{Path: "", Kind: "folder", Mode: 0o700, MTime: m.now().UnixNano()}); err != nil {
		return err
	}
	for _, f := range []struct{ as, path string }{{"master.key", m.k.Dirs.MasterKey()}, {"records.db", filepath.Join(copies.Dir(m.k.Dirs), name)}} {
		r, err := os.Open(f.path)
		if err != nil {
			return err
		}
		ids, n, err := out.Content(r)
		_ = r.Close()
		if err != nil {
			return err
		}
		step(n)
		p.Files, p.Bytes = p.Files+1, p.Bytes+n
		if err := list.Add(vault.File{Path: vault.Path(f.as), Kind: "file", Mode: 0o600, MTime: m.now().UnixNano(), Size: n, Pieces: ids}); err != nil {
			return err
		}
	}
	return nil
}

func (m *Module) rate() int64 {
	switch m.k.Settings.String(setLoad) {
	case "normal":
		return 100 << 20
	case "high":
		return 0
	}
	return 25 << 20
}

// files copies a folder. The worker of the account reads; what has the same
// version as in the last copy is not even opened.
func (m *Module) files(j *core.Job, s source, out *vault.Writer, list *vault.List, last *before, p *vault.Part, step func(int64), c *Copy) error {
	call, err := core.Open(j.Ctx, j.WorkerOf(s.folder.Account), work.OpRead, work.ReadIn{ScanIn: work.ScanIn{Dir: s.folder.Dir, Skip: s.folder.Skip, All: s.folder.All}, Rate: m.rate()})
	if err != nil {
		return err
	}
	defer call.Close()
	old := last.cursor(j, s)
	defer old.stop()
	for {
		msg, err := message[work.ReadMsg](call)
		if err != nil {
			return err
		}
		switch {
		case msg.Done != nil:
			_, err := call.Result()
			return err
		case msg.Entries == nil:
			return fmt.Errorf("bkp: unexpected message of the worker")
		}
		files, prev, want := make([]vault.File, len(msg.Entries)), make([]*vault.File, len(msg.Entries)), work.Want{Files: []int{}}
		for i, e := range msg.Entries {
			files[i] = fileOf(e)
			if o, ok := old.find(files[i].Path); ok && o.Kind == "file" && e.Kind == "file" {
				prev[i] = &o
			}
			if e.Kind != "file" {
				continue
			}
			if o := prev[i]; o != nil && o.Version == e.Version && e.Version != "" && o.Error == "" && !o.Changed {
				ids, err := last.r.Pieces(j, *o)
				if err == nil {
					if has, err := out.Has(ids); err != nil {
						return err
					} else if has {
						files[i].Pieces, files[i].Size, files[i].Method = ids, o.Size, o.Method
						if t := last.tables(s, o.Path); t != nil {
							addTables(p, o.Path, t)
						}
						step(o.Size)
						continue
					}
				}
			}
			want.Files = append(want.Files, i)
		}
		if err := call.Send(want); err != nil {
			return err
		}
		for _, i := range want.Files {
			if err := m.file(call, i, out, &files[i], p, step); err != nil {
				return err
			}
		}
		for i, f := range files {
			if f.Kind == "file" && f.Error == "" {
				p.Files, p.Bytes = p.Files+1, p.Bytes+f.Size
				if prev[i] != nil {
					c.Known++
					if !slices.Equal(prev[i].Pieces, f.Pieces) && !prev[i].Deep {
						c.Changed++
					}
				}
			}
			if f.Changed && len(p.Changed) < marksMax {
				p.Changed = append(p.Changed, f.Path)
			}
			if f.Error != "" && len(p.Failed) < marksMax {
				p.Failed = append(p.Failed, f.Path)
			}
			if err := list.Add(f); err != nil {
				return err
			}
		}
	}
}

func (b *before) tables(s source, path vault.Path) map[string]int64 {
	for _, p := range b.copy.Parts {
		if p.Kind == s.kind && p.ID == s.id {
			return p.Tables[string(path)]
		}
	}
	return nil
}

func addTables(p *vault.Part, path vault.Path, t map[string]int64) {
	if p.Tables == nil {
		p.Tables = map[string]map[string]int64{}
	}
	p.Tables[string(path)] = t
}

func message[T any](call *rpc.Call) (v T, err error) {
	f, err := call.Recv()
	if err != nil {
		if errors.Is(err, io.EOF) {
			err = fmt.Errorf("bkp: the worker ended too early")
		}
		return v, err
	}
	if f.Message == nil {
		return v, fmt.Errorf("bkp: unexpected data of the worker")
	}
	return v, json.Unmarshal(f.Message, &v)
}

// content is one sending of a file: data until the message End.
type content struct {
	call *rpc.Call
	rest []byte
	end  *work.End
	err  error
}

func (r *content) Read(b []byte) (int, error) {
	for len(r.rest) == 0 {
		if r.end != nil {
			return 0, io.EOF
		}
		if r.err != nil {
			return 0, r.err
		}
		f, err := r.call.Recv()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			r.err = err
			continue
		}
		if f.Message == nil {
			r.rest = f.Data
			continue
		}
		var m work.ReadMsg
		if err := json.Unmarshal(f.Message, &m); err != nil || m.End == nil {
			r.err = fmt.Errorf("bkp: unexpected message in a file")
			continue
		}
		r.end = m.End
	}
	n := copy(b, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}

func (m *Module) file(call *rpc.Call, i int, out *vault.Writer, f *vault.File, p *vault.Part, step func(int64)) error {
	msg, err := message[work.ReadMsg](call)
	if err != nil {
		return err
	}
	if msg.Begin == nil || *msg.Begin != i {
		return fmt.Errorf("bkp: another file than wanted")
	}
	for {
		r := &content{call: call}
		ids, n, err := out.Content(r)
		if err != nil {
			return err
		}
		if r.end.Again {
			continue
		}
		if r.end.Error != "" {
			f.Error = r.end.Error
			return nil
		}
		step(n)
		*f = fileOf(r.end.Entry)
		f.Pieces, f.Size, f.Changed = ids, n, r.end.Changed
		if r.end.Tables != nil {
			addTables(p, f.Path, r.end.Tables)
		}
		return nil
	}
}

func fileOf(e work.Entry) vault.File {
	return vault.File{Path: vault.Path(e.Path), Kind: e.Kind, Mode: e.Mode, Size: e.Size, MTime: e.MTime, Link: vault.Path(e.Link), Version: e.Version, Method: e.Method}
}

func entryOf(f vault.File) work.Entry {
	return work.Entry{Path: safefs.Name(f.Path), Kind: f.Kind, Mode: f.Mode, Size: f.Size, MTime: f.MTime, Link: safefs.Name(f.Link), Method: f.Method}
}

func partOf(p vault.Part) Part {
	q := Part{Kind: p.Kind, ID: p.ID, Name: p.Name, Dir: safefs.Name(p.Dir), Account: p.Account, Files: p.Files, Bytes: p.Bytes, Changed: len(p.Changed), Failed: len(p.Failed), Databases: len(p.Tables)}
	if p.Kind == kindDatabase {
		var d DatabaseInfo
		if json.Unmarshal(p.Detail, &d) == nil {
			q.Version, q.Project = d.Version, d.Project
		}
	}
	return q
}

// sample reads a copy back from the target itself: its description, every list
// that is not known by now, and some contents.
func (m *Module) sample(ctx context.Context, k *vault.Keys, t *Target, v *vault.Target, x vault.Copy) error {
	st := v.Store
	if c, ok := st.(cached); ok {
		st = c.Store
	}
	r, err := k.Read(vault.Source{Store: st, Index: v.Index})
	if err != nil {
		return err
	}
	defer r.Close()
	r.Trouble = func(_ int, id vault.ID, err error) { m.trouble(ctx, t, k.ID(), id, err) }
	got, err := r.Copy(ctx, x.ID)
	if err != nil {
		return err
	}
	for _, p := range got.Parts {
		if len(p.List) == 0 {
			return vault.ErrDamaged
		}
		leaf := p.List[rand.IntN(len(p.List))] //nolint:gosec // any choice will do
		if _, err := r.Piece(ctx, leaf.ID); err != nil {
			return err
		}
		seen, chosen := 0, []vault.File{}
		if err := r.Walk(ctx, []vault.Leaf{leaf}, leaf.First, func(f vault.File) (bool, error) {
			if len(f.Pieces) > 0 && !f.Deep {
				if seen++; len(chosen) < 5 {
					chosen = append(chosen, f)
				}
			}
			return true, nil
		}); err != nil {
			return err
		}
		for _, f := range chosen {
			if _, err := r.Piece(ctx, f.Pieces[rand.IntN(len(f.Pieces))]); err != nil { //nolint:gosec // as above
				return err
			}
		}
	}
	return nil
}

// reader opens a copy with all targets that hold it; the targets are returned
// in the same order.
func (m *Module) reader(ctx context.Context, c *Copy) (*vault.Reader, []*Target, error) {
	k, _, err := m.open(ctx, c.key)
	if err != nil {
		return nil, nil, err
	}
	var src []vault.Source
	var ts []*Target
	var last error
	for _, h := range c.Held {
		if h.State != "there" && h.State != "kept" {
			continue
		}
		t, err := m.anyTarget(ctx, h.Target)
		if err != nil {
			continue
		}
		s, err := m.store(ctx, t)
		if err != nil {
			continue
		}
		x, err := m.learned(ctx, t, c.key, s)
		if err != nil {
			last = err
			continue
		}
		src, ts = append(src, vault.Source{Store: s, Index: x}), append(ts, t)
	}
	if len(src) == 0 && last != nil {
		return nil, nil, explain(last)
	}
	if len(src) == 0 {
		return nil, nil, fault.New(404, "BKP-GONE", "This copy lies at no target any more.", "Choose another moment.")
	}
	r, err := k.Read(src...)
	return r, ts, err
}

// prune removes the copies that the rule lets go, and then frees their pieces
// (BKP-06).
func (m *Module) prune(ctx context.Context, p *Plan, k *vault.Keys) error {
	l, err := m.copies(ctx, `WHERE c.plan=? AND c.state IN ('complete','tested','damaged')`, p.ID)
	if err != nil {
		return err
	}
	by := map[string]*Copy{}
	for _, c := range l {
		by[c.ID] = c
	}
	gone := 0
	for _, f := range fates(l, p.Keep, m.now()) {
		if f.Stays {
			continue
		}
		if err := m.takeAway(ctx, by[f.ID]); err != nil {
			return err
		}
		gone++
	}
	if gone > 0 {
		if err := m.k.Audit.System(ctx, "backups.prune", "BKP-06", p.object(), core.Data{"removed": gone}); err != nil {
			return err
		}
	}
	return m.clean(ctx, k)
}

// takeAway removes a copy from all targets. Where that is refused, the rules of
// the storage decide.
func (m *Module) takeAway(ctx context.Context, c *Copy) error {
	if m.using(c.ID) {
		return nil // somebody restores from it; the next run removes it
	}
	left := false
	for i := range c.Held {
		h := &c.Held[i]
		if h.State == "absent" || h.State == "gone" {
			continue
		}
		t, err := m.anyTarget(ctx, h.Target)
		if err != nil {
			continue
		}
		if t.Expires > 0 && core.ParseTime(c.At).AddDate(0, 0, t.Expires).Before(m.now()) {
			h.State = "gone"
			continue
		}
		s, err := m.store(ctx, t)
		if err != nil {
			return err
		}
		switch err := s.Delete(ctx, "copies/"+c.ID); {
		case err == nil, errors.Is(err, vault.ErrAbsent):
			h.State = "gone"
		case errors.Is(err, vault.ErrKept):
			h.State, left = "kept", true
		default:
			left = true
			m.failedAt(ctx, t, err)
		}
	}
	if err := m.saveCopy(ctx, c); err != nil || left {
		return err
	}
	if c.State == running {
		return nil
	}
	return m.become(ctx, c, removed)
}

// clean frees pieces that no copy needs, for each target and key, at most once
// a day. What is still missing in the index is no reason to remove anything.
func (m *Module) clean(ctx context.Context, k *vault.Keys) error {
	ts, err := m.targets(ctx, ``)
	if err != nil {
		return err
	}
	if t, err := m.anyTarget(ctx, localID); err == nil {
		ts = append(ts, t)
	}
	for _, t := range ts {
		if t.Look == nil || !t.Look.Deletes || t.Error != nil {
			continue
		}
		at := t.ID + ":" + k.ID()
		m.mu.Lock()
		early := m.now().Sub(m.cleaned[at]) < 20*time.Hour
		m.mu.Unlock()
		if early {
			continue
		}
		v, err := m.vaultOf(ctx, t, k.ID(), 0)
		if err != nil {
			return err
		}
		ids, err := vault.Copies(ctx, v.Store)
		if err != nil {
			return err
		}
		// Copies of other keys are none of our business.
		own, err := m.ours(ctx, ids, k, v)
		if err != nil {
			return err
		}
		o, err := k.Clean(ctx, v, own, m.now())
		if errors.Is(err, vault.ErrAbsent) {
			err = errors.Join(err, m.index(t, k.ID()).doubt(ctx))
		}
		if err != nil {
			return err
		}
		m.mu.Lock()
		m.cleaned[at] = m.now()
		m.mu.Unlock()
		if o.Packs > 0 {
			m.k.Log.Info("pieces of old copies were freed", "target", t.ID, "bytes", o.Freed, "packs", o.Packs)
		}
	}
	return tidyCache(m.cache())
}

// ours returns the copies at the target that this key opens. A copy that our
// records count to this key but that does not open stops the cleaning.
func (m *Module) ours(ctx context.Context, ids []string, k *vault.Keys, v *vault.Target) ([]string, error) {
	r, err := k.Read(vault.Source{Store: v.Store, Index: v.Index})
	if err != nil {
		return nil, err
	}
	defer r.Close()
	var out []string
	for _, id := range ids {
		if c, err := m.copyOf(ctx, id); err == nil {
			if c.key == k.ID() {
				out = append(out, id)
			}
			continue
		}
		_, err := r.Copy(ctx, id)
		if err == nil {
			out = append(out, id)
		} else if !errors.Is(err, vault.ErrDamaged) {
			return nil, err
		}
	}
	return out, nil
}

func hostName() string { n, _ := os.Hostname(); return strings.TrimSpace(n) }
