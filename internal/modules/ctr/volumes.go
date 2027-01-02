package ctr

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"path"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/looker"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Volumes (CTR-18, CTR-19). Counting their size and recognising what they hold
// takes the engine a while, so it happens in the background and the list shows
// what was found last, with its time.

const (
	sizesFresh = time.Hour
	seenFresh  = 24 * time.Hour
)

func (m *Module) registerVolumes(read func(name, feature string) core.Action) {
	k := m.k
	core.Handle(k, read("volumes.list", "CTR-18"), m.volumeList)
	core.Handle(k, core.Action{Name: "volumes.create", Feature: "CTR-18"}, m.volumeCreate)
	core.Handle(k, core.Action{Name: "volumes.label", Feature: "CTR-18"}, m.volumeLabel)
	core.Handle(k, core.Action{Name: "volumes.copy", Feature: "CTR-18"}, m.volumeCopy)
	// The data are gone afterwards, so this is not a change like the others.
	core.Handle(k, core.Action{Name: "volumes.remove", Feature: "CTR-18", Risk: core.Destroy, Fresh: core.Yes, Timeout: 3 * time.Minute}, m.volumeRemove)

	m.registerBackups()

	core.Handle(k, core.Action{Name: "volumes.files", Feature: "CTR-19", Timeout: 2 * time.Minute}, m.volumeFiles)
	core.Handle(k, core.Action{Name: "volumes.files.change", Feature: "CTR-19", Risk: core.Change, Timeout: 2 * time.Minute}, m.volumeChange)
	core.Stream(k, core.Action{Name: "volumes.files.read", Feature: "CTR-19", Sensitive: true}, m.volumeRead)
	core.Handle(k, core.Action{Name: "volumes.files.text", Feature: "CTR-19", Sensitive: true}, m.volumeText)
	core.Stream(k, core.Action{Name: "volumes.files.write", Feature: "CTR-19", Risk: core.Change}, m.volumeWrite)
	core.Handle(k, core.Action{Name: "volumes.close", Feature: "CTR-19"}, m.volumeClose)
}

// VolumeView is a volume with what NOVA found out about it.
type VolumeView struct {
	api.Volume
	// Label is a name that people gave it.
	Label string `json:"label,omitempty"`
	// SizedAt is when the size was counted; empty if it never was.
	SizedAt string       `json:"sizedAt,omitempty"`
	Seen    *looker.Seen `json:"seen,omitempty"`
	SeenAt  string       `json:"seenAt,omitempty"`
	// Backup is when it was copied last as files.
	Backup string `json:"backup,omitempty"`
	// InProject is the identity of the project to which it belongs.
	InProject string `json:"inProject,omitempty"`
}

type volumesOut struct {
	Volumes []VolumeView `json:"volumes"`
	// Counting: newer sizes come in a moment.
	Counting bool `json:"counting"`
}

// VolumeRef names a volume of an engine.
type VolumeRef struct {
	Engine string `json:"engine"`
	Name   string `json:"name"`
}

func (r VolumeRef) Object() core.Object {
	return core.Object{Kind: "volume", ID: r.Engine + "/" + r.Name, Name: r.Name}
}

func (r VolumeRef) in() api.VolumeIn { return api.VolumeIn{Engine: r.Engine, Name: r.Name} }

// known1 is a row of ctr_volume.
type known1 struct {
	label, sizedAt, seenAt string
	size                   int64
	seen                   *looker.Seen
}

