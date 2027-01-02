package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/app/shelf"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// Ways to follow new versions (APP-03, "When").
const (
	followTell   = "tell"
	followWindow = "window"
	followSmall  = "small"

	// The window for updates without a person, as in the rest of NOVA.
	windowFrom, windowTo = 3, 5
)

func (m *Module) follow() string {
	if m.k.Settings.String(setUpdates) == "small versions" {
		return followSmall
	}
	return followTell
}

func printOf(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:8]) }

// ---- looking ---------------------------------------------------------------------

type PartState struct {
	Service   string `json:"service"`
	Container string `json:"container"`
	State     string `json:"state"`
	Health    string `json:"health,omitempty"`
	Image     string `json:"image"`
}

// AppView is an installed application, or one whose data are kept.
type AppView struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Entry       string        `json:"entry"`
	Title       string        `json:"title"`
	Icon        string        `json:"icon"`
	Purpose     string        `json:"purpose"`
	Engine      string        `json:"engine"`
	Stack       string        `json:"stack"`
	Project     string        `json:"project"`
	ProjectName string        `json:"projectName"`
	Version     string        `json:"version"`
	State       string        `json:"state"`
	Problem     *fault.Fault  `json:"problem,omitempty"`
	Parts       []PartState   `json:"parts"`
	Port        int           `json:"port"`
	Address     string        `json:"address,omitempty"`
	Host        string        `json:"host,omitempty"`
	Wish        string        `json:"wish,omitempty"`
	HTTPS       bool          `json:"https,omitempty"`
	Opened      bool          `json:"opened"`
	Account     shelf.Account `json:"account"`
	// Secret is the one with the first password, in Secrets.
	Secret  string `json:"secret,omitempty"`
	Follow  string `json:"follow"`
	Newer   string `json:"newer,omitempty"`
	Small   bool   `json:"small,omitempty"`
	Itself  bool   `json:"itself,omitempty"`
	Ended   bool   `json:"ended,omitempty"`
	Gone    bool   `json:"gone,omitempty"` // no longer in the list
	HasData bool   `json:"hasData"`
	At      string `json:"at"`
	By      string `json:"by"`
	Until   string `json:"until,omitempty"`
}

type Installed struct {
	Apps []AppView `json:"apps"`
	Kept []AppView `json:"kept"`
}

// newest is the version that an application could get, nil if there is none.
func newest(r *record, e *shelf.Entry) *shelf.Version {
	if e == nil || len(e.Wants) > 0 || shelf.Compare(e.Versions[0].Version, r.Version) <= 0 {
		return nil
	}
	return &e.Versions[0]
}

func (m *Module) view(c *core.Ctx, r *record, x *shown) AppView {
	v := AppView{ID: r.ID, Name: r.Name, Entry: r.Entry.ID, Title: r.Entry.Name, Icon: r.Entry.Icon, Purpose: r.Entry.Purpose, Engine: r.Engine, Stack: r.Stack, Project: r.Project, ProjectName: m.projectName(r.Project),
		Version: r.Version, State: r.State, Problem: r.Problem, Parts: []PartState{}, Port: r.Port, Address: r.Address, Host: r.Host, Wish: r.Wish, HTTPS: r.Entry.HTTPS, Opened: r.Opened, Account: r.Entry.Account,
		Secret: r.Shown, Follow: r.Follow, Itself: r.Entry.Itself, Ended: r.Entry.Ended, HasData: len(r.Volumes) > 0, At: r.At, By: r.By, Until: r.Until}
	if r.State == kept {
		return v
	}
	i := slices.IndexFunc(x.Entries, func(e shelf.Entry) bool { return e.ID == r.Entry.ID })
	if v.Gone = i < 0; i >= 0 {
		e := &x.Entries[i]
		v.Ended, v.Itself = e.Ended, e.Itself
		if n := newest(r, e); n != nil && !slices.Contains(r.Skipped, n.Version) {
			v.Newer, v.Small = n.Version, n.Small
		}
	}
	if t, err := m.ctr(); err == nil {
		for _, p := range t.AppParts(r.Engine, r.Stack) {
			v.Parts = append(v.Parts, PartState{p.Service, p.Name, p.Status, p.Health, p.Image})
		}
	}
	return v
}

