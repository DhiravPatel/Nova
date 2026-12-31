package vault

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
)

// Source is a target to read from.
type Source struct {
	Store Store
	Index Index
}

// Reader reads copies. With several sources it takes the next one when a piece
// is damaged or absent.
type Reader struct {
	k       *Keys
	c       coder
	sources []Source
	mu      sync.Mutex
	packs   []whole // the last ones, newest first
	// Whole fetches complete packs: quicker when many files are read, because
	// they lie together in the order in which they were read.
	Whole bool
	// Trouble is called for each piece that one source could not give.
	Trouble func(source int, id ID, err error)
}

type whole struct {
	source int
	name   string
	body   []byte
}

const wholeMax = 3

func (k *Keys) Read(sources ...Source) (*Reader, error) {
	c, err := newCoder(false)
	return &Reader{k: k, c: c, sources: sources}, err
}

func (r *Reader) Close() { r.c.close() }

// Piece returns the content of a piece, which was checked against its name.
func (r *Reader) Piece(ctx context.Context, id ID) ([]byte, error) {
	err := ErrAbsent
	for i, s := range r.sources {
		var raw []byte
		if raw, err = r.piece(ctx, i, s, id); err == nil {
			return raw, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if r.Trouble != nil {
			r.Trouble(i, id, err)
		}
	}
	return nil, err
}

func (r *Reader) piece(ctx context.Context, i int, s Source, id ID) ([]byte, error) {
	l, ok, err := s.Index.Find(ctx, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrAbsent
	}
	var closed []byte
	if r.Whole {
		b, err := r.whole(ctx, i, s, l.Pack)
		if err != nil {
			return nil, err
		}
		if l.Off < 0 || l.Len < 0 || l.Off+l.Len > int64(len(b)) {
			return nil, ErrDamaged
		}
		closed = b[l.Off : l.Off+l.Len]
	} else if closed, err = s.Store.Get(ctx, l.Pack, l.Off, l.Len); err != nil {
		return nil, err
	}
	return r.open(id, closed)
}

func (r *Reader) open(id ID, closed []byte) ([]byte, error) {
	b, err := open(r.k.box, closed, "piece "+id.String())
	if err != nil {
		return nil, err
	}
	raw, err := r.c.unpack(b)
	if err != nil {
		return nil, err
	}
	if r.k.name(raw) != id {
		return nil, ErrDamaged
	}
	return raw, nil
}

func (r *Reader) whole(ctx context.Context, i int, s Source, name string) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if n := slices.IndexFunc(r.packs, func(p whole) bool { return p.source == i && p.name == name }); n >= 0 {
		p := r.packs[n]
		r.packs = slices.Insert(slices.Delete(r.packs, n, n+1), 0, p)
		return p.body, nil
	}
	b, err := s.Store.Get(ctx, name, 0, -1)
	if err != nil {
		return nil, err
	}
	if len(r.packs) == wholeMax {
		r.packs = r.packs[:wholeMax-1]
	}
	r.packs = slices.Insert(r.packs, 0, whole{i, name, b})
	return b, nil
}

// Pieces returns the names of the pieces that a content consists of.
func (r *Reader) Pieces(ctx context.Context, f File) ([]ID, error) {
	if !f.Deep {
		return f.Pieces, nil
	}
	var out []ID
	for _, id := range f.Pieces {
		raw, err := r.Piece(ctx, id)
		if err != nil {
			return nil, err
		}
		if len(raw)%len(id) != 0 {
			return nil, ErrDamaged
		}
		for b := range slices.Chunk(raw, len(id)) {
			out = append(out, ID(b))
		}
	}
	return out, nil
}

// File writes the content of a file.
func (r *Reader) File(ctx context.Context, f File, to io.Writer) error {
	ids, err := r.Pieces(ctx, f)
	if err != nil {
		return err
	}
	n := int64(0)
	for _, id := range ids {
		raw, err := r.Piece(ctx, id)
		if err != nil {
			return err
		}
		n += int64(len(raw))
		if _, err := to.Write(raw); err != nil {
			return err
		}
	}
	if n != f.Size {
		return ErrDamaged
	}
	return nil
}

// Walk calls fn for path and everything below it, in order, until fn returns
// false. Leaves that cannot contain any of it are not read.
func (r *Reader) Walk(ctx context.Context, l []Leaf, path Path, fn func(File) (bool, error)) error {
	for i := from(l, path); i < len(l); i++ {
		if path.Before(l[i].First) && !l[i].First.Below(path) {
			return nil
		}
		raw, err := r.Piece(ctx, l[i].ID)
		if err != nil {
			return err
		}
		more, err := parseLeaf(raw, func(f File) (bool, error) {
			if f.Path.Below(path) {
				return fn(f)
			}
			return f.Path.Before(path), nil
		})
		if !more || err != nil {
			return err
		}
	}
	return nil
}