func (m *Module) volumeNotes(ctx context.Context, engine string) (map[string]known1, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT name,label,size,sized_at,seen,seen_at FROM ctr_volume WHERE engine=?`, engine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]known1{}
	for rows.Next() {
		var name, seen string
		var x known1
		if err := rows.Scan(&name, &x.label, &x.size, &x.sizedAt, &seen, &x.seenAt); err != nil {
			return nil, err
		}
		if seen != "" {
			if err := json.Unmarshal([]byte(seen), &x.seen); err != nil {
				return nil, err
			}
		}
		out[name] = x
	}
	return out, rows.Err()
}

// placeOfVolume finds the project of a volume: that for which NOVA made it,
// that of the application or stack, or that of a container which uses it.
func (m *Module) placeOfVolume(v *api.Volume, stacks map[string]string) string {
	if v.Owner != "" {
		return v.Owner
	}
	if v.Release != nil {
		if d, ok := core.Use[releases](m.k, "dep"); ok {
			return d.ProjectOf(v.Release.App)
		}
		return ""
	}
	if p := stacks[v.Project]; p != "" {
		return p
	}
	for _, u := range v.Users {
		if r, _, ok := m.row(u.Engine, u.ID); ok {
			if p := m.place(&r).Project; p != "" {
				return p
			}
		}
	}
	return ""
}

// stackProjects are the projects of the stacks that NOVA carried out.
func (m *Module) stackProjects(ctx context.Context, engine string) (map[string]string, error) {
	rows, err := m.stackRows(ctx, `WHERE engine=?`, engine)
	out := map[string]string{}
	for _, r := range rows {
		out[r.Name] = r.Project
	}
	return out, err
}

func (m *Module) volumeViews(c *core.Ctx, engine string, names []string) ([]VolumeView, error) {
	l, err := core.Call[api.VolumesOut](c, c.Broker(), api.OpVolumes, api.VolumesIn{Engine: engine, Names: names})
	if err != nil {
		return nil, err
	}
	notes, err := m.volumeNotes(c, engine)
	if err != nil {
		return nil, err
	}
	stacks, err := m.stackProjects(c, engine)
	if err != nil {
		return nil, err
	}
	out := []VolumeView{}
	for i := range l.Volumes {
		v := VolumeView{Volume: l.Volumes[i], InProject: m.placeOfVolume(&l.Volumes[i], stacks)}
		n, ok := notes[v.Name]
		if v.Size = -1; ok {
			v.Label, v.Seen, v.SeenAt = n.label, n.seen, n.seenAt
			if n.sizedAt != "" {
				v.Size, v.SizedAt = n.size, n.sizedAt
			}
		}
		out = append(out, v)
	}
	return out, nil
}

func (m *Module) volumeList(c *core.Ctx, in EngineIn) (out volumesOut, err error) {
	if _, err := m.known(in.Engine); err != nil {
		return out, err
	}
	l, err := m.volumeViews(c, in.Engine, nil)
	if err != nil {
		return out, err
	}
	out.Counting = m.count(in.Engine, l)
	out.Volumes = []VolumeView{}
	last := map[string]string{}
	if b, ok := m.backups(); ok {
		if last, err = b.LastDatabases(c); err != nil {
			return out, err
		}
	}
	whole := c.MayAll("containers.read")
	for _, v := range l {
		v.Backup = last[volumeID(VolumeRef{in.Engine, v.Name})]
		if whole || sees(c, "containers.read", v.at(in.Engine)) {
			if !whole {
				v.Users = m.users(c, v.Users)
			}
			out.Volumes = append(out.Volumes, v)
		}
	}
	return out, nil
}

func (v *VolumeView) at(engine string) core.Object {
	return core.Object{Kind: "volume", ID: engine + "/" + v.Name, Name: v.Name, Project: v.InProject}
}

// count begins counting in the background if what is known is too old.
func (m *Module) count(engine string, l []VolumeView) bool {
	m.mu.Lock()
	busy := m.counting[engine]
	tried := m.counted[engine]
	m.mu.Unlock()
	if busy {
		return true
	}
	now := time.Now()
	if now.Sub(tried) < time.Minute { // also after a failure
		return false
	}
	old := slices.ContainsFunc(l, func(v VolumeView) bool {
		return v.SizedAt == "" || now.Sub(core.ParseTime(v.SizedAt)) > sizesFresh
	})
	if !old {
		return false
	}
	m.mu.Lock()
	m.counting[engine], m.counted[engine] = true, now
	m.mu.Unlock()
	m.k.Go(func(ctx context.Context) {
		defer func() {
			m.mu.Lock()
			m.counting[engine] = false
			m.mu.Unlock()
		}()
		if err := m.measureVolumes(m.k.System(ctx, "volumes.list", "CTR-18"), engine, l); err != nil && ctx.Err() == nil {
			m.k.Log.Info("the volumes could not be measured", "engine", engine, "err", fault.From(err).Code)
		}
	})
	return true
}

func (m *Module) measureVolumes(c *core.Ctx, engine string, l []VolumeView) error {
	x, err := core.Call[api.VolumesOut](c, c.Broker(), api.OpVolumes, api.VolumesIn{Engine: engine, Sizes: true})
	if err != nil {
		return err
	}
	if err := m.k.Tx(c, func(tx *sql.Tx) error {
		here := []string{}
		for _, v := range x.Volumes {
			here = append(here, v.Name)
			if _, err := tx.Exec(`INSERT INTO ctr_volume VALUES (?,?,'',?,?,'','') ON CONFLICT(engine,name) DO UPDATE SET size=excluded.size,sized_at=excluded.sized_at`, engine, v.Name, v.Size, core.Now()); err != nil {
				return err
			}
		}
		b, _ := json.Marshal(here)
		_, err := tx.Exec(`DELETE FROM ctr_volume WHERE engine=? AND name NOT IN (SELECT value FROM json_each(?))`, engine, string(b))
		return err
	}); err != nil {
		return err
	}
	if m.usable(engine) != nil {
		return nil //nolint:nilerr // looking inside needs a helper container
	}
	var names []string
	for _, v := range l {
		if v.Kind == "local" && (v.SeenAt == "" || time.Since(core.ParseTime(v.SeenAt)) > seenFresh) {
			names = append(names, v.Name)
		}
	}
	return m.recognise(c, engine, names)
}

// recognise looks at the typical files in volumes (CTR-18, step 2).
func (m *Module) recognise(c *core.Ctx, engine string, names []string) error {
	if len(names) == 0 {
		return nil
	}
	seen, err := core.Call[map[string]looker.Seen](c, c.Broker(), api.OpVolumeSee, api.VolumesIn{Engine: engine, Names: names[:min(len(names), 1000)]})
	if err != nil {
		return err
	}
	return m.k.Tx(c, func(tx *sql.Tx) error {
		for n, s := range seen {
			b, _ := json.Marshal(s)
			if _, err := tx.Exec(`INSERT INTO ctr_volume VALUES (?,?,'',-1,'',?,?) ON CONFLICT(engine,name) DO UPDATE SET seen=excluded.seen,seen_at=excluded.seen_at`, engine, n, string(b), core.Now()); err != nil {
				return err
			}
		}
		return nil
	})
}

// volume finds one for an action, or says that there is none.
func (m *Module) volume(c *core.Ctx, r VolumeRef) (v VolumeView, err error) {
	if err := m.usable(r.Engine); err != nil {
		return v, err
	}
	if r.Name == "" {
		return v, fault.NotFound()
	}
	l, err := m.volumeViews(c, r.Engine, []string{r.Name})
	if err != nil {
		return v, err
	}
	if len(l) != 1 || !sees(c, "volumes.manage", l[0].at(r.Engine)) {
		return v, fault.NotFound()
	}
	return l[0], nil
}

// ---- Changing (CTR-18) ------------------------------------------------------------------

type VolumeCreateIn struct {
	VolumeRef
	Label string `json:"label,omitempty"`
	// Folder of the server that the volume shows; empty for an ordinary one.
	Folder  string `json:"folder,omitempty"`
	Project string `json:"project,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

func (i VolumeCreateIn) Object() core.Object {
	o := i.VolumeRef.Object()
	o.Project = i.Project
	return o
}

func labelOf(s string) (string, error) {
	s = strings.TrimSpace(s)
	if len([]rune(s)) > 100 || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return "", fault.Invalid("label", "Use one line with at most 100 characters.")
	}
	return s, nil
}

