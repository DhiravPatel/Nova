package fil

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
)

// uploads knows the uploads that move right now. Everything that has to
// survive a restart lies in the records and, for the pieces, on the disk
// beside the target.
type uploads struct {
	mu   sync.Mutex
	live map[string]*liveUpload
}

type liveUpload struct {
	mu          sync.Mutex
	done, total int64 // bytes
	files, all  int
	now         string
	changed     chan struct{}
	over        chan any // result, or an error
}

func (l *liveUpload) tell(fn func()) {
	l.mu.Lock()
	fn()
	l.mu.Unlock()
	select {
	case l.changed <- struct{}{}:
	default:
	}
}

type session struct {
	id, folder, conflict, state, job string
	files                            int
	bytes                            int64
	at                               string
}

func (s session) dir() Name { return Name(must(s.folder)) }

func must(wire string) Name {
	var n Name
	b, _ := json.Marshal(wire)
	_ = json.Unmarshal(b, &n)
	return n
}

type beginIn struct {
	Folder    Name   `json:"folder"`
	Files     int    `json:"files"`
	Bytes     int64  `json:"bytes"`
	Largest   int64  `json:"largest"` // size of the largest file
	Conflict  string `json:"conflict"`
	KeepTimes bool   `json:"keepTimes,omitempty"`
}

func (i beginIn) Object() core.Object { o := ref(i.Folder); o.Kind = "folder"; return o }

type begun struct {
	ID        string       `json:"id"`
	PieceSize int64        `json:"pieceSize"`
	Job       core.JobInfo `json:"job"`
}

type pieceIn struct {
	Upload string `json:"upload"`
	Path   Name   `json:"path"`
	Size   int64  `json:"size"`
	Index  int    `json:"index"`
	SHA256 string `json:"sha256"`
}

type finishIn struct {
	Upload   string     `json:"upload"`
	Path     Name       `json:"path"`
	Size     int64      `json:"size"`
	Modified *time.Time `json:"modifiedAt,omitempty"`
	SHA256   string     `json:"sha256"`
	Conflict string     `json:"conflict,omitempty"` // another decision for this file
}

type stateIn struct {
	Upload string `json:"upload"`
	Paths  []Name `json:"paths"`
}

type fileState struct {
	Path  Name   `json:"path"`
	State string `json:"state"` // none, partial, done, skipped, failed
	Have  []int  `json:"have,omitempty"`
}

type uploadIn struct {
	Upload string `json:"upload"`
}

type uploadEnd struct {
	Folder  Name  `json:"folder"`
	Files   int   `json:"files"`
	Bytes   int64 `json:"bytes"`
	Skipped int   `json:"skipped"`
	// Paths are the first new files, for selecting them.
	Paths []Name `json:"paths"`
	undone
}

const uploadCols = `id,folder,conflict,state,job,files,bytes,at`

func (m *module) session(ctx context.Context, id, person string) (s session, err error) {
	err = m.k.DB().QueryRowContext(ctx, `SELECT `+uploadCols+` FROM fil_uploads WHERE id=? AND person=? AND state='open'`, id, person).
		Scan(&s.id, &s.folder, &s.conflict, &s.state, &s.job, &s.files, &s.bytes, &s.at)
	if errors.Is(err, sql.ErrNoRows) {
		err = fault.New(404, "FIL-NO-UPLOAD", "This upload is finished, was stopped, or is older than 24 hours.", "Start it again.")
	}
	return s, err
}

