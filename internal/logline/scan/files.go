package scan

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/fields"
)

// File is one file of a source: the present one or an older one that was put
// aside by the rotation.
type File struct {
	Name string // without its folder
	Size int64
	Mod  time.Time
	Ino  uint64 // stays the same when the file gets another name
	Open func() (*os.File, error)
}

func (f *File) packed() bool { return strings.HasSuffix(f.Name, ".gz") }

// older forms that cannot be read here are named and not passed over.
func (f *File) foreign() bool {
	return slices.Contains([]string{".xz", ".zst", ".bz2", ".lz4", ".zip", ".Z"}, filepath.Ext(f.Name))
}

var aside = regexp.MustCompile(`^(?:[.-]\d{1,10}(?:[-_.T]?\d{1,6})?|\.old)?(?:\.(?:gz|xz|zst|bz2|lz4))?$`)

// Belongs tells whether a file is an older part of a log, such as
// access.log.1, access.log.2.gz or access.log-20261227.
func Belongs(name, log string) bool {
	if name == log {
		return true
	}
	if r, ok := strings.CutPrefix(name, log); ok && r != "" {
		return aside.MatchString(r)
	}
	// app-20261227.log beside app.log
	ext := filepath.Ext(log)
	base := strings.TrimSuffix(log, ext)
	r, ok := strings.CutPrefix(name, base)
	if !ok || ext == "" {
		return false
	}
	i := strings.Index(r, ext)
	return i > 0 && dashed.MatchString(r[:i]) && aside.MatchString(r[i+len(ext):])
}

var dashed = regexp.MustCompile(`^-\d{1,8}(?:[-_T]?\d{1,6})?$`)

const (
	block  = 1 << 20
	slack  = 10 * time.Minute // programs with several threads mix their times
	widest = 16 << 20         // a single line longer than this is passed over
	probe  = 64 << 10
)

