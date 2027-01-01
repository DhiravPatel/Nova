// Package edt holds the operations of the Session Worker for the editor. It
// reads and writes files; nothing of a project is ever run here. What runs
// programs of a project lies in the folders below: guest, helpers, tools and
// tasks.
package edt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type Name = safefs.Name

// inline is the size up to which the text travels inside the answer.
const inline = 1 << 20

type OpenIn struct {
	Path     Name   `json:"path"`
	Encoding string `json:"encoding,omitempty"` // chosen by the person
	// Raw shows content that is not text; it can only be read.
	Raw   bool  `json:"raw,omitempty"`
	Limit int64 `json:"limit"` // for full editing
}

// File describes an opened file.
type File struct {
	Path Name `json:"path"`
	// Target is the real file if Path is a link.
	Target     Name      `json:"target,omitempty"`
	Size       int64     `json:"size"`
	Version    string    `json:"version"` // fingerprint of the content
	ModifiedAt time.Time `json:"modifiedAt"`
	Mode       string    `json:"mode"`
	Owner      string    `json:"owner"`
	Writable   bool      `json:"writable"`
	Form
	// Sure is false if the encoding was guessed.
	Sure bool `json:"sure"`
	// Exact is false if the text cannot be written back without a change.
	Exact bool   `json:"exact"`
	Style *Style `json:"style,omitempty"`
	// Viewer: too large for full editing, see edit.slice.
	Viewer bool `json:"viewer,omitempty"`
	// Text is left out above 1 MB; then it is fetched with edit.text.
	Text *string `json:"text,omitempty"`
}

type TextIn struct {
	Path     Name   `json:"path"`
	Encoding string `json:"encoding"`
	Raw      bool   `json:"raw,omitempty"`
	Version  string `json:"version"` // the content must still be this one
	Limit    int64  `json:"limit"`
}

type SaveIn struct {
	Path Name `json:"path"`
	// Base is the version on which the text is based. It is empty for a new
	// file, which then must not exist. To overwrite the change of somebody
	// else, the version of that change is sent, as proof that it was seen.
	Base string `json:"base"`
	Form
	Size  int64 `json:"size"` // of the body; a part is never taken for the whole
	Limit int64 `json:"limit"`
}

type Saved struct {
	Path       Name      `json:"path"`
	Version    string    `json:"version"`
	Size       int64     `json:"size"`
	ModifiedAt time.Time `json:"modifiedAt"`
	Created    bool      `json:"created,omitempty"`
	// Same: the file already had this content.
	Same bool `json:"same,omitempty"`
	// Copy is where the old content lies, if it was overwritten in place.
	Copy     Name   `json:"copy,omitempty"`
	LineEnds string `json:"lineEnds,omitempty"`
}

// Register adds the operations.
func Register(r *ops.Registry) {
	ops.Handle(r, "edit.open", func(_ *ops.Call, in OpenIn) (File, error) { return open(in) })
	ops.Stream(r, "edit.text", text)
	ops.Stream(r, "edit.save", func(_ *ops.Call, in SaveIn, s *rpc.Stream) error {
		b, err := body(s, in.Size, in.Limit)
		if err != nil {
			return err
		}
		out, err := save(in, b)
		if err != nil {
			return err
		}
		return s.Send(out)
	})
	ops.Stream(r, "edit.watch", watch)
	ops.Handle(r, "edit.tree", func(_ *ops.Call, in TreeIn) (TreeOut, error) { return tree(in) })
	ops.Handle(r, "edit.files", func(c *ops.Call, in FilesIn) (FilesOut, error) { return files(c, in) })
	ops.Handle(r, "edit.slice", func(_ *ops.Call, in SliceIn) (SliceOut, error) { return slice(in) })
	ops.Handle(r, "edit.find", func(c *ops.Call, in FindIn) (FindOut, error) { return find(c, in) })
	ops.Stream(r, "edit.search", search)
	ops.Handle(r, "edit.health", func(c *ops.Call, in HealthIn) (Health, error) { return health(c, in) })
	ops.Handle(r, "edit.picture", func(c *ops.Call, in PictureIn) (PictureOut, error) { return picture(c, in) })
	ops.Handle(r, "edit.folder", func(_ *ops.Call, in TreeIn) (struct{}, error) { return struct{}{}, folderThere(in.Path) })
	ops.Handle(r, "edit.symbols", func(c *ops.Call, in SymbolsIn) (SymbolsOut, error) { return symbols(c, in) })
	ops.Handle(r, "edit.outline", func(_ *ops.Call, in OutlineIn) (SymbolsOut, error) { return outline(in) })
	ops.Handle(r, "edit.define", func(c *ops.Call, in DefineIn) (DefineOut, error) { return define(c, in) })
	ops.Handle(r, "edit.replace", func(c *ops.Call, in ReplaceIn) (Replaced, error) { return replace(c, in) })
	ops.Handle(r, "edit.apply", func(c *ops.Call, in ApplyIn) (Replaced, error) { return apply(c, in) })
	ops.Handle(r, "edit.points", func(_ *ops.Call, in PointsIn) (PointsOut, error) { return points(in) })
	ops.Handle(r, "edit.point-back", func(c *ops.Call, in PointIn) (Replaced, error) { return back(c, in) })
	ops.Stream(r, "edit.splice", func(_ *ops.Call, in SpliceIn, s *rpc.Stream) error {
		b, err := body(s, in.Size, 4<<20)
		if err != nil {
			return err
		}
		out, err := splice(in, b)
		if err != nil {
			return err
		}
		return s.Send(out)
	})
}