func (m *module) upload() {
	k := m.k
	core.Handle(k, core.Action{Name: "files.upload.check", Feature: "FIL-04", Risk: core.View}, pass[filapi.UploadCheckIn, filapi.UploadCheck]("fil.upload-check"))
	core.Handle(k, core.Action{Name: "files.upload.begin", Feature: "FIL-04"}, m.uploadBegin)
	// Pieces are steps of an upload that is recorded with its begin and end.
	core.Stream(k, core.Action{Name: "files.upload.piece", Feature: "FIL-04", Quiet: true}, m.uploadPiece)
	core.Stream(k, core.Action{Name: "files.upload.pack", Feature: "FIL-04", Quiet: true}, m.uploadPack)
	core.Handle(k, core.Action{Name: "files.upload.state", Feature: "FIL-04", Risk: core.View}, m.uploadState)
	core.Handle(k, core.Action{Name: "files.upload.finish", Feature: "FIL-04", Quiet: true, Timeout: 2 * time.Hour}, m.uploadFinish)
	core.Handle(k, core.Action{Name: "files.upload.end", Feature: "FIL-04"}, m.uploadEnd)
	core.Handle(k, core.Action{Name: "files.upload.cancel", Feature: "FIL-04", Timeout: long}, func(c *core.Ctx, in uploadIn) (struct{}, error) {
		if _, err := m.session(c, in.Upload, c.Person.ID); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, m.drop(c, in.Upload, "stopped")
	})
	k.Jobs.Resumable("files.upload", m.uploadJob)
}

