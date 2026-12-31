package vault

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
)

const (
	// packSize is where a pack is closed; it can grow by one piece.
	packSize = 8 << 20
	// indexMax is the number of pieces in one index object.
	indexMax = 50_000
	magic    = "NOVA-COPY-1\n"
)

// Kinds of packs. Lists of files lie apart from contents, so that browsing
// touches few objects.
const (
	Contents = "packs"
	Lists    = "lists"
)

// Target is one place with its index.
type Target struct {
	Store Store
	Index Index
	// Fresh tells whether a pack from that time may still be used by new copies,
	// for targets that delete by age. Nil: always.
	Fresh func(at time.Time) bool

	mu   sync.Mutex
	err  error
	sent int64
	news int64
	open map[string]*pack
	// Pieces that wait in an unfinished pack or are on their way.
	waiting map[ID]bool
	queue   chan pack
	ended   chan struct{}
}

type pack struct {
	kind   string
	body   []byte
	pieces []Member
}

// Err is why a target takes part no more, or nil.
func (t *Target) Err() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.err
}

// Sent is the number of bytes that were stored by this run.
func (t *Target) Sent() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.sent
}

func (t *Target) fail(err error) {
	t.mu.Lock()
	if t.err == nil {
		t.err = err
	}
	t.mu.Unlock()
}

// Writer divides contents and stores what is new. If one of several targets
// fails, the others go on.
type Writer struct {
	ctx     context.Context
	k       *Keys
	c       coder
	targets []*Target
	cut     *Cut
	raw     int64
	fresh   int64
}

var ErrTargets = errors.New("vault: no target is left")

// Write begins a run. Close must follow.
func (k *Keys) Write(ctx context.Context, targets ...*Target) (*Writer, error) {
	c, err := newCoder(true)
	if err != nil {
		return nil, err
	}
	w := &Writer{ctx: ctx, k: k, c: c, targets: targets, cut: k.Cut(nil)}
	for _, t := range targets {
		t.open, t.waiting, t.queue, t.ended, t.err, t.sent, t.news = map[string]*pack{}, map[ID]bool{}, make(chan pack, 1), make(chan struct{}), nil, 0, 0
		go t.send(ctx, k)
	}
	return w, nil
}

func (t *Target) send(ctx context.Context, k *Keys) {
	defer close(t.ended)
	for p := range t.queue {
		if t.Err() != nil {
			continue
		}
		if err := t.store(ctx, k, p); err != nil {
			t.fail(err)
		}
	}
}

func random() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func objectName(kind string) string { r := random(); return kind + "/" + r[:2] + "/" + r }

// store finishes a pack: after the pieces comes their list, closed, and its
// length. So an index can be made again from the packs alone.
func (t *Target) store(ctx context.Context, k *Keys, p pack) error {
	name := objectName(p.kind)
	list, err := json.Marshal(p.pieces)
	if err != nil {
		return err
	}
	tail := shut(k.box, list, "list of "+name)
	size := len(p.body)
	body := append(p.body, tail...)
	body = binary.LittleEndian.AppendUint32(body, uint32(len(tail))) //nolint:gosec // far below 4 GB
	if err := t.Store.Put(ctx, name, body); err != nil {
		return err
	}
	x := Pack{Name: name, Size: int64(len(body)), At: time.Now().UTC().Truncate(time.Second), Pieces: p.pieces}
	if err := t.Index.Add(ctx, x, false); err != nil {
		return err
	}
	t.mu.Lock()
	t.sent += int64(size)
	for _, m := range p.pieces {
		delete(t.waiting, m.ID)
	}
	t.mu.Unlock()
	return nil
}

// has tells whether the target holds the piece or is about to.
func (t *Target) has(ctx context.Context, id ID) (bool, error) {
	t.mu.Lock()
	w := t.waiting[id]
	t.mu.Unlock()
	if w {
		return true, nil
	}
	l, ok, err := t.Index.Find(ctx, id)
	return ok && (t.Fresh == nil || t.Fresh(l.At)), err
}

func (t *Target) add(kind string, id ID, closed []byte) {
	p := t.open[kind]
	if p == nil {
		p = &pack{kind: kind, body: append(make([]byte, 0, 1<<20), magic...)}
		t.open[kind] = p
	}
	p.pieces = append(p.pieces, Member{id, int64(len(p.body)), int64(len(closed))})
	p.body = append(p.body, closed...)
	t.mu.Lock()
	t.waiting[id] = true
	t.news += int64(len(closed))
	t.mu.Unlock()
	if len(p.body) >= packSize {
		t.flush(kind)
	}
}

func (t *Target) flush(kind string) {
	if p := t.open[kind]; p != nil {
		delete(t.open, kind)
		t.queue <- *p
	}
}

