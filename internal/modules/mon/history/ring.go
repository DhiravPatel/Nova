// Package history keeps measurements in files of a fixed upper size
// (decision D11). There is one ring of rows for each resolution. A row holds
// all values of one moment, so that writing costs a single small write.
//
// Rows are ordered by a clock that never jumps: every start of the machine is
// a segment, and a row only knows the time since that start. The hour of the
// day is added when reading. If the clock of the server is corrected, one
// number of the segment changes and all its rows move with it.
//
// Every row carries a checksum. After a power cut a damaged row is simply a
// gap.
package history

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"os"
	"path/filepath"
)

const (
	// Slots is the number of series; the format depends on it.
	Slots = 48

	headSize = 64
	rowHead  = 24 // sequence, segment, reserved, clock
	magic    = "NOVAHST1"
)

var (
	castagnoli = crc32.MakeTable(crc32.Castagnoli)
	order      = binary.LittleEndian
	errDamaged = errors.New("history: damaged row")
)

// cell is one value in a row: fine rows keep the average only.
type cell struct{ min, avg, max float32 }

var gap = cell{nan32, nan32, nan32}
var nan32 = float32(math.NaN())

type row struct {
	seq   uint64 // begins with 1
	seg   uint32
	clock int64 // milliseconds since the start of the machine
	cells [Slots]cell
}

type ring struct {
	f       *os.File
	path    string
	fine    bool
	rows    uint64 // capacity
	next    uint64 // sequence of the next row
	unsaved int
	buf     []byte
}

func rowSize(fine bool) int64 {
	if fine {
		return rowHead + Slots*4 + 8
	}
	return rowHead + Slots*12 + 8
}

func (r *ring) size() int64 { return rowSize(r.fine) }

// openRing opens a ring or creates it. A different capacity is adopted by
// copying the newest rows; a file that is no ring is put aside.
func openRing(path string, fine bool, rows uint64) (*ring, error) {
	r := &ring{path: path, fine: fine, rows: rows, next: 1}
	r.buf = make([]byte, r.size())
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	r.f = f
	have, next, err := r.readHead()
	switch {
	case errors.Is(err, io.EOF):
		return r, r.writeHead()
	case err != nil:
		f.Close()
		if err := os.Rename(path, path+".damaged"); err != nil {
			return nil, err
		}
		return openRing(path, fine, rows)
	}
	r.rows, r.next = have, next
	r.recover()
	if have != rows {
		if err := r.resize(rows); err != nil {
			r.f.Close()
			return nil, err
		}
	}
	return r, nil
}

// The head is written twice, one after the other, so that one copy survives.
func (r *ring) writeHead() error {
	var b [headSize]byte
	for i := 0; i < headSize; i += headSize / 2 {
		h := b[i : i+headSize/2]
		copy(h, magic)
		order.PutUint32(h[8:], uint32(r.size()))
		order.PutUint64(h[12:], r.rows)
		order.PutUint64(h[20:], r.next)
		order.PutUint32(h[28:], crc32.Checksum(h[:28], castagnoli))
		if _, err := r.f.WriteAt(h, int64(i)); err != nil {
			return err
		}
	}
	r.unsaved = 0
	return nil
}

func (r *ring) readHead() (rows, next uint64, err error) {
	var b [headSize]byte
	n, _ := r.f.ReadAt(b[:], 0) // what is missing shows in n
	if n == 0 {
		return 0, 0, io.EOF
	}
	if n < headSize {
		return 0, 0, errDamaged
	}
	for i := 0; i < headSize; i += headSize / 2 {
		h := b[i : i+headSize/2]
		if string(h[:8]) != magic || order.Uint32(h[28:]) != crc32.Checksum(h[:28], castagnoli) || order.Uint32(h[8:]) != uint32(r.size()) || order.Uint64(h[12:]) == 0 {
			continue
		}
		rows = order.Uint64(h[12:])
		next = max(next, order.Uint64(h[20:]))
	}
	if rows == 0 {
		return 0, 0, errDamaged
	}
	return rows, next, nil
}

// recover finds rows that were written after the last head.
func (r *ring) recover() {
	const reach = 256 // the head is written far more often
	last := r.next
	for s := r.next; s < r.next+reach; s++ {
		if _, err := r.readRow(s, nil); err == nil {
			last = s + 1
		}
	}
	r.next = last
}

