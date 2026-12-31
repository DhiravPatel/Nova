package vault

import (
	"context"
	"slices"
)

// Forward brings a finished copy from one place to another. Pieces that are
// there already are not sent. Everything stays closed as it is.
func (k *Keys) Forward(ctx context.Context, src Source, to *Target, id string) error {
	r, err := k.Read(src)
	if err != nil {
		return err
	}
	defer r.Close()
	c, err := r.Copy(ctx, id)
	if err != nil {
		return err
	}
	lack := map[string]bool{} // packs with a piece that the target does not have
	need := func(p ID) error {
		if has, err := to.has(ctx, p); err != nil || has {
			return err
		}
		l, ok, err := src.Index.Find(ctx, p)
		if err != nil {
			return err
		}
		if !ok {
			return ErrAbsent
		}
		lack[l.Pack] = true
		return nil
	}
	for _, p := range c.Parts {
		for _, l := range p.List {
			if err := need(l.ID); err != nil {
				return err
			}
			raw, err := r.Piece(ctx, l.ID)
			if err != nil {
				return err
			}
			if _, err := parseLeaf(raw, func(f File) (bool, error) {
				ids := f.Pieces
				if f.Deep {
					deep, err := r.Pieces(ctx, f)
					if err != nil {
						return false, err
					}
					ids = slices.Concat(ids, deep)
				}
				for _, x := range ids {
					if err := need(x); err != nil {
						return false, err
					}
				}
				return true, nil
			}); err != nil {
				return err
			}
		}
	}
	for name := range lack {
		b, err := src.Store.Get(ctx, name, 0, -1)
		if err != nil {
			return err
		}
		if err := to.Store.Put(ctx, name, b); err != nil {
			return err
		}
		p, err := src.Index.Pack(ctx, name)
		if err != nil {
			return err
		}
		if err := to.Index.Add(ctx, p, false); err != nil {
			return err
		}
	}
	if err := to.list(ctx, k); err != nil {
		return err
	}
	b, err := src.Store.Get(ctx, "copies/"+id, 0, -1)
	if err != nil {
		return err
	}
	return to.Store.Put(ctx, "copies/"+id, b)
}
