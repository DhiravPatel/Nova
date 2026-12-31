package carry

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/vault"
)

// Open begins an operation in the part that carries. For the helper it is
// core.Open with c.Helper(), for the sender it is Sender.
type Open = func(ctx context.Context, op string, in In) (*rpc.Call, error)

// Sender opens operations in the sender, which knows Core by its account and
// needs no ticket.
func Sender(d paths.Dirs) Open { return through(rpc.Unix(sender.Socket(d))) }

func through(dial rpc.Dialer) Open {
	return func(ctx context.Context, op string, in In) (*rpc.Call, error) {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		return rpc.Open(ctx, dial, rpc.Request{Op: op, Params: b})
	}
}

// New is the place as the vault sees it.
func New(open Open, place Place) vault.Store { return &store{open, place} }

// Visit writes, reads and deletes at the place and tells what it found.
func Visit(ctx context.Context, open Open, place Place) (l Look, err error) {
	err = (&store{open, place}).call(ctx, OpLook, In{}, func(c *rpc.Call) error {
		b, err := c.Result()
		if err != nil {
			return err
		}
		return json.Unmarshal(b, &l)
	})
	return l, err
}

type store struct {
	open  Open
	place Place
}

func (s *store) call(ctx context.Context, op string, in In, fn func(*rpc.Call) error) error {
	in.Place = s.place
	c, err := s.open(ctx, op, in)
	if err == nil {
		// open may know only a longer context than this one.
		stop := context.AfterFunc(ctx, c.Close)
		err = fn(c)
		stop()
		c.Close()
	}
	var f *fault.Fault
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case errors.Is(err, absent):
		return errors.Join(vault.ErrAbsent, err)
	case errors.Is(err, kept):
		return errors.Join(vault.ErrKept, err)
	case !errors.As(err, &f):
		return fault.Unavailable("The part of NOVA that carries copies").With("again", true).WithDetail(short(err.Error()))
	case f.Code == "PART-UNAVAILABLE":
		return f.With("again", true)
	}
	return err
}

func (s *store) Put(ctx context.Context, name string, data []byte) error {
	if len(data) > vault.ObjectMax {
		return tooLarge()
	}
	return s.call(ctx, OpPut, In{Name: name, Size: int64(len(data))}, func(c *rpc.Call) error {
		// The other side asks for the content when it has room for it.
		if _, err := c.Recv(); err != nil {
			return err
		}
		_, err := c.Write(data)
		if err == nil {
			err = c.CloseSend()
		}
		// If it stopped listening, its answer says why.
		if _, res := c.Result(); res != nil {
			return res
		}
		return err
	})
}

func (s *store) Get(ctx context.Context, name string, off, n int64) (out []byte, err error) {
	err = s.call(ctx, OpGet, In{Name: name, Off: off, N: n}, func(c *rpc.Call) error {
		var b bytes.Buffer
		if n > 0 {
			b.Grow(int(min(n, vault.ObjectMax)))
		}
		if _, err := io.Copy(&b, io.LimitReader(c.Reader(), vault.ObjectMax+1)); err != nil {
			return err
		}
		if b.Len() > vault.ObjectMax {
			return tooLarge()
		}
		out = b.Bytes()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// List has the whole list before it calls each, because the vault reads other
// objects there, and a connection that waits so long would be cut.
func (s *store) List(ctx context.Context, prefix string, each func(vault.Object) error) error {
	var all []vault.Object
	err := s.call(ctx, OpList, In{Name: prefix}, func(c *rpc.Call) error {
		for {
			f, err := c.Recv()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
			var p Page
			if err := json.Unmarshal(f.Message, &p); err != nil {
				return err
			}
			all = append(all, p.Objects...)
		}
	})
	if err != nil {
		return err
	}
	for _, o := range all {
		if err := each(o); err != nil {
			return err
		}
	}
	return nil
}

func (s *store) Delete(ctx context.Context, name string) error {
	return s.call(ctx, OpDelete, In{Name: name}, func(c *rpc.Call) error { _, err := c.Result(); return err })
}
