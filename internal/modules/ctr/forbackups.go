package ctr

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/looker"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
)

// Backups of single volumes (CTR-18). BKP carries them as one file each, a tar
// archive of everything in the volume with its owners and rights. A volume that
// is in use is copied inside the engine first, so that what reads it does not
// see it change. Databases have a better way: what DBS or the App store copies
// by its own method is left out here.

const volumesFresh = 20 * time.Second

// forBackups is offered to BKP as "bkp.volumes".
type forBackups struct{ m *Module }

type volumesLook struct {
	at time.Time
	l  []VolumeView
}

func volumeID(r VolumeRef) string { return plans.VolumeData + r.Engine + "/" + r.Name }

func volumeOfID(id string) (r VolumeRef, ok bool) {
	rest, ok := strings.CutPrefix(id, plans.VolumeData)
	r.Engine, r.Name, _ = strings.Cut(rest, "/")
	return r, ok && r.Engine != "" && r.Name != ""
}

// volumesNow are the volumes of one engine. BKP asks many times in a row.
func (m *Module) volumesNow(ctx context.Context, engine string) []VolumeView {
	m.mu.Lock()
	k, ok := m.volumesSeen[engine]
	m.mu.Unlock()
	if ok && time.Since(k.at) < volumesFresh {
		return k.l
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	l, err := m.volumeViews(m.k.System(ctx, "volumes.list", "CTR-18"), engine, nil)
	if err != nil {
		return k.l // what was known, or nothing
	}
	m.count(engine, l)
	m.mu.Lock()
	m.volumesSeen[engine] = volumesLook{time.Now(), l}
	m.mu.Unlock()
	return l
}

func (m *Module) forgetVolumes() {
	m.mu.Lock()
	defer m.mu.Unlock()
	clear(m.volumesSeen)
}

// copied tells whether BKP copies a volume as files. A nameless one counts when
// somebody has given it a label: most of them are caches.
func copied(v *VolumeView, apps, temporary map[string]bool) bool {
	return v.Kind == "local" && v.Database == "" && !apps[v.Project] && !temporary[v.Name] && (!v.Nameless || v.Label != "") &&
		(v.Seen == nil || !v.Seen.Empty && (!isDatabase(v.Seen.Kind) || len(v.Users) == 0))
}

func (b forBackups) engine(ctx context.Context, engine string) (out []VolumeView) {
	m := b.m
	if m.usable(engine) != nil {
		return nil
	}
	apps, temporary := map[string]bool{}, map[string]bool{}
	rows, err := m.stackRows(ctx, `WHERE engine=? AND owner='apps'`, engine)
	l, e := pairs(ctx, m.k.DB(), `SELECT volume, engine FROM ctr_snap`)
	if errors.Join(err, e) != nil {
		return nil
	}
	for _, r := range rows {
		apps[r.Name] = true
	}
	for n := range l {
		temporary[n] = true
	}
	for _, v := range m.volumesNow(ctx, engine) {
		if copied(&v, apps, temporary) {
			out = append(out, v)
		}
	}
	return out
}

func (b forBackups) All(ctx context.Context) []plans.Database {
	out := []plans.Database{}
	for _, e := range b.m.kinds() {
		for _, v := range b.engine(ctx, e) {
			d := plans.Database{ID: volumeID(VolumeRef{e, v.Name}), Name: v.Name, Project: v.InProject, Bytes: v.Size}
			if v.Label != "" {
				d.Name = v.Label
			}
			out = append(out, d)
		}
	}
	return out
}

func (b forBackups) find(ctx context.Context, id string) (r VolumeRef, v VolumeView, err error) {
	r, ok := volumeOfID(id)
	if !ok {
		return r, v, fault.NotFound()
	}
	l := b.engine(ctx, r.Engine)
	i := slices.IndexFunc(l, func(v VolumeView) bool { return v.Name == r.Name })
	if i < 0 {
		return r, v, fault.NotFound()
	}
	return r, l[i], nil
}

func (b forBackups) Sees(p *core.Person, id string) bool {
	r, v, err := b.find(context.Background(), id)
	return err == nil && b.m.k.MayAt(p, "containers.read", v.at(r.Engine))
}

func (b forBackups) Dump(c *core.Ctx, id string, to io.Writer) (out plans.DatabaseInfo, err error) {
	m := b.m
	m.forgetVolumes()
	r, v, err := b.find(c, id)
	if err != nil {
		return out, err
	}
	// A database that has just begun to work there must not be copied as files.
	if err := m.recognise(c, r.Engine, []string{r.Name}); err != nil {
		return out, err
	}
	notes, err := m.volumeNotes(c, r.Engine)
	if err != nil {
		return out, err
	}
	out = plans.DatabaseInfo{Kind: "volume", Version: "1", Number: 1, Database: r.Name, Project: v.InProject, Bytes: max(0, v.Size)}
	name := r.Name
	if slices.ContainsFunc(v.Users, func(u api.User) bool { return u.Running }) {
		if n := notes[r.Name]; n.seen != nil && isDatabase(n.seen.Kind) {
			return out, fault.New(409, "CTR-VOLUME-DATABASE", "A database works with the files of “"+r.Name+"”. A copy of them would be damaged.", "Back it up in Databases.")
		}
		name = strings.Trim(r.Name[:min(len(r.Name), 80)], "-_.") + "-copying-" + strings.ToLower(core.NewID()[:8])
		if err := m.exec1(c, `INSERT INTO ctr_snap VALUES (?,?)`, name, r.Engine); err != nil {
			return out, err
		}
		defer m.dropSnap(c, r.Engine, name)
		if _, err := core.Call[looker.Out](c, c.Broker(), api.OpVolumeCopy, api.VolumeCopyIn{VolumeIn: r.in(), To: name, Project: v.InProject, Running: true}); err != nil {
			return out, err
		}
	}
	return out, m.AppPack(c, r.Engine, name, to)
}

func (m *Module) dropSnap(c *core.Ctx, engine, name string) {
	c = c.With(context.WithoutCancel(c))
	if err := m.AppDrop(c, engine, name); err != nil {
		m.k.Log.Warn("a copy for a backup was not removed", "volume", name, "err", err)
		return // sweepSnaps tries again
	}
	if err := m.exec1(c, `DELETE FROM ctr_snap WHERE volume=? AND engine=?`, name, engine); err != nil {
		m.k.Log.Warn("a copy for a backup is still noted", "volume", name, "err", err)
	}
}

// sweepSnaps removes copies that an earlier start of Core has left.
func (m *Module) sweepSnaps(ctx context.Context, left map[string]string) map[string]string {
	c := m.k.System(ctx, "volumes.list", "CTR-18")
	for name, engine := range left {
		if m.usable(engine) == nil {
			m.dropSnap(c, engine, name)
			delete(left, name)
		}
	}
	return left
}

// Try has no second place; the copy is read and compared as a file instead.
func (b forBackups) Try(*core.Ctx, string, plans.DatabaseInfo, int64, func(io.Writer) error) (int64, error) {
	return -1, nil
}

func (b forBackups) Beside(c *core.Ctx, id string, info plans.DatabaseInfo, _ int64, write func(io.Writer) error, project string) (string, error) {
	r, ok := volumeOfID(id)
	if !ok {
		return "", fault.NotFound()
	}
	if err := b.m.usable(r.Engine); err != nil {
		return "", err
	}
	to := strings.Trim(info.Database[:min(len(info.Database), 80)], "-_.") + "-" + strings.ToLower(core.NewID()[:6])
	return to, b.m.fromCopy(c, VolumeRef{r.Engine, to}, project, write)
}

// fromCopy makes a new volume. Nothing that exists is changed.
func (m *Module) fromCopy(c *core.Ctx, to VolumeRef, project string, write func(io.Writer) error) error {
	pr, pw := io.Pipe()
	defer pr.Close()
	go func() { _ = pw.CloseWithError(write(pw)) }()
	err := m.AppUnpack(c, api.VolumeUnpackIn{VolumeIn: to.in(), Project: project}, pr)
	m.recount(to.Engine)
	return err
}

// ---- Actions ----------------------------------------------------------------------------

// copiesOf is what BKP offers about its copies.
type copiesOf interface {
	DatabaseCopies(ctx context.Context, id string) ([]plans.DatabaseCopy, error)
	LastDatabases(ctx context.Context) (map[string]string, error)
	OpenDatabase(ctx context.Context, copyID, id string) (*plans.OpenedDatabase, error)
	RunOne(c *core.Ctx, id string) (core.JobInfo, error)
}

func (m *Module) backups() (copiesOf, bool) { return core.Use[copiesOf](m.k, "backups") }

func (m *Module) registerBackups() {
	k := m.k
	k.Provide("bkp.volumes", plans.Databases(forBackups{m}))
	core.Handle(k, core.Action{Name: "volumes.copies", Feature: "CTR-18", Risk: core.View}, m.volumeCopies)
	core.Handle(k, core.Action{Name: "volumes.backup", Feature: "CTR-18"}, m.volumeBackup)
	core.Handle(k, core.Action{Name: "volumes.restore", Feature: "CTR-18"}, m.volumeRestore)
	k.OnStart(func(ctx context.Context) error {
		left, err := pairs(ctx, k.DB(), `SELECT volume, engine FROM ctr_snap`)
		if err != nil {
			return err
		}
		if len(left) > 0 {
			k.Go(func(ctx context.Context) {
				for range 60 { // the engines are connected a moment later
					if left = m.sweepSnaps(ctx, left); len(left) == 0 {
						return
					}
					select {
					case <-ctx.Done():
						return
					case <-time.After(10 * time.Second):
					}
				}
			})
		}
		return nil
	})
}

type volumeCopiesOut struct {
	Copies []plans.DatabaseCopy `json:"copies"`
	// Why it cannot be backed up as files: database, app, folder, empty,
	// nameless. Empty if it can.
	Why string `json:"why,omitempty"`
}

func (m *Module) volumeCopies(c *core.Ctx, in VolumeRef) (out volumeCopiesOut, err error) {
	out.Copies = []plans.DatabaseCopy{}
	v, err := m.volume(c, in)
	if err != nil {
		return out, err
	}
	if _, _, err := (forBackups{m}).find(c, volumeID(in)); err != nil {
		switch {
		case v.Kind != "local":
			out.Why = "folder"
		case v.Database != "" || v.Seen != nil && isDatabase(v.Seen.Kind):
			out.Why = "database"
		case v.Seen != nil && v.Seen.Empty:
			out.Why = "empty"
		case v.Nameless && v.Label == "":
			out.Why = "nameless"
		default:
			out.Why = "app"
		}
	}
	b, ok := m.backups()
	if !ok || !c.MayAt("backups.restore", v.at(in.Engine)) {
		return out, nil
	}
	l, err := b.DatabaseCopies(c, volumeID(in))
	out.Copies = append(out.Copies, l...)
	return out, err
}

// volumeBackup copies one volume now, to where its project is copied to.
func (m *Module) volumeBackup(c *core.Ctx, in VolumeRef) (none core.JobInfo, err error) {
	m.forgetVolumes()
	v, err := m.volume(c, in)
	if err != nil {
		return none, err
	}
	if !c.MayAt("backups.run", v.at(in.Engine)) {
		return none, fault.Forbidden("backups.run")
	}
	b, ok := m.backups()
	if !ok {
		return none, fault.Unavailable("Backups")
	}
	c.Target = v.at(in.Engine)
	job, err := b.RunOne(c, volumeID(in))
	if fault.From(err) != nil && fault.From(err).Code == "NOT-FOUND" {
		return none, fault.New(409, "CTR-VOLUME-NO-COPY", "“"+in.Name+"” is not backed up as files.", "A database is backed up in Databases, and an application in the App store.")
	}
	return job, err
}

type VolumeRestoreIn struct {
	VolumeRef
	Copy string `json:"copy"`
	To   string `json:"to"` // a new volume
}

// volumeRestore brings a copy back as a new volume beside the present one.
func (m *Module) volumeRestore(c *core.Ctx, in VolumeRestoreIn) (none core.JobInfo, err error) {
	// The volume itself may be gone: that is when a copy is needed most.
	o := core.Object{Kind: "volume", ID: in.Engine + "/" + in.Name, Name: in.Name}
	project := ""
	if v, err := m.volume(c, in.VolumeRef); err == nil {
		project, o = v.InProject, v.at(in.Engine)
	} else if fault.From(err).Code != "NOT-FOUND" || !c.MayAll("volumes.manage") {
		return none, err
	}
	if !c.MayAt("backups.restore", o) {
		return none, fault.Forbidden("backups.restore")
	}
	if in.To == in.Name || in.To == "" {
		return none, fault.Invalid("to", "Choose the name of a new volume.")
	}
	b, ok := m.backups()
	if !ok {
		return none, fault.Unavailable("Backups")
	}
	x, err := b.OpenDatabase(c, in.Copy, volumeID(in.VolumeRef)) // so that a missing one is told here
	if err != nil {
		return none, err
	}
	x.Close()
	c.Target = o
	c.Note("to", in.To)
	c.Note("moment", core.FormatTime(x.At))
	return m.job(c, core.JobSpec{Kind: "volumes.restore", Title: "Bring back the volume " + in.Name, Object: o, CanStop: true, StopEffect: "The unfinished volume is removed.", Locks: []string{"volume:" + in.Engine + "/" + in.To}}, func(j *core.Job, note core.Data) (any, error) {
		x, err := b.OpenDatabase(j, in.Copy, volumeID(in.VolumeRef))
		if err != nil {
			return nil, err
		}
		defer x.Close()
		j.Step("Writing the files")
		if err := m.fromCopy(j.Ctx, VolumeRef{in.Engine, in.To}, project, func(w io.Writer) error { return x.Read(j, w) }); err != nil {
			return nil, err
		}
		note["to"], note["bytes"] = in.To, x.Size
		return core.Data{"name": in.To, "bytes": x.Size}, nil
	})
}

// lastBackup is when a volume was copied last, "" if never.
func (m *Module) lastBackup(ctx context.Context, r VolumeRef) string {
	b, ok := m.backups()
	if !ok {
		return ""
	}
	l, err := b.LastDatabases(ctx)
	if err != nil {
		m.k.Log.Warn("the backups are not known", "err", err)
	}
	return l[volumeID(r)]
}