func (m *Module) volumeCreate(c *core.Ctx, in VolumeCreateIn) (out VolumeView, err error) {
	if err := m.usable(in.Engine); err != nil {
		return out, err
	}
	if err := m.mayUse(c, "volumes.manage", in.Project); err != nil {
		return out, err
	}
	if in.Label, err = labelOf(in.Label); err != nil {
		return out, err
	}
	if in.Reason != "" {
		if in.Reason, err = reasonOf(in.Reason); err != nil {
			return out, err
		}
		c.Note("reason", in.Reason)
	}
	if _, err := core.Call[struct{}](c, c.Broker(), api.OpVolumeMake, api.VolumeMakeIn{Engine: in.Engine, Name: in.Name, Folder: in.Folder, Project: in.Project, Rules: m.facts(c), Who: m.who(c, in.Reason, false)}); err != nil {
		return out, err
	}
	c.Note("folder", in.Folder)
	if in.Label != "" {
		if err := m.putLabel(c, in.VolumeRef, in.Label); err != nil {
			return out, err
		}
	}
	m.recount(in.Engine)
	l, err := m.volumeViews(c, in.Engine, []string{in.Name})
	if err != nil {
		return out, err
	}
	if len(l) == 0 {
		return out, fault.NotFound()
	}
	return l[0], nil
}

