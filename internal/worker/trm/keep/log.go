package keep

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Log is the saved output: the newest bytes in memory, all of it in pieces on
// the disk, older pieces compressed while the shell rests, the oldest removed.
//
// A piece is a file named by the position of its first byte. It begins with
// the length (u16) and the text that prepares a screen for it, so that a
// folder can be read without any index, also after a loss of power.
type Log struct {
	dir      string
	maxLines int
	maxBytes uint64

	segs []*seg
	end  uint64
	m    modes

	hot   []byte // the newest output
	hotAt uint64 // position of hot[0]
	saved uint64 // everything before it is on the disk
	f     *os.File
	// full is true when the disk refused. Then only the memory is used.
	full bool

	unz   []byte // the compressed piece that was read last
	unzOf uint64
}

type seg struct {
	at    uint64
	end   uint64
	lines int
	pre   string
	gz    bool
	alt   uint64 // since when the second screen has been in use; 0 if it is not
}

const (
	segBytes = 256 << 10
	hotMax   = 96 << 10
	hotKeep  = 32 << 10
	hotFull  = 1 << 20 // without a disk
	flushAt  = 32 << 10
)

func limits(lines int) (int, uint64) {
	lines = min(max(lines, 1000), 100_000)
	return lines, uint64(min(max(lines*800, 1<<20), 64<<20))
}

func segName(at uint64) string { return fmt.Sprintf("out-%016x", at) }

func NewLog(dir string, lines int) *Log {
	l := &Log{dir: dir}
	l.maxLines, l.maxBytes = limits(lines)
	l.segs = []*seg{{}}
	return l
}

func (l *Log) last() *seg    { return l.segs[len(l.segs)-1] }
func (l *Log) Start() uint64 { return l.segs[0].at }
func (l *Log) End() uint64   { return l.end }

func (l *Log) Append(p []byte) {
	for len(p) > 0 {
		s := l.last()
		n := len(p)
		if room := int(int64(s.at) + segBytes - int64(l.end)); room > 0 {
			n = min(n, room)
		} else if l.full {
			n = min(n, segBytes)
		} else if cut := l.cut(p); cut > 0 {
			n = cut
		} else {
			l.next()
			continue
		}
		c := p[:n]
		before := l.m.alt()
		l.m.write(c)
		s.lines += bytes.Count(c, []byte{'\n'})
		l.hot = append(l.hot, c...)
		l.end += uint64(n)
		s.end = l.end
		if now := l.m.alt(); now != before {
			s.alt = 0
			if now {
				s.alt = max(l.end-uint64(n), 1)
			}
		}
		p = p[n:]
		if l.end-l.saved >= flushAt {
			l.Flush()
		}
		l.trim()
	}
}

// cut tells how much still belongs to a full piece: up to the end of the line,
// or at least of a sequence or character. 0 means that a new one begins here.
func (l *Log) cut(p []byte) int {
	over := l.end - l.last().at - segBytes
	calm := l.m.calm()
	if over >= 4<<10 && calm && p[0] < 0x80 || over >= 64<<10 || over > 0 && calm && len(l.hot) > 0 && l.hot[len(l.hot)-1] == '\n' {
		return 0
	}
	if i := bytes.IndexByte(p, '\n'); i >= 0 {
		return i + 1
	}
	return min(len(p), 1<<10)
}

func (l *Log) next() {
	l.Flush()
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
	l.segs = append(l.segs, &seg{at: l.end, end: l.end, pre: l.m.prepare(), alt: l.last().alt})
	for len(l.segs) > 1 {
		lines := 0
		for _, s := range l.segs[1:] {
			lines += s.lines
		}
		if lines < l.maxLines && l.end-l.segs[0].at <= l.maxBytes {
			break
		}
		_ = os.Remove(l.path(l.segs[0]))
		l.segs = l.segs[1:]
	}
}

func (l *Log) path(s *seg) string {
	p := filepath.Join(l.dir, segName(s.at))
	if s.gz {
		p += ".gz"
	}
	return p
}

// Flush puts everything on the disk.
func (l *Log) Flush() {
	if l.full || l.saved == l.end {
		return
	}
	s := l.last()
	if l.f == nil {
		f, err := os.OpenFile(l.path(s), os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o600)
		if err != nil {
			l.fail()
			return
		}
		l.f = f
		h := binary.BigEndian.AppendUint16(nil, uint16(len(s.pre)))
		if _, err := f.Write(append(h, s.pre...)); err != nil {
			l.fail()
			return
		}
	}
	if _, err := l.f.Write(l.hot[l.saved-l.hotAt:]); err != nil {
		l.fail()
		return
	}
	l.saved = l.end
}

// fail gives up the disk: what is in memory becomes all there is.
func (l *Log) fail() {
	l.full = true
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
	for _, s := range l.segs {
		_ = os.Remove(l.path(s))
	}
	s := *l.last()
	s.at = l.hotAt
	s.pre = l.m.prepare()
	l.segs = []*seg{&s}
}

func (l *Log) trim() {
	limit := hotMax
	if l.full {
		limit = hotFull
	}
	if len(l.hot) <= limit {
		return
	}
	n := len(l.hot) - limit*hotKeep/hotMax
	if !l.full {
		n = min(n, int(l.saved-l.hotAt))
	}
	// Shift in place: the memory stays the same all the time.
	copy(l.hot, l.hot[n:])
	l.hot = l.hot[:len(l.hot)-n]
	l.hotAt += uint64(n)
	if l.full {
		l.segs[0].at = l.hotAt
		l.segs[0].pre = l.m.prepare()
	}
}