// body reads what the browser sends, completely or not at all.
func body(s *rpc.Stream, size, limit int64) ([]byte, error) {
	if size < 0 || size > limit*2 {
		return nil, fault.New(413, "TOO-LARGE", "This text is too large to be saved at once.", "Save a part of it under another name.")
	}
	b, err := io.ReadAll(io.LimitReader(s.Reader(), size+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) != size {
		return nil, fault.New(400, "INCOMPLETE", "The text did not arrive completely, so nothing was saved.", "Save again.").WithWork("The file is unchanged, and your text is still in the editor.")
	}
	return b, nil
}

func version(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:16])
}

// Version is the fingerprint of a content, as the editor knows it.
func Version(b []byte) string { return version(b) }

func ownerName(uid uint32) string {
	if u, err := user.LookupId(strconv.FormatUint(uint64(uid), 10)); err == nil {
		return u.Username
	}
	return strconv.FormatUint(uint64(uid), 10)
}

// look opens the file behind a path for reading.
func look(p Name) (d *safefs.Dir, n Name, f *os.File, st safefs.Info, err error) {
	d, n, err = safefs.Resolve(p)
	if err != nil {
		return nil, "", nil, st, err
	}
	if f, st, err = d.OpenFile(n); err != nil {
		d.Close()
		return nil, "", nil, st, err
	}
	return d, n, f, st, nil
}

func open(in OpenIn) (File, error) {
	d, n, f, st, err := look(in.Path)
	if err != nil {
		return File{}, safefs.Fault(err, in.Path.Base())
	}
	defer d.Close()
	defer f.Close()
	out := File{Path: in.Path, Size: st.Size, ModifiedAt: st.Modified, Mode: fmt.Sprintf("%04o", st.Mode), Owner: ownerName(st.UID), Writable: d.Access(n, unix.W_OK) && !in.Raw}
	if dir, err := d.Path(); err == nil && dir != "" {
		if real := dir.Join(n); real != in.Path && n != in.Path.Base() || isLink(in.Path) {
			out.Target = real
		}
	}
	if st.Size > in.Limit {
		head := make([]byte, 64<<10)
		k, _ := io.ReadFull(f, head)
		form, text, sure := guess(cutRune(head[:k]))
		if !text && !in.Raw {
			return File{}, notText(st.Size)
		}
		if form.Encoding != UTF8 && form.Encoding != Win1252 {
			form = Form{Encoding: Win1252}
		}
		out.Form, out.Sure, out.Viewer, out.Version = form, sure, true, st.Version()
		out.LineEnds = lineEnds(head[:k])
		return out, nil
	}
	b, err := readAll(f, st, in.Limit)
	if err != nil {
		return File{}, safefs.Fault(err, in.Path.Base())
	}
	t, form, sure, exact, err := read(b, in.Encoding, in.Raw)
	if err != nil {
		return File{}, err
	}
	out.Form, out.Sure, out.Exact, out.Version, out.Size = form, sure, exact, version(b), int64(len(b))
	out.Style = styleOf(in.Path)
	if len(t) <= inline {
		s := string(t)
		out.Text = &s
	}
	return out, nil
}

