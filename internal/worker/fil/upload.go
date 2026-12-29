package fil

import (
	"bufio"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
)

// A large file arrives in numbered pieces. They are written to a hidden file
// next to the target. Beside it lies a list: 8 bytes with the size of the
// file, then for each piece one byte (1 = lies safely on the disk) and its
// SHA-256. A restart of any part of NOVA therefore loses nothing.
const (
	record   = 33
	packMax  = 5000
	headMax  = 64 << 10
	maxSlots = 1 << 20 // pieces of one file
)

func damaged(p Name) error {
	f := fault.Spec("FIL-04-E3").WithStatus(422).With("path", p.Wire())
	f.Message = fmt.Sprintf("\"%s\" arrived damaged and will be sent again.", p.Base().Display())
	return f
}

func checkUpload(u filapi.UploadFile) error {
	if !idForm.MatchString(u.Upload) {
		return fault.Invalid("upload", "This upload is not known.")
	}
	if err := errors.Join(u.Folder.CheckPath(), u.Path.CheckRelative()); err != nil {
		return fault.From(err)
	}
	if own(u.Path.Base()) {
		return fault.Invalid("path", "Names of this form are used by NOVA itself.")
	}
	if u.Size < 0 || (u.Size+filapi.PieceSize-1)/filapi.PieceSize > maxSlots {
		return fault.Invalid("size", "This file is too large.")
	}
	switch u.Conflict {
	case "", filapi.Ask, filapi.Skip, filapi.KeepBoth, filapi.Replace:
		return nil
	}
	return fault.Invalid("conflict", "Choose skip, keep both or replace.")
}

func (s *Service) uploadCheck(c *ops.Call, in filapi.UploadCheckIn) (*filapi.UploadCheck, error) {
	d, err := s.openListed(in.Folder)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	if !d.Access(".", unix.W_OK|unix.X_OK) {
		return nil, safefs.Fault(fs.ErrPermission, in.Folder.Base())
	}
	sp, err := disks.Of(d.FD())
	if err != nil {
		return nil, safefs.Fault(err, in.Folder.Base())
	}
	if in.Bytes > sp.Free {
		return nil, filapi.TooSmall(in.Bytes, sp.Free)
	}
	out := &filapi.UploadCheck{Conflicts: []Name{}, Free: sp.Free}
	var last *safefs.Dir
	var lastPath Name
	missing := map[Name]bool{}
	defer func() { last.Close() }()
	for _, p := range in.Paths {
		if err := p.CheckRelative(); err != nil {
			return nil, err
		}
		par := p.Parent()
		if missing[par] {
			continue
		}
		if last == nil || par != lastPath {
			last.Close()
			if last, err = d.Walk(par, nil); err != nil {
				last = nil
				missing[par] = true
				continue
			}
			lastPath = par
		}
		if _, err := last.Lstat(p.Base()); err == nil {
			out.Conflicts = append(out.Conflicts, p)
		}
	}
	return out, nil
}

// target opens the folder of a file and makes missing folders. It returns the
// topmost new one.
func target(folder, rel Name) (d *safefs.Dir, made *filapi.Item, err error) {
	root, err := safefs.Open(folder)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	at := folder
	d, err = root.Walk(rel.Parent(), func(p *safefs.Dir, n Name) error {
		err := p.NewFolder(n)
		if err == nil && made == nil {
			if st, err := p.Lstat(n); err == nil {
				if real, err := p.Path(); err == nil {
					at = real
				}
				made = &filapi.Item{Path: at.Join(n), Ident: st.Ident()}
			}
		}
		return err
	})
	return d, made, err
}

func uploadPart(u filapi.UploadFile) (data, list Name) {
	n := partName(u.Upload, u.Path)
	return n, n + ".list"
}

// mineFile opens or creates an own hidden file. Files that somebody else has
// put there are refused.
func (s *Service) mineFile(d *safefs.Dir, n Name, create bool) (*os.File, safefs.Info, error) {
	flags := unix.O_RDWR
	if create {
		flags |= unix.O_CREAT
	}
	f, st, err := d.OpenFlags(n, flags, 0o600)
	if err != nil {
		return nil, st, err
	}
	if st.UID != s.uid || st.Links != 1 {
		f.Close()
		return nil, st, fs.ErrPermission
	}
	return f, st, nil
}

