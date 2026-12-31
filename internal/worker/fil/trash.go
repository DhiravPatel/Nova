package fil

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
)

// The trash of an account on one file system is a folder that only this
// account may enter: files/ID is the item, info/ID.json tells where it was.
// On the disk of the home folder it is ~/.local/share/nova/trash, on others
// .nova-trash-UID in the highest folder where the account may create it.
const trashPrefix = ".nova-trash-"

func (s *Service) trashName() Name { return Name(trashPrefix + strconv.Itoa(int(s.uid))) }
func (s *Service) homeTrash() Name { return s.home.Join(".local/share/nova/trash") }

type info struct {
	Path    Name        `json:"path"`
	Kind    safefs.Kind `json:"kind"`
	Size    int64       `json:"size"`
	UID     uint32      `json:"uid"`
	GID     uint32      `json:"gid"`
	Mode    uint32      `json:"mode"`
	Deleted time.Time   `json:"deletedAt"`
	// Until: something promised to keep it so long. Only a person ends it earlier.
	Until time.Time `json:"until,omitzero"`
}

var idForm = regexp.MustCompile(`^[0-9a-z]{16,40}$`)

type trashDir struct {
	path        Name
	files, info *safefs.Dir
}

func (t *trashDir) Close() { t.files.Close(); t.info.Close() }

// mine accepts only a real folder of this account that nobody else may enter,
// so that nobody can prepare a trash for another person.
func (s *Service) mine(d *safefs.Dir) error {
	st, err := d.Stat()
	if err != nil {
		return err
	}
	if st.UID != s.uid || st.Mode&0o077 != 0 {
		return fault.New(409, "FIL-TRASH-FOREIGN", "The trash of this disk belongs to somebody else or is open to others.", "Ask an administrator to look at it.")
	}
	return nil
}

// openTrash opens the trash at a path. The path may come from outside and is
// accepted only if it is one of the two forms.
func (s *Service) openTrash(root Name, create bool) (t *trashDir, made bool, err error) {
	if err := root.CheckPath(); err != nil {
		return nil, false, err
	}
	if root != s.homeTrash() && root.Base() != s.trashName() {
		return nil, false, fault.Invalid("root", "This is not a trash.")
	}
	parent := root.Parent()
	if create && root == s.homeTrash() {
		h, err := safefs.Open(s.home)
		if err != nil {
			return nil, false, err
		}
		d, err := h.Walk(".local/share/nova", func(d *safefs.Dir, n Name) error { return d.Mkdir(n, 0o700) })
		h.Close()
		if err != nil {
			return nil, false, err
		}
		d.Close()
	}
	p, err := safefs.Open(parent)
	if err != nil {
		return nil, false, err
	}
	defer p.Close()
	d, err := p.Sub(root.Base(), false)
	if errors.Is(err, fs.ErrNotExist) && create {
		if err = p.Mkdir(root.Base(), 0o700); err == nil {
			made = true
		} else if !errors.Is(err, fs.ErrExist) {
			return nil, false, err
		}
		d, err = p.Sub(root.Base(), false)
	}
	if err != nil {
		return nil, made, err
	}
	defer d.Close()
	if err := s.mine(d); err != nil {
		return nil, made, err
	}
	t = &trashDir{path: root}
	for _, x := range []struct {
		n  Name
		to **safefs.Dir
	}{{"files", &t.files}, {"info", &t.info}} {
		sub, err := d.Sub(x.n, false)
		if errors.Is(err, fs.ErrNotExist) {
			if err := d.Mkdir(x.n, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
				t.Close()
				return nil, made, err
			}
			sub, err = d.Sub(x.n, false)
		}
		if err != nil {
			t.Close()
			return nil, made, err
		}
		*x.to = sub
	}
	return t, made, nil
}

func (s *Service) dropEmpty(root Name) {
	if d, n, err := safefs.Locate(root); err == nil {
		if t, err := d.Sub(n, false); err == nil {
			_ = t.Rmdir("files")
			_ = t.Rmdir("info")
			t.Close()
			_ = d.Rmdir(n)
		}
		d.Close()
	}
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	id := strconv.FormatInt(time.Now().UnixMicro(), 36)
	for _, c := range b {
		id += string("0123456789abcdefghijklmnopqrstuvwxyz"[c%36])
	}
	return id
}

