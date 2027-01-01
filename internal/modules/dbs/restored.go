package dbs

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Restoring a database (BKP-08): the copy appears beside the present one, is
// compared, and then gives back rows or tables, or takes over the name.

func (m *Module) restoreActions() {
	k := m.k
	view := core.Action{Feature: "BKP-08", Permission: "backups.restore", Risk: core.View, Timeout: 2 * time.Minute}
	named := func(a core.Action, name string) core.Action { a.Name = name; return a }
	core.Handle(k, core.Action{Name: "backups.database.copies", Feature: "BKP-08", Permission: "backups.read", Risk: core.View, Timeout: time.Minute}, m.restoreCopies)
	core.Handle(k, named(view, "backups.database.compare"), m.compare)
	core.Handle(k, named(view, "backups.database.rows"), m.compareRows)
	core.Handle(k, core.Action{Name: "backups.database.restore", Feature: "BKP-08", Permission: "backups.restore", Risk: core.Critical}, m.restore)
	core.Handle(k, core.Action{Name: "backups.database.exchange", Feature: "BKP-08", Permission: "backups.restore", Risk: core.Critical, Timeout: 5 * time.Minute}, m.exchange)
	core.Handle(k, core.Action{Name: "backups.database.bring", Feature: "BKP-08", Permission: "backups.restore", Risk: core.Disrupt, Fresh: core.No}, m.bring)
	core.Handle(k, core.Action{Name: "backups.database.discard", Feature: "BKP-08", Permission: "backups.restore", Risk: core.Critical, Timeout: 5 * time.Minute}, m.discard)
	core.Handle(k, core.Action{Name: "backups.database.file", Feature: "BKP-08", Permission: "backups.restore", Risk: core.Critical, Sensitive: true, Timeout: 2 * time.Minute}, m.restoreFile)
	core.Stream(k, core.Action{Name: "backups.database.fetch", Feature: "BKP-08", Permission: "backups.restore", Risk: core.View, Sensitive: true}, m.fetch)
}

// States of a restored database.
const (
	trying    = "trying"    // for a test of a copy, or not finished
	beside    = "beside"    // the restored one is there under another name
	exchanged = "exchanged" // it has the name, and the replaced one is there
)

// keepReplaced is how long the way back stays open.
const keepReplaced = 7 * 24 * time.Hour

// Restored is a second database that came out of a copy.
type Restored struct {
	ID       string `json:"id"`
	Database string `json:"database"` // the one it belongs to, as plans name it
	State    string `json:"state"`
	Original string `json:"original"` // the name that programs use
	// Other is the present name of the second one: the restored one, or after
	// an exchange the replaced one.
	Other string `json:"other"`
	// Connection leads to Other. It is empty for kinds that NOVA does not open.
	Connection string `json:"connection,omitempty"`
	Copy       string `json:"copy"`
	Moment     string `json:"moment"`
	Structure  bool   `json:"structure,omitempty"`
	At         string `json:"at"`
	By         string `json:"by"`
	// Until is when the replaced one is removed.
	Until   string `json:"until,omitempty"`
	Bytes   int64  `json:"bytes"`
	Seconds int    `json:"seconds"` // that loading took
	// Notes: no-connection, views-stay (after an exchange of tables).
	Notes []string `json:"notes"`
}

func (m *Module) saveRestored(ctx context.Context, r *Restored) error {
	if r.Notes == nil {
		r.Notes = []string{}
	}
	r.At = cmp.Or(r.At, core.FormatTime(m.now()))
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = m.k.Records.Exec(ctx, `INSERT INTO dbs_restored VALUES (?1,?2,?3,?4,?5,?6) ON CONFLICT(id) DO UPDATE SET state=?3, detail=?4, until=?6`, r.ID, r.Database, r.State, string(b), r.At, r.Until)
	return err
}

func (m *Module) dropRestored(ctx context.Context, id string) error {
	_, err := m.k.Records.Exec(ctx, `DELETE FROM dbs_restored WHERE id=?`, id)
	return err
}