// recount lets the next list count again.
func (m *Module) recount(engine string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.counted, engine)
}

func (m *Module) putLabel(c *core.Ctx, r VolumeRef, label string) error {
	return m.exec1(c, `INSERT INTO ctr_volume VALUES (?,?,?,-1,'','','') ON CONFLICT(engine,name) DO UPDATE SET label=excluded.label`, r.Engine, r.Name, label)
}

type VolumeLabelIn struct {
	VolumeRef
	Label string `json:"label"`
}

func (m *Module) volumeLabel(c *core.Ctx, in VolumeLabelIn) (none struct{}, err error) {
	if _, err := m.volume(c, in.VolumeRef); err != nil {
		return none, err
	}
	if in.Label, err = labelOf(in.Label); err != nil {
		return none, err
	}
	c.Note("label", in.Label)
	return none, m.putLabel(c, in.VolumeRef, in.Label)
}

type VolumeCopyIn struct {
	VolumeRef
	To string `json:"to"`
	// Running: a program may change files meanwhile. Never for a database.
	Running bool `json:"running,omitempty"`
}

func (m *Module) volumeCopy(c *core.Ctx, in VolumeCopyIn) (job core.JobInfo, err error) {
	v, err := m.volume(c, in.VolumeRef)
	if err != nil {
		return job, err
	}
	// Said before the job begins; the broker looks once more.
	for _, u := range v.Users {
		if u.Running && v.Seen != nil && isDatabase(v.Seen.Kind) {
			f := fault.New(409, "CTR-VOLUME-DATABASE", "The database “"+u.Name+"” works with these files. A copy of them would be damaged.", "Stop it first, or make a backup of the database in Databases.")
			return job, f.With("container", u.Name)
		}
		if u.Running && !in.Running {
			return job, fault.New(409, "CTR-VOLUME-RUNNING", "“"+u.Name+"” can change files while they are copied.", "Stop it first, or copy anyway.").With("container", u.Name)
		}
	}
	c.Note("to", in.To)
	o := v.at(in.Engine)
	return m.job(c, core.JobSpec{Kind: "volumes.copy", Title: "Copy the volume " + in.Name, Object: o, CanStop: true, StopEffect: "The unfinished copy is removed.", Locks: []string{"volume:" + in.Engine + "/" + in.Name, "volume:" + in.Engine + "/" + in.To}}, func(j *core.Job, note core.Data) (any, error) {
		j.Step("Copying the files")
		out, err := core.Call[looker.Out](j.Ctx, j.Broker(), api.OpVolumeCopy, api.VolumeCopyIn{VolumeIn: in.in(), To: in.To, Project: v.InProject, Running: in.Running})
		if err != nil {
			return nil, err
		}
		note["files"], note["bytes"] = out.Files, out.Bytes
		m.recount(in.Engine)
		return core.Data{"name": in.To, "files": out.Files, "bytes": out.Bytes}, nil
	})
}

func isDatabase(kind string) bool {
	return slices.Contains([]string{"postgresql", "postgres", "mysql", "mariadb", "mongodb", "redis", "valkey"}, kind)
}

type VolumeRemoveIn struct {
	VolumeRef
	// Data: the person has read what it holds, and wants it gone.
	Data bool `json:"data,omitempty"`
}