// trashPlaces lists where a trash for the folder d can be, the best first.
func (s *Service) trashPlaces(d *safefs.Dir) []Name {
	st, err := d.Stat()
	if err != nil {
		return nil
	}
	var out []Name
	if h, err := safefs.Open(s.home); err == nil {
		if hs, err := h.Stat(); err == nil && hs.Dev == st.Dev {
			out = append(out, s.homeTrash())
		}
		h.Close()
	}
	at, err := d.Path()
	if err != nil || at.CheckPath() != nil {
		return out
	}
	var up []Name
	for {
		a, err := safefs.Open(at)
		if err == nil {
			as, err2 := a.Stat()
			a.Close()
			if err2 != nil || as.Dev != st.Dev {
				break
			}
			up = append(up, at.Join(s.trashName()))
		}
		if at == "/" {
			break
		}
		at = at.Parent()
	}
	slices.Reverse(up)
	return append(out, up...)
}

// putAway moves one item into the trash of its disk. No data is copied.
func (s *Service) putAway(d *safefs.Dir, n Name) (filapi.TrashEntry, error) {
	return s.putAwayUntil(d, n, time.Time{})
}

func (s *Service) putAwayUntil(d *safefs.Dir, n Name, until time.Time) (filapi.TrashEntry, error) {
	var none filapi.TrashEntry
	st, err := d.Lstat(n)
	if err != nil {
		return none, err
	}
	if own(n) {
		return none, safefs.ErrProtected
	}
	if sp, err := disks.Of(d.FD()); err == nil && nearlyFull(sp) {
		return none, trashFull()
	}
	at, err := d.Path()
	if err != nil {
		return none, err
	}
	in := info{Path: at.Join(n), Kind: st.Kind, Size: -1, UID: st.UID, GID: st.GID, Mode: st.Mode, Deleted: time.Now().UTC(), Until: until}
	if st.Kind != safefs.Folder {
		in.Size = st.Used
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return none, err
	}
	id := newID()
	for _, root := range s.trashPlaces(d) {
		t, made, err := s.openTrash(root, true)
		if err != nil {
			continue
		}
		err = func() error {
			defer t.Close()
			if st.Kind == safefs.Folder {
				// Not into itself; the kernel would refuse as well.
				if in, err := safefs.LiesIn(t.files, st); err != nil || in {
					return unix.EXDEV
				}
			}
			f, err := t.info.Create(Name(id+".json"), 0o600)
			if err != nil {
				return err
			}
			_, err = f.Write(raw)
			if err = errors.Join(err, f.Close()); err == nil {
				err = d.Rename(n, t.files, Name(id))
			}
			if err != nil {
				_ = t.info.Unlink(Name(id + ".json"))
			}
			return err
		}()
		if err == nil {
			return s.trashEntry(id, root, in), nil
		}
		if made {
			s.dropEmpty(root)
		}
		if safefs.Full(err) {
			return none, trashFull()
		}
		if !errors.Is(err, unix.EXDEV) {
			return none, err
		}
	}
	return none, fault.New(409, "FIL-NO-TRASH", "There is no place for a trash on this disk where your account may write.", "Delete it permanently, or move it to another folder.")
}

func trashFull() error { return fault.Spec("FIL-08-E1") }

func (s *Service) trashEntry(id string, root Name, in info) filapi.TrashEntry {
	o, g := s.names.of(in.UID, in.GID)
	return filapi.TrashEntry{ID: id, Root: root, Path: in.Path, Kind: in.Kind, Size: in.Size, Owner: o, Group: g, Mode: mode(safefs.Info{Mode: in.Mode}), Deleted: in.Deleted}
}

