// Package tail follows a growing file. It only reads: the file is never locked
// or changed (LOG-R1).
package tail

import (
	"bytes"
	"context"
	"io"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/logline"
)

const (
	look    = 200 * time.Millisecond
	chunk   = 64 << 10
	maxBack = 64 << 20 // how far back the last lines are searched
)

// Tail reads the lines of one file. Next is for one goroutine.
type Tail struct {
	ctx  context.Context
	open func() (*os.File, error) // the present file under the same name
	f    *os.File
	at   int64 // position behind the last complete line
	rest []byte
	drop int // bytes of a line that is too long
	buf  []byte
	left int // lines until the end, -1 for no limit
	live bool
	from int64 // where the last returned line begins

	mu   sync.Mutex // f may be exchanged while Close is called
	stop context.CancelFunc
	over bool
}

// New opens the file. since > 0 continues at a position; if the file is
// shorter now, it was exchanged and reading begins with the last lines.
func New(ctx context.Context, open func() (*os.File, error), lines int, since int64, limit int) (*Tail, error) {
	f, err := open()
	if err != nil {
		return nil, err
	}
	ctx, stop := context.WithCancel(ctx)
	t := &Tail{ctx: ctx, stop: stop, open: open, f: f, buf: make([]byte, chunk), left: -1}
	if limit > 0 {
		t.left = limit
	}
	st, err := f.Stat()
	if err == nil && since > 0 && since <= st.Size() {
		t.at = since
	} else if err == nil {
		t.at, err = back(f, st.Size(), lines)
	}
	if err != nil {
		t.Close()
		return nil, err
	}
	return t, nil
}

// Begin is the position of the line that Next has returned.
func (t *Tail) Begin() int64 { return t.from }

// Close may be called while Next waits.
func (t *Tail) Close() error {
	t.stop()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.over = true
	return t.f.Close()
}

// back finds the beginning of the last n lines.
func back(f io.ReaderAt, size int64, n int) (int64, error) {
	if n <= 0 {
		return size, nil
	}
	buf := make([]byte, chunk)
	end := size
	for end > 0 && size-end < maxBack {
		k := min(int64(chunk), end)
		if _, err := f.ReadAt(buf[:k], end-k); err != nil && err != io.EOF {
			return 0, err
		}
		b := buf[:k]
		for i := len(b) - 1; i >= 0; i-- {
			if b[i] == '\n' && end-k+int64(i) != size-1 {
				if n--; n == 0 {
					return end - k + int64(i) + 1, nil
				}
			}
		}
		end -= k
	}
	return end, nil
}

// Next blocks until there is a line, the limit is reached or ctx ends.
func (t *Tail) Next() (logline.Raw, error) {
	if t.left == 0 {
		return logline.Raw{}, io.EOF
	}
	for {
		if i := bytes.IndexByte(t.rest, '\n'); i >= 0 {
			l := t.rest[:i]
			t.rest = t.rest[i+1:]
			t.from = t.at
			t.at += int64(i) + 1 + int64(t.drop)
			text, cut := logline.Shorten(string(bytes.TrimSuffix(l, []byte("\r"))))
			r := logline.Raw{Text: text, Cut: cut + t.drop, Pos: strconv.FormatInt(t.at, 10)}
			if t.drop = 0; t.live {
				r.At = time.Now().UnixNano()
			}
			if t.left > 0 {
				t.left--
			}
			return r, nil
		}
		if n := len(t.rest) - 2*logline.MaxLine; n > 0 {
			t.rest = t.rest[:2*logline.MaxLine]
			t.drop += n
		}
		n, err := t.f.ReadAt(t.buf, t.at+int64(len(t.rest)+t.drop))
		if n > 0 {
			t.rest = append(t.rest, t.buf[:n]...)
			continue
		}
		if err != nil && err != io.EOF {
			return logline.Raw{}, err
		}
		t.live = true
		if t.left > 0 {
			return logline.Raw{}, io.EOF // a part of the past was asked for
		}
		select {
		case <-t.ctx.Done():
			return logline.Raw{}, t.ctx.Err()
		case <-time.After(look):
		}
		if err := t.exchanged(); err != nil {
			return logline.Raw{}, err
		}
	}
}

// exchanged notices that the file was cut or that another one has its name.
func (t *Tail) exchanged() error {
	now, err := t.f.Stat()
	if err != nil {
		return err
	}
	if now.Size() < t.at {
		t.at, t.rest, t.drop = 0, nil, 0
		return nil
	}
	if now.Size() > t.at+int64(len(t.rest)+t.drop) {
		return nil // read the old one to its end first
	}
	f, err := t.open()
	if err != nil {
		return nil //nolint:nilerr // between two files there may be none for a moment
	}
	if st, err := f.Stat(); err != nil || os.SameFile(st, now) {
		return f.Close()
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.over {
		f.Close()
		return os.ErrClosed
	}
	t.f.Close()
	t.f, t.at, t.rest, t.drop = f, 0, nil, 0
	return nil
}
