package unit

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/redact"
)

// logMax is the size of one of the two files of a log.
const logMax = 4 << 20

// Line is one line of output. S is "o" for output, "e" for errors and "n" for
// a note of the keeper: started, crashed <code>, stopped, ...
type Line struct {
	N  int64  `json:"n"`
	At int64  `json:"at"` // milliseconds since 1970
	S  string `json:"s"`
	T  string `json:"t"`
}

type logger struct {
	mu   sync.Mutex
	dir  string
	f    *os.File
	size int64
	n    int64
	red  map[string]*redact.Stream

	watch []string
	seen  map[string]bool
}

// found returns the watched words that have appeared.
func (l *logger) found() (out []string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, w := range l.watch {
		if l.seen[w] {
			out = append(out, w)
		}
	}
	return out
}

func openLog(dir string, r *redact.Redactor) (*logger, error) {
	l := &logger{dir: dir, red: map[string]*redact.Stream{"o": r.Stream(), "e": r.Stream()}}
	if old, err := Tail(dir, 1); err == nil && len(old) > 0 {
		l.n = old[0].N
	}
	return l, l.open()
}

func (l *logger) open() error {
	f, err := os.OpenFile(filepath.Join(l.dir, "log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, st.Size()
	return nil
}

func (l *logger) add(s, text string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r := l.red[s]; r != nil {
		text, _ = logline.Shorten(text)
		text, _ = r.Line(logline.Clean(text))
		for _, w := range l.watch {
			if !l.seen[w] && strings.Contains(text, w) {
				if l.seen == nil {
					l.seen = map[string]bool{}
				}
				l.seen[w] = true
			}
		}
	}
	l.n++
	b := strconv.AppendInt(nil, l.n, 10)
	b = append(b, ' ')
	b = strconv.AppendInt(b, time.Now().UnixMilli(), 10)
	b = append(b, ' ')
	b = append(b, s...)
	b = append(b, ' ')
	b = append(b, strings.ReplaceAll(text, "\n", " ")...)
	b = append(b, '\n')
	if l.size+int64(len(b)) > logMax {
		l.f.Close()
		_ = os.Rename(filepath.Join(l.dir, "log"), filepath.Join(l.dir, "log.1"))
		if l.open() != nil {
			return
		}
	}
	n, _ := l.f.Write(b) // a full disk must not stop the program
	l.size += int64(n)
}

// read passes the lines of a program on until its output ends. A line without
// an end is cut after 64 KB.
func (l *logger) read(s string, r io.Reader) {
	b := bufio.NewReaderSize(r, logline.MaxLine)
	for {
		p, err := b.ReadSlice('\n')
		if len(p) > 0 {
			l.add(s, string(bytes.TrimRight(p, "\r\n")))
		}
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return
		}
	}
}

func parse(p []byte) (Line, bool) {
	f := bytes.SplitN(bytes.TrimSuffix(p, []byte("\n")), []byte(" "), 4)
	if len(f) != 4 {
		return Line{}, false
	}
	n, err1 := strconv.ParseInt(string(f[0]), 10, 64)
	at, err2 := strconv.ParseInt(string(f[1]), 10, 64)
	return Line{N: n, At: at, S: string(f[2]), T: string(f[3])}, err1 == nil && err2 == nil
}

func scan(r io.Reader, fn func(Line)) (read int64) {
	b := bufio.NewReaderSize(r, 256<<10)
	for {
		p, err := b.ReadBytes('\n')
		if err != nil {
			return read // an unfinished line is read again
		}
		read += int64(len(p))
		if l, ok := parse(p); ok {
			fn(l)
		}
	}
}

// Tail returns the last lines.
func Tail(dir string, limit int) ([]Line, error) {
	var out []Line
	for _, n := range []string{"log.1", "log"} {
		f, err := os.Open(filepath.Join(dir, n))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		scan(f, func(l Line) {
			if out = append(out, l); len(out) >= 2*limit {
				out = append(out[:0], out[len(out)-limit:]...)
			}
		})
		f.Close()
	}
	return out[max(0, len(out)-limit):], nil
}

// Follow sends the lines after a number, or the last ones if after is
// negative, and then every new one until ctx ends.
func Follow(ctx context.Context, dir string, after int64, limit int, send func([]Line) error) error {
	first, err := Tail(dir, limit)
	if err != nil {
		return err
	}
	var batch []Line
	for _, l := range first {
		if l.N > after {
			batch = append(batch, l)
			after = l.N
		}
	}
	if err := send(batch); err != nil {
		return err
	}
	var f *os.File
	var at int64
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		moved := false
		if f != nil {
			now, err := os.Stat(filepath.Join(dir, "log"))
			mine, err2 := f.Stat()
			moved = err != nil || err2 != nil || !os.SameFile(now, mine)
		}
		if f == nil {
			f, _ = os.Open(filepath.Join(dir, "log"))
			at = 0
		}
		if f != nil {
			batch = batch[:0]
			at += scan(io.NewSectionReader(f, at, 1<<62), func(l Line) {
				if l.N > after {
					batch = append(batch, l)
					after = l.N
				}
			})
			for len(batch) > 0 {
				n := min(len(batch), 500)
				if err := send(batch[:n]); err != nil {
					return err
				}
				batch = batch[n:]
			}
			if moved {
				f.Close()
				f = nil
				continue
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}