func (m *Module) installed(c *core.Ctx, _ struct{}) (Installed, error) {
	out := Installed{Apps: []AppView{}, Kept: []AppView{}}
	l, err := m.all(c)
	if err != nil {
		return out, err
	}
	x, err := m.shelf(c)
	if err != nil {
		return out, err
	}
	for _, r := range l {
		if !c.MayAt("store.browse", r.object()) {
			continue
		}
		if v := m.view(c, r, x); r.State == kept {
			out.Kept = append(out.Kept, v)
		} else {
			out.Apps = append(out.Apps, v)
		}
	}
	return out, nil
}

// Before is a copy from before a change, without its content.
type Before struct {
	ID      string `json:"id"`
	At      string `json:"at"`
	Until   string `json:"until"`
	Version string `json:"version"`
	Why     string `json:"why"`
}

type Detail struct {
	AppView
	Before  []Before `json:"before"`
	Skipped []string `json:"skipped"`
	Backup  string   `json:"backup"`
	Export  string   `json:"export,omitempty"`
	Home    string   `json:"home"`
	Edited  bool     `json:"edited"` // the person changed the file
}

func (m *Module) detail(c *core.Ctx, in AppIn) (out Detail, err error) {
	r, err := m.seen(c, in.App, "store.browse")
	if err != nil {
		return out, err
	}
	x, err := m.shelf(c)
	if err != nil {
		return out, err
	}
	out = Detail{AppView: m.view(c, r, x), Before: []Before{}, Skipped: append([]string{}, r.Skipped...), Export: r.Entry.Export, Home: r.Entry.Home, Edited: r.File != r.Base}
	if len(r.Volumes) > 0 {
		out.Backup = m.covered(c, r.Project)
	}
	for _, x := range slices.Backward(r.Copies) {
		out.Before = append(out.Before, Before{x.ID, x.At, x.Until, x.Version, x.Why})
	}
	return out, nil
}

// ---- the file ----------------------------------------------------------------------

type FileOut struct {
	File string `json:"file"`
	Base string `json:"base"`
	// Own is the part that NOVA writes.
	Own  string `json:"own"`
	Mark string `json:"mark"`
}

type FileIn struct {
	App  string `json:"app"`
	Name string `json:"name"`
	File string `json:"file"`
	Mark string `json:"mark"` // of the file that the person began with
}

func (in FileIn) Object() core.Object { return NamedIn{in.App, in.Name}.Object() }

func (m *Module) file(c *core.Ctx, in AppIn) (FileOut, error) {
	r, err := m.seen(c, in.App, "store.install")
	if err != nil {
		return FileOut{}, err
	}
	return FileOut{r.File, r.Base, r.overlay(), printOf(r.File)}, nil
}

// places names the volumes of a file. It refuses files that would leave data behind without a word.
func (r *record) places(file string) (map[string]string, error) {
	s, err := r.Entry.Look(file)
	if err != nil {
		return nil, refusedFile(err)
	}
	out := map[string]string{}
	for _, v := range s.Volumes {
		if out[v.Key] = r.Volumes[v.Key]; out[v.Key] == "" {
			out[v.Key] = r.Stack + "_" + v.Key
		}
	}
	for k := range r.Volumes {
		if out[k] == "" {
			return nil, fault.New(422, "APP-FILE-DATA", "The volume “"+k+"” with data of this application is missing in the file.", "Keep it. Removing the application asks what happens to its data.").With("volume", k)
		}
	}
	return out, nil
}