func isLink(p Name) bool {
	d, n, err := safefs.Locate(p)
	if err != nil {
		return false
	}
	defer d.Close()
	st, err := d.Lstat(n)
	return err == nil && st.Kind == safefs.Link
}

func notText(size int64) error { return fault.Spec("EDT-01-E1").WithStatus(415).With("size", size) }

// readAll reads a file as one state: if it is written meanwhile, it reads
// again.
func readAll(f *os.File, st safefs.Info, limit int64) ([]byte, error) {
	for range 5 {
		b, err := io.ReadAll(io.LimitReader(io.NewSectionReader(f, 0, 1<<62), limit*2+1))
		if err != nil {
			return nil, err
		}
		now, err := safefs.StatFile(f)
		if err != nil {
			return nil, err
		}
		if now.Version() == st.Version() {
			return b, nil
		}
		st = now
		time.Sleep(20 * time.Millisecond)
	}
	return nil, fault.New(409, "EDT-BUSY", "Another program is writing this file all the time.", "Follow it in the log view, or try again when the program is done.")
}

func read(b []byte, chosen string, raw bool) (t []byte, f Form, sure, exact bool, err error) {
	f, text, sure := guess(b)
	if chosen != "" {
		if !slices.Contains(encodings, chosen) {
			return nil, f, false, false, fault.Invalid("encoding", "This encoding is not known.")
		}
		f, sure = Form{Encoding: chosen, BOM: f.BOM && f.Encoding == chosen}, true
	} else if !text {
		if !raw {
			return nil, f, false, false, notText(int64(len(b)))
		}
		f = Form{Encoding: Win1252}
	}
	t, exact = decode(b, f)
	f.LineEnds = lineEnds(t)
	return plain(t), f, sure, exact, nil
}

// text sends the text of a file that is too large for one answer.
func text(_ *ops.Call, in TextIn, s *rpc.Stream) error {
	d, _, f, st, err := look(in.Path)
	if err != nil {
		return safefs.Fault(err, in.Path.Base())
	}
	defer d.Close()
	defer f.Close()
	if st.Size > in.Limit {
		return fault.Spec("EDT-01-E2").WithStatus(413)
	}
	b, err := readAll(f, st, in.Limit)
	if err != nil {
		return safefs.Fault(err, in.Path.Base())
	}
	if version(b) != in.Version {
		return changed(b, st)
	}
	t, _, _, _, err := read(b, in.Encoding, in.Raw)
	if err != nil {
		return err
	}
	if err := s.Send(map[string]any{"name": in.Path.Base().Display() + ".txt", "size": len(t), "type": "text/plain", "inline": true}); err != nil {
		return err
	}
	_, err = s.Write(t)
	return err
}

// changed is EDT-02-E1. Who made the change is not known to a file, so only
// the time is named.
func changed(b []byte, st safefs.Info) error {
	f := fault.Spec("EDT-02-E1").WithWork("Your text is still in the editor.").
		With("version", version(b)).With("size", len(b)).With("modifiedAt", st.Modified.UTC().Format(time.RFC3339))
	f.Message = "This file was changed on the server while you were editing it."
	f.Next = "Compare both versions, then overwrite it or save yours under another name."
	return f
}