// Files searches the files of a source, the newest first. zone is the zone
// that a person has set, or nil.
func (s *Search) Files(ctx context.Context, files []File, zone *time.Location) error {
	runtime.LockOSThread() // never given back: the thread ends with the goroutine of the caller
	gentle()
	slices.SortStableFunc(files, func(a, b File) int { return b.Mod.Compare(a.Mod) })
	var use []File
	for _, f := range files {
		if s.q.From > 0 && f.Mod.UnixNano() < s.q.From { // everything in it is older
			continue
		}
		if f.foreign() {
			s.part.Skipped = append(s.part.Skipped, f.Name)
			continue
		}
		s.part.All += f.Size
		use = append(use, f)
	}
	loc, sure := zone, zone != nil
	for _, f := range use {
		h, err := f.Open()
		if err != nil {
			s.part.Skipped = append(s.part.Skipped, f.Name)
			continue
		}
		if f.packed() {
			if loc == nil {
				loc = time.Local
			}
			err = s.packed(ctx, h, f, loc)
		} else {
			if zone == nil && !sure {
				loc, sure = s.zoneOf(h, f)
			}
			var old bool
			old, err = s.backwards(ctx, h, f, loc, sure)
			if old {
				h.Close()
				break
			}
		}
		h.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// zoneOf compares the last time in a file with the moment of its last change.
func (s *Search) zoneOf(h io.ReaderAt, f File) (*time.Location, bool) {
	return ZoneOf(h, f.Size, f.Mod)
}

// ZoneOf finds the zone of a file whose times name none. sure is true if it
// was found, or if the times name their zone.
func ZoneOf(h io.ReaderAt, size int64, mod time.Time) (loc *time.Location, sure bool) {
	b := make([]byte, min(size, probe))
	n, _ := h.ReadAt(b, size-int64(len(b)))
	lines := bytes.Split(b[:n], []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		if m, ok := fields.Time(string(lines[i][:min(len(lines[i]), 1000)]), time.UTC, mod); ok {
			if m.Zoned {
				return time.Local, true
			}
			return fields.Zone(m.T, mod)
		}
	}
	return time.Local, true // no times at all
}

// lower writes the small letters of b into dst, eight bytes at a time.
func lower(dst, b []byte) {
	const (
		ones = 0x0101010101010101
		high = 0x8080808080808080
	)
	i := 0
	for ; i+8 <= len(b); i += 8 {
		x := binary.LittleEndian.Uint64(b[i:])
		low := x &^ high
		// The highest bit of a byte is set if it is from A to Z.
		is := (low + (0x80-'A')*ones) &^ (low + (0x80-'Z'-1)*ones) &^ x & high
		binary.LittleEndian.PutUint64(dst[i:], x|is>>2)
	}
	for ; i < len(b); i++ {
		c := b[i]
		if c >= 'A' && c <= 'Z' {
			c |= 0x20
		}
		dst[i] = c
	}
}

// backwards reads a file in blocks from its end. old is true when everything
// before is older than the period, also in older files.
func (s *Search) backwards(ctx context.Context, h io.ReaderAt, f File, loc *time.Location, sure bool) (old bool, err error) {
	low := make([]byte, 0)
	size := int64(block)
	buf := make([]byte, size)
	end := f.Size
	for end > 0 {
		from := max(0, end-size)
		if need := end - from; int64(len(buf)) < need {
			buf = make([]byte, need)
		}
		b := buf[:end-from]
		if s.q.To > 0 && from > 0 { // newer than the period: a small look is enough
			p := b[:min(len(b), probe)]
			n, _ := h.ReadAt(p, from)
			if t := firstTime(p[:n], loc, f.Mod); t != 0 && t >= s.q.To+int64(slack) {
				if i := bytes.IndexByte(p[:n], '\n'); i >= 0 {
					if err := s.step(ctx, 0, end-from); err != nil {
						return false, err
					}
					s.part.Back = t
					end = from + int64(i) + 1
					if i+1 >= len(b) {
						end = from
					}
					continue
				}
			}
		}
		n, err := h.ReadAt(b, from)
		if err != nil && !errors.Is(err, io.EOF) {
			return false, err
		}
		if b = b[:n]; n == 0 { // it was cut meanwhile
			return false, nil
		}
		start := 0
		if from > 0 {
			if start = begins(b); start < 0 {
				if size < widest {
					size *= 2
					continue
				}
				if err := s.step(ctx, 0, end-from); err != nil { // one endless line
					return false, err
				}
				end = from
				continue
			}
		}
		if cap(low) < len(b) {
			low = make([]byte, len(b))
		}
		t := s.block(b, start, from, low[:len(b)], f, loc, sure)
		end = from + int64(start)
		size = block
		if t > 0 {
			s.part.Back = t
		}
		if err := s.step(ctx, int64(bytes.Count(b[start:], []byte("\n"))), int64(len(b)-start)); err != nil {
			return false, err
		}
		if s.q.From > 0 && t > 0 && t < s.q.From-int64(slack) {
			return true, nil
		}
	}
	return false, nil
}

func firstTime(b []byte, loc *time.Location, near time.Time) int64 {
	for range 50 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			return 0
		}
		b = b[i+1:]
		e := bytes.IndexByte(b, '\n')
		if e < 0 {
			e = len(b)
		}
		if m, ok := fields.Time(string(b[:min(e, 1000)]), loc, near); ok {
			return m.T.UnixNano()
		}
	}
	return 0
}

// begins finds the first line in a block at which an entry begins. The part
// before belongs to the block before.
func begins(b []byte) int {
	at := 0
	for n := 0; ; n++ {
		i := bytes.IndexByte(b[at:], '\n')
		if i < 0 || at+i+1 >= len(b) {
			if n > 0 && n < fields.MostJoined {
				return lineAfter(b)
			}
			return -1
		}
		at += i + 1
		e := min(len(b), at+200)
		if n >= fields.MostJoined || fields.Starts(firstLine(b[at:e])) {
			return at
		}
	}
}

func lineAfter(b []byte) int {
	if i := bytes.IndexByte(b, '\n'); i >= 0 && i+1 < len(b) {
		return i + 1
	}
	return -1
}

