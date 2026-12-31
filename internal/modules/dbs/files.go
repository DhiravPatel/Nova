package dbs

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dialect"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/dbs"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	// filesOpen of one person at most; the oldest gives way.
	filesOpen = 50
)

// busyWait is a variable for the tests.
var busyWait = 6 * time.Second

func (m *Module) fileActions() {
	k := m.k
	core.Handle(k, core.Action{Name: "databases.file.open", Feature: "DBS-21", Timeout: time.Minute}, m.fileOpen)
	core.Handle(k, core.Action{Name: "databases.file.check", Feature: "DBS-21"}, m.fileCheck)
	core.Handle(k, core.Action{Name: "databases.file.copy", Feature: "DBS-21", Risk: core.Change}, m.fileCopy)
	core.Handle(k, core.Action{Name: "databases.file.rescue", Feature: "DBS-21", Risk: core.Change}, m.fileRescue)
}

type FileOpenIn struct {
	Path safefs.Name `json:"path"`
	// Write asks for changes; without it the database itself refuses them.
	Write bool `json:"write,omitempty"`
}

func fileObject(p safefs.Name) core.Object {
	return core.Object{Kind: "file", ID: p.Wire(), Name: p.Base().Display()}
}

func (in FileOpenIn) Object() core.Object { return fileObject(in.Path) }

type FileSeen struct {
	Path     safefs.Name `json:"path"`
	Bytes    int64       `json:"bytes"`
	Modified time.Time   `json:"modifiedAt"`
	Owner    string      `json:"owner"`
	Writable bool        `json:"writable"`
	// Missing: the newest changes may lie in files that are not here.
	Missing bool `json:"missing"`
	Network bool `json:"network"` // locks may not work there
	Used    bool `json:"used"`    // an application seems to have it open
}

type FileOpenOut struct {
	Connection *Connection `json:"connection"`
	Look       FileSeen    `json:"look"`
}

// fileOpen makes a connection to a file. It belongs to this person only and is
// stored nowhere. The same file has the same id again, so copies of changed
// rows are found after a restart too.
func (m *Module) fileOpen(c *core.Ctx, in FileOpenIn) (out FileOpenOut, err error) {
	if in.Write && !c.Can("databases.write") {
		return out, fault.Forbidden("databases.write")
	}
	l, err := core.Call[dbs.FileLook](c, c.Worker(), dbs.OpFileLook, dbs.FileIn{Path: in.Path})
	if err != nil {
		return out, err
	}
	if err := fit(l, in.Write); err != nil {
		return out, err
	}
	sum := sha256.Sum256([]byte(c.Person.ID + "\x00" + string(l.Path)))
	x := &Connection{ID: "file" + hex.EncodeToString(sum[:14]), Name: l.Path.Base().Display(), Label: Own, Via: "file", owner: c.Person.ID, person: c.Person.ID,
		settled: settled{Kind: db.SQLite, File: l.Path.Wire(), Level: LevelRead, Ask: 100, RefuseDrop: true, RefuseAll: true}}
	if in.Write {
		x.Level = LevelFree
	}
	m.mu.Lock()
	old := m.files[x.ID]
	m.mu.Unlock()
	if old != nil && old.Level != x.Level {
		m.drop(x.ID) // its sessions still have the former mode
	}
	if err := m.fileTry(c, x); err != nil {
		if db.Is(err, db.FailReadOnly) {
			return out, unsettled()
		}
		return out, fileFault(err, x)
	}
	m.dress(x)
	x.Bytes, x.CheckedAt = l.Size, core.FormatTime(m.now())
	m.keepFile(x)
	c.Target = x.object()
	return FileOpenOut{x, FileSeen{Path: l.Path, Bytes: l.Size, Modified: l.Modified, Owner: l.Owner, Writable: l.Writable, Missing: l.CompanionsMissing, Network: l.Network,
		Used: slices.Contains(l.Companions, "-shm") || slices.Contains(l.Companions, "-journal")}}, nil
}

// fit refuses what cannot be opened.
func fit(l dbs.FileLook, write bool) error {
	switch {
	case l.Encrypted:
		return fault.New(422, "DBS-FILE-ENCRYPTED", "This file seems to be encrypted.", "Only the application that made it can read it.")
	case l.NotADatabase:
		return fault.New(422, "DBS-FILE-UNKNOWN", "This file is no database of SQLite.", "Open it with the editor.")
	case l.Damaged:
		return fault.Spec("DBS-21-E2")
	case write && !l.Writable:
		return fault.New(403, "DBS-FILE-WRITE", "Your account may only read this file.", "Open it for reading, or have the rights of the file changed.")
	}
	return nil
}

func unsettled() error {
	return fault.New(409, "DBS-FILE-UNSETTLED", "A change to this file was interrupted and is still half done.", "Open it for changes, or start its application. SQLite then takes back the unfinished change.")
}

