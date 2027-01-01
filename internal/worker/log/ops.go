// Package logs holds the operations of the Session Worker for this module:
// reading and searching files that the person's own account may read, and the
// output of the programs that NOVA runs for this account.
package logs

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Register adds the operations.
func Register(r *ops.Registry) {
	ops.Stream(r, logapi.OpFollow, func(c *ops.Call, in logapi.FileIn, s *rpc.Stream) error {
		if in.Lines < 0 || in.Lines > 50_000 || in.Since < 0 || in.Limit < 0 || in.At < 0 || in.Age < 0 {
			return fault.Invalid("lines", "Choose a number of lines from 1 to 50,000.")
		}
		send := func(b logline.Batch) error { return s.Send(b) }
		if in.Program != "" {
			return program(c, in, send)
		}
		if err := in.Path.CheckPath(); err != nil {
			return err
		}
		zone, err := scan.ZoneBy(in.Zone)
		if err != nil {
			return err
		}
		list, base := files(in.Path, in.Age)
		next, stop, err := scan.Follow(c, list, base, scan.Place{Lines: in.Lines, Limit: in.Limit, Since: in.Since, At: in.At, Zone: zone, Named: in.Named})
		if err != nil {
			return plainly(err, in.Path)
		}
		defer stop()
		if err := logline.Pump(c, next, send); !errors.Is(err, io.EOF) {
			return err
		}
		return nil
	})
	ops.Stream(r, logapi.OpSearch, func(c *ops.Call, in logapi.SearchIn, s *rpc.Stream) error {
		if len(in.Targets) == 0 || len(in.Targets) > 100 || in.Seconds < 1 || in.Seconds > 900 {
			return fault.Invalid("targets", "Choose 1 to 100 sources.")
		}
		return search(c, in, func(p scan.Part) error { return s.Send(p) })
	})
	ops.Handle(r, logapi.OpAround, func(_ *ops.Call, in logapi.AroundIn) (logapi.AroundOut, error) { return around(in) })
	ops.Handle(r, logapi.OpLook, func(_ *ops.Call, in logapi.LookIn) (logapi.Look, error) {
		p, err := safefs.FromWire(in.Name)
		if err != nil {
			return logapi.Look{}, err
		}
		if err := p.CheckPath(); err != nil {
			return logapi.Look{}, err
		}
		list, base := files(p, 0)
		f, err := scan.Inspect(list, base, scan.Hide{})
		if errors.Is(err, fs.ErrNotExist) { // it may be there, but for others only
			if _, err2 := open(p); err2 != nil {
				err = err2
			}
		}
		if err != nil {
			return logapi.Look{}, plainly(err, p)
		}
		return logapi.LookOf(f), nil
	})
	ops.Handle(r, logapi.OpFind, func(c *ops.Call, in logapi.FindIn) ([]logapi.Candidate, error) {
		if len(in.Folders) > 500 {
			return nil, fault.Invalid("folders", "Too many folders.")
		}
		return find(c, in.Folders), nil
	})
}

func plainly(err error, p safefs.Name) error {
	var f *fault.Fault
	if errors.As(err, &f) {
		return err
	}
	return safefs.Fault(err, p)
}

func open(p safefs.Name) (*os.File, error) {
	d, n, err := safefs.Resolve(p)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	f, _, err := d.OpenFile(n)
	return f, err
}

// files of a path. The account of the person decides what can be opened.
func files(p safefs.Name, days int) (scan.Lister, string) {
	dir, base := path.Split(string(p))
	return func() ([]scan.File, error) {
		// A link may lead to the log itself, such as current.log.
		if !strings.Contains(base, "*") {
			d, n, err := safefs.Resolve(p)
			if err != nil {
				return nil, err
			}
			defer d.Close()
			real, err := d.Path()
			if err != nil {
				return nil, err
			}
			if string(n) != base || path.Clean(string(real)) != path.Clean(dir) {
				st, err := d.Target(n)
				if err != nil {
					return nil, err
				}
				return []scan.File{{Name: base, Size: st.Size, Mod: st.Modified, Ino: st.Ino, Open: func() (*os.File, error) { return open(p) }}}, nil
			}
		}
		h, err := os.Open(dir) //nolint:gosec // opens what the account may open
		if err != nil {
			return nil, err
		}
		defer h.Close()
		return scan.Gather(h, func(n string) (*os.File, error) { return open(safefs.Name(path.Join(dir, n))) }, base, days)
	}, base
}

