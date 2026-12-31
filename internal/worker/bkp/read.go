package bkp

import (
	"context"
	"errors"
	"io"
	"os"
	"time"

	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	batchMost  = 1000
	batchBytes = 256 << 10 // of paths
	bufSize    = 256 << 10
)

type reader struct {
	ctx   context.Context
	s     *rpc.Stream
	root  *safefs.Dir
	dir   *safefs.Dir // the folder of the last file
	rel   Name
	desk  *desk
	pace  pace
	buf   []byte
	stray func(Left) // is told about logs that could not be taken along
}

// pace holds the reading below a number of bytes for each second.
type pace struct {
	rate int64
	next time.Time
}

func (p *pace) wait(ctx context.Context, n int) {
	if p.rate <= 0 {
		return
	}
	now := time.Now()
	if p.next.Before(now) {
		p.next = now
	}
	p.next = p.next.Add(time.Duration(float64(n) / float64(p.rate) * float64(time.Second)))
	if d := p.next.Sub(now); d > 5*time.Millisecond {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
		case <-t.C:
		}
	}
}

func read(c *ops.Call, in ReadIn, s *rpc.Stream) error {
	low()
	ctx, cancel := context.WithCancel(c)
	w, d, err := in.open(ctx)
	if err != nil {
		cancel()
		return err
	}
	defer d.Close()
	// The folders are read ahead a little, while the files are on their way.
	batches := make(chan []Entry, 2)
	var l, more lefts
	var walked error
	send := func(b []Entry) error {
		select {
		case batches <- b:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	go func() {
		defer close(batches)
		low()
		var b []Entry
		size := 0
		w.left = l.add
		w.see = func(e Entry) error {
			b = append(b, e)
			if size += len(e.Path) + len(e.Link); len(b) < batchMost && size < batchBytes {
				return nil
			}
			full := b
			b, size = nil, 0
			return send(full)
		}
		if walked = w.walk(d); walked == nil && len(b) > 0 {
			walked = send(b)
		}
	}()
	defer func() {
		cancel()
		for range batches { //nolint:revive // the walk ends before its folder is closed
		}
	}()
	r := &reader{ctx: ctx, s: s, root: d, pace: pace{rate: in.Rate}, buf: make([]byte, bufSize), stray: more.add}
	defer r.close()
	for b := range batches {
		if err := s.Send(ReadMsg{Entries: b}); err != nil {
			return err
		}
		var want Want
		if data, err := message(s, &want); err != nil {
			return err
		} else if data != nil {
			return badStream()
		}
		for _, i := range want.Files {
			if i < 0 || i >= len(b) || b[i].Kind != "file" {
				return badStream()
			}
			if err := s.Send(ReadMsg{Begin: &i}); err != nil {
				return err
			}
			end, err := r.one(b[i])
			if err != nil {
				return err
			}
			if err := s.Send(ReadMsg{End: &end}); err != nil {
				return err
			}
		}
	}
	if walked != nil {
		return walked
	}
	return s.Send(ReadMsg{Done: &ReadDone{Left: append(l.all(), more.all()...)}})
}

func (r *reader) close() {
	r.dir.Close()
	if r.desk != nil {
		r.desk.Close()
	}
}

// folder opens the folder of a file. Files come in order, so it is mostly the
// same as before.
func (r *reader) folder(rel Name) (*safefs.Dir, error) {
	if r.dir != nil && r.rel == rel {
		return r.dir, nil
	}
	d, err := r.root.Walk(rel, nil)
	if err != nil {
		return nil, err
	}
	r.dir.Close()
	r.dir, r.rel = d, rel
	return d, nil
}

// one sends a file. The error is one of the stream; what happens to the file
// stands in End.
func (r *reader) one(e Entry) (End, error) {
	d, err := r.folder(parent(e.Path))
	if err != nil {
		return failed(e, err), nil
	}
	n := e.Path.Base()
	why := ""
	if e.Method != "" {
		var end End
		if end, why, err = r.database(d, n, e); err != nil || why == "" {
			return end, err
		}
	}
	end, err := r.bytes(d, n, e)
	if err == nil && end.Changed {
		if err := r.s.Send(ReadMsg{End: &End{Again: true, Entry: end.Entry}}); err != nil {
			return end, err
		}
		end, err = r.bytes(d, n, e)
	}
	if end.Error == "" && why != "" {
		end.Error = why
		// Without its log the file may be older than it was.
		for _, s := range sideNames {
			if st, err := d.Lstat(n + s); err == nil && s != "-shm" && st.Size > 0 {
				r.stray(Left{Path: e.Path + s, Why: "database", Bytes: st.Size, Files: 1})
			}
		}
	}
	if end.Changed || end.Error != "" {
		end.Entry.Version = once(end.Entry.Version, time.Now())
	}
	return end, err
}

// failed describes a file that could not be read at all.
func failed(e Entry, err error) End {
	e.Method = ""
	why := word(err)
	if why == "path" {
		why = "gone" // a link or a file lies there now
	}
	e.Version = once(e.Version, time.Now())
	return End{Entry: e, Error: why}
}

func (r *reader) bytes(d *safefs.Dir, n Name, e Entry) (End, error) {
	f, st, err := d.OpenFile(n)
	if err != nil {
		return failed(e, err), nil
	}
	defer f.Close()
	if st, err = settled(func() (safefs.Info, error) { return safefs.StatFile(f) }); err != nil {
		return failed(e, err), nil
	}
	e.Method, e.Mode, e.MTime, e.Version = "", st.Mode&0o777, st.Modified.UnixNano(), marked(st, time.Now())
	// Not more than its size: a log that grows would never end.
	sent, bad, err := r.send(f, st.Size)
	if err != nil {
		return End{}, err
	}
	e.Size = sent
	if bad != nil {
		return failed(e, bad), nil
	}
	now, err := safefs.StatFile(f)
	return End{Entry: e, Changed: err != nil || sent != st.Size || version(now) != version(st)}, nil
}

// send passes on at most size bytes. bad is an error of the disk, err one of
// the stream.
func (r *reader) send(f *os.File, size int64) (sent int64, bad, err error) {
	for sent < size {
		if err := r.ctx.Err(); err != nil {
			return sent, nil, err
		}
		n, e := f.Read(r.buf[:min(int64(len(r.buf)), size-sent)])
		if n > 0 {
			r.pace.wait(r.ctx, n)
			if _, err := r.s.Write(r.buf[:n]); err != nil {
				return sent, nil, err
			}
			sent += int64(n)
		}
		if errors.Is(e, io.EOF) {
			break
		}
		if e != nil {
			return sent, e, nil
		}
	}
	return sent, nil, nil
}

// database sends a consistent copy. If there is none, why tells the reason and
// nothing was sent.
func (r *reader) database(d *safefs.Dir, n Name, e Entry) (end End, why string, err error) {
	if r.desk == nil {
		if r.desk, err = newDesk(); err != nil {
			return end, "database-no-room", nil //nolint:nilerr // the bytes are better than nothing
		}
	}
	st, err := d.Lstat(n)
	if err != nil {
		return failed(e, err), "", nil
	}
	l := lockOf(st)
	l.Lock()
	// The version is from before the copy: what is written meanwhile makes the
	// next copy read it again.
	v := databaseVersion(d, n, st, time.Now())
	c, err := copyDatabase(r.ctx, d, n, r.desk)
	l.Unlock()
	defer os.Remove(c.path)
	switch {
	case r.ctx.Err() != nil:
		return end, "", r.ctx.Err()
	case err != nil:
		return end, refusal(err), nil
	}
	f, err := os.Open(c.path)
	if err != nil {
		return end, "database-no-room", nil //nolint:nilerr // see above
	}
	defer f.Close()
	i, err := f.Stat()
	if err != nil {
		return end, "database-no-room", nil //nolint:nilerr // see above
	}
	e.Mode, e.MTime, e.Version, e.Method = st.Mode&0o777, st.Modified.UnixNano(), v, "sqlite"
	sent, bad, err := r.send(f, i.Size())
	if err != nil {
		return end, "", err
	}
	if e.Size = sent; bad != nil {
		return failed(e, bad), "", nil
	}
	return End{Entry: e, Tables: c.tables}, "", nil
}