func (m *Module) restoredOnes(ctx context.Context, where string, args ...any) ([]*Restored, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT detail FROM dbs_restored `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Restored{}
	for rows.Next() {
		var b string
		if err := rows.Scan(&b); err != nil {
			return nil, err
		}
		r := &Restored{}
		if err := json.Unmarshal([]byte(b), r); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// copiesOf is what this module needs of the backups.
type copiesOf interface {
	DatabaseCopies(ctx context.Context, id string) ([]plans.DatabaseCopy, error)
	OpenDatabase(ctx context.Context, copyID, id string) (*plans.OpenedDatabase, error)
	LastDatabases(ctx context.Context) (map[string]string, error)
}

func (m *Module) backups() (copiesOf, error) {
	b, ok := core.Use[copiesOf](m.k, "backups")
	if !ok {
		return nil, fault.Unavailable("The part for backups")
	}
	return b, nil
}

// ---- What can be restored --------------------------------------------------

// RestoreOf names a database by a connection, or by its id in the plans.
type RestoreOf struct {
	Connection string `json:"connection,omitempty"`
	Database   string `json:"database,omitempty"`
}

func (m *Module) aim(c *core.Ctx, in RestoreOf) (*spot, error) {
	var s *spot
	if in.Connection != "" {
		x, err := m.find(c, in.Connection)
		if err != nil {
			return nil, err
		}
		if x.File != "" {
			return nil, fault.New(422, "DBS-KIND", "A database file is restored like every other file.", "Open “Restore files” in the backups.")
		}
		if x.Restored != "" {
			return nil, fault.New(422, "DBS-RESTORED", "This is a second database that came out of a copy.", "Choose the original one.")
		}
		if s, err = m.spotOf(c, x); err != nil {
			return nil, err
		}
	} else {
		var err error
		if s, err = m.spot(c, in.Database); err != nil {
			return nil, err
		}
	}
	if !m.seesProject(c.Person, s.project) {
		return nil, fault.NotFound()
	}
	c.Target = s.object()
	return s, nil
}

func (s *spot) object() core.Object {
	o := core.Object{Kind: "database", ID: s.id, Name: s.name, Project: s.project}
	if s.x != nil {
		o.ID = s.x.ID
	}
	return o
}

type RestoreCopies struct {
	Database string `json:"database"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Version  string `json:"version"`
	// Ways that this kind knows: beside, exchange, tables, structure, file.
	Ways     []string             `json:"ways"`
	Copies   []plans.DatabaseCopy `json:"copies"`
	Restored []*Restored          `json:"restored"`
	Free     int64                `json:"free"` // on its disk, -1 if not known
}

func (s *spot) ways() []string {
	switch {
	case s.kind == db.Postgres:
		return []string{"beside", "exchange", "tables", "structure", "file"}
	case s.x != nil:
		return []string{"beside", "exchange", "tables", "file"}
	case s.kind == recipe.MongoDB:
		return []string{"beside", "file"}
	}
	return []string{"file"}
}

func (m *Module) restoreCopies(c *core.Ctx, in RestoreOf) (RestoreCopies, error) {
	out := RestoreCopies{Ways: []string{}, Copies: []plans.DatabaseCopy{}, Restored: []*Restored{}, Free: -1}
	s, err := m.aim(c, in)
	if err != nil {
		return out, err
	}
	b, err := m.backups()
	if err != nil {
		return out, err
	}
	out.Database, out.Name, out.Kind, out.Version, out.Ways = s.id, s.name, s.kind, cmp.Or(s.f.Version, s.version), s.ways()
	if n, ok := s.f.free(); ok {
		out.Free = n
	}
	if out.Copies, err = b.DatabaseCopies(c, s.id); err != nil {
		return out, err
	}
	if out.Restored, err = m.restoredOnes(c, `WHERE spot=? AND state<>? ORDER BY at DESC`, s.id, trying); err != nil {
		return out, err
	}
	for _, r := range out.Restored {
		if p, err := m.k.IDs.Person(c, r.By); err == nil {
			r.By = p.Name
		} else {
			r.By = ""
		}
	}
	return out, nil
}

// ---- Restoring -------------------------------------------------------------

type RestoreIn struct {
	RestoreOf
	Name string `json:"name"`
	Copy string `json:"copy"`
	How  string `json:"how"` // beside, exchange, tables
	// Tables whose rows of that moment come back, with how "tables".
	Tables    []TableRef `json:"tables,omitempty"`
	Structure bool       `json:"structure,omitempty"` // without the content
}

