package lite

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	sqlite3 "modernc.org/sqlite/lib"
)

// A table is a tree of pages. If a page in the upper part is lost, SQLite does
// not find the pages below it, although all their rows are undamaged. They are
// looked for one by one here. Nobody can tell to which table they belong, so
// they go into a table of their own, like SQLite's own tool does it.

const (
	orphanTable = "lost_and_found"
	treeInner   = 5
	treeLeaf    = 13
	indexInner  = 2
	indexLeaf   = 10
	columnsMax  = 1900
)

type pages struct {
	r       *rescuer
	read    *stmt
	size    int // of a page
	usable  int
	count   uint32
	enc     uint8
	reached []uint64 // one bit for each page
}

func (p *pages) mark(n uint32) (first bool) {
	if n == 0 || n > p.count {
		return false
	}
	bit := uint64(1) << (n % 64)
	first = p.reached[n/64]&bit == 0
	p.reached[n/64] |= bit
	return first
}

func (p *pages) has(n uint32) bool { return p.reached[n/64]&(1<<(n%64)) != 0 }

// page returns the bytes of a page, or nil if it cannot be read.
func (p *pages) page(n uint32) ([]byte, error) {
	if n == 0 || n > p.count {
		return nil, nil
	}
	defer p.read.reset()
	if err := p.read.int(0, int64(n)); err != nil {
		return nil, err
	}
	row, err := p.read.step()
	if err != nil && (p.r.ctx.Err() != nil || !broken(err)) {
		return nil, err
	}
	if err != nil || !row {
		return nil, nil
	}
	b := append([]byte{}, p.read.bytes(0)...)
	if len(b) != p.size {
		return nil, nil
	}
	return b, nil
}

// cells returns the beginnings of the cells of a page, or false if this is
// none of the kinds of a tree.
func (p *pages) cells(n uint32, b []byte) (kind byte, l []int, ok bool) {
	at := 0
	if n == 1 {
		at = 100
	}
	kind = b[at]
	head := 8
	switch kind {
	case treeInner, indexInner:
		head = 12
	case treeLeaf, indexLeaf:
	default:
		return 0, nil, false
	}
	count := int(binary.BigEndian.Uint16(b[at+3:]))
	first := at + head + 2*count
	if first > p.usable {
		return 0, nil, false
	}
	for i := range count {
		c := int(binary.BigEndian.Uint16(b[at+head+2*i:]))
		if c < first || c+4 > p.usable {
			return 0, nil, false
		}
		l = append(l, c)
	}
	return kind, l, true
}

// follow marks everything that hangs on a page.
func (p *pages) follow(root uint32) error {
	todo := []uint32{root}
	for len(todo) > 0 {
		n := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if !p.mark(n) {
			continue
		}
		b, err := p.page(n)
		if err != nil {
			return err
		}
		if b == nil {
			continue
		}
		kind, l, ok := p.cells(n, b)
		if !ok || kind == treeLeaf || kind == indexLeaf {
			continue
		}
		for _, c := range l {
			todo = append(todo, binary.BigEndian.Uint32(b[c:]))
		}
		at := 8
		if n == 1 {
			at += 100
		}
		todo = append(todo, binary.BigEndian.Uint32(b[at:]))
	}
	return nil
}

// unused marks the pages that were given back: they hold rows that were deleted.
func (p *pages) unused() error {
	first, err := p.page(1)
	if err != nil || first == nil {
		return err
	}
	for n := binary.BigEndian.Uint32(first[32:]); p.mark(n); {
		b, err := p.page(n)
		if err != nil {
			return err
		}
		if b == nil {
			return nil
		}
		count := min(int(binary.BigEndian.Uint32(b[4:])&math.MaxInt32), p.usable/4-2)
		for i := range count {
			p.mark(binary.BigEndian.Uint32(b[8+4*i:]))
		}
		n = binary.BigEndian.Uint32(b)
	}
	return nil
}

// orphans copies the rows of all pages that belong to nothing any more.
func (r *rescuer) orphans(roots []uint32, columns int) error {
	var size, count int64
	var head [2]string
	for i, q := range []string{"PRAGMA page_size", "PRAGMA page_count"} {
		v, err := r.from.one(q)
		if err != nil {
			return nil //nolint:nilerr // without this nothing can be found
		}
		head[i] = v
	}
	size, _ = strconv.ParseInt(head[0], 10, 64)
	count, _ = strconv.ParseInt(head[1], 10, 64)
	count = min(count, r.size/max(size, 1), math.MaxUint32-1)
	if count < 1 {
		return nil
	}
	read, _, err := r.from.prepare("SELECT data FROM sqlite_dbpage WHERE pgno = ?")
	if err != nil {
		return err
	}
	defer read.close()
	p := &pages{r: r, read: read, size: int(size), usable: int(size), count: uint32(count), enc: sqlite3.SQLITE_UTF8, reached: make([]uint64, count/64+1)}
	first, err := p.page(1)
	if err != nil || first == nil {
		return err
	}
	p.usable -= int(first[20])
	if e := first[59]; e == sqlite3.SQLITE_UTF16LE || e == sqlite3.SQLITE_UTF16BE {
		p.enc = e
	}
	if err := p.unused(); err != nil {
		return err
	}
	for _, n := range append(roots, 1) {
		if err := p.follow(n); err != nil {
			return err
		}
	}
	var in *stmt
	table, rows, lost := orphanTable, int64(0), int64(0)
	columns = min(max(columns, 1), columnsMax)
	for n := uint32(1); n <= p.count; n++ {
		if p.has(n) {
			continue
		}
		b, err := p.page(n)
		if err != nil {
			return err
		}
		if b == nil || b[0] != treeLeaf {
			continue
		}
		_, cells, ok := p.cells(n, b)
		if !ok {
			continue
		}
		if in == nil {
			if table, err = r.orphanTable(columns); err != nil {
				return err
			}
			if in, _, err = r.to.prepare("INSERT INTO " + Quote(table) + " VALUES (?, ?" + strings.Repeat(", ?", columns) + ")"); err != nil {
				return err
			}
			defer in.close()
		}
		for _, c := range cells {
			id, record, err := p.record(b, c)
			if err != nil {
				return err
			}
			if record == nil || !p.fits(record) {
				lost++
				continue
			}
			if err := errors.Join(in.int(0, int64(n)), in.int(1, id), p.bind(in, record, columns)); err != nil {
				return err
			}
			if _, err := in.step(); err != nil {
				return err
			}
			in.reset()
			rows++
		}
	}
	if in != nil {
		r.out.Tables = append(r.out.Tables, RescuedTable{Name: table, Rows: rows, Lost: lost})
	}
	return nil
}