// Folder returns what lies directly in a folder. What is below of its folders
// is skipped where it fills whole leaves.
func (r *Reader) Folder(ctx context.Context, l []Leaf, path Path, max int) (out []File, partial bool, err error) {
	depth := 0
	if path != "" {
		depth = strings.Count(string(path), "/") + 1
	}
	for i := from(l, path); i < len(l); i++ {
		if path.Before(l[i].First) && !l[i].First.Below(path) {
			break
		}
		if n := len(out); n > 0 && i+1 < len(l) && out[n-1].Kind == "folder" && l[i].First.Below(out[n-1].Path) && l[i+1].First.Below(out[n-1].Path) {
			continue
		}
		raw, err := r.Piece(ctx, l[i].ID)
		if err != nil {
			return out, false, err
		}
		more, err := parseLeaf(raw, func(f File) (bool, error) {
			if !f.Path.Below(path) {
				return f.Path.Before(path), nil
			}
			if f.Path != path && strings.Count(string(f.Path), "/") == depth {
				if len(out) == max {
					partial = true
					return false, nil
				}
				out = append(out, f)
			}
			return true, nil
		})
		if err != nil || !more {
			return out, partial, err
		}
	}
	return out, partial, nil
}

// Find returns the line of one path.
func (r *Reader) Find(ctx context.Context, l []Leaf, path Path) (f File, ok bool, err error) {
	err = r.Walk(ctx, l, path, func(x File) (bool, error) {
		if x.Path == path {
			f, ok = x, true
		}
		return false, nil
	})
	return f, ok, err
}

// closedObject opens what putClosed wrote.
func (r *Reader) closedObject(ctx context.Context, s Store, name string, to any) error {
	b, err := s.Get(ctx, name, 0, -1)
	if err != nil {
		return err
	}
	b, ok := bytes.CutPrefix(b, []byte(magic))
	if !ok {
		return ErrDamaged
	}
	if b, err = open(r.k.box, b, name); err != nil {
		return err
	}
	if b, err = r.unlimited(b); err != nil {
		return err
	}
	if json.Unmarshal(b, to) != nil {
		return ErrDamaged
	}
	return nil
}

func (r *Reader) unlimited(b []byte) ([]byte, error) {
	if len(b) > 0 && b[0] == compressed {
		c, err := newWideDecoder()
		if err != nil {
			return nil, err
		}
		defer c.Close()
		raw, err := c.DecodeAll(b[1:], nil)
		if err != nil {
			return nil, ErrDamaged
		}
		return raw, nil
	}
	return r.c.unpack(b)
}

// Copy reads the description of a copy from the first source that has it.
func (r *Reader) Copy(ctx context.Context, id string) (c Copy, err error) {
	if !copyID.MatchString(id) {
		return c, ErrAbsent
	}
	err = ErrAbsent
	for _, s := range r.sources {
		if err = r.closedObject(ctx, s.Store, "copies/"+id, &c); err == nil {
			if c.ID != id {
				return c, ErrDamaged
			}
			return c, nil
		}
	}
	return c, err
}

// Copies lists the names of the copies at a target, the oldest first.
func Copies(ctx context.Context, s Store) (ids []string, err error) {
	err = s.List(ctx, "copies/", func(o Object) error {
		if id := strings.TrimPrefix(o.Name, "copies/"); copyID.MatchString(id) {
			ids = append(ids, id)
		}
		return nil
	})
	slices.Sort(ids)
	return ids, err
}

// Learn fills an index from the index objects of a target. missing are index
// objects that could not be read; then Repair helps.
func (r *Reader) Learn(ctx context.Context, s Source) (missing []string, err error) {
	var names []string
	if err := s.Store.List(ctx, "index/", func(o Object) error { names = append(names, o.Name); return nil }); err != nil {
		return nil, err
	}
	for _, n := range names {
		var l []Pack
		if err := r.closedObject(ctx, s.Store, n, &l); errors.Is(err, ErrDamaged) || errors.Is(err, ErrAbsent) {
			missing = append(missing, n)
			continue
		} else if err != nil {
			return missing, err
		}
		for _, p := range l {
			if err := s.Index.Add(ctx, p, true); err != nil {
				return missing, err
			}
		}
	}
	return missing, nil
}

// Repair reads the lists at the end of all packs that the index does not know.
func (r *Reader) Repair(ctx context.Context, s Source) (found int, err error) {
	for _, kind := range []string{Contents, Lists} {
		err := s.Store.List(ctx, kind+"/", func(o Object) error {
			if _, err := s.Index.Pack(ctx, o.Name); err == nil {
				return nil
			}
			p, err := r.packList(ctx, s.Store, o)
			if err != nil {
				return ctx.Err() // an unfinished or damaged pack
			}
			found++
			return s.Index.Add(ctx, p, false)
		})
		if err != nil {
			return found, err
		}
	}
	return found, nil
}

func (r *Reader) packList(ctx context.Context, s Store, o Object) (p Pack, err error) {
	if o.Size < 4 {
		return p, ErrDamaged
	}
	b, err := s.Get(ctx, o.Name, o.Size-4, 4)
	if err != nil {
		return p, err
	}
	if len(b) != 4 {
		return p, ErrDamaged
	}
	n := int64(binary.LittleEndian.Uint32(b))
	if n > o.Size-4 {
		return p, ErrDamaged
	}
	if b, err = s.Get(ctx, o.Name, o.Size-4-n, n); err != nil {
		return p, err
	}
	if b, err = open(r.k.box, b, "list of "+o.Name); err != nil {
		return p, err
	}
	p = Pack{Name: o.Name, Size: o.Size, At: o.At}
	if json.Unmarshal(b, &p.Pieces) != nil {
		return p, ErrDamaged
	}
	return p, nil
}

// Explain says in words what is wrong with a piece of a copy.
func Explain(err error) string {
	switch {
	case errors.Is(err, ErrAbsent):
		return "absent"
	case errors.Is(err, ErrDamaged):
		return "damaged"
	}
	return fmt.Sprint(err)
}