func search(c *ops.Call, in logapi.SearchIn, send func(scan.Part) error) error {
	until := time.Now().Add(time.Duration(in.Seconds) * time.Second)
	for i, t := range in.Targets {
		r, err := logapi.Reader(t)
		if err != nil {
			return err
		}
		x, err := scan.New(in.Query, nil, r, i, until, send)
		if err != nil {
			return err
		}
		zone, err := scan.ZoneBy(t.Zone)
		if err != nil {
			return err
		}
		done := make(chan error, 1)
		switch t.Kind {
		case logapi.Path:
			if err := t.Path.CheckPath(); err != nil {
				return err
			}
			list, base := files(t.Path, t.Age)
			go func() { // its thread is not used again
				done <- x.Run(c, func() ([]scan.File, error) {
					l, err := list()
					if err != nil {
						err = plainly(err, t.Path)
					} else if len(l) == 0 {
						err = fault.NotFound()
					}
					return l, err
				}, base, zone, t.After)
			}()
		case logapi.Program:
			l, err := output(t.Name)
			if err != nil {
				done <- x.End(err, t.After)
				break
			}
			after, _ := strconv.ParseInt(t.After, 10, 64)
			f, mark, n, size := x.Flow(), t.After, int64(0), int64(0)
			for _, e := range l {
				if e.N <= after || e.S == "n" {
					continue
				}
				f.Feed(raw(e))
				n, size, mark = n+1, size+int64(len(e.T)), strconv.FormatInt(e.N, 10)
			}
			f.End()
			done <- x.End(x.Step(c, n, size), mark)
		default:
			return fault.NotFound()
		}
		if err := <-done; err != nil {
			return err
		}
	}
	return nil
}

// ---- output of the programs that NOVA runs for this account ------------------

func output(id string) ([]unit.Line, error) {
	d, err := (&unit.Units{Root: unit.Root()}).Dir(id)
	if err != nil {
		return nil, fault.NotFound()
	}
	return unit.Tail(d, 1<<20) // at most the two files of 4 MB
}

func raw(l unit.Line) logline.Raw {
	return logline.Raw{At: l.At * 1e6, Text: l.T, Err: l.S == "e", Pos: strconv.FormatInt(l.N, 10)}
}

func program(c *ops.Call, in logapi.FileIn, send func(logline.Batch) error) error {
	d, err := (&unit.Units{Root: unit.Root()}).Dir(in.Program)
	if err != nil {
		return fault.NotFound()
	}
	past, n := true, 0
	over := errors.New("over")
	err = unit.Follow(c, d, -1, min(max(in.Lines, 1), 50_000), func(l []unit.Line) error {
		b := logline.Batch{Live: past}
		for _, e := range l {
			if e.S != "n" && e.At*1e6 >= in.Since {
				b.Lines = append(b.Lines, raw(e))
			}
		}
		past = false
		if in.Limit > 0 {
			b.Lines = b.Lines[:min(len(b.Lines), in.Limit-n)]
			n += len(b.Lines)
		}
		if err := send(b); err != nil {
			return err
		}
		if in.Limit > 0 { // a part of the past was asked for
			return over
		}
		return nil
	})
	if errors.Is(err, over) {
		return nil
	}
	return err
}

func around(in logapi.AroundIn) (out logapi.AroundOut, err error) {
	out.Lines, out.At = []logline.Raw{}, -1
	if in.Before < 0 || in.Before > 100 || in.Behind < 0 || in.Behind > 100 {
		return out, fault.Invalid("before", "Choose 0 to 100 entries.")
	}
	switch in.Kind {
	case logapi.Path:
		if err := in.Path.CheckPath(); err != nil {
			return out, err
		}
		list, _ := files(in.Path, in.Age)
		l, i, err := scan.Beside(list, in.Pos, in.Before, in.Behind, in.Full)
		if err != nil {
			return out, plainly(err, in.Path)
		}
		return logapi.AroundOut{Lines: append(out.Lines, l...), At: i}, nil
	case logapi.Program:
		l, err := output(in.Name)
		if err != nil {
			return out, err
		}
		l = slices.DeleteFunc(l, func(e unit.Line) bool { return e.S == "n" })
		i := slices.IndexFunc(l, func(e unit.Line) bool { return strconv.FormatInt(e.N, 10) == in.Pos })
		if i < 0 {
			return out, fault.NotFound()
		}
		from := max(0, i-in.Before)
		for _, e := range l[from:min(len(l), i+in.Behind+1)] {
			out.Lines = append(out.Lines, raw(e))
		}
		out.At = i - from
		return out, nil
	}
	return out, fault.NotFound()
}