type TableRef struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
}

func (in RestoreIn) Object() core.Object {
	return core.Object{Kind: "database", ID: cmp.Or(in.Connection, in.Database), Name: in.Name}
}

type RestoreDone struct {
	Restored *Restored `json:"restored"`
	// Tables tells what came back, with how "tables".
	Tables []BringDone `json:"tables"`
}

func renamedFault() error {
	return fault.New(409, "DBS-RENAMED", "This database has another name by now.", "Look at it again and confirm the present name.")
}

func (m *Module) restore(c *core.Ctx, in RestoreIn) (core.JobInfo, error) {
	in.How = cmp.Or(in.How, "beside")
	bad := func(err error) (core.JobInfo, error) { return core.JobInfo{}, err }
	switch {
	case !slices.Contains([]string{"beside", "exchange", "tables"}, in.How):
		return bad(fault.Invalid("how", "Choose beside it, an exchange, or single tables."))
	case in.How == "tables" && (len(in.Tables) == 0 || len(in.Tables) > 100):
		return bad(fault.Invalid("tables", "Choose between one and 100 tables."))
	case in.Structure && in.How != "beside":
		return bad(fault.Invalid("structure", "The structure alone is only restored beside the present database."))
	case in.Copy == "":
		return bad(fault.Invalid("copy", "Choose a moment."))
	}
	s, err := m.aim(c, in.RestoreOf)
	if err != nil {
		return bad(err)
	}
	if s.name != in.Name {
		return bad(renamedFault())
	}
	want := in.How
	if in.Structure {
		want = "structure"
	}
	if !slices.Contains(s.ways(), want) {
		return bad(fault.New(422, "DBS-KIND", kindName(s.kind)+" cannot do this while it runs.", "Save the copy as a file and load it with the program of the database."))
	}
	if err := s.awake(); err != nil {
		return bad(err)
	}
	b, err := m.backups()
	if err != nil {
		return bad(err)
	}
	l, err := b.DatabaseCopies(c, s.id)
	if err != nil {
		return bad(err)
	}
	i := slices.IndexFunc(l, func(x plans.DatabaseCopy) bool { return x.Copy == in.Copy })
	if i < 0 {
		return bad(fault.New(404, "BKP-GONE", "This copy does not hold the database any more.", "Choose another moment."))
	}
	c.Note("moment", l[i].At)
	c.Note("way", in.How)
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "databases.restore", Title: "Restore the database “" + s.name + "” as it was " + l[i].Name, Object: s.object(), CanStop: true,
		StopEffect: "What was loaded so far is removed again. The present database stays as it is.", Heavy: true, Locks: []string{"database:" + s.id}}, func(j *core.Job) (any, error) {
		return m.runRestore(j, s, in)
	})
}

// progress tells a job how much of a copy has gone.
type progress struct {
	io.Writer
	j           *core.Job
	done, total int64
}

func (p *progress) Write(b []byte) (int, error) {
	n, err := p.Writer.Write(b)
	p.done += int64(n)
	p.j.Progress(p.done, p.total, "bytes")
	return n, err
}

