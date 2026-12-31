package carry

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/vault"
)

const (
	// transfers at the same time in one part; each holds an object in memory.
	transfers = 4
	pageSize  = 500
	// probe begins the names of what a visit writes. If it may not be deleted,
	// it stays, and no list shows it.
	probe    = "look-"
	probeMax = 8 << 20
)

// site is a place that was opened for one operation.
type site interface {
	vault.Store
	// about fills in what is known of the place itself.
	about(ctx context.Context, l *Look) error
	// erase deletes for good what this site has just put.
	erase(ctx context.Context, name string) error
	close()
}

// carrier answers the operations. open refuses the kinds of the other part.
type carrier struct {
	open  func(ctx context.Context, p Place, op string) (site, error)
	slots chan struct{}
}

func newCarrier(open func(context.Context, Place, string) (site, error)) *carrier {
	return &carrier{open, make(chan struct{}, transfers)}
}

// ForSender are the operations for object storage and SFTP. The sender answers
// only Core's account, so they come without a ticket.
func ForSender() map[string]rpc.Handler { return newCarrier(newLine(nil).site).handlers() }

func (a *carrier) handlers() map[string]rpc.Handler {
	h := map[string]rpc.Handler{}
	add := func(op string, fn func(context.Context, In, *rpc.Stream) (any, error)) {
		h[op] = func(ctx context.Context, _ rpc.Peer, r rpc.Request, s *rpc.Stream) (any, error) {
			var in In
			if err := ops.Decode(r.Params, &in); err != nil {
				return nil, err
			}
			return fn(ctx, in, s)
		}
	}
	none := func(fn func(context.Context, In, *rpc.Stream) error) func(context.Context, In, *rpc.Stream) (any, error) {
		return func(ctx context.Context, in In, s *rpc.Stream) (any, error) { return nil, fn(ctx, in, s) }
	}
	add(OpPut, none(a.put))
	add(OpGet, none(a.get))
	add(OpList, none(a.list))
	add(OpDelete, none(func(ctx context.Context, in In, _ *rpc.Stream) error { return a.delete(ctx, in) }))
	add(OpLook, func(ctx context.Context, in In, _ *rpc.Stream) (any, error) { return a.look(ctx, in) })
	return h
}

// Register adds the operations for folders to the helper.
func Register(r *ops.Registry) { newCarrier(newFolders().site).register(r) }

func (a *carrier) register(r *ops.Registry) {
	ops.Stream(r, OpPut, func(c *ops.Call, in In, s *rpc.Stream) error { return a.put(c, in, s) })
	ops.Stream(r, OpGet, func(c *ops.Call, in In, s *rpc.Stream) error { return a.get(c, in, s) })
	ops.Stream(r, OpList, func(c *ops.Call, in In, s *rpc.Stream) error { return a.list(c, in, s) })
	ops.Handle(r, OpDelete, func(c *ops.Call, in In) (struct{}, error) { return struct{}{}, a.delete(c, in) })
	ops.Handle(r, OpLook, func(c *ops.Call, in In) (Look, error) { return a.look(c, in) })
}

func otherKind() error {
	return fault.New(422, "BKP-KIND", "This part of NOVA does not carry copies to such a target.", "Restart NOVA so that all parts have the same version.")
}

func tooLarge() error {
	return fault.New(413, "BKP-TOO-LARGE", "This part of a copy is larger than NOVA ever stores.", "Check whether something else writes at this target.")
}

func badName() error {
	return fault.New(422, "BKP-OBJECT", "This is not a name of a part of a copy.", "Report this, because NOVA makes these names by itself.")
}

// valid accepts the names of vault.Store. Parts that are empty or begin with a
// dot could leave the folder or meet NOVA's own files there.
func valid(name string) bool {
	return !strings.HasPrefix(name, probe) && plain(name)
}

func plain(name string) bool {
	for p := range strings.SplitSeq(name, "/") {
		if p == "" || p[0] == '.' || len(p) > 200 {
			return false
		}
	}
	return len(name) <= 400 && strings.IndexFunc(name, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.' || r == '/')
	}) < 0
}

// validPrefix accepts the beginning of a name.
func validPrefix(p string) bool { return p == "" || plain(p+"x") }