func (m *Module) volumeRemove(c *core.Ctx, in VolumeRemoveIn) (none struct{}, err error) {
	v, err := m.volume(c, in.VolumeRef)
	if err != nil {
		return none, err
	}
	if len(v.Users) > 0 {
		f := fault.Spec("CTR-18-E1").With("users", m.users(c, v.Users))
		f.Message = "“" + v.Users[0].Name + "” uses this volume."
		if n := len(v.Users); n > 1 {
			f.Message = count(n, "container") + " use this volume."
		}
		f.Next = "Remove them first. A stopped container holds its volumes too."
		return none, f
	}
	if !in.Data {
		// What is known may be old, and this is the last moment to look.
		if v.Kind == "local" {
			if err := m.recognise(c, in.Engine, []string{in.Name}); err != nil {
				return none, err
			}
			if l, err := m.volumeNotes(c, in.Engine); err != nil {
				return none, err
			} else if n, ok := l[in.Name]; ok {
				v.Seen = n.seen
			}
		}
		if v.Seen == nil || !v.Seen.Empty {
			f := fault.Spec("CTR-18-E2").With("size", v.Size).With("seen", v.Seen)
			what := "data"
			if v.Size > 0 {
				what = bytesOf(v.Size)
			}
			f.Message = "This volume is unused but holds " + what + "."
			if v.Seen != nil && isDatabase(v.Seen.Kind) {
				f.Message = strings.TrimSuffix(f.Message, ".") + " that look like a database."
			}
			f.Next = "Back it up first if you are not sure. Without a backup, nothing brings it back."
			return none, f
		}
	}
	if _, err := core.Call[struct{}](c, c.Broker(), api.OpVolumeDrop, in.in()); err != nil {
		return none, err
	}
	m.volumeGone(c, in.VolumeRef, v.Size, v.InProject)
	c.Note("size", v.Size)
	c.Note("data", in.Data)
	return none, m.exec1(c, `DELETE FROM ctr_volume WHERE engine=? AND name=?`, in.Engine, in.Name)
}

func (m *Module) volumeGone(c *core.Ctx, r VolumeRef, size int64, project string) {
	o := r.Object()
	o.Project = project
	c.EmitFor("volume.removed", o, core.Data{"name": r.Name, "size": size, "lastBackup": m.lastBackup(c, r)})
}

// ---- Looking inside (CTR-19) --------------------------------------------------------------

type VolumePath struct {
	VolumeRef
	Path string `json:"path"`
}

type VolumeFilesIn struct {
	VolumePath
	// From leaves out entries that were shown already.
	From int `json:"from,omitempty"`
}

func (m *Module) volumeFiles(c *core.Ctx, in VolumeFilesIn) (out api.FilesOut, err error) {
	if _, err := m.volume(c, in.VolumeRef); err != nil {
		return out, err
	}
	return core.Call[api.FilesOut](c, c.Broker(), api.OpVolumeFiles, api.FilesIn{VolumeIn: in.in(), Op: "list", In: looker.In{Path: in.Path, From: in.From}})
}

type VolumeChangeIn struct {
	VolumePath
	// Do: folder, rename, remove, undo.
	Do string `json:"do"`
	// To is the new name, and for undo the mark that the removal gave.
	To string `json:"to,omitempty"`
}

func (m *Module) volumeChange(c *core.Ctx, in VolumeChangeIn) (out api.FilesOut, err error) {
	if !slices.Contains([]string{"folder", "rename", "remove", "undo"}, in.Do) {
		return out, fault.Invalid("do", "This cannot be done in a volume.")
	}
	if _, err := m.volume(c, in.VolumeRef); err != nil {
		return out, err
	}
	c.Note("path", in.Path)
	c.Note("do", in.Do)
	c.Note("to", in.To)
	what := looker.In{Path: in.Path, To: in.To}
	if in.Do == "undo" {
		what.To, what.Version = "", in.To
	}
	return core.Call[api.FilesOut](c, c.Broker(), api.OpVolumeFiles, api.FilesIn{VolumeIn: in.in(), Write: true, Op: in.Do, In: what})
}

// head is what a download needs to know first.
type head struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Type    string `json:"type"`
	Version string `json:"version"`
}

