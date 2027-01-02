package app

import (
	"archive/tar"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/app/shelf"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/rpc"
)

// The data of an application as one file: a tar archive that begins with a
// short description, and then has each volume in a folder of its own. It is
// what people save (APP-04) and what backups hold (APP-02).

const (
	describedIn = "nova-app.json"
	passLife    = 2 * time.Minute
)

type described struct {
	Entry   string   `json:"entry"`
	Name    string   `json:"name"`
	Version string   `json:"version"`
	At      string   `json:"at"`
	Base    string   `json:"base"`
	File    string   `json:"file"`
	Volumes []string `json:"volumes"`
	// Secrets are only in a backup, which is encrypted: without them, a
	// database would not open on another server.
	Secrets map[string]string `json:"secrets,omitempty"`
}

// still takes a copy of all volumes of one moment. The application stands
// still only while the volumes are copied, not while they are read.
func (m *Module) still(c *core.Ctx, r *record) (out map[string]string, drop func(), err error) {
	x, err := m.ctr()
	if err != nil {
		return nil, nil, err
	}
	out = map[string]string{}
	names := []string{}
	drop = func() {
		if err := x.AppDrop(c, r.Engine, names...); err != nil {
			m.k.Log.Warn("a copy for reading was not removed", "app", r.Name, "err", err)
			return // sweep tries again
		}
		for _, n := range names {
			_, _ = m.k.Records.Exec(context.WithoutCancel(c), `DELETE FROM app_snap WHERE engine=? AND volume=?`, r.Engine, n)
		}
	}
	done := make(chan error, 1)
	// A job of its own, so that nobody updates or removes it meanwhile.
	_, err = m.k.Jobs.Start(c, core.JobSpec{Kind: "store.still", Title: "Copy the data of “" + r.Name + "”", Object: r.object(), Locks: r.locks()}, func(j *core.Job) (_ any, err error) {
		defer func() { done <- err }()
		now, err := m.get(j, r.ID)
		if err != nil {
			return nil, err
		}
		*r = *now
		end := "_" + strings.ToLower(core.NewID()[:6])
		j.Step("Stopping")
		halted, err := x.AppHalt(j.Ctx, r.Engine, r.Stack)
		defer func() {
			j.Step("Starting")
			err = errors.Join(err, x.AppResume(j.Ctx, halted))
		}()
		if err != nil {
			return nil, err
		}
		j.Step("Copying")
		for _, k := range sorted(r.Volumes) {
			to := r.Stack + "_" + k + end
			if _, err := m.k.Records.Exec(j, `INSERT INTO app_snap VALUES (?,?)`, r.Engine, to); err != nil {
				return nil, err
			}
			names = append(names, to)
			if err := x.AppCopy(j.Ctx, r.Engine, r.Volumes[k], to, r.Project); err != nil {
				return nil, err
			}
			out[k] = to
		}
		return nil, nil
	})
	if err != nil {
		return nil, nil, err
	}
	if err := <-done; err != nil {
		drop()
		return nil, nil, err
	}
	return out, drop, nil
}