func firstLine(b []byte) string {
	if i := bytes.IndexByte(b, '\n'); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

var (
	keyBegins = []byte("-----BEGIN")
	keyEnds   = []byte("-----END")
)

// block searches b[start:], whose first byte lies at the position from in the
// file. It returns the time of its first entry.
func (s *Search) block(b []byte, start int, from int64, low []byte, f File, loc *time.Location, sure bool) (first int64) {
	flow := func() *Flow {
		x := s.Flow()
		x.Loc, x.Near = loc, f.Mod
		return x
	}
	feed := func(x *Flow, i, e int) {
		for i < e {
			n := bytes.IndexByte(b[i:e], '\n')
			next := i + n + 1
			if n < 0 {
				n, next = e-i, e
			}
			text, cut := logline.Shorten(string(bytes.TrimSuffix(b[i:i+min(n, 4*logline.MaxLine)], []byte("\r"))))
			x.Feed(logline.Raw{Text: text, Cut: cut + max(0, n-4*logline.MaxLine), Pos: f.Name + ":" + strconv.FormatInt(from+int64(i), 10)})
			i = next
		}
		x.End()
		s.part.Local = s.part.Local || x.Local && !sure
	}
	first = firstTime(append([]byte("\n"), b[start:min(len(b), start+probe)]...), loc, f.Mod)
	body := b[start:]
	strange := bytes.IndexByte(body, 0x1b) >= 0 || bytes.IndexByte(body, 0x08) >= 0 || bytes.IndexByte(body, 0) >= 0
	begin, end := bytes.Index(body, keyBegins), bytes.Index(body, keyEnds)
	if s.needle == "" || strange || begin >= 0 || end >= 0 {
		x := flow()
		if end >= 0 && (begin < 0 || end < begin) {
			x.Inside()
		} else if start > 0 {
			x.Before(before(b, start), 0)
		}
		feed(x, start, len(b))
		return first
	}
	// Only the entries around a possible hit are taken apart.
	lower(low, b)
	needle := []byte(s.needle)
	for at := start; at < len(b); {
		i := bytes.Index(low[at:], needle)
		if i < 0 {
			break
		}
		i += at
		head := bytes.LastIndexByte(b[start:i], '\n') + 1 + start
		for n := 0; head > at && n < fields.MostJoined && !fields.Starts(firstLine(b[head:min(len(b), head+200)])); n++ {
			head = bytes.LastIndexByte(b[start:head-1], '\n') + 1 + start
		}
		tail := i
		var j fields.Joiner
		j.Continues(firstLine(b[head:min(len(b), head+200)]))
		for e := head; e < len(b); {
			n := bytes.IndexByte(b[e:], '\n')
			if n < 0 {
				tail = len(b)
				break
			}
			if e += n + 1; e > i {
				if e >= len(b) || !j.Continues(firstLine(b[e:min(len(b), e+200)])) {
					tail = e
					break
				}
			} else {
				j.Continues(firstLine(b[e:min(len(b), e+200)]))
			}
		}
		x := flow()
		if head > 0 {
			x.Before(before(b, head), 0)
			if _, ok := fields.Time(firstLine(b[head:min(len(b), head+1000)]), loc, f.Mod); !ok {
				x.last = above(b, head, loc, f.Mod)
			}
		}
		feed(x, head, tail)
		at = max(tail, i+1)
	}
	return first
}

func before(b []byte, at int) string {
	if at < 1 {
		return ""
	}
	i := bytes.LastIndexByte(b[:at-1], '\n') + 1
	return string(b[max(i, at-1-4096) : at-1])
}

// above looks for the time of an entry that has none in the lines before it.
func above(b []byte, at int, loc *time.Location, near time.Time) int64 {
	for range 100 {
		if at < 1 {
			return 0
		}
		i := bytes.LastIndexByte(b[:at-1], '\n') + 1
		if m, ok := fields.Time(string(b[i:min(at-1, i+1000)]), loc, near); ok {
			return m.T.UnixNano()
		}
		at = i
	}
	return 0
}

// packed reads a compressed file as a stream, from its beginning.
func (s *Search) packed(ctx context.Context, h *os.File, f File, loc *time.Location) error {
	z, err := gzip.NewReader(bufio.NewReaderSize(h, 256<<10))
	if err != nil {
		s.part.Skipped = append(s.part.Skipped, f.Name)
		return nil //nolint:nilerr // named in the answer
	}
	defer z.Close()
	err = s.Stream(ctx, z, f.Name, 0, loc, f.Mod, nil)
	if err != nil && ctx.Err() == nil && !errors.Is(err, errTime) && !errors.Is(err, errBytes) {
		s.part.Skipped = append(s.part.Skipped, f.Name) // damaged somewhere
		return nil
	}
	return err
}

// Stream reads lines from the beginning to the end. at is the position of the
// first byte; done learns the position behind the last complete line.
func (s *Search) Stream(ctx context.Context, r io.Reader, name string, at int64, loc *time.Location, near time.Time, done func(int64)) error {
	b := bufio.NewReaderSize(r, 256<<10)
	x := s.Flow()
	x.Loc, x.Near = loc, near
	var line []byte
	var lines, size int64
	drop := 0
	report := func() error {
		err := s.step(ctx, lines, size)
		lines, size = 0, 0
		return err
	}
	for {
		p, err := b.ReadSlice('\n')
		size += int64(len(p))
		if room := 4*logline.MaxLine - len(line); room >= len(p) {
			line = append(line, p...)
		} else {
			line = append(line, p[:max(0, room)]...)
			drop += len(p) - max(0, room)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		whole := err == nil
		if len(line) > 0 && (whole || done == nil) {
			n := int64(len(line) + drop)
			text, cut := logline.Shorten(string(bytes.TrimRight(line, "\r\n")))
			x.Feed(logline.Raw{Text: text, Cut: cut + drop, Pos: name + ":" + strconv.FormatInt(at, 10)})
			at += n
			line, drop = line[:0], 0
			lines++
			if done != nil {
				done(at)
			}
		}
		if size >= block || err != nil {
			if e := report(); e != nil {
				x.End()
				return e
			}
		}
		if err != nil {
			x.End()
			s.part.Local = s.part.Local || x.Local && loc == nil
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
	}
}

// Find returns the position in a file at which a time begins, for following a
// log from then on. Files are in the order of time, apart from small steps.
func Find(h io.ReaderAt, size, at int64, loc *time.Location, near time.Time) int64 {
	lo, hi := int64(0), size
	p := make([]byte, probe)
	for hi-lo > probe {
		mid := lo + (hi-lo)/2
		n, _ := h.ReadAt(p, mid)
		t := firstTime(p[:n], loc, near)
		if t == 0 { // no time near here; the later half is the safe guess for a live view
			lo = mid
			continue
		}
		if t < at {
			lo = mid
		} else {
			hi = mid
		}
	}
	n, _ := h.ReadAt(p, lo)
	b, pos := p[:n], lo
	if lo > 0 {
		i := bytes.IndexByte(b, '\n')
		if i < 0 {
			return hi
		}
		b, pos = b[i+1:], pos+int64(i)+1
	}
	for len(b) > 0 {
		i := bytes.IndexByte(b, '\n')
		if m, ok := fields.Time(firstLine(b[:min(len(b), 1000)]), loc, near); ok && m.T.UnixNano() >= at {
			return pos
		}
		if i < 0 {
			break
		}
		b, pos = b[i+1:], pos+int64(i)+1
	}
	return min(pos, size)
}

// Around returns the entries beside a position, and the one there. With full
// it is only that entry, up to 4 MB long.
func Around(f File, pos int64, before, after int, full bool) (out []logline.Raw, err error) {
	h, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer h.Close()
	most := logline.MaxLine
	if full {
		before, after, most = 0, 0, FullEntry
	}
	var r io.Reader
	at := int64(0)
	if f.packed() {
		z, err := gzip.NewReader(bufio.NewReader(h))
		if err != nil {
			return nil, err
		}
		defer z.Close()
		r = z
		if pos > 8<<30 {
			return nil, nil
		}
	} else {
		if at, err = linesBack(h, pos, before); err != nil {
			return nil, err
		}
		r = io.NewSectionReader(h, at, 1<<62)
	}
	b := bufio.NewReaderSize(r, 64<<10)
	left := -1
	var line []byte
	drop, n := 0, int64(0)
	for left != 0 {
		p, err := b.ReadSlice('\n')
		n += int64(len(p))
		keep := min(len(p), max(0, most+2048-len(line)))
		line = append(line, p[:keep]...)
		drop += len(p) - keep
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if len(line) > 0 {
			t := string(bytes.TrimRight(line, "\r\n"))
			e := logline.Raw{Text: t, Cut: drop, Pos: f.Name + ":" + strconv.FormatInt(at, 10)}
			if !full {
				e.Text, e.Cut = logline.Shorten(t)
				e.Cut += drop
			}
			if at <= pos || left > 0 {
				out = append(out, e)
			}
			if len(out) > before+1 && left < 0 {
				out = out[1:]
			}
			if at >= pos && left < 0 {
				left = after
			} else if left > 0 {
				left--
			}
			at += n
			n, line, drop = 0, line[:0], 0
		}
		if err != nil {
			break
		}
	}
	return out, nil
}

// FullEntry is the longest entry that can be opened in full.
const FullEntry = 4 << 20

func linesBack(h io.ReaderAt, pos int64, n int) (int64, error) {
	if n <= 0 {
		return pos, nil
	}
	b := make([]byte, 64<<10)
	end := pos
	for end > 0 && pos-end < 32<<20 {
		k := min(int64(len(b)), end)
		if _, err := h.ReadAt(b[:k], end-k); err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		for i := k - 1; i >= 0; i-- {
			if b[i] == '\n' && end-k+i != pos-1 {
				if n--; n == 0 {
					return end - k + i + 1, nil
				}
			}
		}
		end -= k
	}
	return end, nil
}
