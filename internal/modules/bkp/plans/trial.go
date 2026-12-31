package plans

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/bkp/copies"
	"github.com/nova-desktop/nova/internal/vault"
	work "github.com/nova-desktop/nova/internal/worker/bkp"
)

// Limits of one restore test. What is larger is tested in turns, because the
// choice is another one each time.
const (
	testBytes  = 4 << 30
	testFiles  = 200 // of each part
	testSample = 256 << 20
	testRoom   = 2 << 30 // stays free on the disk
)

type PlanRef struct {
	Plan string `json:"plan"`
}

func (in PlanRef) Object() core.Object { return core.Object{Kind: "backup-plan", ID: in.Plan} }

func (m *Module) testNow(c *core.Ctx, in PlanRef) (core.JobInfo, error) {
	p, err := m.plan(c, in.Plan)
	if err != nil {
		return core.JobInfo{}, err
	}
	c.Target = p.object()
	l, err := m.copies(c, `WHERE c.plan=? AND c.state IN ('complete','tested') LIMIT 1`, p.ID)
	if err != nil {
		return core.JobInfo{}, err
	}
	if len(l) == 0 {
		return core.JobInfo{}, fault.New(409, "BKP-NO-COPY", "This plan has no copy yet.", "Back up now, then test it.")
	}
	return m.startTest(c, p)
}

func (m *Module) startTest(c *core.Ctx, p *Plan) (core.JobInfo, error) {
	i, err := m.k.Jobs.Start(c, core.JobSpec{Kind: "backups.test", Title: "Test restoring “" + p.Name + "”", Object: p.object(), CanStop: true, StopEffect: "Nothing was changed; the test does not count.", Locks: []string{lockName}, Heavy: true},
		func(j *core.Job) (any, error) { return m.trial(j, p.ID) })
	if err != nil && fault.From(err).Code == "BUSY" {
		if b := m.busy(); b != nil {
			return i, b
		}
	}
	return i, err
}

// trial takes the way of a real disaster: it reads the newest copy from a
// target and not from this server, opens it with the kept key, and compares it
// with what was written down when the copy was made (BKP-11).
func (m *Module) trial(j *core.Job, plan string) (any, error) {
	p, err := m.plan(j, plan)
	if err != nil {
		return nil, err
	}
	l, err := m.copies(j, `WHERE c.plan=? AND c.state IN ('complete','tested') ORDER BY c.at DESC LIMIT 1`, p.ID)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, fault.New(409, "BKP-NO-COPY", "This plan has no copy yet.", "Back up now, then test it.")
	}
	c := l[0]
	m.mu.Lock()
	m.reading[c.ID]++
	m.mu.Unlock()
	defer func() { m.mu.Lock(); m.reading[c.ID]--; m.mu.Unlock() }()
	t := Test{ID: core.NewID(), Plan: p.ID, Copy: c.ID, At: core.FormatTime(m.now()), CopyAt: c.At, Checks: []Check{}}
	target, err := m.turn(j, p, c)
	if err != nil {
		return nil, err
	}
	t.Target = target.ID
	err = m.try(j, c, target, &t)
	if j.Err() != nil {
		return nil, j.Err()
	}
	if err != nil && !broken(err) && !errors.Is(err, vault.ErrFormat) && !errors.Is(err, vault.ErrKey) {
		// The target did not answer: that says nothing about the copy.
		m.failedAt(j, target, err)
		p.NextTest = core.FormatTime(m.now().Add(6 * time.Hour))
		return nil, errors.Join(explain(err), m.saveNextTest(j, p))
	}
	hurt := broken(err) || slices.ContainsFunc(t.Checks, func(k Check) bool { return k.Why == "damaged" })
	if hurt {
		// Damage is rarely alone. Everything is read once, so that the next copy
		// brings all that is broken and not only what this test has met.
		if e := m.verify(j, target, c.key); e != nil {
			if j.Err() != nil {
				return nil, j.Err()
			}
			m.k.Log.Warn("a damaged target could not be read completely", "target", target.ID, "err", e)
		}
	}
	t.OK, t.Ended = err == nil, core.FormatTime(m.now())
	for _, k := range t.Checks {
		t.OK = t.OK && k.OK
	}
	if !t.OK {
		t.Error = failure(t, err)
	}
	b, err := json.Marshal(t)
	if err != nil {
		return nil, err
	}
	after := context.WithoutCancel(j)
	if err := m.exec(after, `INSERT INTO bkp_tests VALUES (?,?,?,?,?)`, t.ID, t.Plan, t.Copy, t.At, string(b)); err != nil {
		return nil, err
	}
	err = m.exec(after, `DELETE FROM bkp_tests WHERE plan=?1 AND id NOT IN (SELECT id FROM bkp_tests WHERE plan=?1 ORDER BY at DESC LIMIT 100)`, p.ID)
	if t.OK {
		c.Tested = t.Ended
		if h := c.at(target.ID); h != nil {
			h.CheckedAt = t.Ended
		}
		err = errors.Join(err, m.saveCopy(after, c), m.become(after, c, tested))
	} else if h := c.at(target.ID); h != nil {
		h.State, h.Error = "absent", t.Error.Message
		err = errors.Join(err, m.saveCopy(after, c))
		if !slices.ContainsFunc(c.Held, func(h Held) bool { return h.State == "there" }) {
			err = errors.Join(err, m.become(after, c, damaged))
		}
	}
	// The plan may have been changed during the test.
	if q, e := m.plan(after, p.ID); e == nil {
		q.NextTest = stamp(q.testAfter(m.now()))
		if !t.OK {
			q.NextTest = core.FormatTime(m.now().Add(time.Hour))
		}
		err = errors.Join(err, m.saveNextTest(after, q))
		p = q
	}
	if err != nil {
		return nil, err
	}
	_ = m.k.Audit.System(after, "backups.test", "BKP-11", p.object(), core.Data{"ok": t.OK, "files": t.Files, "bytes": t.Bytes, "copy": c.At})
	m.k.Emit("backup.test-finished", p.object(), core.Data{"ok": t.OK, "files": t.Files, "bytes": t.Bytes, "result": map[bool]string{true: "passed", false: "failed"}[t.OK]})
	m.watchAll(after)
	if !t.OK {
		// The next copy is made at once and stores again what was damaged.
		m.soon(after, p.ID)
		return nil, t.Error
	}
	return t, nil
}

