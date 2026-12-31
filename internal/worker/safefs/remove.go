package safefs

import (
	"context"
	"errors"
	"io/fs"

	"golang.org/x/sys/unix"
)

// maxDepth limits how many folders lie open at the same time.
const maxDepth = 1500

var errDeep = errors.New("folders are nested too deeply")

// Remover deletes trees. It works relative to opened folders, never follows a
// link and never enters another file system.
type Remover struct {
	Ctx context.Context
	// Keep names things that stay, with the reason. May be nil.
	Keep func(Info) error
	// Gone is told about everything deleted, with its size on the disk.
	Gone func(rel Name, i Info, freed int64)
	// Kept is told about everything that stays.
	Kept func(rel Name, err error)

	linked map[[2]uint64]uint64
}

// Remove deletes n and everything below it. The only errors are those of the
// context; everything else goes to Kept.
func (r *Remover) Remove(d *Dir, n Name) error {
	_, err := r.remove(d, n, n, 0)
	return err
}

func (r *Remover) keep(rel Name, err error) {
	if r.Kept != nil {
		r.Kept(rel, err)
	}
}

func (r *Remover) remove(d *Dir, n, rel Name, depth int) (gone bool, err error) {
	if err := r.Ctx.Err(); err != nil {
		return false, err
	}
	st, err := d.Lstat(n)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		r.keep(rel, err)
		return false, nil
	}
	if r.Keep != nil {
		if err := r.Keep(st); err != nil {
			r.keep(rel, err)
			return false, nil
		}
	}
	if st.Kind == Folder {
		sub, err := d.Sub(n, true)
		switch {
		case err == nil:
			return r.folder(d, sub, n, rel, st, depth)
		case errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) || errors.Is(err, fs.ErrNotExist):
			// Exchanged since the look above. What is there now is not what
			// was chosen; if it is a link, only the link goes.
			if st, err = d.Lstat(n); err != nil || st.Kind == Folder {
				r.keep(rel, ErrChanged)
				return false, nil //nolint:nilerr // told in the list of what is kept
			}
		case errors.Is(err, fs.ErrPermission) && d.Rmdir(n) == nil:
			r.gone(rel, st)
			return true, nil
		default:
			r.keep(rel, err)
			return false, nil
		}
	}
	if err := d.Unlink(n); err != nil && !errors.Is(err, fs.ErrNotExist) {
		r.keep(rel, err)
		return false, nil
	}
	r.gone(rel, st)
	return true, nil
}

func (r *Remover) gone(rel Name, st Info) {
	freed := st.Used
	if st.Kind != Folder && st.Links > 1 {
		// The space is free only when the last of its names is gone.
		if r.linked == nil {
			r.linked = map[[2]uint64]uint64{}
		}
		k := [2]uint64{st.Dev, st.Ino}
		r.linked[k]++
		freed = 0
	} else if r.linked != nil {
		delete(r.linked, [2]uint64{st.Dev, st.Ino})
	}
	if r.Gone != nil {
		r.Gone(rel, st, freed)
	}
}

// Linked reports whether another name of this file was deleted by r, which
// changes the time of the last change.
func (r *Remover) Linked(i Info) bool { _, ok := r.linked[[2]uint64{i.Dev, i.Ino}]; return ok }

func (r *Remover) folder(d, sub *Dir, n, rel Name, st Info, depth int) (bool, error) {
	defer sub.Close()
	if depth >= maxDepth {
		r.keep(rel, errDeep)
		return false, nil
	}
	// The folder that was opened decides, not the one that was looked at.
	if now, err := sub.Stat(); err == nil && !now.Same(st) && r.Keep != nil {
		if err := r.Keep(now); err != nil {
			r.keep(rel, err)
			return false, nil
		}
	}
	kept := map[Name]bool{}
	for {
		removed := 0
		err := sub.Each(func(e Entry) error {
			if kept[e.Name] {
				return nil
			}
			ok, err := r.remove(sub, e.Name, rel.Join(e.Name), depth+1)
			if ok {
				removed++
			} else {
				kept[e.Name] = true
			}
			return err
		})
		if r.Ctx.Err() != nil {
			return false, r.Ctx.Err()
		}
		if err != nil {
			r.keep(rel, err)
			return false, nil
		}
		if len(kept) > 0 && removed == 0 {
			return false, nil // the reasons were reported for the entries
		}
		// Reading a folder while it changes may leave out names.
		err = d.Rmdir(n)
		if err == nil || errors.Is(err, fs.ErrNotExist) {
			r.gone(rel, st)
			return true, nil
		}
		if removed == 0 || !(errors.Is(err, unix.ENOTEMPTY) || errors.Is(err, unix.EEXIST)) {
			r.keep(rel, err)
			return false, nil
		}
	}
}