func (m *Module) runRestore(j *core.Job, s *spot, in RestoreIn) (out RestoreDone, err error) {
	out.Tables = []BringDone{}
	b, err := m.backups()
	if err != nil {
		return out, err
	}
	j.Step("Opening the copy")
	o, err := b.OpenDatabase(j, in.Copy, s.id)
	if err != nil {
		return out, err
	}
	defer o.Close()
	if o.Info.Project != "" && s.project != "" && o.Info.Project != s.project {
		// Another database had this name in this place before.
		return out, fault.New(409, "BKP-OTHER", "This copy belongs to a database of another project.", "Choose another moment.")
	}
	if err := s.fits(o.Info, o.Size, in.Structure); err != nil {
		return out, err
	}
	j.Step("Loading it beside the present database")
	begin := time.Now()
	r := &Restored{ID: core.NewID(), Database: s.id, State: beside, Original: s.database, Copy: in.Copy, Moment: core.FormatTime(o.At), Structure: in.Structure, By: j.Person.ID, Bytes: o.Size}
	r.Other, err = m.beside(j.Ctx, s, load{from: o.Info.Database, like: s.database, structure: in.Structure, write: func(w io.Writer) error {
		return o.Read(j, &progress{Writer: w, j: j, total: o.Size})
	}}, stampOf(o.At))
	if err != nil {
		return out, err
	}
	r.Seconds = max(1, int(time.Since(begin).Seconds()))
	c := j.Ctx.With(context.WithoutCancel(j)) // it is there now, so it is also noted
	if err := m.saveRestored(c, r); err != nil {
		if e := m.throwAway(c, s, r.Other); e != nil {
			m.k.Log.Warn("a restored database was left", "database", r.Other, "err", e)
		}
		return out, err
	}
	out.Restored = r
	if s.x != nil {
		x, err := m.sibling(c, s, r.Other, s.name+" ("+o.Name+")", s.project, r.ID)
		if err != nil {
			return out, err
		}
		r.Connection = x.ID
		if m.look(c, x, func(context.Context, *db.Session, dialect.Dialect) error { return nil }) != nil {
			r.Notes = append(r.Notes, "no-connection") // the account may not enter
		}
		if err := m.saveRestored(c, r); err != nil {
			return out, err
		}
	}
	say := func() {
		c.EmitFor("database.restored", s.object(), core.Data{"database": s.name, "moment": r.Moment, "way": in.How})
	}
	switch in.How {
	case "exchange":
		if j.Err() != nil {
			return out, j.Err()
		}
		j.Step("Exchanging both names")
		if err := m.swap(c, s, r); err != nil {
			return out, err
		}
	case "tables":
		say()
		for _, t := range in.Tables {
			d, err := m.bringTable(j, s, r, BringIn{Restored: r.ID, Schema: t.Schema, Table: t.Name, What: "all"})
			if err != nil {
				return out, err
			}
			out.Tables = append(out.Tables, d)
		}
		return out, nil
	}
	say()
	return out, nil
}

// ---- One that is there -----------------------------------------------------

type RestoredIn struct {
	Restored string `json:"restored"`
	Name     string `json:"name"` // of the original database
}

func (in RestoredIn) Object() core.Object {
	return core.Object{Kind: "database", ID: in.Restored, Name: in.Name}
}

func (m *Module) second(c *core.Ctx, id string) (*spot, *Restored, error) {
	l, err := m.restoredOnes(c, `WHERE id=? AND state<>?`, id, trying)
	if err != nil {
		return nil, nil, err
	}
	if len(l) == 0 {
		return nil, nil, fault.NotFound()
	}
	s, err := m.aim(c, RestoreOf{Database: l[0].Database})
	return s, l[0], err
}

type ExchangeIn struct {
	RestoredIn
	To string `json:"to"` // restored, or original for the way back
}

func (m *Module) exchange(c *core.Ctx, in ExchangeIn) (*Restored, error) {
	s, r, err := m.second(c, in.Restored)
	if err != nil {
		return nil, err
	}
	if s.name != in.Name {
		return nil, renamedFault()
	}
	want := map[string]string{"restored": beside, "original": exchanged}[in.To]
	switch {
	case want == "":
		return nil, fault.Invalid("to", "Choose the restored or the original database.")
	case r.State != want:
		return nil, fault.New(409, "BKP-EXCHANGED", "This was exchanged already.", "Look at the present state.")
	case !slices.Contains(s.ways(), "exchange"):
		return nil, fault.New(422, "DBS-KIND", kindName(s.kind)+" cannot give a database another name.", "Give your program the name of the restored one instead.")
	case r.Structure:
		return nil, fault.New(422, "BKP-EMPTY", "The restored database has no content.", "Restore the whole database to exchange it.")
	}
	if err := s.awake(); err != nil {
		return nil, err
	}
	c.Note("moment", r.Moment)
	c.Note("way", "exchange")
	c.Note("back", in.To == "original")
	// Once it has begun, it is finished, also if the browser goes away.
	c = c.With(context.WithoutCancel(c))
	if err := m.swap(c, s, r); err != nil {
		return nil, err
	}
	c.EmitFor("database.restored", s.object(), core.Data{"database": s.name, "moment": r.Moment, "way": "exchange"})
	return r, nil
}