func (s *Service) uploadPiece(c *ops.Call, in filapi.PieceIn, st *rpc.Stream) error {
	if err := checkUpload(in.UploadFile); err != nil {
		return err
	}
	pieces := int((in.Size + filapi.PieceSize - 1) / filapi.PieceSize)
	want, err := hex.DecodeString(in.SHA256)
	if in.Index < 0 || in.Index >= pieces || err != nil || len(want) != sha256.Size {
		return fault.Invalid("index", "This piece does not belong to the file.")
	}
	d, made, err := target(in.Folder, in.Path)
	if err != nil {
		return safefs.Fault(err, in.Path.Base())
	}
	defer d.Close()
	data, list := uploadPart(in.UploadFile)
	f, info, err := s.mineFile(d, data, true)
	if err != nil {
		return safefs.Fault(err, in.Path.Base())
	}
	defer f.Close()
	l, _, err := s.mineFile(d, list, true)
	if err != nil {
		return safefs.Fault(err, in.Path.Base())
	}
	defer l.Close()
	if info.Used == 0 {
		if err := safefs.Reserve(f, in.Size); err != nil {
			_ = d.Unlink(data)
			_ = d.Unlink(list)
			return safefs.Fault(err, in.Path.Base())
		}
	}
	var size [8]byte
	binary.BigEndian.PutUint64(size[:], uint64(in.Size))
	var was [8]byte
	if n, _ := l.ReadAt(was[:], 0); n == 8 && was != size {
		return safefs.Fault(safefs.ErrChanged, in.Path.Base())
	}
	if _, err := l.WriteAt(size[:], 0); err != nil {
		return safefs.Fault(err, in.Path.Base())
	}
	off := int64(in.Index) * filapi.PieceSize
	length := min(filapi.PieceSize, in.Size-off)
	h := sha256.New()
	n, err := io.Copy(io.NewOffsetWriter(f, off), io.TeeReader(io.LimitReader(st.Reader(), length), h))
	if err != nil {
		return safefs.Fault(err, in.Path.Base())
	}
	if n != length || string(h.Sum(nil)) != string(want) {
		return damaged(in.Path)
	}
	// First the content, then the note that it is there.
	if err := f.Sync(); err != nil {
		return safefs.Fault(err, in.Path.Base())
	}
	if _, err := l.WriteAt(append([]byte{1}, want...), 8+int64(in.Index)*record); err != nil {
		return safefs.Fault(err, in.Path.Base())
	}
	if err := l.Sync(); err != nil {
		return safefs.Fault(err, in.Path.Base())
	}
	return st.Send(filapi.PieceOut{Index: in.Index, NewDir: made})
}

func (s *Service) uploadState(c *ops.Call, in filapi.DropIn) ([]filapi.PieceState, error) {
	out := []filapi.PieceState{}
	for _, p := range in.Paths {
		u := filapi.UploadFile{Upload: in.Upload, Folder: in.Folder, Path: p}
		if err := checkUpload(u); err != nil {
			return nil, err
		}
		st := filapi.PieceState{Path: p, Have: []int{}}
		if d, _, err := s.existing(u); err == nil {
			_, list := uploadPart(u)
			if l, _, err := s.mineFile(d, list, false); err == nil {
				r := bufio.NewReader(l)
				_, _ = r.Discard(8)
				var rec [record]byte
				for i := 0; ; i++ {
					if _, err := io.ReadFull(r, rec[:]); err != nil {
						break
					}
					if rec[0] == 1 {
						st.Have = append(st.Have, i)
					}
				}
				l.Close()
			}
			d.Close()
		}
		out = append(out, st)
	}
	return out, nil
}

func (s *Service) existing(u filapi.UploadFile) (*safefs.Dir, *filapi.Item, error) {
	root, err := safefs.Open(u.Folder)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	d, err := root.Walk(u.Path.Parent(), nil)
	return d, nil, err
}

func (s *Service) uploadDrop(c *ops.Call, in filapi.DropIn) (struct{}, error) {
	for _, p := range in.Paths {
		u := filapi.UploadFile{Upload: in.Upload, Folder: in.Folder, Path: p}
		if err := checkUpload(u); err != nil {
			return struct{}{}, err
		}
		if d, _, err := s.existing(u); err == nil {
			data, list := uploadPart(u)
			_ = d.Unlink(data)
			_ = d.Unlink(list)
			d.Close()
		}
	}
	return struct{}{}, nil
}