func (m *Module) setFile(c *core.Ctx, in FileIn) (none core.JobInfo, err error) {
	r, err := m.named(c, NamedIn{in.App, in.Name}, ready, unready)
	if err != nil {
		return none, err
	}
	if in.Mark != printOf(r.File) {
		return none, fault.New(409, "APP-FILE-CHANGED", "The file was changed in the meantime.", "Look at the present one, and make your change there.")
	}
	if _, err := r.places(in.File); err != nil {
		return none, err
	}
	c.Note("print", printOf(in.File))
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "store.file", Title: "Change the file of “" + r.Name + "”", Object: r.object(), CanStop: true, StopEffect: "The former file counts again.", Locks: r.locks()}, func(j *core.Job) (any, error) {
		r, err := m.get(j, r.ID)
		if err != nil {
			return nil, err
		}
		was, volumes := *r, r.Volumes
		if r.Volumes, err = r.places(in.File); err != nil {
			return nil, err
		}
		for k, v := range r.Volumes {
			if volumes[k] == "" {
				r.New = append(r.New, v)
			}
		}
		r.File, r.State = in.File, updating
		former := was
		former.New, former.State = r.New, updating // for the next start after a crash
		if err := m.save(j, &former); err != nil {
			return nil, err
		}
		if err := m.apply(j, r, false); err != nil {
			made := r.New
			j.Step("Going back to the former file")
			if back := m.applyBack(j, &was); back != nil {
				return nil, back
			}
			if x, xerr := m.ctr(); xerr == nil {
				_ = x.AppDrop(j.Ctx, r.Engine, made...)
			}
			f := fault.New(422, "APP-FILE-BACK", "With this file the application did not work, so the former one counts again.", "Look at what its parts said, and change the file again.").With("app", r.ID)
			f = f.With("parts", fault.From(err).Data["parts"]).WithDetail(fault.From(err).Message)
			return nil, f
		}
		r.New, r.State, r.Problem = nil, ready, nil
		return Done{App: r.ID, Name: r.Name, Notes: []string{}}, m.save(j, r)
	})
}

// applyBack brings a former state back, whatever the person has stopped.
func (m *Module) applyBack(j *core.Job, was *record) error {
	present := j.Ctx
	j.Ctx = j.With(context.WithoutCancel(present))
	defer func() { j.Ctx = present }()
	err := m.apply(j, was, true)
	was.New, was.State, was.Problem = nil, ready, nil
	if err != nil {
		f := fault.New(500, "APP-BACK", "The former state of “"+was.Name+"” could not be started again. Its data are there.", "Start it again from its page.").With("app", was.ID).With("parts", fault.From(err).Data["parts"]).WithDetail(fault.From(err).Message)
		was.State, was.Problem = unready, f
	}
	if serr := m.save(j, was); serr != nil {
		return serr
	}
	if was.Problem != nil {
		return was.Problem
	}
	return nil
}

// ---- updating ------------------------------------------------------------------------

type UpdateLook struct {
	From    string   `json:"from"`
	To      string   `json:"to"`
	Through []string `json:"through"` // versions in between
	// Notice is APP-03-E2 if there are some.
	Notice  *fault.Fault `json:"notice,omitempty"`
	Changes []Past       `json:"changes"`
	// Edited: the person's changes were carried over into File, except for the
	// conflicts.
	Edited    bool             `json:"edited"`
	File      string           `json:"file"`
	Conflicts []shelf.Conflict `json:"conflicts"`
	Data      int64            `json:"data"`
	Itself    bool             `json:"itself,omitempty"`
	Skipped   bool             `json:"skipped,omitempty"` // it failed here before
	Keep      int              `json:"keep"`              // days of the copy
}