func save(in SaveIn, b []byte) (Saved, error) {
	none := Saved{}
	if !slices.Contains(encodings, in.Encoding) {
		return none, fault.Invalid("encoding", "This encoding is not known.")
	}
	if !slices.Contains([]string{"", "lf", "crlf", "cr", "mixed"}, in.LineEnds) {
		return none, fault.Invalid("lineEnds", "Choose LF, CRLF or CR.")
	}
	d, n, err := safefs.Resolve(in.Path)
	if err != nil {
		return none, safefs.Fault(err, in.Path.Base())
	}
	defer d.Close()

	var old []byte
	var was safefs.Info
	exists := false
	switch f, st, err := d.OpenFile(n); {
	case err == nil:
		old, err = readAll(f, st, max(in.Limit, st.Size))
		if err == nil {
			was, err = safefs.StatFile(f)
		}
		f.Close()
		if err != nil {
			return none, safefs.Fault(err, in.Path.Base())
		}
		exists = true
	case errors.Is(err, fs.ErrNotExist):
	default:
		return none, refused(err, d, n, in.Path)
	}
	out := withEnds(b, in.LineEnds, plainOld(old, in.Form))
	if out, err = encode(out, in.Form); err != nil {
		return none, err
	}
	done := Saved{Path: in.Path, Version: version(out), Size: int64(len(out)), LineEnds: in.LineEnds}
	if exists && version(old) != in.Base {
		if bytes.Equal(old, out) {
			// The answer to an earlier attempt was lost, or somebody had the
			// same idea.
			done.Same, done.ModifiedAt = true, was.Modified
			return done, nil
		}
		if in.Base == "" {
			return none, fault.New(409, "EDT-EXISTS", "There is already a file with this name.", "Choose another name, or compare it with yours.").
				With("version", version(old)).WithWork("Your text is still in the editor.")
		}
		return none, changed(old, was)
	}
	if !exists && in.Base != "" {
		f := fault.Spec("EDT-02-E1").WithWork("Your text is still in the editor.").With("gone", true)
		f.Message = "This file was moved or deleted while you were editing it."
		f.Next = "Create it again with your text, or save it under another name."
		return none, f
	}
	if exists && bytes.Equal(old, out) {
		done.Same, done.ModifiedAt = true, was.Modified
		return done, nil
	}
	if exists && !d.Access(n, unix.W_OK) {
		return none, refused(fs.ErrPermission, d, n, in.Path)
	}
	o := safefs.WriteOptions{New: !exists}
	if exists {
		o.IfVersion = was.Version()
		if direct(d, was) {
			if done.Copy, err = keepCopy(in.Path, old); err != nil {
				return none, refused(err, d, n, in.Path)
			}
		}
	}
	w, err := d.WriteFile(n, bytes.NewReader(out), o)
	switch {
	case errors.Is(err, safefs.ErrChanged), errors.Is(err, fs.ErrExist):
		in.Base = "?" // compare again with what is there now
		return save(in, b)
	case err != nil:
		return none, refused(err, d, n, in.Path)
	}
	if !w.InPlace && done.Copy != "" {
		_ = os.Remove(string(done.Copy))
		done.Copy = ""
	}
	done.Created, done.ModifiedAt = w.Created, w.Modified
	return done, nil
}

// plainOld is the old content as far as line ends matter.
func plainOld(old []byte, f Form) []byte {
	if f.LineEnds != "mixed" {
		return nil
	}
	t, _ := decode(old, f)
	return t
}

// direct tells whether the file has to be overwritten in its place, because
// an exchange would break hard links or change the owner, or the folder is
// closed. The old content is then kept elsewhere first.
func direct(d *safefs.Dir, st safefs.Info) bool {
	return st.Links > 1 || int(st.UID) != os.Geteuid() || !d.Access(".", unix.W_OK|unix.X_OK)
}

const copiesKept = 50

// copies lie in the person's own state folder.
func copies() Name {
	if d := os.Getenv("NOVA_DEV_ROOT"); d != "" {
		return Name(filepath.Join(d, "state", "edits"))
	}
	base := os.Getenv("XDG_STATE_HOME")
	if !filepath.IsAbs(base) {
		h := "/"
		if u, err := user.Current(); err == nil {
			h = u.HomeDir
		}
		base = filepath.Join(h, ".local", "state")
	}
	return Name(filepath.Join(base, "nova", "edits"))
}

func keepCopy(p Name, old []byte) (Name, error) {
	dir := copies()
	if err := os.MkdirAll(string(dir), 0o700); err != nil {
		return "", err
	}
	d, err := safefs.Open(dir)
	if err != nil {
		return "", err
	}
	defer d.Close()
	n := Name(time.Now().UTC().Format("20060102-150405.000") + "-" + version([]byte(p))[:8] + "-" + strings.ToValidUTF8(string(p.Base())[:min(len(p.Base()), 100)], ""))
	if _, err := d.WriteFile(n, bytes.NewReader(old), safefs.WriteOptions{New: true, Mode: 0o600}); err != nil {
		return "", err
	}
	var all []Name
	_ = d.Each(func(e safefs.Entry) error {
		if e.Kind == safefs.File && !e.Name.Hidden() {
			all = append(all, e.Name)
		}
		return nil
	})
	slices.Sort(all)
	for len(all) > copiesKept {
		_ = d.Unlink(all[0])
		all = all[1:]
	}
	return dir.Join(n), nil
}

