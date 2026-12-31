package history

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"
)

const (
	tierFine = iota
	tierMinute
	tierHour
	tiers
)

var tierNames = [tiers]string{"fine.ring", "minute.ring", "hour.ring"}

// Options fix the size. Rows are kept for as long as the size allows.
type Options struct {
	Dir      string
	Interval time.Duration // distance of the fine values
	Keep     time.Duration // of the values for each hour
	MaxBytes int64
}

// segment is the time between two starts of the machine.
type segment struct {
	ID     uint32        `json:"id"`
	Boot   string        `json:"boot"`
	Offset int64         `json:"offset"` // time of day = clock + offset, in milliseconds
	First  [tiers]uint64 `json:"first"`  // first row in each ring
}

// slot is a place for one series in every row.
type slot struct {
	Name  string        `json:"name"`
	First [tiers]uint64 `json:"first"` // older rows belong to a former owner of the place
	Seen  int64         `json:"seen"`
}

type meta struct {
	Began    int64     `json:"began"` // when the first value was stored
	Segments []segment `json:"segments"`
	Slots    []slot    `json:"slots"`
}

// Store is the history. One goroutine adds; any number may read.
type Store struct {
	o    Options
	mu   sync.RWMutex
	r    [tiers]*ring
	m    meta
	cur  *segment
	part [tiers]bucket // unfinished minute and hour
	step [tiers]int64  // milliseconds

	metaDirty bool
	synced    int64
}

// bucket joins rows of a finer ring.
type bucket struct {
	key int64 // number of the interval, on the clock of the segment
	sum [Slots]float64
	n   [Slots]int32
	min [Slots]float32
	max [Slots]float32
	any bool
}

func (b *bucket) add(c *[Slots]cell) {
	for i, v := range c {
		if v.avg != v.avg {
			continue
		}
		if b.n[i] == 0 || v.min < b.min[i] {
			b.min[i] = v.min
		}
		if b.n[i] == 0 || v.max > b.max[i] {
			b.max[i] = v.max
		}
		b.sum[i] += float64(v.avg)
		b.n[i]++
	}
	b.any = true
}

func (b *bucket) cells() (c [Slots]cell) {
	for i := range c {
		c[i] = gap
		if b.n[i] > 0 {
			c[i] = cell{b.min[i], float32(b.sum[i] / float64(b.n[i])), b.max[i]}
		}
	}
	return c
}

// plan divides the permitted space: a day of fine values, weeks of minutes,
// and the rest of the time in hours. Hours have priority, since they are the
// smallest part and the longest memory.
func plan(o Options) (rows [tiers]uint64) {
	hours := uint64(o.Keep / time.Hour)
	fine := uint64(24 * time.Hour / o.Interval)
	left := o.MaxBytes - int64(hours)*rowSize(false)
	fine = min(fine, uint64(max(left/3, 0)/rowSize(true)))
	left -= int64(fine) * rowSize(true)
	minutes := min(uint64(35*24*60), uint64(max(left, 0)/rowSize(false)))
	return [tiers]uint64{max(fine, 720), max(minutes, 1440), max(hours, 168)}
}

// Open opens or creates the history.
func Open(o Options) (*Store, error) {
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return nil, err
	}
	s := &Store{o: o, step: [tiers]int64{o.Interval.Milliseconds(), 60_000, 3_600_000}}
	b, err := os.ReadFile(s.metaPath())
	if err == nil {
		err = json.Unmarshal(b, &s.m)
	}
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			// Rows without their segments have no time. They are put aside.
			for _, n := range tierNames {
				_ = os.Rename(filepath.Join(o.Dir, n), filepath.Join(o.Dir, n+".damaged"))
			}
		}
		s.m = meta{}
	}
	rows := plan(o)
	for i := range s.r {
		if s.r[i], err = openRing(filepath.Join(o.Dir, tierNames[i]), i == tierFine, rows[i]); err != nil {
			s.Close()
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) metaPath() string { return filepath.Join(s.o.Dir, "segments.json") }

func (s *Store) saveMeta() error {
	b, err := json.Marshal(s.m)
	if err != nil {
		return err
	}
	tmp := s.metaPath() + ".new"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.metaPath()); err != nil {
		return err
	}
	syncDir(s.o.Dir)
	s.metaDirty = false
	return nil
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var err error
	if s.cur != nil {
		err = s.saveMeta()
	}
	for _, r := range s.r {
		if r != nil {
			err = errors.Join(err, r.sync(), r.f.Close())
		}
	}
	return err
}