func (m *module) uploadBegin(c *core.Ctx, in beginIn) (*begun, error) {
	switch in.Conflict {
	case filapi.Ask, filapi.Skip, filapi.KeepBoth, filapi.Replace:
	default:
		return nil, fault.Invalid("conflict", "Choose skip, keep both or replace.")
	}
	if in.Files < 1 || in.Bytes < 0 || in.Largest < 0 || in.Largest > in.Bytes {
		return nil, fault.Invalid("files", "Choose at least one file.")
	}
	if most := int64(m.k.Settings.Int("fil.largest-upload")) * 1_000_000; in.Largest > most {
		return nil, fault.New(413, "FIL-UPLOAD-LIMIT", fmt.Sprintf("One of these files is larger than the limit of %d MB.", most/1_000_000), "An administrator can change the limit in Settings under Largest upload.")
	}
	if _, err := core.Call[filapi.UploadCheck](c, c.Worker(), "fil.upload-check", filapi.UploadCheckIn{Folder: in.Folder, Paths: []Name{}, Bytes: in.Bytes}); err != nil {
		return nil, err
	}
	c.Note("folder", in.Folder)
	c.Note("files", in.Files)
	c.Note("size", in.Bytes)
	id := core.NewID()
	now := core.FormatTime(m.now())
	if err := m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO fil_uploads VALUES (?,?,?,?,?,?,?,?,'open','')`, id, c.Person.ID, in.Folder.Wire(), in.Conflict, in.Files, in.Bytes, now, now)
		return err
	}); err != nil {
		return nil, err
	}
	title := fmt.Sprintf("Upload %d files to “%s”", in.Files, in.Folder.Base().Display())
	if in.Files == 1 {
		title = fmt.Sprintf("Upload a file to “%s”", in.Folder.Base().Display())
	}
	m.liveOf(id, in.Files, in.Bytes)
	info, err := m.k.Jobs.Start(c, core.JobSpec{Kind: "files.upload", Title: title, Object: c.Target, CanStop: true, Params: uploadIn{id},
		StopEffect: "Files that have arrived stay. Unfinished ones are removed."}, m.uploadJob)
	if err != nil {
		return nil, err
	}
	_, _ = m.k.Records.Exec(c, `UPDATE fil_uploads SET job=? WHERE id=?`, info.ID, id)
	return &begun{ID: id, PieceSize: filapi.PieceSize, Job: info}, nil
}

func (m *module) liveOf(id string, files int, bytes int64) *liveUpload {
	m.uploads.mu.Lock()
	defer m.uploads.mu.Unlock()
	l := m.uploads.live[id]
	if l == nil {
		l = &liveUpload{total: bytes, all: files, changed: make(chan struct{}, 1), over: make(chan any, 1)}
		m.uploads.live[id] = l
	}
	return l
}

func (m *module) finishLive(id string, res any) {
	m.uploads.mu.Lock()
	l := m.uploads.live[id]
	delete(m.uploads.live, id)
	m.uploads.mu.Unlock()
	if l != nil {
		l.over <- res
	}
}

// uploadJob shows an upload in the list of jobs. The bytes come from the
// browser; the job only follows them. After a restart it waits for the
// browser to go on.
func (m *module) uploadJob(j *core.Job) (any, error) {
	var in uploadIn
	if err := json.Unmarshal(j.Params, &in); err != nil {
		return nil, err
	}
	s, err := m.session(j, in.Upload, j.Person.ID)
	if err != nil {
		return nil, err
	}
	l := m.liveOf(in.Upload, s.files, s.bytes)
	var arrived int64
	var count int
	_ = m.k.DB().QueryRowContext(j, `SELECT count(*), coalesce(sum(size),0) FROM fil_upload_files WHERE upload=? AND state NOT IN ('open','folder')`, in.Upload).Scan(&count, &arrived)
	l.mu.Lock()
	l.done, l.files = max(l.done, arrived), max(l.files, count)
	l.mu.Unlock()
	quiet := time.NewTimer(20 * time.Second)
	defer quiet.Stop()
	// Every message goes to all open browsers, so four in a second are enough.
	changed := l.changed
	var pause <-chan time.Time
	for {
		select {
		case <-pause:
			changed, pause = l.changed, nil
		case <-j.Done():
			if j.Info().State != "stopping" {
				return nil, j.Err() // NOVA ends; the upload stays
			}
			if err := m.drop(j.With(context.WithoutCancel(j.Ctx)), in.Upload, "stopped"); err != nil {
				return nil, err
			}
			return nil, context.Canceled
		case <-quiet.C:
			j.Step("Paused, waits for the browser")
		case <-changed:
			changed, pause = nil, time.After(250*time.Millisecond)
			quiet.Reset(20 * time.Second)
			l.mu.Lock()
			done, now := l.done, l.now
			l.mu.Unlock()
			j.Progress(min(done, s.bytes), s.bytes, "bytes")
			if now != "" && now != j.Info().Step {
				j.Step(now)
			}
		case res := <-l.over:
			if err, bad := res.(error); bad {
				return nil, err
			}
			j.Progress(s.bytes, s.bytes, "bytes")
			return res, nil
		}
	}
}

func (m *module) seen(id string) {
	_, _ = m.k.Records.Exec(context.Background(), `UPDATE fil_uploads SET seen=? WHERE id=?`, core.FormatTime(m.now()), id)
}

// relay passes the bytes of the browser on and returns the last message.
func relay(c *core.Ctx, op string, in any, s *rpc.Stream, each func(int)) (json.RawMessage, error) {
	call, err := core.Open(c, c.Worker(), op, in)
	if err != nil {
		return nil, err
	}
	defer call.Close()
	go func() {
		for {
			f, err := s.Recv()
			if err != nil {
				if errors.Is(err, io.EOF) {
					_ = call.CloseSend()
				} else {
					call.Close() // half a piece must not look like a whole one
				}
				return
			}
			if _, err := call.Write(f.Data); err != nil {
				return
			}
			each(len(f.Data))
		}
	}()
	var last json.RawMessage
	for {
		f, err := call.Recv()
		if err != nil {
			if last != nil && c.Err() == nil {
				return last, nil
			}
			return nil, err
		}
		if f.Message != nil {
			last = f.Message
		}
	}
}

func (m *module) uploadPiece(c *core.Ctx, in pieceIn, s *rpc.Stream) error {
	u, err := m.session(c, in.Upload, c.Person.ID)
	if err != nil {
		return err
	}
	l := m.liveOf(u.id, u.files, u.bytes)
	// Known before the first byte is written, so that it can be removed.
	if _, err := m.k.Records.Exec(c, `INSERT OR IGNORE INTO fil_upload_files VALUES (?,?,'open',?,'')`, u.id, in.Path.Wire(), in.Size); err != nil {
		return err
	}
	m.seen(u.id)
	var sent atomic.Int64
	raw, err := relay(c, "fil.upload-piece", filapi.PieceIn{UploadFile: filapi.UploadFile{Upload: u.id, Folder: u.dir(), Path: in.Path, Size: in.Size},
		Index: in.Index, SHA256: in.SHA256}, s, func(n int) {
		sent.Add(int64(n))
		l.tell(func() { l.done += int64(n); l.now = in.Path.Base().Display() })
	})
	if err != nil {
		l.tell(func() { l.done -= sent.Load() })
		return m.full(c, u, err)
	}
	var out filapi.PieceOut
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	if out.NewDir != nil {
		if err := m.arrived(c, u.id, []filapi.UploadedFile{{Path: out.NewDir.Path, State: "folder", Ident: out.NewDir.Ident, NewDir: out.NewDir}}); err != nil {
			return err
		}
	}
	return s.Send(core.Data{"index": out.Index})
}

// full gives FIL-04-E2 its numbers.
func (m *module) full(ctx context.Context, u session, err error) error {
	f := fault.From(err)
	if f.Code != "FIL-03-E2" {
		return err
	}
	var n int
	_ = m.k.DB().QueryRowContext(ctx, `SELECT count(*) FROM fil_upload_files WHERE upload=? AND state='done'`, u.id).Scan(&n)
	e := fault.Spec("FIL-04-E2").WithStatus(507).With("done", n).With("total", u.files).WithDetail(f.Detail)
	e.Message = fmt.Sprintf("The server ran out of space after %d of %d files.", n, u.files)
	return e
}

func (m *module) arrived(ctx context.Context, id string, files []filapi.UploadedFile) error {
	return m.k.Tx(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
		q, err := tx.Prepare(`INSERT INTO fil_upload_files VALUES (?,?,?,?,?) ON CONFLICT DO UPDATE SET state=excluded.state, size=excluded.size, result=excluded.result`)
		if err != nil {
			return err
		}
		defer q.Close()
		for _, f := range files {
			if f.State == "damaged" || f.State == "failed" || f.State == "conflict" {
				continue // may be sent again
			}
			b, err := json.Marshal(f)
			if err != nil {
				return err
			}
			key := f.Path.Wire()
			if f.State == "folder" {
				key = "//folder:" + key // no relative path looks like this
			}
			if _, err := q.Exec(id, key, f.State, f.Size, string(b)); err != nil {
				return err
			}
			if f.NewDir != nil && f.State != "folder" {
				d := filapi.UploadedFile{Path: f.NewDir.Path, State: "folder", Ident: f.NewDir.Ident, NewDir: f.NewDir}
				b, _ := json.Marshal(d)
				if _, err := q.Exec(id, "//folder:"+d.Path.Wire(), d.State, 0, string(b)); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (m *module) uploadPack(c *core.Ctx, in uploadIn, s *rpc.Stream) error {
	u, err := m.session(c, in.Upload, c.Person.ID)
	if err != nil {
		return err
	}
	l := m.liveOf(u.id, u.files, u.bytes)
	m.seen(u.id)
	var sent atomic.Int64
	raw, err := relay(c, "fil.upload-pack", filapi.PackIn{Upload: u.id, Folder: u.dir(), Conflict: u.conflict}, s, func(n int) {
		sent.Add(int64(n))
		l.tell(func() { l.done += int64(n) })
	})
	if err != nil {
		l.tell(func() { l.done -= sent.Load() })
		return m.full(c, u, err)
	}
	var out filapi.PackOut
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	var bytes int64
	var roots []Name
	for _, f := range out.Files {
		bytes += f.Size
		if f.Trash != nil {
			roots = append(roots, f.Trash.Root)
		}
	}
	m.roots(c, roots)
	l.tell(func() {
		l.done += bytes - sent.Load() // without the headers
		l.files += len(out.Files)
		if n := len(out.Files); n > 0 {
			l.now = out.Files[n-1].Path.Base().Display()
		}
	})
	if err := m.arrived(c, u.id, out.Files); err != nil {
		return err
	}
	if out.Full {
		return m.full(c, u, fault.Spec("FIL-03-E2"))
	}
	return s.Send(out)
}

func (m *module) uploadState(c *core.Ctx, in stateIn) ([]fileState, error) {
	u, err := m.session(c, in.Upload, c.Person.ID)
	if err != nil {
		return nil, err
	}
	if len(in.Paths) > 10_000 {
		return nil, fault.Invalid("paths", "Ask for at most 10,000 files at once.")
	}
	m.seen(u.id)
	known := map[string]string{}
	rows, err := m.k.DB().QueryContext(c, `SELECT path, state FROM fil_upload_files WHERE upload=?`, u.id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p, s string
		if err := rows.Scan(&p, &s); err != nil {
			return nil, err
		}
		known[p] = s
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]fileState, 0, len(in.Paths))
	var open []Name
	at := map[Name]int{}
	for _, p := range in.Paths {
		st := known[p.Wire()]
		switch st {
		case "":
			st = "none"
		case "open":
			st = "partial"
			at[p] = len(out)
			open = append(open, p)
		}
		out = append(out, fileState{Path: p, State: st})
	}
	if len(open) > 0 {
		l, err := core.Call[[]filapi.PieceState](c, c.Worker(), "fil.upload-state", filapi.DropIn{Upload: u.id, Folder: u.dir(), Paths: open})
		if err != nil {
			return nil, err
		}
		for _, p := range l {
			out[at[p.Path]].Have = p.Have
		}
	}
	return out, nil
}

func (m *module) uploadFinish(c *core.Ctx, in finishIn) (*filapi.UploadedFile, error) {
	u, err := m.session(c, in.Upload, c.Person.ID)
	if err != nil {
		return nil, err
	}
	m.seen(u.id)
	conflict := u.conflict
	if in.Conflict != "" {
		conflict = in.Conflict
	}
	out, err := core.Call[filapi.UploadedFile](c, c.Worker(), "fil.upload-finish", filapi.FinishIn{SHA256: in.SHA256,
		UploadFile: filapi.UploadFile{Upload: u.id, Folder: u.dir(), Path: in.Path, Size: in.Size, Modified: in.Modified, Conflict: conflict}})
	if err != nil {
		return nil, m.full(c, u, err)
	}
	if out.Trash != nil {
		m.roots(c, []Name{out.Trash.Root})
	}
	if err := m.arrived(c, u.id, []filapi.UploadedFile{out}); err != nil {
		return nil, err
	}
	l := m.liveOf(u.id, u.files, u.bytes)
	l.tell(func() { l.files++ })
	return &out, nil
}

// results reads what has arrived, in the order of arrival.
func (m *module) results(ctx context.Context, id string) (files, folders []filapi.UploadedFile, open []Name, err error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT path, state, result FROM fil_upload_files WHERE upload=? ORDER BY rowid`, id)
	if err != nil {
		return nil, nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p, s, raw string
		if err := rows.Scan(&p, &s, &raw); err != nil {
			return nil, nil, nil, err
		}
		if s == "open" {
			open = append(open, must(p))
			continue
		}
		var f filapi.UploadedFile
		if err := json.Unmarshal([]byte(raw), &f); err != nil {
			return nil, nil, nil, err
		}
		if s == "folder" {
			folders = append(folders, f)
		} else {
			files = append(files, f)
		}
	}
	return files, folders, open, rows.Err()
}