func (m *Module) updateLook(c *core.Ctx, in AppIn) (out UpdateLook, err error) {
	r, err := m.seen(c, in.App, "store.install")
	if err != nil {
		return out, err
	}
	e, v, way, err := m.way(c, r)
	if err != nil {
		return out, err
	}
	out = UpdateLook{From: r.Version, To: v.Version, Through: way[:len(way)-1], Changes: []Past{}, Edited: r.File != r.Base, Itself: e.Itself, Skipped: slices.Contains(r.Skipped, v.Version), Keep: int(keepCopies.Hours() / 24)}
	if len(out.Through) > 0 {
		out.Notice = fault.Spec("APP-03-E2").With("through", out.Through)
		out.Notice.Message = "This update must go through version " + strings.Join(out.Through, ", then ") + " first."
	}
	for _, x := range e.Versions {
		if shelf.Compare(x.Version, r.Version) > 0 && len(x.Changes) > 0 {
			out.Changes = append(out.Changes, Past{x.Version, x.Date, x.Changes})
		}
	}
	out.File, out.Conflicts = shelf.Merge(r.Base, r.File, v.Compose)
	if x, err := m.ctr(); err == nil {
		sizes, err := x.AppVolumes(c, r.Engine, r.names())
		if err != nil {
			return out, err
		}
		for _, n := range sizes {
			out.Data += max(n, 0)
		}
	}
	return out, nil
}

func (r *record) names() []string {
	out := []string{}
	for _, k := range sorted(r.Volumes) {
		out = append(out, r.Volumes[k])
	}
	return out
}

func (m *Module) way(ctx context.Context, r *record) (*shelf.Entry, *shelf.Version, []string, error) {
	e, _, err := m.entry(ctx, r.Entry.ID)
	if err != nil {
		return nil, nil, nil, fault.New(409, "APP-GONE", "“"+r.Entry.Name+"” is no longer in the list.", "It goes on running as it is. Containers can change it.")
	}
	v := newest(r, e)
	if v == nil {
		return nil, nil, nil, fault.New(409, "APP-CURRENT", "“"+r.Name+"” has the newest version of the list.", "Refresh the list to look for a newer one.")
	}
	way, err := e.Way(r.Version, v.Version)
	if err != nil {
		return nil, nil, nil, fault.New(409, "APP-WAY", "The list names no way from version "+r.Version+" to "+v.Version+".", "Export the data, and install the application anew.").WithDetail(err.Error())
	}
	return e, v, way, nil
}

type UpdateIn struct {
	App     string `json:"app"`
	Name    string `json:"name"`
	Version string `json:"version"`
	// File is the combined one, needed if there are conflicts.
	File string `json:"file,omitempty"`
}

func (in UpdateIn) Object() core.Object { return NamedIn{in.App, in.Name}.Object() }

// UpdateDone is the result of an update.
type UpdateDone struct {
	App  string `json:"app"`
	From string `json:"from"`
	To   string `json:"to"`
	Copy string `json:"copy,omitempty"` // until when the way back is open
}

func (m *Module) update(c *core.Ctx, in UpdateIn) (none core.JobInfo, err error) {
	r, err := m.named(c, NamedIn{in.App, in.Name}, ready, unready)
	if err != nil {
		return none, err
	}
	_, v, _, err := m.way(c, r)
	if err != nil {
		return none, err
	}
	if v.Version != in.Version {
		return none, fault.New(409, "APP-NEWER", "The list has another version now: "+v.Version+".", "Look at it, then update.")
	}
	if in.File == "" {
		if _, l := shelf.Merge(r.Base, r.File, v.Compose); len(l) > 0 {
			return none, fault.New(409, "APP-CONFLICT", "Your changes and the new version touch the same lines.", "Decide for each place which line counts.").With("conflicts", l)
		}
	} else if _, err := r.places(in.File); err != nil {
		return none, err
	}
	c.Note("from", r.Version)
	c.Note("to", v.Version)
	return m.updateStart(c, r, in.File)
}

func (m *Module) updateStart(c *core.Ctx, r *record, file string) (core.JobInfo, error) {
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "store.update", Title: "Update “" + r.Name + "”", Object: r.object(), CanStop: true, StopEffect: "The former version and its data are brought back.", Locks: r.locks()},
		func(j *core.Job) (any, error) { return m.updateRun(j, r.ID, file) })
}