func (s *Service) trash(c *ops.Call, in filapi.TrashIn) (*filapi.Trashed, error) {
	if err := checkPaths(in.Paths); err != nil {
		return nil, err
	}
	out := &filapi.Trashed{Entries: []filapi.TrashEntry{}, Left: []filapi.Left{}, OpenBy: []filapi.Program{}}
	g := s.guard()
	var ids []Name
	var first error
	for i, p := range in.Paths {
		if c.Err() != nil {
			break // what is done is reported, so that it can be taken back
		}
		e, err := func() (e filapi.TrashEntry, err error) {
			d, n, err := safefs.Locate(p)
			if err != nil {
				return e, err
			}
			defer d.Close()
			if err := g.Check(d, n); err != nil {
				return e, err
			}
			if i < len(in.Idents) {
				if st, err := d.Lstat(n); err != nil || st.Ident() != in.Idents[i] {
					return e, safefs.ErrChanged
				}
			}
			return s.putAway(d, n)
		}()
		if err != nil {
			if first == nil {
				first = safefs.Fault(err, p.Base())
			}
			out.Left = append(out.Left, left(p, err))
			continue
		}
		out.Entries = append(out.Entries, e)
		if !slices.Contains(out.Roots, e.Root) {
			out.Roots = append(out.Roots, e.Root)
		}
		ids = append(ids, e.Root.Join("files").Join(Name(e.ID)))
	}
	if len(out.Entries) == 0 && first != nil {
		return nil, first
	}
	out.OpenBy = openBy(ids)
	return out, nil
}

func (t *trashDir) read(id string) (info, error) {
	var in info
	if !idForm.MatchString(id) {
		return in, fault.Invalid("id", "This is not an entry of the trash.")
	}
	f, _, err := t.info.OpenFile(Name(id + ".json"))
	if err == nil {
		defer f.Close()
		var raw []byte
		if raw, err = io.ReadAll(io.LimitReader(f, 64<<10)); err == nil {
			err = json.Unmarshal(raw, &in)
		}
		if err == nil {
			err = in.Path.CheckPath()
		}
	}
	if err != nil {
		// The item is more important than its description.
		st, err := t.files.Lstat(Name(id))
		if err != nil {
			return in, err
		}
		return info{Path: t.path.Parent().Join(Name(id)), Kind: st.Kind, Size: -1, UID: st.UID, GID: st.GID, Mode: st.Mode, Deleted: st.Changed.UTC()}, nil
	}
	return in, nil
}

func (t *trashDir) forget(id string) { _ = t.info.Unlink(Name(id + ".json")) }

// ids lists the entries by what is really there.
func (t *trashDir) ids() ([]string, error) {
	var out []string
	err := t.files.Each(func(e safefs.Entry) error {
		if idForm.MatchString(string(e.Name)) {
			out = append(out, string(e.Name))
		}
		return nil
	})
	return out, err
}

// used measures an entry on the disk and remembers the result.
func (t *trashDir) used(ctx context.Context, id string, in *info) error {
	if in.Size >= 0 {
		return nil
	}
	var sum int64
	w := walker{ctx: ctx, see: func(_ *safefs.Dir, _, _ Name, st safefs.Info) error { sum += st.Used; return nil }}
	if err := w.walk(t.files, Name(id), Name(id)); err != nil {
		return err
	}
	in.Size = sum
	if raw, err := json.Marshal(in); err == nil {
		_, _ = t.info.WriteFile(Name(id+".json"), strings.NewReader(string(raw)), safefs.WriteOptions{Mode: 0o600})
	}
	return nil
}

func (s *Service) trashList(c *ops.Call, in filapi.TrashListIn) (*filapi.TrashList, error) {
	out := &filapi.TrashList{Entries: []filapi.TrashEntry{}, Roots: []filapi.TrashRoot{}}
	// Counting large folders may take long; it continues with the next look.
	ctx, cancel := context.WithTimeout(c, 2*time.Second)
	defer cancel()
	roots := in.Roots
	if !slices.Contains(roots, s.homeTrash()) {
		roots = append([]Name{s.homeTrash()}, roots...)
	}
	for _, root := range roots {
		t, _, err := s.openTrash(root, false)
		if err != nil {
			continue // the disk is not there now
		}
		r := filapi.TrashRoot{Root: root, Disk: diskOf(t.files)}
		ids, err := t.ids()
		if err != nil {
			t.Close()
			return nil, safefs.Fault(err, root.Base())
		}
		for _, id := range ids {
			e, err := t.read(id)
			if err != nil {
				continue
			}
			if err := t.used(ctx, id, &e); err != nil {
				out.Partial = true
			}
			r.Bytes += max(0, e.Size)
			out.Entries = append(out.Entries, s.trashEntry(id, root, e))
		}
		t.Close()
		out.Roots = append(out.Roots, r)
	}
	slices.SortStableFunc(out.Entries, func(a, b filapi.TrashEntry) int { return b.Deleted.Compare(a.Deleted) })
	return out, nil
}

