package fil

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// What other modules of the worker need to set files aside.

// kept is how long the trash keeps at least what was set aside, whatever its
// own rules say (BKP-07).
const kept = 7 * 24 * time.Hour

// PutAway moves one item into the trash of its disk.
func (s *Service) PutAway(d *safefs.Dir, n Name) (filapi.TrashEntry, error) {
	if err := s.guard().Check(d, n); err != nil {
		return filapi.TrashEntry{}, err
	}
	return s.putAwayUntil(d, n, time.Now().Add(kept).UTC())
}

// PutBack undoes PutAway if the old place is free.
func (s *Service) PutBack(e filapi.TrashEntry) error {
	_, err := s.restoreOne(e)
	return err
}

// Gathering is one entry of the trash that holds many items of a folder below
// their old relative paths, so that a large change does not fill the list.
type Gathering struct {
	filapi.TrashEntry
	s   *Service
	dir *safefs.Dir
}

func (g *Gathering) Close() { g.dir.Close() }

// Gather begins a gathering with its first item. as is the path at which the
// whole appears if it is restored from the trash.
func (s *Service) Gather(d *safefs.Dir, n, rel, as Name) (*Gathering, error) {
	in := info{Path: as, Kind: safefs.Folder, Size: -1, UID: s.uid, Mode: 0o700, Deleted: time.Now().UTC(), Until: time.Now().Add(kept).UTC()}
	if st, err := d.Stat(); err == nil {
		in.GID = st.GID
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	for _, root := range s.trashPlaces(d) {
		t, made, err := s.openTrash(root, true)
		if err != nil {
			continue
		}
		id := newID()
		g := &Gathering{TrashEntry: s.trashEntry(id, root, in), s: s}
		err = func() error {
			defer t.Close()
			f, err := t.info.Create(Name(id+".json"), 0o600)
			if err != nil {
				return err
			}
			_, err = f.Write(raw)
			if err = errors.Join(err, f.Close()); err == nil {
				err = t.files.Mkdir(Name(id), 0o700)
			}
			if err == nil {
				g.dir, err = t.files.Sub(Name(id), false)
			}
			if err == nil {
				if err = g.Put(d, n, rel); err != nil {
					g.dir.Close()
					_ = (&safefs.Remover{Ctx: context.Background()}).Remove(t.files, Name(id))
				}
			}
			if err != nil {
				t.forget(id)
			}
			return err
		}()
		if err == nil {
			return g, nil
		}
		if made {
			s.dropEmpty(root)
		}
		if !errors.Is(err, unix.EXDEV) {
			return nil, err
		}
	}
	return nil, fault.New(409, "FIL-NO-TRASH", "There is no place for a trash on this disk where your account may write.", "Choose another folder.")
}

func (g *Gathering) at(rel Name, create bool) (*safefs.Dir, error) {
	mk := func(d *safefs.Dir, n Name) error { return d.Mkdir(n, 0o700) }
	if !create {
		mk = nil
	}
	return g.dir.Walk(parentOf(rel), mk)
}

func parentOf(rel Name) Name {
	if p := rel.Parent(); p != "." {
		return p
	}
	return ""
}

// Put moves the item n of d to rel inside.
func (g *Gathering) Put(d *safefs.Dir, n, rel Name) error {
	if st, err := d.Lstat(n); err != nil {
		return err
	} else if st.Kind == safefs.Folder {
		if err := g.s.guard().Check(d, n); err != nil {
			return err
		}
	}
	to, err := g.at(rel, true)
	if err != nil {
		return err
	}
	defer to.Close()
	return d.Rename(n, to, rel.Base())
}

// Back undoes Put.
func (g *Gathering) Back(d *safefs.Dir, n, rel Name) error {
	from, err := g.at(rel, false)
	if err != nil {
		return err
	}
	defer from.Close()
	return from.Rename(rel.Base(), d, n)
}

// Inside is the present path of an item.
func (g *Gathering) Inside(rel Name) Name { return g.Root.Join("files").Join(Name(g.ID)).Join(rel) }