func (m *Module) verify(j *core.Job, t *Target, key string) error {
	k, _, err := m.open(j, key)
	if err != nil {
		return err
	}
	place, err := m.whole(j, t)
	if err != nil {
		return err
	}
	x := m.index(t, key)
	total, done := int64(0), int64(0)
	if err := x.s.Read().QueryRowContext(j, `SELECT coalesce(sum(size),0) FROM packs WHERE target=?`, x.target).Scan(&total); err != nil {
		return err
	}
	j.Step("Looking for further damage")
	return k.Verify(j, vault.Source{Store: m.reach(place), Index: x}, func(pack string, ids []vault.ID) error {
		m.k.Log.Error("pieces of the copies are damaged", "target", t.ID, "pack", pack, "pieces", len(ids))
		return x.loseIn(j, pack, ids)
	}, func(n int64) { done += n; j.Progress(done, total, "bytes") })
}

// failure says in one sentence what did not fit.
func failure(t Test, err error) *fault.Fault {
	f := fault.Spec("BKP-11-E1")
	f.Message = "The restore test failed: part of the copy is damaged."
	if err != nil && !broken(err) {
		f.Message = "The restore test failed. " + fault.From(explain(err)).Message
	}
	for _, k := range t.Checks {
		if k.OK {
			continue
		}
		switch k.What {
		case "database":
			f.Message = fmt.Sprintf("The restore test failed: the database “%s” of “%s” is not complete.", k.Name, k.Part)
			if k.Why == "table" {
				f.Message = fmt.Sprintf("The restore test failed: the table “%s” of “%s” is not complete.", k.Name, k.Part)
			}
		case "records":
			f.Message = "The restore test failed: NOVA's own records cannot be opened."
		default:
			f.Message = fmt.Sprintf("The restore test failed: files of “%s” are damaged.", k.Part)
		}
		return f.With("test", t.ID)
	}
	return f.With("test", t.ID)
}