// alone lets only one hand at the names of a database, and only if r is still
// how it is now.
func (m *Module) alone(ctx context.Context, r *Restored) (func(), error) {
	busy := fault.New(409, "BKP-EXCHANGED", "This was changed meanwhile.", "Look at the present state.")
	m.mu.Lock()
	taken := m.swapping[r.Database]
	m.swapping[r.Database] = true
	m.mu.Unlock()
	if taken {
		return nil, busy
	}
	free := func() { m.mu.Lock(); delete(m.swapping, r.Database); m.mu.Unlock() }
	l, err := m.restoredOnes(ctx, `WHERE id=?`, r.ID)
	if err == nil && (len(l) != 1 || l[0].State != r.State || l[0].Other != r.Other) {
		err = busy
	}
	if err != nil {
		free()
		return nil, err
	}
	return free, nil
}

func (m *Module) discard(c *core.Ctx, in RestoredIn) (struct{}, error) {
	s, r, err := m.second(c, in.Restored)
	if err != nil {
		return struct{}{}, err
	}
	if s.name != in.Name {
		return struct{}{}, renamedFault()
	}
	if s.x == nil {
		return struct{}{}, fault.New(422, "DBS-KIND", "NOVA cannot remove a database of "+kindName(s.kind)+".", "Remove “"+r.Other+"” with its own programs.")
	}
	if err := s.awake(); err != nil {
		return struct{}{}, err
	}
	c.Note("removed", r.Other)
	return struct{}{}, m.endRestored(c.With(context.WithoutCancel(c)), s, r)
}

// endRestored removes the second database and everything about it.
func (m *Module) endRestored(c *core.Ctx, s *spot, r *Restored) error {
	free, err := m.alone(c, r)
	if err != nil {
		return err
	}
	defer free()
	if r.Connection != "" {
		m.drop(r.Connection)
	}
	if err := m.throwAway(c, s, r.Other); err != nil {
		return err
	}
	if r.Connection != "" {
		l, err := m.query(c, `WHERE id=?`, r.Connection)
		if err != nil {
			return err
		}
		for _, x := range l {
			if k, err := m.secrets(); err == nil && x.secret != "" {
				_ = k.Drop(c, x.secret)
			}
			if err := m.erase(c, x.ID); err != nil {
				return err
			}
		}
	}
	return m.dropRestored(c, r.ID)
}

// sweepRestored removes replaced databases after a week, and what a cut-off
// test has left. With start, nothing can be on its way.
func (m *Module) sweepRestored(ctx context.Context, start bool) {
	l, err := m.restoredOnes(ctx, `WHERE state=? AND until<? OR state=? AND (? OR at<?)`, exchanged, core.FormatTime(m.now()), trying, start, core.FormatTime(m.now().Add(-24*time.Hour)))
	if err != nil {
		m.k.Log.Warn("restored databases were not looked through", "err", err)
		return
	}
	for _, r := range l {
		cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		c := m.k.System(cctx, "backups.database.discard", "BKP-08")
		s, err := m.spot(c, r.Database)
		if err == nil {
			err = m.endRestored(c, s, r)
		}
		if err != nil {
			m.k.Log.Warn("a database that is not needed any more is still there", "database", r.Other, "err", err)
		} else if r.State == exchanged {
			_ = m.k.Audit.System(ctx, "backups.database.discard", "BKP-08", s.object(), core.Data{"removed": r.Other})
		}
		cancel()
	}
}

// ---- As a file -------------------------------------------------------------

type RestoreFileIn struct {
	RestoreOf
	Name string `json:"name"`
	Copy string `json:"copy"`
}

func (in RestoreFileIn) Object() core.Object {
	return RestoreIn{RestoreOf: in.RestoreOf, Name: in.Name}.Object()
}

// FilePass lets this session fetch the file once, within a minute. A download
// is an address of the browser and cannot carry a confirmation itself.
type FilePass struct {
	Pass string `json:"pass"`
}

type FetchIn struct {
	Pass string `json:"pass"`
}