func (s *Service) restore(c *ops.Call, in filapi.RestoreIn) (*filapi.Restored, error) {
	if len(in.Entries) == 0 || len(in.Entries) > maxPaths {
		return nil, fault.Invalid("entries", "Choose at least one item.")
	}
	switch in.Conflict {
	case "":
		in.Conflict = filapi.Ask
	case filapi.Ask, filapi.KeepBoth, filapi.Replace, filapi.Skip:
	default:
		return nil, fault.Invalid("conflict", "Choose skip, keep both or replace.")
	}
	if in.To != "" {
		if err := in.To.CheckPath(); err != nil {
			return nil, err
		}
	}
	open := map[Name]*trashDir{}
	defer func() {
		for _, t := range open {
			t.Close()
		}
	}()
	type job struct {
		id string
		t  *trashDir
		to Name
		in info
	}
	var jobs []job
	conflicts := []filapi.Conflict{}
	missing := []Name{}
	// First everything is looked at, so that one question is enough.
	for _, e := range in.Entries {
		t := open[e.Root]
		if t == nil {
			var err error
			if t, _, err = s.openTrash(e.Root, false); err != nil {
				return nil, safefs.Fault(err, e.Root.Base())
			}
			open[e.Root] = t
		}
		i, err := t.read(e.ID)
		if err != nil {
			return nil, safefs.Fault(err, "")
		}
		to := i.Path
		if in.To != "" {
			to = in.To.Join(i.Path.Base())
		}
		d, n, err := safefs.Locate(to)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ENOTDIR) {
			missing = append(missing, to.Parent())
		} else if err != nil {
			return nil, safefs.Fault(err, to.Parent().Base())
		} else {
			if st, err := d.Lstat(n); err == nil {
				conflicts = append(conflicts, filapi.Conflict{Name: to, Kind: i.Kind, Exists: st.Kind, Was: st.Size, When: st.Modified.UTC(), Size: i.Size})
			}
			d.Close()
		}
		jobs = append(jobs, job{e.ID, t, to, i})
	}
	if len(missing) > 0 && !in.CreateFolder {
		return nil, fault.Spec("FIL-08-E2").With("folders", missing)
	}
	if len(conflicts) > 0 && in.Conflict == filapi.Ask {
		return nil, conflictFault(conflicts)
	}
	out := &filapi.Restored{Paths: []Name{}, Items: []filapi.Item{}, Left: []filapi.Left{}}
	var first error
	for _, j := range jobs {
		err := func() error {
			if in.CreateFolder {
				if d, err := safefs.Open(j.to.Parent()); err == nil {
					d.Close()
				} else if err := makeFolders(j.to.Parent()); err != nil {
					return err
				}
			}
			d, n, err := safefs.Locate(j.to)
			if err != nil {
				return err
			}
			defer d.Close()
			err = j.t.back(j.id, d, n)
			if errors.Is(err, fs.ErrExist) {
				switch in.Conflict {
				case filapi.Skip:
					return nil
				case filapi.KeepBoth:
					if n, err = d.FreeName(n); err != nil {
						return err
					}
				case filapi.Replace:
					if err := s.guard().Check(d, n); err != nil {
						return err
					}
					e, err := s.putAway(d, n)
					if err != nil {
						return err
					}
					out.Roots = append(out.Roots, e.Root)
					out.Undo = append([]filapi.Step{{Do: "restore", Trash: e.ID, Root: e.Root}}, out.Undo...)
				default:
					return err
				}
				err = j.t.back(j.id, d, n)
			}
			if err != nil {
				return err
			}
			d.Sync()
			j.t.forget(j.id)
			at := j.to.Parent().Join(n)
			out.Paths = append(out.Paths, at)
			if st, err := d.Lstat(n); err == nil {
				out.Items = append(out.Items, filapi.Item{Path: at, Ident: st.Ident()})
				out.Undo = append([]filapi.Step{{Do: "trash", Item: filapi.Item{Path: at, Ident: st.Ident()}}}, out.Undo...)
			}
			return nil
		}()
		if err != nil {
			if errors.Is(err, unix.EXDEV) {
				err = fault.New(409, "FIL-RESTORE-DISK", "This can only be put back on the disk where it was.", "Choose a folder on the same disk, and move it afterwards.")
			}
			if first == nil {
				first = safefs.Fault(err, j.to.Base())
			}
			out.Left = append(out.Left, left(j.to, err))
		}
	}
	if len(out.Paths) == 0 && first != nil {
		return nil, first
	}
	return out, nil
}