func (r *ring) offset(seq uint64) int64 { return headSize + int64((seq-1)%r.rows)*r.size() }

// first is the oldest row that can still exist.
func (r *ring) first() uint64 {
	if r.next > r.rows {
		return r.next - r.rows
	}
	return 1
}

func (r *ring) encode(w *row, b []byte) {
	order.PutUint64(b, w.seq)
	order.PutUint32(b[8:], w.seg)
	order.PutUint32(b[12:], 0)
	order.PutUint64(b[16:], uint64(w.clock))
	p := b[rowHead:]
	for i, c := range w.cells {
		if r.fine {
			order.PutUint32(p[i*4:], math.Float32bits(c.avg))
			continue
		}
		order.PutUint32(p[i*12:], math.Float32bits(c.min))
		order.PutUint32(p[i*12+4:], math.Float32bits(c.avg))
		order.PutUint32(p[i*12+8:], math.Float32bits(c.max))
	}
	n := len(b) - 8
	order.PutUint32(b[n+4:], 0)
	order.PutUint32(b[n:], crc32.Checksum(b[:n], castagnoli))
}

func (r *ring) decode(b []byte, seq uint64, w *row) error {
	n := len(b) - 8
	if order.Uint64(b) != seq || order.Uint32(b[n:]) != crc32.Checksum(b[:n], castagnoli) {
		return errDamaged
	}
	if w == nil {
		return nil
	}
	w.seq, w.seg, w.clock = seq, order.Uint32(b[8:]), int64(order.Uint64(b[16:]))
	p := b[rowHead:]
	for i := range w.cells {
		if r.fine {
			v := math.Float32frombits(order.Uint32(p[i*4:]))
			w.cells[i] = cell{v, v, v}
			continue
		}
		w.cells[i] = cell{math.Float32frombits(order.Uint32(p[i*12:])), math.Float32frombits(order.Uint32(p[i*12+4:])), math.Float32frombits(order.Uint32(p[i*12+8:]))}
	}
	return nil
}

func (r *ring) readRow(seq uint64, w *row) (*row, error) {
	b := make([]byte, r.size())
	if _, err := r.f.ReadAt(b, r.offset(seq)); err != nil {
		return nil, err
	}
	return w, r.decode(b, seq, w)
}

func (r *ring) append(w *row) error {
	w.seq = r.next
	r.encode(w, r.buf)
	if _, err := r.f.WriteAt(r.buf, r.offset(w.seq)); err != nil {
		return err
	}
	r.next++
	if r.unsaved++; r.unsaved >= 32 {
		return r.writeHead()
	}
	return nil
}

// scan reads rows in order, many at a time. Damaged ones are left out.
func (r *ring) scan(from, to uint64, fn func(*row) bool) error {
	from, to = max(from, r.first()), min(to, r.next)
	const batch = 128
	size := r.size()
	b := make([]byte, batch*size)
	var w row
	for from < to {
		n := min(to-from, batch, r.rows-(from-1)%r.rows)
		m, err := r.f.ReadAt(b[:int64(n)*size], r.offset(from))
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		for i := int64(0); i < int64(n); i++ {
			if (i+1)*size > int64(m) || r.decode(b[i*size:(i+1)*size], from+uint64(i), &w) != nil {
				continue
			}
			if !fn(&w) {
				return nil
			}
		}
		from += n
	}
	return nil
}

func (r *ring) resize(rows uint64) error {
	tmp := r.path + ".new"
	_ = os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	n := &ring{f: f, path: r.path, fine: r.fine, rows: rows, next: r.next, buf: r.buf}
	from := r.first()
	if r.next > rows {
		from = max(from, r.next-rows)
	}
	err = r.scan(from, r.next, func(w *row) bool {
		n.encode(w, n.buf)
		_, err = f.WriteAt(n.buf, n.offset(w.seq))
		return err == nil
	})
	if err = errors.Join(err, n.writeHead(), f.Sync()); err == nil {
		err = os.Rename(tmp, r.path)
	}
	if err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("history: new size: %w", err)
	}
	syncDir(filepath.Dir(r.path))
	r.f.Close()
	*r = *n
	return nil
}

func (r *ring) sync() error { return errors.Join(r.writeHead(), r.f.Sync()) }

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
}