// refused chooses between the errors of EDT-02.
func refused(err error, d *safefs.Dir, n, p Name) error {
	switch {
	case safefs.Full(err):
		return fault.Spec("EDT-02-E3").WithStatus(507).WithDetail(err.Error())
	case errors.Is(err, unix.EROFS):
		return safefs.Fault(err, p.Base())
	case errors.Is(err, fs.ErrPermission):
		f := fault.Spec("EDT-02-E2").WithStatus(403).WithWork("Your text stays in the editor.").WithDetail(err.Error())
		f.Next = "Save it under another name, or ask the owner of the file."
		st, e := d.Lstat(n)
		switch {
		case e != nil: // a new file in a closed folder
			f.Message = "Your account may not create files in this folder."
			f.Next = "Save it in another folder, or ask the owner of this one."
		case int(st.UID) == os.Geteuid():
			f.Message = "This file is set to read-only."
			f.Next = "Change its rights in Files, or save it under another name."
		default:
			f.Message = "This file belongs to " + ownerName(st.UID) + "."
			f = f.With("owner", ownerName(st.UID))
		}
		return f
	}
	return safefs.Fault(err, p.Base())
}

// ---- changes from outside --------------------------------------------------

type Watched struct {
	Path    Name   `json:"path"`
	Version string `json:"version"`
}

type WatchIn struct {
	Files []Watched `json:"files"`
	Limit int64     `json:"limit"`
}

// Change is told when a file no longer has the version that the editor knows.
type Change struct {
	Path       Name      `json:"path"`
	Version    string    `json:"version,omitempty"`
	Size       int64     `json:"size,omitempty"`
	ModifiedAt time.Time `json:"modifiedAt,omitzero"`
	Gone       bool      `json:"gone,omitempty"`
	Writable   bool      `json:"writable"`
}

const watchEvery = 1500 * time.Millisecond

// watch looks at the open files. Asking for the state of a few files costs
// next to nothing, works on every disk and notices an exchange by rename.
func watch(c *ops.Call, in WatchIn, s *rpc.Stream) error {
	if len(in.Files) > 200 {
		return fault.Invalid("files", "Too many files at once.")
	}
	type state struct{ stat, version string }
	known := make([]state, len(in.Files))
	for i, f := range in.Files {
		known[i].version = f.Version
	}
	go func() { _, _ = io.Copy(io.Discard, s.Reader()) }()
	t := time.NewTicker(watchEvery)
	defer t.Stop()
	for {
		for i, w := range in.Files {
			ch, stat, version, ok := compare(w.Path, known[i].stat, in.Limit)
			if !ok {
				continue
			}
			told := known[i].version == version
			known[i] = state{stat, version}
			if told {
				continue
			}
			if err := s.Send(ch); err != nil {
				return err
			}
		}
		select {
		case <-c.Done():
			return c.Err()
		case <-t.C:
		}
	}
}

func compare(p Name, stat string, limit int64) (ch Change, now, v string, ok bool) {
	ch.Path = p
	d, n, err := safefs.Resolve(p)
	if err != nil {
		return ch, "", "", false
	}
	defer d.Close()
	st, err := d.Lstat(n)
	if errors.Is(err, fs.ErrNotExist) {
		// Many programs replace a file by deleting it first.
		time.Sleep(100 * time.Millisecond)
		if st, err = d.Lstat(n); errors.Is(err, fs.ErrNotExist) {
			ch.Gone = true
			return ch, "gone", "gone", stat != "gone"
		}
	}
	if err != nil || st.Version() == stat {
		return ch, "", "", false
	}
	ch.Size, ch.ModifiedAt, ch.Writable = st.Size, st.Modified, d.Access(n, unix.W_OK)
	ch.Version = st.Version()
	if st.Size <= limit {
		f, st, err := d.OpenFile(n)
		if err != nil {
			return ch, "", "", false
		}
		defer f.Close()
		b, err := readAll(f, st, limit)
		if err != nil {
			return ch, "", "", false
		}
		ch.Version = version(b)
	}
	return ch, st.Version(), ch.Version, true
}

// ---- the tree --------------------------------------------------------------

type TreeIn struct {
	Path Name `json:"path"`
}

type Entry struct {
	Name   Name `json:"name"`
	Folder bool `json:"folder,omitempty"`
	Link   bool `json:"link,omitempty"`
	// Heavy: dependencies and build results, folded and not searched.
	Heavy bool `json:"heavy,omitempty"`
	// Special: neither file nor folder; it cannot be opened.
	Special bool `json:"special,omitempty"`
}