type FileHead struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// passLife is short: the browser begins at once.
const passLife = time.Minute

type filePass struct {
	in      RestoreFileIn
	session string
	person  string
	until   time.Time
}

// copyOf opens the copy that is asked for.
func (m *Module) copyOf(c *core.Ctx, in RestoreFileIn) (*spot, *plans.OpenedDatabase, error) {
	s, err := m.aim(c, in.RestoreOf)
	if err != nil {
		return nil, nil, err
	}
	if s.name != in.Name {
		return nil, nil, renamedFault()
	}
	b, err := m.backups()
	if err != nil {
		return nil, nil, err
	}
	o, err := b.OpenDatabase(c, in.Copy, s.id)
	return s, o, err
}

// restoreFile allows to take the copy out as the program of the database made
// it. It is the only way back into Valkey and Redis, which read theirs at the
// start.
func (m *Module) restoreFile(c *core.Ctx, in RestoreFileIn) (FilePass, error) {
	if c.Session == nil || c.Person == nil {
		return FilePass{}, fault.Forbidden("backups.restore")
	}
	_, o, err := m.copyOf(c, in) // so that a missing copy is told here
	if err != nil {
		return FilePass{}, err
	}
	o.Close()
	c.Note("moment", core.FormatTime(o.At))
	c.Note("way", "file")
	p, now := rand.Text(), m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, x := range m.passes {
		if now.After(x.until) {
			delete(m.passes, k)
		}
	}
	m.passes[p] = filePass{in, c.Session.ID, c.Person.ID, now.Add(passLife)}
	return FilePass{p}, nil
}

// fetch hands out the file that was allowed. The rights are looked at again.
func (m *Module) fetch(c *core.Ctx, in FetchIn, w *rpc.Stream) error {
	m.mu.Lock()
	p, ok := m.passes[in.Pass]
	mine := ok && c.Session != nil && c.Person != nil && p.session == c.Session.ID && p.person == c.Person.ID
	if mine {
		delete(m.passes, in.Pass)
	}
	m.mu.Unlock()
	if !mine || m.now().After(p.until) {
		return fault.New(403, "BKP-PASS", "This download is no longer allowed.", "Choose “Save as a file” again.")
	}
	s, o, err := m.copyOf(c, p.in)
	if err != nil {
		return err
	}
	defer o.Close()
	c.Note("moment", core.FormatTime(o.At))
	end := map[string]string{db.Postgres: ".dump", db.MySQL: ".sql", db.MariaDB: ".sql", recipe.MongoDB: ".archive"}[s.kind]
	if err := w.Send(FileHead{newName(cmp.Or(s.database, s.name), stampOf(o.At)) + cmp.Or(end, ".rdb"), o.Size}); err != nil {
		return err
	}
	return o.Read(c, w)
}

// ---- Exchanging names ------------------------------------------------------

// swap gives the second database the name of the first one, and the other way
// round. The database does it in one step, so a crash leaves the state before
// or the one after it.
func (m *Module) swap(c *core.Ctx, s *spot, r *Restored) error {
	free, err := m.alone(c, r)
	if err != nil {
		return err
	}
	defer free()
	word := "before"
	if r.State == exchanged {
		word = "restored"
	}
	aside := newName(s.database, word+"_"+stampOf(m.now())+"_"+randomName(3))
	conns, err := m.query(c, `WHERE removed_at=''`)
	if err != nil {
		return err
	}
	for _, x := range conns { // sessions of NOVA would stand in the way
		if x.Database == s.database || x.Database == r.Other {
			m.drop(x.ID)
		}
	}
	// Visitors would only see errors while the sessions of the program end.
	if x, ok := core.Use[interface {
		Pause(c *core.Ctx, project, values string) (end func())
	}](m.k, "dep"); ok {
		label := ""
		if s.x != nil {
			if label = s.x.Label; label == Own {
				label = "development" // the word of the environments
			}
		}
		defer x.Pause(c, s.project, label)()
	}
	if s.kind == db.Postgres {
		err = m.swapPostgres(c, s, r.Other, aside)
	} else {
		err = m.swapMySQL(c, s, r.Other, aside)
	}
	if err != nil {
		return err
	}
	if r.State == beside {
		r.State, r.Until = exchanged, core.FormatTime(m.now().Add(keepReplaced))
	} else {
		r.State, r.Until = beside, ""
	}
	r.Other = aside
	if s.kind != db.Postgres && !slices.Contains(r.Notes, "views-stay") {
		r.Notes = append(r.Notes, "views-stay")
	}
	err = m.saveRestored(c, r)
	if r.Connection != "" {
		if l, e := m.query(c, `WHERE id=?`, r.Connection); e == nil && len(l) == 1 {
			x := l[0]
			x.Database, x.Name = aside, short(s.name+" ("+strings.ReplaceAll(word, "before", "replaced")+")", 79)
			err = errors.Join(err, m.k.Tx(c, func(tx *sql.Tx) error { return m.save(tx, x) }))
			m.changed(x.ID)
		}
	}
	for _, x := range conns {
		if x.Database == s.database {
			m.changed(x.ID)
		}
	}
	return err
}