// uploadFinish compares the whole file with the checksums and gives it its
// name in one step.
func (s *Service) uploadFinish(c *ops.Call, in filapi.FinishIn) (*filapi.UploadedFile, error) {
	if err := checkUpload(in.UploadFile); err != nil {
		return nil, err
	}
	name := in.Path.Base()
	d, _, err := s.existing(in.UploadFile)
	if err != nil {
		return nil, safefs.Fault(err, name)
	}
	defer d.Close()
	data, list := uploadPart(in.UploadFile)
	f, _, err := s.mineFile(d, data, false)
	if err != nil {
		return nil, safefs.Fault(err, name)
	}
	defer f.Close()
	l, _, err := s.mineFile(d, list, false)
	if err != nil {
		return nil, safefs.Fault(err, name)
	}
	defer l.Close()
	pieces := int((in.Size + filapi.PieceSize - 1) / filapi.PieceSize)
	all := sha256.New()
	buf := make([]byte, 256<<10)
	missing := []int{}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, safefs.Fault(err, name)
	}
	for i := range pieces {
		if c.Err() != nil {
			return nil, c.Err()
		}
		var rec [record]byte
		_, err := l.ReadAt(rec[:], 8+int64(i)*record)
		ok := err == nil && rec[0] == 1
		h := sha256.New()
		length := min(filapi.PieceSize, in.Size-int64(i)*filapi.PieceSize)
		if n, err := io.CopyBuffer(struct{ io.Writer }{h}, io.LimitReader(f, length), buf); ok && (err != nil || n != length || string(h.Sum(nil)) != string(rec[1:])) {
			ok = false
			_, _ = l.WriteAt([]byte{0}, 8+int64(i)*record)
		}
		if !ok {
			missing = append(missing, i)
			if _, err := f.Seek(int64(i+1)*filapi.PieceSize, io.SeekStart); err != nil {
				return nil, safefs.Fault(err, name)
			}
		}
		all.Write(rec[1:])
	}
	if len(missing) > 0 {
		return nil, fault.From(damaged(in.Path)).With("pieces", missing)
	}
	if hex.EncodeToString(all.Sum(nil)) != in.SHA256 {
		// Every piece is what was sent, but this is not the file that the
		// browser has now. It has to begin again.
		_ = d.Unlink(data)
		_ = d.Unlink(list)
		return nil, damaged(in.Path)
	}
	if err := f.Truncate(in.Size); err != nil {
		return nil, safefs.Fault(err, name)
	}
	if err := s.dress(d, f, in.Modified); err != nil {
		return nil, safefs.Fault(err, name)
	}
	if err := f.Sync(); err != nil {
		return nil, safefs.Fault(err, name)
	}
	out := s.place(d, data, in.UploadFile, nil)
	if out.State == "failed" || out.State == "conflict" {
		return out, nil // the pieces stay for another decision
	}
	_ = d.Unlink(list)
	d.Sync()
	return out, nil
}

// dress gives a new file the usual rights and, if wanted, its old time.
func (s *Service) dress(d *safefs.Dir, f *os.File, at *time.Time) error {
	if err := d.Usual(f); err != nil {
		return err
	}
	if at != nil {
		tv := unix.NsecToTimeval(at.UnixNano())
		return unix.Futimes(int(f.Fd()), []unix.Timeval{tv, tv})
	}
	return nil
}

// place gives a complete hidden file its real name.
func (s *Service) place(d *safefs.Dir, tmp Name, u filapi.UploadFile, made *filapi.Item) *filapi.UploadedFile {
	out := &filapi.UploadedFile{Path: u.Path, Size: u.Size, NewDir: made, State: "done"}
	fail := func(err error) *filapi.UploadedFile {
		l := left(u.Path, err)
		out.State, out.Reason, out.Code = "failed", l.Reason, l.Code
		return out
	}
	n := u.Path.Base()
	err := d.Rename(tmp, d, n)
	if errors.Is(err, fs.ErrExist) {
		switch u.Conflict {
		case filapi.Skip:
			_ = d.Unlink(tmp)
			out.State = "skipped"
			return out
		case filapi.KeepBoth:
			for range 5 {
				if n, err = d.FreeName(u.Path.Base()); err != nil {
					break
				}
				if err = d.Rename(tmp, d, n); !errors.Is(err, fs.ErrExist) {
					break
				}
			}
		case filapi.Replace:
			if err := s.guard().Check(d, n); err != nil {
				return fail(err)
			}
			e, err := s.putAway(d, n)
			if err != nil {
				return fail(err)
			}
			if err := d.Rename(tmp, d, n); err != nil {
				_, _ = s.restoreOne(e)
				return fail(err)
			}
			out.Trash = &filapi.TrashRef{ID: e.ID, Root: e.Root}
			return s.placed(d, n, u, out)
		default:
			out.State = "conflict"
			return out
		}
	}
	if err != nil {
		return fail(err)
	}
	return s.placed(d, n, u, out)
}

func (s *Service) placed(d *safefs.Dir, n Name, u filapi.UploadFile, out *filapi.UploadedFile) *filapi.UploadedFile {
	out.Final = u.Folder.Join(u.Path)
	if n != u.Path.Base() {
		out.Final = out.Final.Parent().Join(n)
	}
	if st, err := d.Lstat(n); err == nil {
		out.Ident = st.Ident()
	}
	return out
}