func (m *Module) updateRun(j *core.Job, id, file string) (out UpdateDone, err error) {
	r, err := m.get(j, id)
	if err != nil {
		return out, err
	}
	e, _, way, err := m.way(j, r)
	if err != nil {
		return out, err
	}
	out = UpdateDone{App: r.ID, From: r.Version}
	// The steps in between are carried out one after another (APP-03-E2).
	for i, version := range way {
		v := e.Version(version)
		text, _ := shelf.Merge(r.Base, r.File, v.Compose)
		if i == len(way)-1 && file != "" {
			text = file
		}
		if len(way) > 1 {
			j.Logf("Step %d of %d: version %s", i+1, len(way), version)
		}
		next := *r
		next.Entry, next.Version, next.Base, next.File = *e, version, v.Compose, text
		next.Entry.Versions = []shelf.Version{}
		if err := m.exchange(j, r, &next, "update"); err != nil {
			if j.Err() == nil && fault.From(err).Code == "APP-03-E1" {
				if r.Skipped = append(r.Skipped, version); len(r.Skipped) > 20 {
					r.Skipped = r.Skipped[1:]
				}
				if serr := m.save(j, r); serr != nil {
					return out, serr
				}
			}
			j.EmitFor("app.updated", r.object(), core.Data{"application": r.Entry.Name, "from": out.From, "to": version, "result": "reversed"})
			return out, err
		}
		r = &next
		if i > 0 { // the way back leads to where the person began
			m.letGo(j.Ctx, r, len(r.Copies)-1)
		}
	}
	out.To = r.Version
	if n := len(r.Copies); n > 0 {
		out.Copy = r.Copies[n-1].Until
	}
	j.EmitFor("app.updated", r.object(), core.Data{"application": r.Entry.Name, "from": out.From, "to": out.To, "result": "done"})
	return out, nil
}

// letGo removes a copy with its volumes.
func (m *Module) letGo(c *core.Ctx, r *record, i int) {
	x, err := m.ctr()
	if err != nil {
		return
	}
	names := []string{}
	for _, v := range r.Copies[i].Volumes {
		names = append(names, v)
	}
	if err := x.AppDrop(c, r.Engine, names...); err != nil {
		m.k.Log.Warn("a copy of an application was not removed", "app", r.Name, "err", err)
		return // it is tried again when its time is over
	}
	r.Copies = slices.Delete(slices.Clone(r.Copies), i, i+1)
	if err := m.save(c, r); err != nil {
		m.k.Log.Warn("a copy of an application is still in the records", "app", r.Name, "err", err)
	}
}