const endSessions = `SELECT pg_catalog.pg_terminate_backend(pid) FROM pg_catalog.pg_stat_activity WHERE datname::text IN ($1::text, $2::text) AND pid <> pg_catalog.pg_backend_pid()`

func (m *Module) swapPostgres(c *core.Ctx, s *spot, other, aside string) error {
	now, then, old := quote(s.kind, s.database), quote(s.kind, other), quote(s.kind, aside)
	return m.visit(c, s, "postgres", false, func(ctx context.Context, q *db.Session) error {
		if err := likewise(ctx, q, s.database, other); err != nil {
			return err
		}
		return m.visit(c, s, "postgres", false, func(ctx context.Context, k *db.Session) error {
			// The first renaming holds the name, so that nobody can come in any
			// more, and waits five seconds for those who are there. They are
			// ended meanwhile; programs connect again by themselves.
			ctx, cancel := context.WithTimeout(ctx, time.Minute)
			defer cancel()
			over, gone := make(chan struct{}), make(chan struct{})
			go func() {
				defer close(gone)
				for {
					if _, err := do(ctx, k, endSessions, s.database, other); err != nil {
						return // the renaming will say what is wrong
					}
					select {
					case <-over:
						return
					case <-time.After(200 * time.Millisecond):
					}
				}
			}()
			defer func() { close(over); <-gone }()
			if err := q.Begin(ctx, db.Begin{HoldMs: time.Minute.Milliseconds()}); err != nil {
				return err
			}
			for _, sql := range []string{"ALTER DATABASE " + now + " RENAME TO " + old, "ALTER DATABASE " + then + " RENAME TO " + now} {
				if _, err := do(ctx, q, sql); err != nil {
					back, end := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
					defer end()
					_ = q.Rollback(back)
					return err
				}
			}
			return q.Commit(ctx)
		})
	})
}