// fileTry looks inside. An application that writes holds the file only for
// moments, so NOVA waits for it a little.
func (m *Module) fileTry(c *core.Ctx, x *Connection) error {
	for until := time.Now().Add(busyWait); ; {
		s, err := m.fileSession(c, x)
		if err == nil {
			x.Version, x.Number = s.Hello.Version, s.Hello.Number
			s.Close()
			return nil
		}
		if !db.Is(err, db.FailLock) || time.Now().After(until) {
			return err
		}
		select {
		case <-c.Done():
			return c.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// fileSession opens the file and reads its structure once.
func (m *Module) fileSession(c *core.Ctx, x *Connection) (*db.Session, error) {
	a, err := m.address(c, x)
	if err != nil {
		return nil, err
	}
	s, err := db.Connect(c, m.way(c, x), a)
	if err != nil {
		return nil, err
	}
	d, err := dialect.For(s.Hello)
	if err == nil {
		_, err = d.Mark(c, s)
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func fileFault(err error, x *Connection) error {
	if db.Is(err, db.FailLock) {
		return fault.Spec("DBS-21-E1").With("again", true)
	}
	return explain(err, x)
}

// keepFile remembers an open file until its window is closed.
func (m *Module) keepFile(x *Connection) {
	m.mu.Lock()
	m.files[x.ID] = x
	l := []*Connection{}
	for _, f := range m.files {
		if f.owner == x.owner {
			l = append(l, f)
		}
	}
	slices.SortFunc(l, func(a, b *Connection) int { return cmp.Compare(a.CheckedAt, b.CheckedAt) })
	gone := []string{}
	for len(l) > filesOpen {
		delete(m.files, l[0].ID)
		gone, l = append(gone, l[0].ID), l[1:]
	}
	m.mu.Unlock()
	for _, id := range gone {
		m.drop(id)
	}
}

type FilePathIn struct {
	Path safefs.Name `json:"path"`
}

func (in FilePathIn) Object() core.Object { return fileObject(in.Path) }

type FileChecked struct {
	OK       bool     `json:"ok"`
	Problems []string `json:"problems"` // in the words of SQLite, at most 100
}

func (m *Module) fileCheck(c *core.Ctx, in FilePathIn) (core.JobInfo, error) {
	if err := in.Path.CheckPath(); err != nil {
		return core.JobInfo{}, err
	}
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "databases.file.check", Title: "Check “" + in.Path.Base().Display() + "”", Object: in.Object(), CanStop: true, StopEffect: "Nothing is changed by the check."}, func(j *core.Job) (any, error) {
		r, err := core.Call[dbs.FileCheck](j.Ctx, j.Worker(), dbs.OpFileCheck, dbs.FileIn{Path: in.Path})
		if err != nil {
			return nil, err
		}
		return FileChecked{r.OK, append([]string{}, r.Lines...)}, nil
	})
}

type FileToIn struct {
	Path safefs.Name `json:"path"`
	To   safefs.Name `json:"to"` // must not exist
}

func (in FileToIn) Object() core.Object { return fileObject(in.Path) }

// fileTo starts work that writes a new file.
func (m *Module) fileTo(c *core.Ctx, in FileToIn, title, op string) (core.JobInfo, error) {
	for _, p := range []safefs.Name{in.Path, in.To} {
		if err := p.CheckPath(); err != nil {
			return core.JobInfo{}, err
		}
	}
	if strings.EqualFold(string(in.Path), string(in.To)) {
		return core.JobInfo{}, fault.Invalid("to", "Choose another name for the new file.")
	}
	c.Note("to", in.To.Display())
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "databases." + op, Title: title + " “" + in.Path.Base().Display() + "”", Object: in.Object(), CanStop: true, StopEffect: "The unfinished new file is removed."}, func(j *core.Job) (any, error) {
		to := dbs.FileTo{Path: in.Path, To: in.To}
		if op == "file.copy" {
			r, err := core.Call[dbs.FileMade](j.Ctx, j.Worker(), dbs.OpFileCopy, to)
			if err != nil {
				return nil, err
			}
			return r, nil
		}
		r, err := core.Call[dbs.FileRescued](j.Ctx, j.Worker(), dbs.OpFileRescue, to)
		if err != nil {
			return nil, err
		}
		r.Tables, r.Left = append([]dbs.RescuedTable{}, r.Tables...), append([]string{}, r.Left...)
		return r, nil
	})
}

func (m *Module) fileCopy(c *core.Ctx, in FileToIn) (core.JobInfo, error) {
	return m.fileTo(c, in, "Copy", "file.copy")
}

func (m *Module) fileRescue(c *core.Ctx, in FileToIn) (core.JobInfo, error) {
	return m.fileTo(c, in, "Rescue", "file.rescue")
}