// turn chooses the target that was not tested for the longest time.
func (m *Module) turn(ctx context.Context, p *Plan, c *Copy) (*Target, error) {
	l, err := m.tests(ctx, `WHERE plan=? ORDER BY at DESC LIMIT 50`, p.ID)
	if err != nil {
		return nil, err
	}
	var best *Target
	at := ""
	for _, h := range c.Held {
		if h.State != "there" || h.Target == localID {
			continue
		}
		t, err := m.target(ctx, h.Target)
		if err != nil {
			continue
		}
		last := ""
		if i := slices.IndexFunc(l, func(x Test) bool { return x.Target == h.Target }); i >= 0 {
			last = l[i].At
		}
		if best == nil || last < at {
			best, at = t, last
		}
	}
	if best == nil {
		return nil, fault.New(409, "BKP-NO-TARGET", "The newest copy does not lie at a target yet.", "Look at the targets, then test again.")
	}
	return best, nil
}

func (m *Module) try(j *core.Job, c *Copy, t *Target, out *Test) error {
	k, _, err := m.open(j, c.key)
	if err != nil {
		return err
	}
	place, err := m.whole(j, t)
	if err != nil {
		return err
	}
	st := m.reach(place)
	idx, err := m.learned(j, t, c.key, st)
	if err != nil {
		return err
	}
	r, err := k.Read(vault.Source{Store: st, Index: idx})
	if err != nil {
		return err
	}
	defer r.Close()
	r.Whole = true
	r.Trouble = func(_ int, id vault.ID, err error) { m.trouble(j, t, c.key, id, err) }
	x, err := r.Copy(j, c.ID)
	if err != nil {
		return err
	}
	left := int64(testBytes)
	var first error
	for _, i := range rand.Perm(len(x.Parts)) { //nolint:gosec // any order will do
		p := x.Parts[i]
		j.Step("Testing " + p.Name)
		var err error
		if p.Kind == kindRecords {
			err = m.tryRecords(j, r, p, out)
		} else if p.Kind == kindDatabase {
			err = m.tryDatabase(j, r, p, out, &left)
		} else {
			err = errors.Join(m.tryDatabases(j, r, p, out, &left), m.tryFiles(j, r, p, out))
		}
		if err != nil {
			if !broken(err) || j.Err() != nil {
				return err
			}
			first = errors.Join(first, err)
		}
	}
	return first
}

// tryDatabases opens the databases of a part in the worker and counts them.
func (m *Module) tryDatabases(j *core.Job, r *vault.Reader, p vault.Part, out *Test, left *int64) error {
	paths := []string{}
	for f := range p.Tables {
		paths = append(paths, f)
	}
	rand.Shuffle(len(paths), func(a, b int) { paths[a], paths[b] = paths[b], paths[a] })
	for _, path := range paths {
		f, ok, err := r.Find(j, p.List, vault.Path(path))
		if err != nil {
			return err
		}
		c := Check{Part: p.Name, What: "database", Name: path}
		if !ok {
			c.Why = "absent"
			out.Checks = append(out.Checks, c)
			continue
		}
		if f.Size > *left {
			continue
		}
		got, err := m.count(j, r, p.Account, f)
		if err != nil {
			if broken(err) {
				c.Why = "damaged"
				out.Checks = append(out.Checks, c)
				continue
			}
			switch x := fault.From(err); x.Code {
			case "BKP-NO-SPACE":
				// A smaller one may still fit.
				j.Logf("%s: %s", path, fault.Spec("BKP-11-E2").Message)
				continue
			case "NO-ACCOUNT", "PART-UNAVAILABLE":
				j.Logf("%s: %s", path, x.Message)
				continue
			}
			return err
		}
		*left -= f.Size
		out.Files, out.Bytes = out.Files+1, out.Bytes+f.Size
		c.OK = got.OK
		if !got.OK {
			c.Why = "damaged"
		}
		for t, n := range p.Tables[path] {
			c.N += n
			if g, ok := got.Tables[t]; !ok || g != n {
				c.OK, c.Why, c.Name = false, "table", t
				break
			}
		}
		out.Checks = append(out.Checks, c)
	}
	return nil
}