// openFile opens a file of a volume for reading, and records it.
func (m *Module) openFile(c *core.Ctx, in VolumePath) (call *rpc.Call, o looker.Out, err error) {
	if _, err := m.volume(c, in.VolumeRef); err != nil {
		return nil, o, err
	}
	if err := c.Record("done", core.Data{"path": in.Path}); err != nil {
		return nil, o, err
	}
	if call, err = core.Open(c, c.Broker(), api.OpVolumeRead, api.FilesIn{VolumeIn: in.in(), In: looker.In{Path: in.Path}}); err != nil {
		return nil, o, err
	}
	f, err := call.Recv()
	if err != nil {
		if _, e := call.Result(); e != nil {
			err = e
		}
	} else if err = json.Unmarshal(f.Message, &o); err != nil || o.Entry == nil {
		err = errors.Join(err, errors.New("the broker named no file"))
	}
	if err != nil {
		call.Close()
		return nil, o, err
	}
	return call, o, nil
}

func (m *Module) volumeRead(c *core.Ctx, in VolumePath, s *rpc.Stream) error {
	call, o, err := m.openFile(c, in)
	if err != nil {
		return err
	}
	defer call.Close()
	// Foreign files are never shown inside the page, whatever they are.
	if err := s.Send(head{Name: path.Base(in.Path), Size: o.Entry.Size, Type: "application/octet-stream"}); err != nil {
		return err
	}
	_, err = io.Copy(s, call.Reader())
	return err
}

// maxVolumeText is the largest file that can be changed in the browser.
const maxVolumeText = 1 << 20

// VolumeText is a file of a volume for changing it here. Saving hands back the
// version, so that what a program wrote meanwhile is not lost.
type VolumeText struct {
	Text    string `json:"text"`
	Version string `json:"version"`
}

func (m *Module) volumeText(c *core.Ctx, in VolumePath) (out VolumeText, err error) {
	call, o, err := m.openFile(c, in)
	if err != nil {
		return out, err
	}
	defer call.Close()
	no := fault.New(422, "CTR-NOT-TEXT", "“"+path.Base(in.Path)+"” cannot be changed here.", "NOVA changes text files of at most 1 MB. Save it to your computer, change it there, and send it back.")
	if o.Entry.Size > maxVolumeText {
		return out, no
	}
	b, err := io.ReadAll(io.LimitReader(call.Reader(), maxVolumeText+1))
	if err != nil {
		return out, err
	}
	if len(b) > maxVolumeText || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return out, no
	}
	return VolumeText{Text: string(b), Version: o.Version}, nil
}

type VolumeWriteIn struct {
	VolumePath
	Size int64 `json:"size"`
	// Version is what the person saw; empty for a new file.
	Version string `json:"version,omitempty"`
}

func (m *Module) volumeWrite(c *core.Ctx, in VolumeWriteIn, s *rpc.Stream) error {
	if in.Size < 0 || in.Size > looker.MaxWrite {
		return fault.New(413, "TOO-LARGE", "A file for a volume has at most 1 GB.", "Bring larger files in with the program that uses the volume.")
	}
	if _, err := m.volume(c, in.VolumeRef); err != nil {
		return err
	}
	c.Note("path", in.Path)
	c.Note("size", in.Size)
	call, err := core.Open(c, c.Broker(), api.OpVolumeWrite, api.FilesIn{VolumeIn: in.in(), Write: true, In: looker.In{Path: in.Path, Size: in.Size, Version: in.Version}})
	if err != nil {
		return err
	}
	defer call.Close()
	ended := func(err error) error {
		if _, e := call.Result(); e != nil {
			return e
		}
		return err
	}
	if n, err := io.Copy(struct{ io.Writer }{call}, io.LimitReader(s.Reader(), in.Size)); err != nil {
		return ended(err)
	} else if n != in.Size {
		return fault.Invalid("size", "The file ended too early.")
	}
	if err := call.CloseSend(); err != nil {
		return ended(err)
	}
	f, err := call.Recv()
	if err != nil {
		return ended(err)
	}
	var o looker.Out
	if err := json.Unmarshal(f.Message, &o); err != nil {
		return err
	}
	return s.Send(o)
}

func (m *Module) volumeClose(c *core.Ctx, in VolumeRef) (none struct{}, err error) {
	if _, err := m.volume(c, in); err != nil {
		return none, err
	}
	return core.Call[struct{}](c, c.Broker(), api.OpVolumeClosed, in.in())
}