// exchange brings an application from one state to the next, and back if the
// next one does not work. The new version works on copies of the data; the
// former volumes are not touched and are the way back (APP-03).
//
// fill, if given, brings the data of the next state; otherwise the present
// ones are copied.
func (m *Module) exchange(j *core.Job, r, next *record, why string, fill ...func(j *core.Job, key, to string) error) error {
	x, err := m.ctr()
	if err != nil {
		return err
	}
	places, err := r.places(next.File)
	if err != nil {
		return err
	}
	// A new version may need more values. The former one does not mind them.
	if err := m.makeSecrets(j.Ctx, r, next.Entry.Secrets); err != nil {
		return err
	}
	next.Hoard = r.Hoard
	sizes, err := x.AppVolumes(j.Ctx, r.Engine, r.names())
	if err != nil {
		return err
	}
	var need int64
	for _, n := range sizes {
		need += max(n, 0)
	}
	if room := m.room(); room.space >= 0 && need+spare > room.space {
		return fault.New(507, "APP-COPY-ROOM", "There is not enough space for a copy of the data: "+size(need)+" are needed, and "+size(room.space)+" are free.", "Make room first. Nothing was changed.")
	}
	end := "_" + strings.ToLower(core.NewID()[:6])
	next.Volumes = map[string]string{}
	r.New = nil
	for k := range places {
		next.Volumes[k] = r.Stack + "_" + k + end
		r.New = append(r.New, next.Volumes[k])
	}
	was := r.State
	r.State = updating
	if err := m.save(j, r); err != nil {
		return err
	}
	j.Step("Stopping")
	halted, err := x.AppHalt(j.Ctx, r.Engine, r.Stack)
	still := func(err error) error { // nothing was exchanged yet
		_ = x.AppResume(j.Ctx, halted)
		_ = x.AppDrop(j.Ctx, r.Engine, r.New...)
		r.New, r.State = nil, was
		if serr := m.save(j, r); serr != nil {
			return serr
		}
		return err
	}
	if err != nil {
		return still(err)
	}
	for _, k := range sorted(next.Volumes) {
		from, there := r.Volumes[k]
		if len(fill) > 0 {
			err = fill[0](j, k, next.Volumes[k])
		} else if _, real := sizes[from]; there && real {
			j.Step("Copying the data")
			err = x.AppCopy(j.Ctx, r.Engine, from, next.Volumes[k], r.Project)
		}
		if err != nil {
			return still(err)
		}
	}
	now := m.now()
	err = m.apply(j, next, true)
	if err == nil && j.Err() != nil {
		err = j.Err()
	}
	if err != nil {
		cause := fault.From(err)
		j.Step("Going back to the former state")
		made := r.New
		if back := m.applyBack(j, r); back != nil {
			return back
		}
		if derr := x.AppDrop(j.Ctx, r.Engine, made...); derr != nil {
			m.k.Log.Warn("the data of a failed change stayed", "app", r.Name, "err", derr)
		}
		if j.Err() != nil {
			return j.Err()
		}
		f := fault.Spec("APP-03-E1").WithStatus(422).With("app", r.ID).With("version", next.Version).With("parts", cause.Data["parts"]).WithDetail(cause.Message)
		if why != "update" {
			f.Next = "Nothing has changed."
		}
		return f
	}
	next.Copies = slices.Clone(r.Copies)
	next.New, next.State, next.Problem = nil, ready, nil
	if len(r.Volumes) > 0 || why == "update" {
		c := Copy{ID: core.NewID(), At: core.FormatTime(now), Until: core.FormatTime(now.Add(keepCopies)), Version: r.Version, Why: why, Base: r.Base, File: r.File, Volumes: r.Volumes}
		next.Copies = append(next.Copies, c)
		if err := x.AppKeep(j.Ctx, r.Engine, r.names()...); err != nil {
			m.k.Log.Warn("a copy is not protected from cleaning up", "app", r.Name, "err", err)
		}
	}
	return m.save(j, next)
}

type BackIn struct {
	App  string `json:"app"`
	Name string `json:"name"`
	Copy string `json:"copy"`
}

func (in BackIn) Object() core.Object { return NamedIn{in.App, in.Name}.Object() }

// back exchanges the present state with a copy, file and data together. What
// was the present one becomes a copy, so that this can be taken back too.
func (m *Module) back(c *core.Ctx, in BackIn) (none core.JobInfo, err error) {
	r, err := m.named(c, NamedIn{in.App, in.Name}, ready, unready)
	if err != nil {
		return none, err
	}
	i := slices.IndexFunc(r.Copies, func(x Copy) bool { return x.ID == in.Copy })
	if i < 0 {
		return none, fault.NotFound()
	}
	c.Note("from", r.Version)
	c.Note("to", r.Copies[i].Version)
	c.Note("moment", r.Copies[i].At)
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "store.back", Title: "Bring “" + r.Name + "” back", Object: r.object(), Locks: r.locks()}, func(j *core.Job) (any, error) {
		r, err := m.get(j, r.ID)
		if err != nil {
			return nil, err
		}
		i := slices.IndexFunc(r.Copies, func(x Copy) bool { return x.ID == in.Copy })
		if i < 0 {
			return nil, fault.NotFound()
		}
		x, was, now := r.Copies[i], *r, m.now()
		r.State = updating
		if err := m.save(j, r); err != nil {
			return nil, err
		}
		r.Version, r.Base, r.File, r.Volumes = x.Version, x.Base, x.File, x.Volumes
		if err := m.apply(j, r, true); err != nil {
			if b := m.applyBack(j, &was); b != nil {
				return nil, b
			}
			f := fault.Spec("APP-03-E1").WithStatus(422).With("app", r.ID).With("parts", fault.From(err).Data["parts"])
			f.Message, f.Next = "The former state did not work either, so the present one counts again.", "Look at what its parts said."
			return nil, f
		}
		r.Copies = append(slices.Delete(slices.Clone(r.Copies), i, i+1), Copy{ID: core.NewID(), At: core.FormatTime(now), Until: core.FormatTime(now.Add(keepCopies)), Version: was.Version, Why: "back", Base: was.Base, File: was.File, Volumes: was.Volumes})
		if r.State, r.Problem = ready, nil; shelf.Compare(was.Version, r.Version) > 0 {
			r.Skipped = append(r.Skipped, was.Version)
		}
		if t, err := m.ctr(); err == nil {
			_ = t.AppKeep(j.Ctx, r.Engine, was.names()...)
		}
		j.EmitFor("app.updated", r.object(), core.Data{"application": r.Entry.Name, "from": was.Version, "to": r.Version, "result": "back"})
		return UpdateDone{App: r.ID, From: was.Version, To: r.Version}, m.save(j, r)
	})
}