// Piece stores one piece and returns its name.
func (w *Writer) Piece(kind string, raw []byte) (ID, error) {
	id := w.k.name(raw)
	if len(raw) > pieceMax {
		return id, errors.New("vault: a piece is too long")
	}
	w.raw += int64(len(raw))
	var closed []byte
	alive := false
	for _, t := range w.targets {
		if t.Err() != nil {
			continue
		}
		has, err := t.has(w.ctx, id)
		if err != nil {
			t.fail(err)
			continue
		}
		alive = true
		if has {
			continue
		}
		if closed == nil {
			closed = shut(w.k.box, w.c.pack(raw), "piece "+id.String())
			w.fresh += int64(len(raw))
		}
		t.add(kind, id, closed)
	}
	if err := w.ctx.Err(); err != nil {
		return id, err
	}
	if !alive {
		return id, w.failed()
	}
	return id, nil
}

func (w *Writer) failed() error {
	err := ErrTargets
	for _, t := range w.targets {
		err = errors.Join(err, t.Err())
	}
	return err
}

// Has tells whether every target that still takes part holds all pieces, so
// that the content need not be read again.
func (w *Writer) Has(ids []ID) (bool, error) {
	for _, t := range w.targets {
		if t.Err() != nil {
			continue
		}
		for _, id := range ids {
			if ok, err := t.has(w.ctx, id); !ok || err != nil {
				return false, err
			}
		}
	}
	return true, nil
}

// Content stores all of r and returns the names of its pieces in order.
func (w *Writer) Content(r io.Reader) (ids []ID, size int64, err error) {
	w.cut.Reset(r)
	for {
		err := w.cut.Next(func(raw []byte) error {
			id, err := w.Piece(Contents, raw)
			ids, size = append(ids, id), size+int64(len(raw))
			return err
		})
		if errors.Is(err, io.EOF) {
			return ids, size, nil
		}
		if err != nil {
			return ids, size, err
		}
	}
}

// Counts of the run: all bytes that were looked at, and those that were new.
func (w *Writer) Counts() (all, fresh int64) { return w.raw, w.fresh }

// settle waits until everything lies at the targets, and writes the index objects.
func (w *Writer) settle(ctx context.Context) {
	for _, t := range w.targets {
		t.flush(Contents)
		t.flush(Lists)
		close(t.queue)
	}
	for _, t := range w.targets {
		<-t.ended
		if t.Err() == nil {
			if err := t.list(ctx, w.k); err != nil {
				t.fail(err)
			}
		}
	}
}

// list writes packs that no index object names yet.
func (t *Target) list(ctx context.Context, k *Keys) error {
	l, err := t.Index.Unlisted(ctx)
	if err != nil || len(l) == 0 {
		return err
	}
	if err := t.writeIndex(ctx, k, l); err != nil {
		return err
	}
	return t.Index.Listed(ctx)
}

func (t *Target) writeIndex(ctx context.Context, k *Keys, l []Pack) error {
	for len(l) > 0 {
		n, pieces := 0, 0
		for n < len(l) && (n == 0 || pieces+len(l[n].Pieces) <= indexMax) {
			pieces += len(l[n].Pieces)
			n++
		}
		if _, err := t.putClosed(ctx, k, "index", l[:n]); err != nil {
			return err
		}
		l = l[n:]
	}
	return nil
}

// putClosed stores a value as one closed object under a new name.
func (t *Target) putClosed(ctx context.Context, k *Keys, kind string, v any) (string, error) {
	c, err := newCoder(true)
	if err != nil {
		return "", err
	}
	defer c.close()
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	name := kind + "/" + random()
	return name, t.Store.Put(ctx, name, append([]byte(magic), shut(k.box, c.pack(b), name)...))
}

// Abort ends a run without a copy. What was stored stays and is used by the
// next run.
func (w *Writer) Abort() {
	for _, t := range w.targets {
		clear(t.open)
	}
	w.settle(context.WithoutCancel(w.ctx))
	w.c.close()
}

// Finish stores the description of the copy, last of all: a copy that can be
// seen is complete. It succeeds if at least one target has it; the others tell
// why in Err.
func (w *Writer) Finish(c Copy) error {
	defer w.c.close()
	w.settle(w.ctx)
	good := 0
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if !copyID.MatchString(c.ID) {
		return fmt.Errorf("vault: %q is no name for a copy", c.ID)
	}
	name := "copies/" + c.ID
	closed := append([]byte(magic), shut(w.k.box, w.c.pack(b), name)...)
	for _, t := range w.targets {
		if t.Err() == nil {
			if err := t.Store.Put(w.ctx, name, closed); err != nil {
				t.fail(err)
			} else {
				good++
			}
		}
	}
	if good == 0 {
		return w.failed()
	}
	return nil
}