func (m *module) uploadEnd(c *core.Ctx, in uploadIn) (*uploadEnd, error) {
	u, err := m.session(c, in.Upload, c.Person.ID)
	if err != nil {
		return nil, err
	}
	out, err := m.close(c, u, "done")
	if err != nil {
		return nil, err
	}
	m.finishLive(u.id, out)
	return out, nil
}

// close ends an upload: it removes unfinished pieces, tells the others and
// prepares the way back.
func (m *module) close(c *core.Ctx, u session, state string) (*uploadEnd, error) {
	files, folders, open, err := m.results(c, u.id)
	if err != nil {
		return nil, err
	}
	if len(open) > 0 {
		if _, err := core.Call[struct{}](c, c.Worker(), "fil.upload-drop", filapi.DropIn{Upload: u.id, Folder: u.dir(), Paths: open}); err != nil {
			return nil, err
		}
	}
	out := &uploadEnd{Folder: u.dir(), Paths: []Name{}}
	var back []filapi.Step
	for _, d := range folders {
		back = append(back, filapi.Step{Do: "trash", Item: *d.NewDir})
	}
	inNew := func(p Name) bool {
		for _, d := range folders {
			if p.Within(d.NewDir.Path) {
				return true
			}
		}
		return false
	}
	for _, f := range files {
		if f.State != "done" {
			out.Skipped++
			continue
		}
		if f.Final == "" || (f.Ident == "" && f.NewDir == nil) {
			continue
		}
		out.Files++
		out.Bytes += f.Size
		if len(out.Paths) < eventNames {
			out.Paths = append(out.Paths, f.Final)
		}
		if f.Ident != "" && !inNew(f.Final) {
			back = append(back, filapi.Step{Do: "trash", Item: filapi.Item{Path: f.Final, Ident: f.Ident}})
			if f.Trash != nil {
				back = append(back, filapi.Step{Do: "restore", Trash: f.Trash.ID, Root: f.Trash.Root})
			}
		}
	}
	if err := m.k.Tx(context.WithoutCancel(c), func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM fil_uploads WHERE id=?`, u.id)
		if err == nil {
			_, err = tx.Exec(`DELETE FROM fil_upload_files WHERE upload=?`, u.id)
		}
		return err
	}); err != nil {
		return nil, err
	}
	c.Note("folder", u.dir())
	c.Note("files", out.Files)
	c.Note("size", out.Bytes)
	c.Note("state", state)
	if out.Files > 0 {
		o := ref(u.dir())
		o.Kind = "folder"
		emit(c, "file.uploaded", o, core.Data{"folder": u.dir(), "count": out.Files, "size": out.Bytes, "paths": out.Paths})
		if len(back) <= 20_000 {
			out.undone = m.remember(c, "upload", out.Paths[0].Base().Display(), out.Files, back)
		}
	}
	return out, nil
}

// drop stops an upload.
func (m *module) drop(c *core.Ctx, id, state string) error {
	u, err := m.session(c, id, c.Person.ID)
	if err != nil {
		return nil //nolint:nilerr // ended in the meantime
	}
	if _, err := m.close(c, u, state); err != nil {
		return err
	}
	msg := fault.New(499, "STOPPED", "This upload was stopped.", "Files that had arrived are in the folder.")
	if state == "abandoned" {
		msg = fault.New(410, "FIL-UPLOAD-OVER", "This upload was paused for more than 24 hours and has ended.", "Files that had arrived are in the folder. Upload the others again.")
	}
	m.finishLive(id, error(msg))
	return nil
}

func (m *module) abandonUploads(ctx context.Context, before time.Time) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, person FROM fil_uploads WHERE state='open' AND seen < ?`, core.FormatTime(before))
	if err != nil {
		return
	}
	var list [][2]string
	for rows.Next() {
		var x [2]string
		if rows.Scan(&x[0], &x[1]) == nil {
			list = append(list, x)
		}
	}
	rows.Close()
	for _, x := range list {
		if c, err := m.k.ForPerson(ctx, x[1], "files.upload.cancel", "FIL-04"); err == nil {
			if err := m.drop(c, x[0], "abandoned"); err != nil {
				m.k.Log.Warn("an old upload was not removed", "err", err)
			}
		}
	}
}