// sweep removes copies that a crash has left.
func (m *Module) sweep(ctx context.Context) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT engine, volume FROM app_snap`)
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
	if rows.Err() != nil || len(l) == 0 {
		return
	}
	x, err := m.ctr()
	if err != nil {
		return
	}
	c := m.k.System(ctx, "store.tend", "APP-03")
	for range 60 {
		if slices.Contains(x.AppEngines(), l[0][0]) {
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
	for _, v := range l {
		if x.AppDrop(c, v[0], v[1]) == nil {
			_, _ = m.k.Records.Exec(ctx, `DELETE FROM app_snap WHERE engine=? AND volume=?`, v[0], v[1])
		}
	}
}

// write makes the archive of copies that still has made.
func (m *Module) write(c *core.Ctx, r *record, copies map[string]string, secrets map[string]string, to io.Writer) error {
	x, err := m.ctr()
	if err != nil {
		return err
	}
	w := tar.NewWriter(to)
	head, err := json.MarshalIndent(described{r.Entry.ID, r.Name, r.Version, core.FormatTime(m.now()), r.Base, r.File, sorted(copies), secrets}, "", " ")
	if err != nil {
		return err
	}
	if err := w.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: describedIn, Mode: 0o600, Size: int64(len(head)), ModTime: m.now(), Format: tar.FormatPAX}); err != nil {
		return err
	}
	if _, err := w.Write(head); err != nil {
		return err
	}
	for _, k := range sorted(copies) {
		pr, pw := io.Pipe()
		go func() { _ = pw.CloseWithError(x.AppPack(c, r.Engine, copies[k], pw)) }()
		err := func() error {
			in := tar.NewReader(pr)
			for {
				h, err := in.Next()
				if errors.Is(err, io.EOF) {
					_, err = io.Copy(io.Discard, pr) // and the end of the other side
					return err
				}
				if err != nil {
					return err
				}
				h.Name = "volumes/" + k + "/" + h.Name
				if err := w.WriteHeader(h); err != nil {
					return err
				}
				if _, err := io.Copy(w, in); err != nil { //nolint:gosec // as large as the volume, which is ours
					return err
				}
			}
		}()
		_ = pr.CloseWithError(errors.Join(err, io.ErrClosedPipe))
		if err != nil {
			return err
		}
	}
	return w.Close()
}

// ---- saving as a file -----------------------------------------------------------

type PassOut struct {
	Pass string `json:"pass"`
}

type PassIn struct {
	Pass string `json:"pass"`
}

// FileHead is the first message of the stream; the bytes follow.
type FileHead struct {
	Name string `json:"name"`
	Size int64  `json:"size"` // -1: not known before
}

func (m *Module) save1(c *core.Ctx, in NamedIn) (PassOut, error) {
	if c.Session == nil || c.Person == nil {
		return PassOut{}, fault.Forbidden("store.install")
	}
	r, err := m.named(c, in, ready, unready)
	if err != nil {
		return PassOut{}, err
	}
	if len(r.Volumes) == 0 {
		return PassOut{}, fault.New(409, "APP-NO-DATA", "“"+r.Name+"” keeps no data.", "There is nothing to save.")
	}
	p, now := rand.Text(), m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, x := range m.passes {
		if now.After(x.until) {
			delete(m.passes, k)
		}
	}
	m.passes[p] = pass{r.ID, c.Session.ID, c.Person.ID, now.Add(passLife)}
	return PassOut{p}, nil
}

func (m *Module) fetch(c *core.Ctx, in PassIn, s *rpc.Stream) error {
	m.mu.Lock()
	p, ok := m.passes[in.Pass]
	mine := ok && c.Session != nil && c.Person != nil && p.session == c.Session.ID && p.person == c.Person.ID
	if mine {
		delete(m.passes, in.Pass)
	}
	m.mu.Unlock()
	if !mine || m.now().After(p.until) {
		return fault.New(403, "APP-PASS", "This download is no longer allowed.", "Choose “Save the data” again.")
	}
	r, err := m.seen(c, p.app, "store.install", ready, unready)
	if err != nil {
		return err
	}
	copies, drop, err := m.still(c, r)
	if err != nil {
		return err
	}
	defer drop()
	if err := s.Send(FileHead{r.Stack + "-" + m.now().Format("2006-01-02") + ".tar", -1}); err != nil {
		return err
	}
	if err := m.write(c, r, copies, nil, s); err != nil {
		return err
	}
	// Only a whole file counts as saved.
	r, err = m.get(c, p.app)
	if err != nil {
		return err
	}
	r.Exported = core.FormatTime(m.now())
	return m.save(c, r)
}

// ---- backups -----------------------------------------------------------------------

// forBackups is offered to BKP as "bkp.apps".
type forBackups struct{ m *Module }

func (b forBackups) find(ctx context.Context, id string) (*record, error) {
	r, err := b.m.get(ctx, strings.TrimPrefix(id, plans.AppData))
	if err == nil && (r.State == kept || len(r.Volumes) == 0) {
		return nil, fault.NotFound()
	}
	return r, err
}

func (b forBackups) All(ctx context.Context) []plans.Database {
	out := []plans.Database{}
	l, _ := b.m.all(ctx)
	for _, r := range l {
		if r.State != kept && r.State != installing && len(r.Volumes) > 0 {
			out = append(out, plans.Database{ID: plans.AppData + r.ID, Name: r.Name, Project: r.Project, Bytes: -1})
		}
	}
	return out
}

func (b forBackups) Sees(p *core.Person, id string) bool {
	r, err := b.find(context.Background(), id)
	return err == nil && b.m.k.MayAt(p, "store.browse", r.object())
}

func (b forBackups) Dump(c *core.Ctx, id string, to io.Writer) (out plans.DatabaseInfo, err error) {
	r, err := b.find(c, id)
	if err != nil {
		return out, err
	}
	if r.State != ready && r.State != unready {
		return out, fault.New(409, "APP-BUSY", "Something is being done with “"+r.Name+"” at the moment.", "The next backup has it again.")
	}
	copies, drop, err := b.m.still(c, r)
	if err != nil {
		return out, err
	}
	defer drop()
	secrets, err := b.m.hoard(c, r)
	if err != nil {
		return out, err
	}
	return plans.DatabaseInfo{Kind: "app", Version: r.Version, Number: 1, Database: r.Name, Project: r.Project}, b.m.write(c, r, copies, secrets, to)
}

// Try cannot start a second one beside the first; the copy is read and
// compared as a file instead.
func (b forBackups) Try(*core.Ctx, string, plans.DatabaseInfo, int64, func(io.Writer) error) (int64, error) {
	return -1, nil
}

func (b forBackups) Beside(*core.Ctx, string, plans.DatabaseInfo, int64, func(io.Writer) error, string) (string, error) {
	return "", fault.New(409, "APP-BESIDE", "An application is not copied beside itself.", "Bring its data back in the App store, under “Copies”.")
}

type CopiesOut struct {
	Copies []plans.DatabaseCopy `json:"copies"`
}

func (m *Module) copies(c *core.Ctx, in AppIn) (CopiesOut, error) {
	out := CopiesOut{Copies: []plans.DatabaseCopy{}}
	r, err := m.seen(c, in.App, "store.install")
	if err != nil {
		return out, err
	}
	b, ok := m.bkp()
	if !ok || !c.MayAt("backups.restore", r.object()) {
		return out, nil
	}
	l, err := b.DatabaseCopies(c, plans.AppData+r.ID)
	out.Copies = append(out.Copies, l...)
	return out, err
}

// RestoreIn brings a backup back into the application.
type RestoreIn struct {
	App  string `json:"app"`
	Name string `json:"name"`
	Copy string `json:"copy"`
}

func (in RestoreIn) Object() core.Object { return NamedIn{in.App, in.Name}.Object() }

func (m *Module) restore(c *core.Ctx, in RestoreIn) (none core.JobInfo, err error) {
	r, err := m.named(c, NamedIn{in.App, in.Name}, ready, unready)
	if err != nil {
		return none, err
	}
	if !c.MayAt("backups.restore", r.object()) {
		return none, fault.Forbidden("backups.restore")
	}
	b, ok := m.bkp()
	if !ok {
		return none, fault.Unavailable("Backups")
	}
	o, err := b.OpenDatabase(c, in.Copy, plans.AppData+r.ID) // so that a missing one is told here
	if err != nil {
		return none, err
	}
	o.Close()
	c.Note("moment", core.FormatTime(o.At))
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "store.restore", Title: "Bring the data of “" + r.Name + "” back", Object: r.object(), CanStop: true, StopEffect: "The present data stay.", Locks: r.locks()}, func(j *core.Job) (any, error) {
		r, err := m.get(j, r.ID)
		if err != nil {
			return nil, err
		}
		o, err := b.OpenDatabase(j, in.Copy, plans.AppData+r.ID)
		if err != nil {
			return nil, err
		}
		defer o.Close()
		return m.restoreRun(j, r, func(w io.Writer) error { return o.Read(j, w) })
	})
}

func damaged(err error) error {
	return fault.New(422, "APP-COPY", "This copy cannot be read completely.", "The present data stay. Choose an earlier copy.").WithDetail(err.Error())
}

func (m *Module) restoreRun(j *core.Job, r *record, read func(io.Writer) error) (out UpdateDone, err error) {
	pr, pw := io.Pipe()
	defer pr.Close()
	go func() { _ = pw.CloseWithError(read(pw)) }()
	in := tar.NewReader(pr)
	h, err := in.Next()
	if err != nil || h.Name != describedIn || h.Size > 4*shelf.MaxFile {
		return out, damaged(errors.Join(err, errors.New("it has no description")))
	}
	var d described
	if err := json.NewDecoder(io.LimitReader(in, h.Size)).Decode(&d); err != nil || d.Entry != r.Entry.ID {
		return out, damaged(errors.Join(err, errors.New("it belongs to another application")))
	}
	have, err := m.hoard(j.Ctx, r)
	if err != nil {
		return out, err
	}
	for k, v := range d.Secrets {
		if have[k] != v {
			return out, fault.New(409, "APP-COPY-SECRET", "This copy was made with other passwords than the application has now.", "Its data would not open.")
		}
	}
	next := *r
	next.Version, next.Base, next.File = d.Version, d.Base, d.File
	x, err := m.ctr()
	if err != nil {
		return out, err
	}
	h, err = in.Next()
	fill := func(j *core.Job, key, to string) error {
		if !slices.Contains(d.Volumes, key) {
			return damaged(errors.New("the volume " + key + " is missing"))
		}
		j.Step("Bringing the data back")
		qr, qw := io.Pipe()
		done := make(chan error, 1)
		go func() {
			err := x.AppUnpack(j.Ctx, api.VolumeUnpackIn{VolumeIn: api.VolumeIn{Engine: r.Engine, Name: to}, Stack: r.Stack, Key: key, Project: r.Project}, qr)
			_ = qr.CloseWithError(errors.Join(err, io.ErrClosedPipe))
			done <- err
		}()
		w := tar.NewWriter(qw)
		werr := func() error {
			for ; err == nil; h, err = in.Next() {
				name, ok := strings.CutPrefix(h.Name, "volumes/"+key+"/")
				if !ok {
					return w.Close() // the next volume begins
				}
				h.Name = name
				if e := w.WriteHeader(h); e != nil {
					return e
				}
				if _, e := io.Copy(w, in); e != nil { //nolint:gosec // a copy of our own, checked piece by piece
					return e
				}
			}
			if !errors.Is(err, io.EOF) {
				return damaged(err)
			}
			if _, e := io.Copy(io.Discard, pr); e != nil { // a copy that broke off
				return damaged(e)
			}
			return w.Close()
		}()
		_ = qw.CloseWithError(werr) // nil is the plain end
		uerr := <-done
		if werr != nil && !errors.Is(werr, io.ErrClosedPipe) {
			return werr
		}
		return uerr
	}
	out = UpdateDone{App: r.ID, From: r.Version, To: d.Version}
	if err := m.exchange(j, r, &next, "restore", fill); err != nil {
		return out, err
	}
	out.Copy = next.Copies[len(next.Copies)-1].Until
	return out, nil
}

func (m *Module) dataActions() {
	k := m.k
	// The whole data leave the server, so it asks as for a restore into a file.
	core.Handle(k, core.Action{Name: "store.data", Feature: "APP-04", Risk: core.Critical, Sensitive: true}, m.save1)
	core.Stream(k, core.Action{Name: "store.data.fetch", Feature: "APP-04", Risk: core.View, Fresh: core.No, Sensitive: true}, m.fetch)
	core.Handle(k, core.Action{Name: "store.copies", Feature: "APP-02", Permission: "store.install", Risk: core.View, Fresh: core.No}, m.copies)
	core.Handle(k, core.Action{Name: "store.restore", Feature: "APP-02", Risk: core.Destroy, Timeout: 2 * time.Minute}, m.restore)
}