// uploadPack unpacks many small files from one stream. They get their names
// at the end, when all of them lie safely on the disk; if the connection
// breaks before, none of them appears.
func (s *Service) uploadPack(c *ops.Call, in filapi.PackIn, st *rpc.Stream) error {
	if err := checkUpload(filapi.UploadFile{Upload: in.Upload, Folder: in.Folder, Path: "x", Conflict: in.Conflict}); err != nil {
		return err
	}
	type waiting struct {
		d    *safefs.Dir
		tmp  Name
		file filapi.UploadFile
		made *filapi.Item
	}
	var list []waiting
	dirs := map[Name]*safefs.Dir{}
	out := filapi.PackOut{Files: []filapi.UploadedFile{}}
	committed := false
	defer func() {
		if !committed {
			for _, w := range list {
				_ = w.d.Unlink(w.tmp)
			}
		}
		for _, d := range dirs {
			d.Close()
		}
	}()
	r := bufio.NewReaderSize(st.Reader(), 64<<10)
	buf := make([]byte, 64<<10)
	for {
		var l [4]byte
		if _, err := io.ReadFull(r, l[:]); err == io.EOF {
			break
		} else if err != nil {
			return safefs.Fault(err, "")
		}
		n := binary.BigEndian.Uint32(l[:])
		if n > headMax || len(list)+len(out.Files) >= packMax {
			return fault.Invalid("pack", "This pack of files is not written correctly.")
		}
		raw := make([]byte, n)
		if _, err := io.ReadFull(r, raw); err != nil {
			return safefs.Fault(err, "")
		}
		var h filapi.PackHead
		if err := ops.Decode(raw, &h); err != nil {
			return err
		}
		u := filapi.UploadFile{Upload: in.Upload, Folder: in.Folder, Path: h.Path, Size: h.Size, Modified: h.Modified, Conflict: in.Conflict}
		if err := checkUpload(u); err != nil {
			return err
		}
		body := io.LimitReader(r, h.Size)
		bad := func(state string, err error) error {
			if _, err := io.CopyBuffer(struct{ io.Writer }{io.Discard}, body, buf); err != nil {
				return err
			}
			f := filapi.UploadedFile{Path: h.Path, Size: h.Size, State: state}
			if err != nil {
				l := left(h.Path, err)
				f.Reason, f.Code = l.Reason, l.Code
			}
			out.Files = append(out.Files, f)
			return nil
		}
		where := h.Path.Parent()
		if h.Folder {
			where = h.Path
		}
		d := dirs[where]
		var made *filapi.Item
		if d == nil {
			if len(dirs) > 200 {
				used := map[*safefs.Dir]bool{}
				for _, w := range list {
					used[w.d] = true
				}
				for k, d := range dirs {
					if !used[d] {
						d.Close()
						delete(dirs, k)
					}
				}
			}
			var err error
			if d, made, err = target(in.Folder, where.Join("x")); err != nil {
				if safefs.Full(err) {
					out.Full = true
					break
				}
				if err := bad("failed", err); err != nil {
					return err
				}
				continue
			}
			dirs[where] = d
		}
		if h.Folder {
			out.Files = append(out.Files, filapi.UploadedFile{Path: h.Path, State: "done", NewDir: made, Final: in.Folder.Join(h.Path)})
			continue
		}
		tmp := safefs.TempName()
		err := func() error {
			f, err := d.Create(tmp, 0o600)
			if err != nil {
				return err
			}
			defer f.Close()
			sum := sha256.New()
			n, err := io.CopyBuffer(struct{ io.Writer }{io.MultiWriter(f, sum)}, body, buf)
			if err != nil {
				return err
			}
			if n != h.Size {
				return io.ErrUnexpectedEOF
			}
			if !strings.EqualFold(hex.EncodeToString(sum.Sum(nil)), h.SHA256) {
				return safefs.ErrDamaged
			}
			return s.dress(d, f, h.Modified)
		}()
		switch {
		case err == nil:
			list = append(list, waiting{d, tmp, u, made})
			continue
		case errors.Is(err, io.ErrUnexpectedEOF) || c.Err() != nil:
			_ = d.Unlink(tmp)
			return safefs.Fault(err, h.Path.Base())
		}
		_ = d.Unlink(tmp)
		if safefs.Full(err) {
			out.Full = true
			break
		}
		state := "failed"
		if errors.Is(err, safefs.ErrDamaged) {
			state = "damaged"
		}
		if err := bad(state, err); err != nil {
			return safefs.Fault(err, h.Path.Base())
		}
	}
	if len(list) > 0 {
		if err := list[0].d.SyncDisk(); err != nil {
			return safefs.Fault(err, "")
		}
	}
	committed = true
	for _, w := range list {
		f := s.place(w.d, w.tmp, w.file, w.made)
		if f.State == "failed" || f.State == "conflict" {
			_ = w.d.Unlink(w.tmp)
		}
		out.Files = append(out.Files, *f)
	}
	for _, d := range dirs {
		d.Sync()
	}
	return st.Send(out)
}
