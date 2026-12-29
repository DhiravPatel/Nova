package history

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

var t0 = time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)

func open(t testing.TB, dir string) *Store {
	t.Helper()
	s, err := Open(Options{Dir: dir, Interval: 5 * time.Second, Keep: 365 * 24 * time.Hour, MaxBytes: 500 << 20})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func one(v float64) []Value { return []Value{{"cpu", v, v, v}} }

func add(t testing.TB, s *Store, boot string, clock time.Duration, at time.Time, v []Value) {
	t.Helper()
	if err := s.Add(boot, clock, at, v); err != nil {
		t.Fatal(err)
	}
}

func query(t testing.TB, s *Store, from, to time.Time, n int) Series {
	t.Helper()
	r, err := s.Query([]string{"cpu"}, from, to, n)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// A short peak survives in every resolution.
func TestMON02_T01_PeaksSurvive(t *testing.T) {
	s := open(t, t.TempDir())
	for i := range 3 * 720 { // three hours
		v := 10.0
		if i == 1000 {
			v = 97
		}
		add(t, s, "a", time.Duration(i)*5*time.Second, t0.Add(time.Duration(i)*5*time.Second), one(v))
	}
	for _, n := range []int{2000, 180, 3} {
		r := query(t, s, t0, t0.Add(3*time.Hour), n)
		top, avg := 0.0, 0.0
		for _, p := range r.Points["cpu"] {
			top = math.Max(top, p.Max)
			avg = math.Max(avg, p.Avg)
		}
		if math.Abs(top-97) > 0.01 {
			t.Errorf("%d points: the peak is %v", n, top)
		}
		if n == 3 && avg > 11 {
			t.Errorf("average %v is not an average", avg)
		}
		if len(r.Points["cpu"]) > n+1 {
			t.Errorf("%d points instead of %d", len(r.Points["cpu"]), n)
		}
	}
}

// The server was off: nothing is stored and nothing is invented.
func TestMON02_T03_ServerWasOff(t *testing.T) {
	s := open(t, t.TempDir())
	for i := range 120 {
		add(t, s, "a", time.Duration(i)*5*time.Second, t0.Add(time.Duration(i)*5*time.Second), one(1))
	}
	again := t0.Add(time.Hour)
	for i := range 120 {
		add(t, s, "b", time.Duration(i)*5*time.Second, again.Add(time.Duration(i)*5*time.Second), one(2))
	}
	p := query(t, s, t0, t0.Add(2*time.Hour), 2000).Points["cpu"]
	if len(p) != 240 {
		t.Fatalf("%d points", len(p))
	}
	for _, x := range p {
		at := time.UnixMilli(x.At)
		if at.After(t0.Add(10*time.Minute)) && at.Before(again.Add(-5*time.Second)) {
			t.Fatalf("a value at %v, when the server was off", at)
		}
	}
}

// The clock was corrected: rows are sorted by the clock that does not jump
// and move to the right time.
func TestMON02_T04_ClockCorrected(t *testing.T) {
	for _, jump := range []time.Duration{-3 * time.Hour, 3 * time.Hour, 56 * 365 * 24 * time.Hour} {
		s := open(t, t.TempDir())
		wrong := t0.Add(-jump)
		for i := range 200 {
			c := time.Duration(i) * 5 * time.Second
			at := wrong.Add(c)
			if i >= 100 {
				at = t0.Add(c)
			}
			add(t, s, "a", c, at, one(float64(i)))
		}
		p := query(t, s, t0.Add(-time.Second), t0.Add(time.Hour), 2000).Points["cpu"]
		if len(p) != 200 {
			t.Fatalf("jump %v: %d points at the right time", jump, len(p))
		}
		for i, x := range p {
			if int(x.Avg) != i {
				t.Fatalf("jump %v: wrong order at %d", jump, i)
			}
		}
	}
}

// A restart of NOVA continues the unfinished minute and hour.
func TestMON02_RestartKeepsUnfinishedIntervals(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	n := 0
	put := func(k int) {
		for range k {
			c := time.Duration(n) * 5 * time.Second
			add(t, s, "a", c, t0.Add(c), one(float64(n%7)))
			n++
		}
	}
	for range 9 {
		put(173)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		s = open(t, dir)
	}
	put(720 - n%720 + 13) // an hour is complete when the first minute of the next one is
	var rows, sum float64
	_ = s.r[tierHour].scan(1, s.r[tierHour].next, func(w *row) bool { rows++; sum += float64(w.cells[0].avg); return true })
	if want := float64(n / 720); rows != want {
		t.Fatalf("%v hours instead of %v", rows, want)
	}
	if math.Abs(sum/rows-3) > 0.05 {
		t.Fatalf("average of the hours is %v", sum/rows)
	}
}

// A power cut leaves half a row and an old head.
func TestMON02_PowerCut(t *testing.T) {
	dir := t.TempDir()
	s := open(t, dir)
	for i := range 100 {
		c := time.Duration(i) * 5 * time.Second
		add(t, s, "a", c, t0.Add(c), one(5))
	}
	if err := s.saveMeta(); err != nil {
		t.Fatal(err)
	}
	copyDir := t.TempDir()
	for _, n := range append([]string{"segments.json"}, tierNames[:]...) {
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			t.Fatal(err)
		}
		if n == "fine.ring" {
			b = b[:len(b)-50]                                 // the last row is torn
			copy(b[headSize+20*rowSize(true)+30:], "damaged") // and one in the middle
		}
		if err := os.WriteFile(filepath.Join(copyDir, n), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := open(t, copyDir)
	c := 100 * 5 * time.Second
	add(t, r, "a", c, t0.Add(c), one(5))
	if p := query(t, r, t0, t0.Add(time.Hour), 2000).Points["cpu"]; len(p) != 99 {
		t.Fatalf("%d points instead of 99", len(p))
	}
	// Even a file full of nonsense does not prevent the start.
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copyDir, "minute.ring"), []byte("nonsense that is longer than the head of the file, much longer than that"), 0o600); err != nil {
		t.Fatal(err)
	}
	open(t, copyDir)
}

// The files never grow beyond their size, and a year fits.
func TestMON02_T07_FixedSize(t *testing.T) {
	s := open(t, t.TempDir())
	if _, limit := s.Size(); limit > 200<<20 {
		t.Fatalf("a year needs %d MB", limit>>20)
	}
	for _, o := range []Options{{Interval: time.Second, Keep: 3 * 365 * 24 * time.Hour, MaxBytes: 50 << 20}, {Interval: 5 * time.Second, Keep: 365 * 24 * time.Hour, MaxBytes: 50 << 20}} {
		var sum int64
		for i, n := range plan(o) {
			sum += int64(n) * rowSize(i == tierFine)
		}
		if sum > o.MaxBytes {
			t.Errorf("%+v needs %d MB", o, sum>>20)
		}
	}
	dir := t.TempDir()
	r, err := openRing(filepath.Join(dir, "x"), true, 50)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 1234 {
		if err := r.append(&row{seg: 1, clock: int64(i)}); err != nil {
			t.Fatal(err)
		}
	}
	st, _ := r.f.Stat()
	if st.Size() != headSize+50*rowSize(true) {
		t.Fatalf("size %d", st.Size())
	}
	check := func(rows, first, last int) {
		t.Helper()
		n, a, z := 0, int64(-1), int64(0)
		_ = r.scan(0, r.next, func(w *row) bool {
			if a < 0 {
				a = w.clock
			}
			z = w.clock
			n++
			return true
		})
		if n != rows || int(a) != first || int(z) != last {
			t.Fatalf("%d rows from %d to %d", n, a, z)
		}
	}
	check(50, 1184, 1233)
	for _, size := range []uint64{20, 80} {
		if err := r.resize(size); err != nil {
			t.Fatal(err)
		}
		check(20, 1214, 1233)
	}
}

// A place that is given to another series does not show the old values.
func TestMON02_SlotReuse(t *testing.T) {
	s := open(t, t.TempDir())
	var v []Value
	for i := range Slots {
		v = append(v, Value{string(rune('A' + i)), 1, 1, 1})
	}
	add(t, s, "a", 0, t0, v)
	add(t, s, "a", 5*time.Second, t0.Add(5*time.Second), []Value{{"new", 2, 2, 2}})
	if got := len(s.Names()); got != Slots {
		t.Fatal(got)
	}
	late := 4 * 24 * time.Hour
	add(t, s, "a", late, t0.Add(late), append(v[1:], Value{"new", 2, 2, 2}))
	r, err := s.Query([]string{"new"}, t0.Add(-time.Hour), t0.Add(late+time.Hour), 100000)
	if err != nil || len(r.Points["new"]) != 1 {
		t.Fatalf("%v %v", r, err)
	}
}

func BenchmarkAdd(b *testing.B) {
	s := open(b, b.TempDir())
	v := make([]Value, 24)
	for i := range v {
		v[i] = Value{string(rune('A' + i)), 1, 2, 3}
	}
	i := 0
	for b.Loop() {
		c := time.Duration(i) * 5 * time.Second
		add(b, s, "a", c, t0.Add(c), v)
		i++
	}
}

func BenchmarkQueryWeek(b *testing.B) {
	s := open(b, b.TempDir())
	for i := range 30 * 1440 {
		w := row{seg: 1, clock: int64(i) * 60_000}
		if i == 0 {
			add(b, s, "a", 0, t0, one(1))
		}
		if err := s.r[tierMinute].append(&w); err != nil {
			b.Fatal(err)
		}
	}
	for b.Loop() {
		query(b, s, t0, t0.Add(7*24*time.Hour), 400)
	}
}