// ReadAt copies saved output from a position. It returns 0 at the end.
func (l *Log) ReadAt(p []byte, at uint64) (int, error) {
	if at >= l.end {
		return 0, nil
	}
	if at >= l.hotAt {
		return copy(p, l.hot[at-l.hotAt:]), nil
	}
	i, ok := slices.BinarySearchFunc(l.segs, at, func(s *seg, at uint64) int {
		switch {
		case at < s.at:
			return 1
		case at >= s.end:
			return -1
		}
		return 0
	})
	if !ok {
		return 0, fmt.Errorf("position %d is not saved", at)
	}
	s := l.segs[i]
	n := min(uint64(len(p)), s.end-at)
	off := at - s.at
	if !s.gz {
		f, err := os.Open(l.path(s))
		if err != nil {
			return 0, err
		}
		defer f.Close()
		r, err := f.ReadAt(p[:n], int64(2+uint64(len(s.pre))+off))
		if r > 0 {
			err = nil
		}
		return r, err
	}
	if l.unz == nil || l.unzOf != s.at {
		b, err := readGzip(l.path(s))
		if err != nil {
			return 0, err
		}
		l.unz, l.unzOf = b[min(len(b), 2+len(s.pre)):], s.at
	}
	if off >= uint64(len(l.unz)) {
		return 0, io.ErrUnexpectedEOF
	}
	return copy(p[:n], l.unz[off:]), nil
}

// skipTo spares a new viewer what can no longer be seen: a program that has
// been drawing on the second screen for days has produced much of that. It
// returns where to continue and what prepares the screen there.
func (l *Log) skipTo(at uint64) (uint64, string, bool) {
	cur := l.last()
	if cur.alt == 0 || at < cur.alt {
		return 0, "", false
	}
	i := len(l.segs) - 1
	if i > 0 && l.segs[i-1].at >= cur.alt {
		i--
	}
	if s := l.segs[i]; s.at > at && s.at >= cur.alt {
		return s.at, s.pre, true
	}
	return 0, "", false
}

// Pre is the preparation for the oldest saved output.
func (l *Log) Pre() string { return l.segs[0].pre }

// Rest is called when the shell has been quiet. Each call compresses one
// finished piece; it returns false when nothing is left to do.
func (l *Log) Rest() (more bool) {
	l.Flush()
	l.unz = nil
	if l.full {
		return false
	}
	for _, s := range l.segs[:len(l.segs)-1] {
		if s.gz {
			continue
		}
		if err := squeeze(l.path(s)); err != nil {
			return false
		}
		s.gz = true
		return true
	}
	if n := len(l.hot); cap(l.hot) > 16<<10 {
		k := min(n, 8<<10)
		l.hotAt += uint64(n - k)
		l.hot = append(make([]byte, 0, k), l.hot[n-k:]...)
	}
	return false
}

func (l *Log) Close() {
	l.Flush()
	if l.f != nil {
		l.f.Close()
		l.f = nil
	}
}

func squeeze(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	tmp := path + ".new"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	z, _ := gzip.NewWriterLevel(f, gzip.BestSpeed)
	_, err = z.Write(b)
	if e := z.Close(); err == nil {
		err = e
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		err = os.Rename(tmp, path+".gz")
	}
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Remove(path)
}

func readGzip(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(z, 8<<20))
}

// OpenLog reads the saved output of a shell that has ended.
func OpenLog(dir string) (*Log, error) {
	names, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	l := &Log{dir: dir, full: true}
	for _, n := range names {
		hex, ok := strings.CutPrefix(n.Name(), "out-")
		if !ok || strings.HasSuffix(hex, ".new") {
			continue
		}
		hex, gz := strings.CutSuffix(hex, ".gz")
		at, err := strconv.ParseUint(hex, 16, 64)
		if err != nil {
			continue
		}
		s := &seg{at: at, gz: gz}
		if len(l.segs) > 0 && l.last().at == at {
			l.segs = l.segs[:len(l.segs)-1] // compressed just when the power went off
		}
		var b []byte
		if gz {
			b, err = readGzip(l.path(s))
		} else {
			b, err = os.ReadFile(l.path(s))
		}
		if err != nil || len(b) < 2 || len(b) < 2+int(binary.BigEndian.Uint16(b)) {
			continue
		}
		pre := 2 + int(binary.BigEndian.Uint16(b))
		s.pre, s.end = string(b[2:pre]), at+uint64(len(b)-pre)
		if len(l.segs) > 0 && l.last().end != at {
			l.segs = nil // a piece is missing; only what follows is whole
		}
		l.segs = append(l.segs, s)
	}
	if len(l.segs) == 0 {
		l.segs = []*seg{{}}
	}
	l.end = l.last().end
	l.hotAt = l.end
	l.full = false
	return l, nil
}

// Newest returns up to about most bytes from the end of the saved output. It
// reads only the last pieces, so that a list with many shells stays quick.
func Newest(dir string, most int) []byte {
	l, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []byte
	next := ""
	for i := len(l) - 1; i >= 0 && len(out) < most; i-- {
		n := l[i].Name()
		if !strings.HasPrefix(n, "out-") || strings.HasSuffix(n, ".new") {
			continue
		}
		at, gz := strings.CutSuffix(n, ".gz")
		if at == next {
			continue // both forms of the same piece
		}
		next = at
		var b []byte
		if gz {
			b, err = readGzip(filepath.Join(dir, n))
		} else {
			b, err = os.ReadFile(filepath.Join(dir, n))
		}
		if err != nil || len(b) < 2 || len(b) < 2+int(binary.BigEndian.Uint16(b)) {
			break
		}
		out = append(b[2+int(binary.BigEndian.Uint16(b)):], out...)
	}
	return out[max(0, len(out)-most):]
}