// Resize adopts new limits while running.
func (s *Store) Resize(interval, keep time.Duration, maxBytes int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.o.Interval, s.o.Keep, s.o.MaxBytes = interval, keep, maxBytes
	s.step[tierFine] = interval.Milliseconds()
	rows := plan(s.o)
	for i, r := range s.r {
		if r.rows != rows[i] {
			if err := r.resize(rows[i]); err != nil {
				return err
			}
		}
	}
	return nil
}

// begin finds the segment of this start of the machine, or opens a new one.
func (s *Store) begin(boot string, offset, at int64) error {
	if n := len(s.m.Segments); n > 0 && s.m.Segments[n-1].Boot == boot {
		s.cur = &s.m.Segments[n-1]
		s.resume()
		return nil
	}
	g := segment{ID: 1, Boot: boot, Offset: offset}
	if n := len(s.m.Segments); n > 0 {
		g.ID = s.m.Segments[n-1].ID + 1
	}
	for i, r := range s.r {
		g.First[i] = r.next
	}
	// Segments whose rows have all been overwritten are forgotten.
	s.m.Segments = slices.DeleteFunc(s.m.Segments, func(o segment) bool {
		return s.end(o.ID, tierHour) <= s.r[tierHour].first() && s.end(o.ID, tierMinute) <= s.r[tierMinute].first() && s.end(o.ID, tierFine) <= s.r[tierFine].first() &&
			s.r[tierHour].first() > 1
	})
	s.m.Segments = append(s.m.Segments, g)
	s.cur = &s.m.Segments[len(s.m.Segments)-1]
	if s.m.Began == 0 {
		s.m.Began = at
	}
	return s.saveMeta()
}

// end is the first row after a segment.
func (s *Store) end(id uint32, tier int) uint64 {
	for _, g := range s.m.Segments {
		if g.ID == id+1 {
			return g.First[tier]
		}
	}
	return s.r[tier].next
}

// resume rebuilds the unfinished minute and hour from the finer rings, so
// that a restart of NOVA loses nothing.
func (s *Store) resume() {
	for t := tierMinute; t < tiers; t++ {
		after := int64(-1)
		if last := s.r[t].next - 1; last >= s.cur.First[t] && last > 0 {
			var w row
			if _, err := s.r[t].readRow(last, &w); err == nil && w.seg == s.cur.ID {
				after = w.clock / s.step[t]
			}
		}
		fine := s.r[t-1]
		from := s.cur.First[t-1]
		if n := uint64(2 * s.step[t] / max(s.step[t-1], 1000)); fine.next > n {
			from = max(from, fine.next-n)
		}
		_ = fine.scan(from, fine.next, func(w *row) bool {
			if k := w.clock / s.step[t]; w.seg == s.cur.ID && k > after {
				_ = s.join(t, k, &w.cells)
			}
			return true
		})
	}
}

// join adds cells to an unfinished interval and stores it when the next one
// begins.
func (s *Store) join(t int, key int64, c *[Slots]cell) error {
	b := &s.part[t]
	var err error
	if b.any && b.key != key {
		err = s.finish(t)
	}
	b.key = key
	b.add(c)
	return err
}

func (s *Store) finish(t int) error {
	b := &s.part[t]
	if !b.any {
		return nil
	}
	w := row{seg: s.cur.ID, clock: b.key * s.step[t], cells: b.cells()}
	key := b.key
	*b = bucket{}
	if err := s.r[t].append(&w); err != nil {
		return err
	}
	if t+1 < tiers {
		return s.join(t+1, key*s.step[t]/s.step[t+1], &w.cells)
	}
	return nil
}

// Value is one measurement with the extremes since the last call of Add.
type Value struct {
	Name          string
	Min, Avg, Max float64
}