func (r *rescuer) orphanTable(columns int) (name string, err error) {
	l := make([]string, columns)
	for i := range l {
		l[i] = fmt.Sprintf("c%d", i)
	}
	for i := 0; ; i++ {
		name = orphanTable
		if i > 0 {
			name += strconv.Itoa(i)
		}
		used, err := r.to.one("SELECT count(*) FROM sqlite_schema WHERE name = ? COLLATE NOCASE", name)
		if err != nil {
			return "", err
		}
		if used == "0" {
			return name, r.to.exec("CREATE TABLE " + Quote(name) + "(page INTEGER, id INTEGER, " + strings.Join(l, ", ") + ")")
		}
	}
}

// varint reads a number of SQLite and returns its length, 0 if it is cut off.
func varint(b []byte) (v uint64, n int) {
	for i := 0; i < 9 && i < len(b); i++ {
		if i == 8 {
			return v<<8 | uint64(b[i]), 9
		}
		v = v<<7 | uint64(b[i]&0x7f)
		if b[i] < 0x80 {
			return v, i + 1
		}
	}
	return 0, 0
}

// record returns the content of a row, which can go on in further pages. It is
// nil if some of it is missing.
func (p *pages) record(b []byte, at int) (id int64, out []byte, err error) {
	size, n := varint(b[at:p.usable])
	if n == 0 || size == 0 || size > valueMax {
		return 0, nil, nil
	}
	at += n
	v, n := varint(b[at:p.usable])
	if n == 0 {
		return 0, nil, nil
	}
	at += n
	total, here := int(size), int(size)
	if total > p.usable-35 {
		least := (p.usable-12)*32/255 - 23
		if here = least + (total-least)%(p.usable-4); here > p.usable-35 {
			here = least
		}
	}
	if at+here > p.usable || here < total && at+here+4 > p.usable {
		return 0, nil, nil
	}
	out = append([]byte{}, b[at:at+here]...)
	if here == total {
		return int64(v), out, nil
	}
	for next := binary.BigEndian.Uint32(b[at+here:]); len(out) < total; {
		o, err := p.page(next)
		if err != nil || o == nil || p.has(next) {
			return 0, nil, err
		}
		out = append(out, o[4:4+min(p.usable-4, total-len(out))]...)
		next = binary.BigEndian.Uint32(o)
	}
	return int64(v), out, nil
}

// serial tells how many bytes a value of this kind has.
func serial(t uint64) int {
	switch {
	case t < 5:
		return int(t)
	case t == 5:
		return 6
	case t < 8:
		return 8
	case t < 12:
		return 0
	}
	return int((t - 12) / 2)
}

// fits tells whether the kinds at the beginning of a record match its length.
func (p *pages) fits(b []byte) bool {
	head, at := varint(b)
	if at == 0 || head > uint64(len(b)) {
		return false
	}
	sum := int(head)
	for at < int(head) {
		t, n := varint(b[at:head])
		if n == 0 || t == 10 || t == 11 || t > 2*valueMax+13 {
			return false
		}
		at += n
		if sum += serial(t); sum > len(b) {
			return false
		}
	}
	return at == int(head) && sum == len(b)
}

func (p *pages) bind(in *stmt, b []byte, columns int) error {
	head, at := varint(b)
	data := b[head:]
	for i := range columns {
		if at >= int(head) {
			if err := in.null(i + 2); err != nil {
				return err
			}
			continue
		}
		t, n := varint(b[at:head])
		at += n
		v := data[:serial(t)]
		data = data[len(v):]
		var err error
		switch {
		case t == 0:
			err = in.null(i + 2)
		case t < 7:
			x := int64(int8(v[0]))
			for _, c := range v[1:] {
				x = x<<8 | int64(c)
			}
			err = in.int(i+2, x)
		case t == 7:
			err = in.real(i+2, math.Float64frombits(binary.BigEndian.Uint64(v)))
		case t < 10:
			err = in.int(i+2, int64(t-8))
		case t%2 == 0:
			err = in.blob(i+2, v)
		default:
			var m uintptr
			if m, err = in.c.put(string(v)); err == nil {
				err = in.check(sqlite3.Xsqlite3_bind_text64(in.c.tls, in.p, int32(i+3), m, sqlite3.Tsqlite3_uint64(len(v)), sqlite3.SQLITE_TRANSIENT, p.enc))
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}