func (m *Module) count(j *core.Job, r *vault.Reader, account string, f vault.File) (work.CountOut, error) {
	call, err := core.Open(j.Ctx, j.WorkerOf(account), work.OpCount, work.CountIn{Size: f.Size})
	if err != nil {
		return work.CountOut{}, err
	}
	defer call.Close()
	if err := r.File(j, f, call); err != nil {
		if !broken(err) {
			if _, e := call.Result(); e != nil && j.Err() == nil {
				return work.CountOut{}, e
			}
		}
		return work.CountOut{}, err
	}
	if err := call.CloseSend(); err != nil {
		return work.CountOut{}, err
	}
	o, err := message[work.CountOut](call)
	if err != nil {
		return o, err
	}
	_, err = call.Result()
	return o, err
}

type nothing struct{ n int64 }

func (w *nothing) Write(b []byte) (int, error) { w.n += int64(len(b)); return len(b), nil }

// tryFiles reads a sample of files. The name of each piece is the fingerprint
// of its content, so whatever can be read is right.
func (m *Module) tryFiles(j *core.Job, r *vault.Reader, p vault.Part, out *Test) error {
	seen, sample := 0, []vault.File{}
	// The whole list is read: without it, nothing of the part can be found.
	if err := r.Walk(j, p.List, "", func(f vault.File) (bool, error) {
		if f.Kind != "file" || f.Error != "" && len(f.Pieces) == 0 {
			return true, nil
		}
		seen++
		if len(sample) < testFiles {
			sample = append(sample, f)
		} else if i := rand.IntN(seen); i < testFiles { //nolint:gosec // any choice will do
			sample[i] = f
		}
		return true, nil
	}); err != nil {
		if broken(err) {
			out.Checks = append(out.Checks, Check{Part: p.Name, What: "files", Why: "list"})
		}
		return err
	}
	c := Check{Part: p.Name, What: "files", OK: true}
	if seen != p.Files {
		c.OK, c.Why = false, "count"
	}
	sum := int64(0)
	for _, f := range sample {
		if sum > 0 && sum+f.Size > testSample {
			continue
		}
		w := &nothing{}
		err := r.File(j, f, w)
		if err != nil && !broken(err) {
			return err
		}
		if err != nil || w.n != f.Size {
			c.OK, c.Why, c.Name = false, "damaged", string(f.Path)
			break
		}
		sum += f.Size
		c.N++
	}
	out.Files, out.Bytes, out.Checks = out.Files+int(c.N), out.Bytes+sum, append(out.Checks, c)
	return nil
}

// tryRecords opens NOVA's own records with the key from the copy.
func (m *Module) tryRecords(j *core.Job, r *vault.Reader, p vault.Part, out *Test) error {
	c := Check{Part: p.Name, What: "records"}
	dir := filepath.Join(m.k.Dirs.Core(), "copies-test")
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	free, err := copies.Space(dir)
	if err != nil {
		return err
	}
	if free < 2*p.Bytes+testRoom/4 {
		j.Logf("%s", fault.Spec("BKP-11-E2").Message)
		return nil
	}
	same := false
	for _, n := range []vault.Path{"master.key", "records.db"} {
		f, ok, err := r.Find(j, p.List, n)
		if err != nil {
			return err
		}
		if !ok {
			c.Why = "absent"
			out.Checks = append(out.Checks, c)
			return nil
		}
		w, err := os.OpenFile(filepath.Join(dir, string(n)), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		err = r.File(j, f, w)
		if err = errors.Join(err, w.Close()); err != nil {
			return err
		}
		if n == "master.key" {
			a, err1 := os.ReadFile(filepath.Join(dir, string(n)))
			b, err2 := os.ReadFile(m.k.Dirs.MasterKey())
			if err := errors.Join(err1, err2); err != nil {
				return err
			}
			same = string(a) == string(b)
		}
		out.Files, out.Bytes = out.Files+1, out.Bytes+f.Size
	}
	if err := openRecords(j, filepath.Join(dir, "records.db")); err != nil {
		c.Why = "damaged"
	} else if c.OK = same; !same {
		c.Why = "key" // the master key was changed since; a new copy has the new one
	}
	out.Checks = append(out.Checks, c)
	return nil
}

func openRecords(ctx context.Context, path string) error {
	s, err := core.OpenCopy(path)
	if err != nil {
		return err
	}
	return errors.Join(s.Check(ctx), s.Close())
}