// Add stores the values of one moment. boot names the start of the machine,
// clock is the time since then, and at the time of day.
func (s *Store) Add(boot string, clock time.Duration, at time.Time, values []Value) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ms := clock.Milliseconds()
	offset := at.UnixMilli() - ms
	if s.cur == nil || s.cur.Boot != boot {
		if s.cur != nil { // only in tests: a machine that starts again
			_ = errors.Join(s.finish(tierMinute), s.finish(tierHour))
		}
		if err := s.begin(boot, offset, at.UnixMilli()); err != nil {
			return err
		}
	}
	// The clock was corrected: everything measured since the start of the
	// machine moves with it.
	if d := offset - s.cur.Offset; d > 1000 || d < -1000 {
		if len(s.m.Segments) == 1 {
			s.m.Began += d
		}
		s.cur.Offset = offset
		s.metaDirty = true
	}
	w := row{seg: s.cur.ID, clock: ms}
	for i := range w.cells {
		w.cells[i] = gap
	}
	wide := w.cells
	for _, v := range values {
		i := s.slot(v.Name, at.UnixMilli())
		if i < 0 || v.Avg != v.Avg {
			continue
		}
		w.cells[i] = cell{nan32, float32(v.Avg), nan32}
		wide[i] = cell{float32(v.Min), float32(v.Avg), float32(v.Max)}
	}
	err := s.r[tierFine].append(&w)
	err = errors.Join(err, s.join(tierMinute, ms/s.step[tierMinute], &wide))
	if s.metaDirty {
		err = errors.Join(err, s.saveMeta())
	}
	// Once in ten minutes everything reaches the disk for certain. In between
	// the kernel writes when it suits, which spares slow disks.
	if ms-s.synced > 600_000 || ms < s.synced {
		s.synced = ms
		for _, r := range s.r {
			err = errors.Join(err, r.sync())
		}
	}
	return err
}

// slot returns the place of a series. New series take a free place, or the
// place of the one that has been silent for the longest time.
func (s *Store) slot(name string, now int64) int {
	for i := range s.m.Slots {
		if s.m.Slots[i].Name == name {
			if now-s.m.Slots[i].Seen > 86_400_000 {
				s.m.Slots[i].Seen, s.metaDirty = now, true
			}
			return i
		}
	}
	i := len(s.m.Slots)
	if i >= Slots {
		i = -1
		for n, o := range s.m.Slots {
			if now-o.Seen > 3*86_400_000 && (i < 0 || o.Seen < s.m.Slots[i].Seen) {
				i = n
			}
		}
		if i < 0 {
			return -1
		}
	} else {
		s.m.Slots = append(s.m.Slots, slot{})
	}
	n := slot{Name: name, Seen: now}
	for t, r := range s.r {
		n.First[t] = r.next
	}
	s.m.Slots[i] = n
	s.metaDirty = true
	return i
}

// Names lists the stored series.
func (s *Store) Names() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, len(s.m.Slots))
	for i, o := range s.m.Slots {
		out[i] = o.Name
	}
	return out
}

// Began is the time of the first stored value, or zero.
func (s *Store) Began() time.Time {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.m.Began == 0 {
		return time.Time{}
	}
	return time.UnixMilli(s.m.Began)
}

// Size returns the bytes in use and the upper limit of the files.
func (s *Store) Size() (used, limit int64) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, r := range s.r {
		limit += headSize + int64(r.rows)*r.size()
		if st, err := r.f.Stat(); err == nil {
			used += st.Size()
		}
	}
	return used, limit
}

// Point is one interval. A missing interval is not in the list at all.
type Point struct {
	At            int64 // milliseconds since 1970, the beginning of the interval
	Min, Avg, Max float64
}

// Series is the answer to one question.
type Series struct {
	Step   time.Duration      // distance of two points without a gap
	Points map[string][]Point // sorted by time
}