type FollowIn struct {
	App    string `json:"app"`
	Follow string `json:"follow"`
}

func (in FollowIn) Object() core.Object { return AppIn{in.App}.Object() }

func (m *Module) setFollow(c *core.Ctx, in FollowIn) (struct{}, error) {
	if !slices.Contains([]string{followTell, followWindow, followSmall}, in.Follow) {
		return struct{}{}, fault.Invalid("follow", "Choose tell, window or small.")
	}
	r, err := m.seen(c, in.App, "store.install", ready, unready)
	if err != nil {
		return struct{}{}, err
	}
	r.Follow = in.Follow
	return struct{}{}, m.save(c, r)
}

func (m *Module) updateActions() {
	k := m.k
	look := func(name string) core.Action {
		return core.Action{Name: name, Feature: "APP-03", Permission: "store.install", Risk: core.View, Fresh: core.No, Timeout: time.Minute}
	}
	core.Handle(k, look("store.file"), m.file)
	core.Handle(k, core.Action{Name: "store.file.set", Feature: "APP-03"}, m.setFile)
	core.Handle(k, look("store.update.look"), m.updateLook)
	core.Handle(k, core.Action{Name: "store.update", Feature: "APP-03", Timeout: time.Minute}, m.update)
	core.Handle(k, core.Action{Name: "store.update.back", Feature: "APP-03"}, m.back)
	core.Handle(k, core.Action{Name: "store.follow", Feature: "APP-03", Risk: core.Change, Fresh: core.No}, m.setFollow)
}

// ---- without a person -------------------------------------------------------------

// recover cleans up after an interruption: an installation is taken back, and
// every other change too, because the former state is whole until the end.
func (m *Module) recover(ctx context.Context) error {
	m.k.Go(m.sweep)
	l, err := m.all(ctx)
	if err != nil {
		return err
	}
	for _, r := range l {
		if r.State != installing && r.State != updating && r.State != removing {
			continue
		}
		c := m.k.System(ctx, "store.recover", "APP-03")
		_, err := m.k.Jobs.Start(c, core.JobSpec{Kind: "store.recover", Title: "Put “" + r.Name + "” in order after an interruption", Object: r.object(), Locks: r.locks()}, func(j *core.Job) (any, error) {
			if err := m.waitEngine(j, r.Engine); err != nil {
				return nil, err
			}
			switch r.State {
			case installing:
				left, err := m.undo(j.Ctx, r, "")
				if err != nil {
					r.State, r.Problem = unready, fault.From(err)
					_ = m.save(j, r)
					return nil, err
				}
				m.tell(j, dsk.Note{Cause: "store-undone:" + r.ID, Severity: dsk.Warning, Title: "The installation of “" + r.Name + "” was interrupted", Body: "Everything that was made for it is removed. You can install it again."})
				return Removed{Name: r.Name, Gone: []string{"program", "data", "secrets"}, Stayed: stayed("folder", left)}, nil
			case removing:
				r.State = unready
				r.Problem = fault.New(409, "APP-REMOVING", "Removing was interrupted.", "Remove it again.")
				return nil, m.save(j, r)
			}
			made := r.New
			if err := m.applyBack(j, r); err != nil {
				return nil, err
			}
			if x, err := m.ctr(); err == nil {
				_ = x.AppDrop(j.Ctx, r.Engine, made...)
			}
			m.tell(j, dsk.Note{Cause: "store-back:" + r.ID, Severity: dsk.Warning, Title: "A change of “" + r.Name + "” was interrupted", Body: "The former version runs again with its data.", Object: r.object()})
			return nil, nil
		})
		if err != nil {
			m.k.Log.Warn("an application was not put in order", "app", r.Name, "err", err)
		}
	}
	return nil
}