func (t *trashDir) back(id string, d *safefs.Dir, n Name) error {
	return t.files.Rename(Name(id), d, n)
}

// makeFolders creates the missing part of a path, beginning at the nearest
// folder that exists.
func makeFolders(p Name) error {
	at := p
	for {
		at = at.Parent()
		d, err := safefs.Open(at)
		if err != nil {
			if at == "/" {
				return err
			}
			continue
		}
		defer d.Close()
		rel := strings.TrimPrefix(strings.TrimPrefix(string(p), string(at)), "/")
		end, err := d.Walk(Name(rel), func(d *safefs.Dir, n Name) error { return d.NewFolder(n) })
		if err != nil {
			return err
		}
		return end.Close()
	}
}

func conflictFault(l []filapi.Conflict) error {
	f := fault.New(409, "FIL-NAMES-TAKEN", "Some of these names are already in use here.", "Choose what to do with them.")
	return f.With("count", len(l)).With("conflicts", l[:min(len(l), 200)])
}

// sweep removes what is too old, and the oldest while the trash is larger
// than its share of the disk. What was deleted within the last day stays
// unless the disk itself is tight, so that nobody loses the first regret.
func (s *Service) sweep(c *ops.Call, in filapi.SweepIn) (*filapi.DeletedOut, error) {
	if in.Days < 1 || in.Days > 90 || in.Percent < 1 || in.Percent > 30 {
		return nil, fault.Invalid("days", "The keeping time is 1 to 90 days and the size 1 to 30 percent.")
	}
	out := newDeleted()
	roots := in.Roots
	if !slices.Contains(roots, s.homeTrash()) {
		roots = append([]Name{s.homeTrash()}, roots...)
	}
	for _, root := range roots {
		t, _, err := s.openTrash(root, false)
		if err != nil {
			continue
		}
		err = s.sweepOne(c, t, in, out)
		t.Close()
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

func (s *Service) sweepOne(c *ops.Call, t *trashDir, in filapi.SweepIn, out *filapi.DeletedOut) error {
	ids, err := t.ids()
	if err != nil {
		return err
	}
	type entry struct {
		id string
		in info
	}
	var list []entry
	var sum int64
	for _, id := range ids {
		if i, err := t.read(id); err == nil {
			if err := t.used(c, id, &i); err != nil {
				return err
			}
			list = append(list, entry{id, i})
			sum += i.Size
		}
	}
	slices.SortFunc(list, func(a, b entry) int { return a.in.Deleted.Compare(b.in.Deleted) })
	sp, err := disks.Of(t.files.FD())
	if err != nil {
		return err
	}
	most := sp.Total / 100 * int64(in.Percent)
	tight := sp.Percent() >= 95
	for _, e := range list {
		if e.in.Until.After(time.Now()) {
			continue
		}
		age := time.Since(e.in.Deleted)
		if age < time.Duration(in.Days)*24*time.Hour && !((sum > most) && (age > 24*time.Hour || tight)) {
			continue
		}
		before := out.Freed
		if s.erase(c, t.files, Name(e.id), e.in.Path, out, nil) {
			t.forget(e.id)
			out.Gone = append(out.Gone, e.in.Path)
		}
		sum -= max(e.in.Size, out.Freed-before)
		if c.Err() != nil {
			return c.Err()
		}
	}
	return nil
}