func (a *carrier) take(ctx context.Context) (func(), error) {
	select {
	case a.slots <- struct{}{}:
		return func() { <-a.slots }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// tell turns the errors of the vault into those that travel.
func tell(err error) error {
	switch {
	case errors.Is(err, vault.ErrAbsent):
		return absent
	case errors.Is(err, vault.ErrKept):
		return kept
	}
	return err
}

func (a *carrier) put(ctx context.Context, in In, s *rpc.Stream) error {
	if !valid(in.Name) {
		return badName()
	}
	if in.Size < 0 || in.Size > vault.ObjectMax {
		return tooLarge()
	}
	to, err := a.open(ctx, in.Place, OpPut)
	if err != nil {
		return err
	}
	defer to.close()
	free, err := a.take(ctx)
	if err != nil {
		return err
	}
	defer free()
	if err := s.Send(struct{}{}); err != nil {
		return err
	}
	data := make([]byte, in.Size)
	r := s.Reader()
	if _, err := io.ReadFull(r, data); err != nil {
		return incomplete()
	}
	if n, err := r.Read(make([]byte, 1)); n != 0 || !errors.Is(err, io.EOF) {
		return incomplete()
	}
	return tell(to.Put(ctx, in.Name, data))
}

func incomplete() error {
	return fault.New(422, "BKP-INCOMPLETE", "The content did not arrive completely, so nothing was stored.", "Try again.").With("again", true)
}

func (a *carrier) get(ctx context.Context, in In, s *rpc.Stream) error {
	if !valid(in.Name) || in.Off < 0 {
		return badName()
	}
	from, err := a.open(ctx, in.Place, OpGet)
	if err != nil {
		return err
	}
	defer from.close()
	free, err := a.take(ctx)
	if err != nil {
		return err
	}
	defer free()
	b, err := from.Get(ctx, in.Name, in.Off, in.N)
	if err != nil {
		return tell(err)
	}
	_, err = s.Write(b)
	return err
}

func (a *carrier) list(ctx context.Context, in In, s *rpc.Stream) error {
	if !validPrefix(in.Name) {
		return badName()
	}
	from, err := a.open(ctx, in.Place, OpList)
	if err != nil {
		return err
	}
	defer from.close()
	var p Page
	err = from.List(ctx, in.Name, func(o vault.Object) error {
		if !valid(o.Name) || !strings.HasPrefix(o.Name, in.Name) {
			return nil // not ours
		}
		p.Objects = append(p.Objects, o)
		if len(p.Objects) < pageSize {
			return nil
		}
		err := s.Send(p)
		p.Objects = p.Objects[:0]
		return err
	})
	if err != nil || len(p.Objects) == 0 {
		return tell(err)
	}
	return s.Send(p)
}

func (a *carrier) delete(ctx context.Context, in In) error {
	if !valid(in.Name) {
		return badName()
	}
	at, err := a.open(ctx, in.Place, OpDelete)
	if err != nil {
		return err
	}
	defer at.close()
	return tell(at.Delete(ctx, in.Name))
}

func (a *carrier) look(ctx context.Context, in In) (Look, error) {
	l := Look{Free: -1, Total: -1}
	at, err := a.open(ctx, in.Place, OpLook)
	if err != nil {
		return l, err
	}
	defer at.close()
	if h, ok := at.(*hostKey); ok { // no key yet: this is all there is to see
		l.HostKey, l.Fingerprint, l.Address = h.key, h.print, h.address
		return l, nil
	}
	l.Deletes = true
	rate, err := try(ctx, at, 64<<10, &l)
	if err != nil {
		return l, tell(err)
	}
	// The first object is small, so that a slow line is not blocked; the second
	// one takes about two seconds in each direction.
	if size := min(2*rate, probeMax); size >= 128<<10 {
		some, cancel := context.WithTimeout(ctx, 8*time.Second)
		_, err := try(some, at, size, &l)
		cancel()
		if err != nil && ctx.Err() != nil {
			return l, ctx.Err()
		}
	}
	return l, tell(at.about(ctx, &l))
}

// try carries one object of random bytes there and back.
func try(ctx context.Context, at site, size int64, l *Look) (rate int64, err error) {
	data := make([]byte, size)
	id := make([]byte, 12)
	_, _ = rand.Read(data)
	_, _ = rand.Read(id)
	name := probe + hex.EncodeToString(id)
	speed := func(since time.Time) int64 {
		return int64(float64(size) / max(time.Since(since), time.Microsecond).Seconds())
	}
	start := time.Now()
	err = at.Put(ctx, name, data)
	up := speed(start)
	var down int64
	if err == nil {
		start = time.Now()
		var got []byte
		got, err = at.Get(ctx, name, 0, -1)
		down = speed(start)
		if err == nil && !bytes.Equal(got, data) || errors.Is(err, vault.ErrAbsent) {
			err = damaged()
		}
	}
	// It is deleted even if the time is over or something went wrong.
	last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	gone := at.erase(last, name)
	if err != nil {
		return 0, err
	}
	l.Up, l.Down = up, down
	switch {
	case errors.Is(gone, vault.ErrKept):
		l.Deletes = false
	case gone != nil:
		return 0, gone
	}
	return min(up, down), nil
}