// Query returns at most about points intervals for each name.
func (s *Store) Query(names []string, from, to time.Time, points int) (Series, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	a, b := from.UnixMilli(), to.UnixMilli()
	out := Series{Points: map[string][]Point{}}
	points = max(points, 1)
	tier := s.choose(a, b, points)
	step := s.step[tier]
	if n := (b - a) / step; n > int64(points) {
		step *= (n + int64(points) - 1) / int64(points)
	}
	out.Step = time.Duration(step) * time.Millisecond
	type want struct {
		name  string
		slot  int
		first uint64
	}
	var ws []want
	for _, n := range names {
		out.Points[n] = []Point{}
		for i, o := range s.m.Slots {
			if o.Name == n {
				ws = append(ws, want{n, i, o.First[tier]})
			}
		}
	}
	type sum struct {
		p Point
		n float64
	}
	acc := make([]map[int64]*sum, len(ws))
	for i := range acc {
		acc[i] = map[int64]*sum{}
	}
	take := func(at int64, seq uint64, c *[Slots]cell) {
		if at < a || at >= b {
			return
		}
		key := at / step
		for i, w := range ws {
			v := c[w.slot]
			if seq < w.first || v.avg != v.avg {
				continue
			}
			x := acc[i][key]
			if x == nil {
				acc[i][key] = &sum{Point{key * step, float64(v.min), float64(v.avg), float64(v.max)}, 1}
				continue
			}
			x.p.Min, x.p.Max = math.Min(x.p.Min, float64(v.min)), math.Max(x.p.Max, float64(v.max))
			x.p.Avg += float64(v.avg)
			x.n++
		}
	}
	r := s.r[tier]
	for _, g := range s.m.Segments {
		lo, hi := max(g.First[tier], r.first()), s.end(g.ID, tier)
		if lo >= hi {
			continue
		}
		lo = s.find(r, g, lo, hi, a-g.Offset)
		err := r.scan(lo, hi, func(w *row) bool {
			if w.seg != g.ID {
				return true
			}
			if w.clock+g.Offset >= b {
				return false
			}
			take(w.clock+g.Offset, w.seq, &w.cells)
			return true
		})
		if err != nil {
			return out, err
		}
	}
	// The interval that is not finished yet belongs to the picture as well.
	if tier > tierFine && s.cur != nil {
		for t := tier; t > tierFine; t-- {
			if p := &s.part[t]; p.any {
				c := p.cells()
				take(p.key*s.step[t]+s.cur.Offset, math.MaxUint64, &c)
			}
		}
	}
	for i, w := range ws {
		l := make([]Point, 0, len(acc[i]))
		for _, x := range acc[i] {
			x.p.Avg /= x.n
			l = append(l, x.p)
		}
		sort.Slice(l, func(i, j int) bool { return l[i].At < l[j].At })
		out.Points[w.name] = l
	}
	return out, nil
}

// choose takes the coarsest ring that still gives enough points, or a coarser
// one if the finer one no longer reaches back far enough.
func (s *Store) choose(a, b int64, points int) int {
	for t := tierFine; t < tierHour; t++ {
		if (b-a)/s.step[t+1] >= int64(points) {
			continue // the coarser one is fine enough
		}
		if old, ok := s.oldest(t); ok && (old <= a+s.step[t] || s.reaches(t, old)) {
			return t
		}
	}
	return tierHour
}

func (s *Store) oldest(t int) (int64, bool) {
	r := s.r[t]
	var at int64
	found := false
	_ = r.scan(r.first(), r.first()+4, func(w *row) bool {
		for _, g := range s.m.Segments {
			if g.ID == w.seg {
				at, found = w.clock+g.Offset, true
			}
		}
		return !found
	})
	return at, found
}

// reaches tells whether no coarser ring knows more of the past.
func (s *Store) reaches(t int, old int64) bool {
	for u := t + 1; u < tiers; u++ {
		if o, ok := s.oldest(u); ok && o < old-s.step[u] {
			return false
		}
	}
	return true
}

// find is a search by halves inside one segment, where the clock only rises.
func (s *Store) find(r *ring, g segment, lo, hi uint64, clock int64) uint64 {
	var w row
	for lo < hi {
		mid := lo + (hi-lo)/2
		i := mid
		for i < hi { // damaged rows are skipped
			if _, err := r.readRow(i, &w); err == nil && w.seg == g.ID {
				break
			}
			i++
		}
		if i == hi || w.clock >= clock {
			hi = mid
		} else {
			lo = i + 1
		}
	}
	return lo
}