type TreeOut struct {
	Path     Name    `json:"path"`
	Entries  []Entry `json:"entries"`
	Total    int     `json:"total"`
	Writable bool    `json:"writable"`
}

const treeMax = 5000

var heavy = map[Name]bool{"node_modules": true, "bower_components": true, "vendor": true, "venv": true, ".venv": true, "__pycache__": true,
	".git": true, ".hg": true, ".svn": true, "target": true, "dist": true, "build": true, ".next": true, ".nuxt": true, ".cache": true,
	".gradle": true, ".tox": true, ".mypy_cache": true, ".pytest_cache": true, "Pods": true}

// tree reads one folder; without a path it is the home folder.
func tree(in TreeIn) (TreeOut, error) {
	if in.Path == "" {
		u, err := user.Current()
		if err != nil {
			return TreeOut{}, err
		}
		in.Path = Name(u.HomeDir)
	}
	d, err := safefs.Open(in.Path)
	if err != nil {
		return TreeOut{}, safefs.Fault(err, in.Path.Base())
	}
	defer d.Close()
	out := TreeOut{Path: in.Path, Entries: []Entry{}, Writable: d.Access(".", unix.W_OK)}
	err = d.Each(func(e safefs.Entry) error {
		if strings.HasPrefix(string(e.Name), safefs.TempPrefix) {
			return nil
		}
		out.Total++
		x := Entry{Name: e.Name, Folder: e.Kind == safefs.Folder}
		switch e.Kind {
		case safefs.Link:
			x.Link = true
			if st, err := d.Target(e.Name); err == nil {
				x.Folder = st.Kind == safefs.Folder
				x.Special = !x.Folder && st.Kind != safefs.File
			} else {
				x.Special = true
			}
		case safefs.File, safefs.Folder:
		default:
			x.Special = true
		}
		x.Heavy = x.Folder && heavy[e.Name]
		out.Entries = append(out.Entries, x)
		return nil
	})
	if err != nil {
		return out, safefs.Fault(err, in.Path.Base())
	}
	slices.SortFunc(out.Entries, func(a, b Entry) int {
		if a.Folder != b.Folder {
			if a.Folder {
				return -1
			}
			return 1
		}
		if c := strings.Compare(strings.ToLower(string(a.Name)), strings.ToLower(string(b.Name))); c != 0 {
			return c
		}
		return strings.Compare(string(a.Name), string(b.Name))
	})
	if len(out.Entries) > treeMax {
		out.Entries = out.Entries[:treeMax]
	}
	return out, nil
}

type FilesIn struct {
	Path Name `json:"path"`
}

type FilesOut struct {
	Files []Name `json:"files"` // relative to the folder
	// Partial: more files than the list can hold, or the disk was too slow.
	Partial bool `json:"partial,omitempty"`
	// Left counts dependency folders that were not entered.
	Left int `json:"left"`
}

const (
	filesMax   = 50_000
	filesBytes = 4 << 20
)

// files lists what "go to file" offers, near folders first.
func files(c context.Context, in FilesIn) (FilesOut, error) {
	root, err := safefs.Open(in.Path)
	if err != nil {
		return FilesOut{}, safefs.Fault(err, in.Path.Base())
	}
	defer root.Close()
	out := FilesOut{Files: []Name{}}
	size := 0
	end := time.Now().Add(8 * time.Second)
	full := errors.New("full")
	queue := []Name{""}
	for len(queue) > 0 && !out.Partial {
		rel := queue[0]
		queue = queue[1:]
		if c.Err() != nil {
			return out, c.Err()
		}
		d, err := root.Walk(rel, nil)
		if err != nil {
			continue
		}
		err = d.Each(func(e safefs.Entry) error {
			p := e.Name
			if rel != "" {
				p = rel.Join(e.Name)
			}
			switch {
			case strings.HasPrefix(string(e.Name), safefs.TempPrefix):
			case e.Kind == safefs.Folder && heavy[e.Name]:
				out.Left++
			case e.Kind == safefs.Folder:
				queue = append(queue, p)
			case e.Kind == safefs.File || e.Kind == safefs.Link:
				if size += len(p) + 4; len(out.Files) >= filesMax || size > filesBytes || time.Now().After(end) {
					return full
				}
				out.Files = append(out.Files, p)
			}
			return nil
		})
		d.Close()
		out.Partial = errors.Is(err, full)
	}
	return out, nil
}