// waitEngine gives the engine time after a start of the machine.
func (m *Module) waitEngine(j *core.Job, engine string) error {
	x, err := m.ctr()
	if err != nil {
		return err
	}
	for range 60 {
		if slices.Contains(x.AppEngines(), engine) {
			return nil
		}
		select {
		case <-j.Done():
			return j.Err()
		case <-time.After(5 * time.Second):
		}
	}
	return fault.New(503, "APP-ENGINE", "The container engine does not answer.", "Start it, then start NOVA again.")
}

// tend does what is due: telling about new versions, updates in the window,
// and letting go of copies and kept data whose time is over.
func (m *Module) tend(ctx context.Context) {
	l, err := m.all(ctx)
	if err != nil {
		m.k.Log.Warn("the applications were not read", "err", err)
		return
	}
	x, err := m.shelf(ctx)
	if err != nil {
		return
	}
	now := m.now()
	c := m.k.System(ctx, "store.tend", "APP-03")
	for _, r := range l {
		if r.State == kept {
			if now.After(core.ParseTime(r.Until)) {
				m.expire(c, r)
			}
			continue
		}
		if r.State != ready && r.State != unready {
			continue
		}
		for i := len(r.Copies) - 1; i >= 0; i-- {
			if now.After(core.ParseTime(r.Copies[i].Until)) {
				m.letGo(c, r, i)
			}
		}
		i := slices.IndexFunc(x.Entries, func(e shelf.Entry) bool { return e.ID == r.Entry.ID })
		if i < 0 || r.State != ready {
			continue
		}
		v := newest(r, &x.Entries[i])
		if v == nil || slices.Contains(r.Skipped, v.Version) {
			continue
		}
		if why := m.byItself(r, &x.Entries[i]); why == "" {
			if h := now.Local().Hour(); h >= windowFrom && h < windowTo {
				if _, err := m.updateStart(m.k.System(ctx, "store.update", "APP-03"), r, ""); err != nil && fault.From(err).Code != "BUSY" {
					m.k.Log.Warn("an application was not updated", "app", r.Name, "err", err)
				}
				return // one at a time
			}
			continue
		}
		if r.Told != v.Version {
			r.Told = v.Version
			if err := m.save(ctx, r); err == nil {
				m.tell(ctx, dsk.Note{Cause: "store-update:" + r.ID, Severity: dsk.Info, Title: "Version " + v.Version + " of “" + r.Name + "” is there", Body: "The App store shows what is new. A copy of the data is made before.", Object: r.object()})
			}
		}
	}
}

// byItself tells why an update has to wait for a person; empty: it does not.
func (m *Module) byItself(r *record, e *shelf.Entry) string {
	if r.Follow == followTell {
		return "asked"
	}
	way, err := e.Way(r.Version, e.Versions[0].Version)
	if err != nil {
		return "way"
	}
	for _, v := range e.Versions {
		if shelf.Compare(v.Version, r.Version) <= 0 {
			break
		}
		if slices.ContainsFunc(v.Changes, func(c shelf.Change) bool { return c.Attention }) {
			return "attention"
		}
		if r.Follow == followSmall && !v.Small {
			return "large"
		}
	}
	if len(way) > 1 && r.Follow == followSmall {
		return "large"
	}
	if _, l := shelf.Merge(r.Base, r.File, e.Versions[0].Compose); len(l) > 0 {
		return "conflict"
	}
	return ""
}
