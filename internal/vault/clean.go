package vault

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

const (
	// idleFor is how long a pack stays after the last copy that needed it.
	idleFor = 24 * time.Hour
	// wasteful packs, of which less than this part is needed, are written anew.
	wasteful = 0.5
)

// Cleaned tells what Clean did.
type Cleaned struct {
	Freed int64 `json:"freed"`
	Packs int   `json:"packs"`
	Later int   `json:"later"` // packs that nothing needs, but only since a short time
	Kept  int   `json:"kept"`  // packs that the target refused to delete
}

// Clean frees what no copy needs any more. Nobody may write to the target
// meanwhile. copies are all that remain there; if a single one of their lists
// cannot be read, nothing at all is removed.
func (k *Keys) Clean(ctx context.Context, t *Target, copies []string, now time.Time) (out Cleaned, err error) {
	r, err := k.Read(Source{t.Store, t.Index})
	if err != nil {
		return out, err
	}
	defer r.Close()
	if err := t.Index.Forget(ctx); err != nil {
		return out, err
	}
	seen := map[ID]bool{} // leaves are shared by many copies
	for _, id := range copies {
		c, err := r.Copy(ctx, id)
		if err != nil {
			return out, err
		}
		for _, p := range c.Parts {
			for _, l := range p.List {
				if seen[l.ID] {
					continue
				}
				seen[l.ID] = true
				ids := []ID{l.ID}
				raw, err := r.Piece(ctx, l.ID)
				if err != nil {
					return out, err
				}
				if _, err := parseLeaf(raw, func(f File) (bool, error) {
					ids = append(ids, f.Pieces...)
					if !f.Deep {
						return true, nil
					}
					real, err := r.Pieces(ctx, f)
					ids = append(ids, real...)
					return true, err
				}); err != nil {
					return out, err
				}
				if err := t.Index.Mark(ctx, ids); err != nil {
					return out, err
				}
			}
		}
	}
	usage, err := t.Index.Usage(ctx, now)
	if err != nil {
		return out, err
	}
	var gone, thin []string
	for _, u := range usage {
		switch {
		case u.Used == 0 && now.Sub(u.Idle) >= idleFor:
			gone = append(gone, u.Name)
			out.Freed += u.Size
		case u.Used == 0:
			out.Later++
		case !u.Whole && float64(u.Used) < wasteful*float64(u.Size):
			thin = append(thin, u.Name)
			out.Freed += u.Size - u.Used
		}
	}
	if len(gone)+len(thin) == 0 {
		return out, nil
	}
	if len(thin) > 0 {
		if err := k.rewrite(ctx, t, thin); err != nil {
			return Cleaned{Later: out.Later}, err
		}
		gone = append(gone, thin...)
	}
	err = t.drop(ctx, k, gone, &out)
	return out, err
}

// rewrite moves the pieces that are still needed out of packs that are mostly
// waste. They stay closed as they are.
func (k *Keys) rewrite(ctx context.Context, t *Target, thin []string) error {
	for _, name := range thin {
		p, err := t.Index.Pack(ctx, name)
		if err != nil {
			return err
		}
		body, err := t.Store.Get(ctx, name, 0, -1)
		if err != nil {
			return err
		}
		kind, _, _ := strings.Cut(name, "/")
		n := pack{kind: kind, body: []byte(magic)}
		for _, m := range p.Pieces {
			if ok, err := t.Index.Marked(ctx, m.ID); err != nil {
				return err
			} else if !ok {
				continue
			}
			if m.Off < 0 || m.Len < 0 || m.Off+m.Len > int64(len(body)) {
				return ErrDamaged
			}
			closed := body[m.Off : m.Off+m.Len]
			if _, err := open(k.box, closed, "piece "+m.ID.String()); err != nil {
				return err // the damage must not be carried on unnoticed
			}
			n.pieces = append(n.pieces, Member{m.ID, int64(len(n.body)), m.Len})
			n.body = append(n.body, closed...)
		}
		if len(n.pieces) > 0 {
			if err := t.store(ctx, k, n); err != nil {
				return err
			}
		}
	}
	return nil
}

// own names the index objects that this key opens. Others belong to another
// server or an earlier key, or are damaged, and stay.
func (k *Keys) own(ctx context.Context, s Store) (names []string, err error) {
	r, err := k.Read()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	var all []string
	if err := s.List(ctx, "index/", func(o Object) error { all = append(all, o.Name); return nil }); err != nil {
		return nil, err
	}
	for _, n := range all {
		var l []Pack
		if err := r.closedObject(ctx, s, n, &l); err == nil {
			names = append(names, n)
		} else if !errors.Is(err, ErrDamaged) && !errors.Is(err, ErrAbsent) {
			return nil, err
		}
	}
	return names, nil
}

// drop deletes packs. The index objects are written anew first: whoever reads
// the target at any moment finds every piece that a copy needs.
func (t *Target) drop(ctx context.Context, k *Keys, gone []string, out *Cleaned) error {
	old, err := k.own(ctx, t.Store)
	if err != nil {
		return err
	}
	var l []Pack
	pieces := 0
	flush := func() error {
		if len(l) == 0 {
			return nil
		}
		err := t.writeIndex(ctx, k, l)
		l, pieces = l[:0], 0
		return err
	}
	for p, err := range t.Index.All(ctx) {
		if err != nil {
			return err
		}
		if slices.Contains(gone, p.Name) {
			continue
		}
		l = append(l, p)
		if pieces += len(p.Pieces); pieces >= indexMax {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := flush(); err != nil {
		return err
	}
	if err := t.Index.Listed(ctx); err != nil {
		return err
	}
	for _, n := range old {
		if err := t.Store.Delete(ctx, n); err != nil && !errors.Is(err, ErrAbsent) && !errors.Is(err, ErrKept) {
			return err
		}
	}
	var removed []string
	for _, n := range gone {
		switch err := t.Store.Delete(ctx, n); {
		case err == nil || errors.Is(err, ErrAbsent):
			removed = append(removed, n)
		case errors.Is(err, ErrKept):
			out.Kept++
			removed = append(removed, n) // the target frees it by its own rules
		default:
			return errors.Join(err, t.Index.Remove(ctx, removed))
		}
	}
	out.Packs = len(removed)
	return t.Index.Remove(ctx, removed)
}