// likewise gives a restored database what belongs to a database itself and is
// in no copy of its content: who may enter, and its settings.
func likewise(ctx context.Context, q *db.Session, from, to string) error {
	grants, err := do(ctx, q, `SELECT format('GRANT %s ON DATABASE %I TO %s%s', a.privilege_type, $2::text, CASE WHEN a.grantee = 0 THEN 'PUBLIC' ELSE quote_ident(r.rolname) END, CASE WHEN a.is_grantable AND a.grantee <> 0 THEN ' WITH GRANT OPTION' ELSE '' END)
		FROM pg_catalog.pg_database d CROSS JOIN LATERAL aclexplode(COALESCE(d.datacl, acldefault('d', d.datdba))) a LEFT JOIN pg_catalog.pg_roles r ON r.oid = a.grantee
		WHERE d.datname::text = $1::text AND a.grantee <> d.datdba AND (a.grantee = 0 OR r.rolname IS NOT NULL)`, from, to)
	if err != nil {
		return err
	}
	for _, g := range grants {
		if _, err := do(ctx, q, g[0]); err != nil {
			return err
		}
	}
	settings, err := do(ctx, q, `SELECT COALESCE(r.rolname, ''), split_part(v, '=', 1), substr(v, strpos(v, '=') + 1) FROM pg_catalog.pg_db_role_setting s JOIN pg_catalog.pg_database d ON d.oid = s.setdatabase
		LEFT JOIN pg_catalog.pg_roles r ON r.oid = s.setrole CROSS JOIN LATERAL unnest(s.setconfig) v WHERE d.datname::text = $1::text AND (s.setrole = 0 OR r.rolname IS NOT NULL)`, from)
	if err != nil {
		return err
	}
	for _, x := range settings {
		// Taken from the session, a value needs no quoting of its own kind.
		if err := q.Begin(ctx, db.Begin{HoldMs: time.Minute.Milliseconds()}); err != nil {
			return err
		}
		sql := "ALTER DATABASE " + quote(db.Postgres, to)
		if x[0] != "" {
			sql = "ALTER ROLE " + quote(db.Postgres, x[0]) + " IN DATABASE " + quote(db.Postgres, to)
		}
		_, err := do(ctx, q, `SELECT set_config($1::text, $2::text, true)`, x[1], x[2])
		if err == nil {
			name := []string{}
			for _, p := range strings.Split(x[1], ".") {
				name = append(name, quote(db.Postgres, p))
			}
			_, err = do(ctx, q, sql+" SET "+strings.Join(name, ".")+" FROM CURRENT")
		}
		if err != nil {
			_ = q.Rollback(ctx)
			return err
		}
		if err := q.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}

// swapMySQL moves the tables, because a database has no name there that could
// be changed. Views and procedures stay as they are today and find the tables
// by their names.
func (m *Module) swapMySQL(c *core.Ctx, s *spot, other, aside string) error {
	return m.visit(c, s, s.common(), false, func(ctx context.Context, q *db.Session) error {
		n := func(d, t string) string { return quote(s.kind, d) + "." + quote(s.kind, t) }
		tables := func(d string) ([][]string, error) {
			return do(ctx, q, `SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_TYPE = 'BASE TABLE'`, d)
		}
		l, err := do(ctx, q, `SELECT TRIGGER_NAME FROM information_schema.TRIGGERS WHERE TRIGGER_SCHEMA IN (?, ?) LIMIT 1`, s.database, other)
		if err != nil {
			return err
		}
		if len(l) > 0 {
			return fault.New(422, "BKP-TRIGGERS", "This database has triggers, and "+kindName(s.kind)+" cannot move tables that have some.", "Bring single tables back, or give your program the name “"+other+"”.")
		}
		now, err := tables(s.database)
		if err != nil {
			return err
		}
		then, err := tables(other)
		if err != nil {
			return err
		}
		if len(then) == 0 {
			return fault.New(422, "BKP-EMPTY", "The other database has no tables.", "Choose another moment.")
		}
		set, err := do(ctx, q, `SELECT DEFAULT_CHARACTER_SET_NAME, DEFAULT_COLLATION_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME = ?`, s.database)
		if err != nil || len(set) != 1 {
			return errors.Join(err, fault.NotFound())
		}
		for _, w := range set[0] {
			if strings.Trim(w, "abcdefghijklmnopqrstuvwxyz0123456789_") != "" {
				return errors.New("dbs: an unexpected character set")
			}
		}
		moves := []string{}
		for _, t := range now {
			moves = append(moves, n(s.database, t[0])+" TO "+n(aside, t[0]))
		}
		for _, t := range then {
			moves = append(moves, n(other, t[0])+" TO "+n(s.database, t[0]))
		}
		if _, err := do(ctx, q, "SET SESSION lock_wait_timeout = 30"); err != nil {
			return err
		}
		if _, err := do(ctx, q, "CREATE DATABASE "+quote(s.kind, aside)+" CHARACTER SET "+set[0][0]+" COLLATE "+set[0][1]); err != nil {
			return err
		}
		empty := func(d string) {
			// What is left holds no tables, only views and procedures.
			if l, err := tables(d); err != nil || len(l) > 0 {
				return
			}
			if _, err := do(ctx, q, "DROP DATABASE "+quote(s.kind, d)); err != nil {
				m.k.Log.Warn("an empty database was left", "database", d, "err", err)
			}
		}
		if _, err := do(ctx, q, "RENAME TABLE "+strings.Join(moves, ", ")); err != nil {
			empty(aside)
			return err
		}
		empty(other)
		return nil
	})
}
