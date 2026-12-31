package vault

import (
	"context"
	"errors"
)

// Verify reads every pack of the index at a target and opens all its pieces.
// bad hears about each pack with pieces that cannot be used; step about the
// bytes that were read. It is slow, and meant for a target that has shown one
// damaged piece already.
func (k *Keys) Verify(ctx context.Context, t Source, bad func(pack string, ids []ID) error, step func(int64)) error {
	r, err := k.Read(t)
	if err != nil {
		return err
	}
	defer r.Close()
	// First all, then the work: bad changes the index.
	var packs []Pack
	for p, err := range t.Index.All(ctx) {
		if err != nil {
			return err
		}
		packs = append(packs, p)
	}
	for _, p := range packs {
		b, err := t.Store.Get(ctx, p.Name, 0, -1)
		if err != nil && !errors.Is(err, ErrAbsent) && !errors.Is(err, ErrDamaged) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var ids []ID
		for _, m := range p.Pieces {
			if err == nil && m.Off >= 0 && m.Len >= 0 && m.Off+m.Len <= int64(len(b)) {
				if _, e := r.open(m.ID, b[m.Off:m.Off+m.Len]); e == nil {
					continue
				}
			}
			ids = append(ids, m.ID)
		}
		if len(ids) > 0 {
			if err := bad(p.Name, ids); err != nil {
				return err
			}
		}
		if step != nil {
			step(p.Size)
		}
	}
	return nil
}
