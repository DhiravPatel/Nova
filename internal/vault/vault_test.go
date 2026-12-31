package vault

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type mem struct {
	mu   sync.Mutex
	m    map[string][]byte
	fail func(op, name string) error
	gets int
}

func store() *mem { return &mem{m: map[string][]byte{}} }

func (s *mem) check(op, name string) error {
	if s.fail != nil {
		return s.fail(op, name)
	}
	return nil
}

func (s *mem) Put(_ context.Context, name string, b []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check("put", name); err != nil {
		return err
	}
	if len(b) > ObjectMax {
		return errors.New("too large")
	}
	if _, ok := s.m[name]; ok {
		return errors.New("written twice: " + name)
	}
	s.m[name] = bytes.Clone(b)
	return nil
}

func (s *mem) Get(_ context.Context, name string, off, n int64) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gets++
	b, ok := s.m[name]
	if !ok {
		return nil, ErrAbsent
	}
	if n < 0 {
		n = int64(len(b)) - off
	}
	return bytes.Clone(b[off : off+n]), nil
}

func (s *mem) List(_ context.Context, prefix string, each func(Object) error) error {
	s.mu.Lock()
	var l []Object
	for n, b := range s.m {
		if strings.HasPrefix(n, prefix) {
			l = append(l, Object{n, int64(len(b)), time.Now()})
		}
	}
	s.mu.Unlock()
	for _, o := range l {
		if err := each(o); err != nil {
			return err
		}
	}
	return nil
}

func (s *mem) Delete(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.check("delete", name); err != nil {
		return err
	}
	delete(s.m, name)
	return nil
}

func (s *mem) count(prefix string) (n, size int) {
	for k, b := range s.m {
		if strings.HasPrefix(k, prefix) {
			n, size = n+1, size+len(b)
		}
	}
	return n, size
}

func noise(seed uint64, n int) []byte {
	r := rand.New(rand.NewPCG(seed, 1))
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

func must[T any](v T, err error) func(testing.TB) T {
	return func(t testing.TB) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

func keys(t testing.TB) *Keys { return must(NewKeys())(t) }

type tree map[Path][]byte

func (x tree) save(t testing.TB, k *Keys, targets ...*Target) Copy {
	t.Helper()
	w := must(k.Write(t.Context(), targets...))(t)
	l := w.List()
	names := []Path{}
	for n := range x {
		names = append(names, n)
	}
	slices.SortFunc(names, func(a, b Path) int {
		if a.Before(b) {
			return -1
		}
		return 1
	})
	p := Part{Kind: "folder", Name: "x"}
	for _, n := range names {
		f := File{Path: n, Kind: "file", Mode: 0o644}
		if x[n] == nil {
			f.Kind = "folder"
		} else {
			var err error
			if f.Pieces, f.Size, err = w.Content(bytes.NewReader(x[n])); err != nil {
				t.Fatal(err)
			}
			p.Files, p.Bytes = p.Files+1, p.Bytes+f.Size
		}
		if err := l.Add(f); err != nil {
			t.Fatal(err)
		}
	}
	p.List = must(l.End())(t)
	c := Copy{ID: NewCopyID(time.Now()), At: time.Now(), Parts: []Part{p}}
	c.Raw, c.New = w.Counts()
	if err := w.Finish(c); err != nil {
		t.Fatal(err)
	}
	return c
}

func (x tree) compare(t testing.TB, r *Reader, id string) {
	t.Helper()
	c := must(r.Copy(t.Context(), id))(t)
	n := 0
	err := r.Walk(t.Context(), c.Parts[0].List, "", func(f File) (bool, error) {
		n++
		want, ok := x[f.Path]
		if !ok {
			return false, fmt.Errorf("%q should not be there", f.Path)
		}
		if f.Kind == "folder" {
			return true, nil
		}
		var b bytes.Buffer
		if err := r.File(t.Context(), f, &b); err != nil {
			return false, fmt.Errorf("%s: %w", f.Path, err)
		}
		if !bytes.Equal(b.Bytes(), want) {
			return false, fmt.Errorf("%s is different", f.Path)
		}
		return true, nil
	})
	if err != nil || n != len(x) {
		t.Fatalf("%d of %d: %v", n, len(x), err)
	}
}

func TestSCRWords(t *testing.T) {
	for range 200 {
		s := NewSecret()
		w := s.Words()
		back, err := ParseWords(" " + strings.ToUpper(strings.Join(w, ",\n")))
		if err != nil || back != s {
			t.Fatal(w, err)
		}
		for i, x := range w {
			w[i] = x[:min(4, len(x))]
		}
		if back, err = ParseWords(strings.Join(w, " ")); err != nil || back != s {
			t.Fatal("shortened", w, err)
		}
	}
	// A vector of the standard: the same list and the same checksum.
	want := "legal winner thank year wave sausage worth useful legal winner thank yellow"
	var s Secret
	for i := range s.Entropy {
		s.Entropy[i] = 0x7f
	}
	if got := strings.Join(s.Words(), " "); got != want {
		t.Fatal(got)
	}
	for _, bad := range []string{"", "legal", want + " legal", strings.Replace(want, "yellow", "zoo", 1), strings.Replace(want, "winner", "winmer", 1)} {
		if _, err := ParseWords(bad); !errors.Is(err, ErrWords) {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestBKP04_Keys(t *testing.T) {
	k := keys(t)
	s := NewSecret()
	for _, password := range []string{"", "a password"} {
		s.Password = password
		o := must(k.Close(s, time.Now()))(t)
		if x := must(OpenKeys(o, s))(t); !bytes.Equal(x.Bytes(), k.Bytes()) || x.ID() != k.ID() {
			t.Fatal("another key")
		}
		if need := must(NeedsPassword(o))(t); need != (password != "") {
			t.Error(need)
		}
		if bytes.Contains(o, []byte(k.ID()+"x")) || bytes.Contains(o, k.master[:]) {
			t.Error("the key is open")
		}
		if _, err := OpenKeys(o, NewSecret()); !errors.Is(err, ErrKey) {
			t.Error(err)
		}
		if password != "" {
			if _, err := OpenKeys(o, Secret{Entropy: s.Entropy, Password: "wrong"}); !errors.Is(err, ErrKey) {
				t.Error(err)
			}
		}
		if _, err := OpenKeys(bytes.Replace(o, []byte(`"format": 1`), []byte(`"format": 2`), 1), s); !errors.Is(err, ErrFormat) {
			t.Error(err)
		}
	}
}

func TestCut(t *testing.T) {
	k := keys(t)
	cut := func(b []byte) (out []ID, sizes []int) {
		c := k.Cut(bytes.NewReader(b))
		var all []byte
		for {
			err := c.Next(func(p []byte) error {
				out, sizes, all = append(out, k.name(p)), append(sizes, len(p)), append(all, p...)
				return nil
			})
			if err != nil {
				break
			}
		}
		if !bytes.Equal(all, b) {
			t.Fatal("content lost")
		}
		return out, sizes
	}
	b := noise(1, 40<<20)
	a, sizes := cut(b)
	for i, n := range sizes {
		if n > pieceMax || n < pieceMin && i < len(sizes)-1 {
			t.Error("piece of", n)
		}
	}
	if len(a) < 15 || len(a) > 60 {
		t.Errorf("%d pieces", len(a))
	}
	// A word at the beginning changes the first pieces only.
	c, _ := cut(append([]byte("word"), b...))
	same := 0
	for _, id := range c {
		if slices.Contains(a, id) {
			same++
		}
	}
	if same < len(a)-3 {
		t.Errorf("%d of %d are the same", same, len(a))
	}
	for _, n := range []int{0, 1, pieceMin, pieceMin + 1, pieceMax, pieceMax + 1} {
		cut(noise(2, n))
	}
	if other := keys(t); other.name(b) == k.name(b) {
		t.Error("names do not depend on the key")
	}
}

func TestRoundTrip(t *testing.T) {
	k, s := keys(t), store()
	x := tree{"": nil, "a": nil, "a/one": []byte("one"), "a.txt": []byte("two"), "empty": {}, "big": noise(3, 9<<20), "na\xffme": []byte("bytes"), "ä": []byte("three"), "text": bytes.Repeat([]byte("the same line\n"), 400_000)}
	for i := range 5000 {
		x[Path(fmt.Sprintf("a/many/%04d", i))] = []byte(fmt.Sprint(i))
	}
	x["a/many"] = nil
	to := &Target{Store: s, Index: NewMemory()}
	c := x.save(t, k, to)
	if _, size := s.count(""); size > 10<<20 {
		t.Errorf("%d bytes for 9 MB of noise and text", size)
	}
	for name, b := range s.m {
		for _, plain := range []string{"the same line", "a/many", `"k":"folder"`, `"pieces"`} {
			if bytes.Contains(b, []byte(plain)) || strings.Contains(name, plain) {
				t.Errorf("%s shows %q", name, plain)
			}
		}
	}
	// The same once more costs almost nothing.
	n, before := s.count("packs/")
	c2 := x.save(t, k, to)
	if n2, _ := s.count("packs/"); n2 != n || c2.New != 0 {
		t.Errorf("%d instead of %d packs (%d bytes), new %d", n2, n, before, c2.New)
	}
	x2 := tree{}
	for p, b := range x {
		x2[p] = b
	}
	x2["a/many/2500"] = []byte("changed")
	c3 := x2.save(t, k, to)
	if c3.New > 1<<20 {
		t.Errorf("one small file made %d new bytes", c3.New)
	}

	// Without the index of the server: from the target alone.
	idx := NewMemory()
	r := must(k.Read(Source{s, idx}))(t)
	defer r.Close()
	if missing, err := r.Learn(t.Context(), Source{s, idx}); err != nil || len(missing) != 0 {
		t.Fatal(missing, err)
	}
	r.Whole = true
	x.compare(t, r, c.ID)
	x2.compare(t, r, c3.ID)
	if ids := must(Copies(t.Context(), s))(t); len(ids) != 3 || !slices.IsSorted(ids) {
		t.Error(ids)
	}
	// Even if all index objects are gone.
	for n := range s.m {
		if strings.HasPrefix(n, "index/") {
			delete(s.m, n)
		}
	}
	idx2 := NewMemory()
	r2 := must(k.Read(Source{s, idx2}))(t)
	defer r2.Close()
	if n := must(r2.Repair(t.Context(), Source{s, idx2}))(t); n == 0 {
		t.Fatal("nothing found")
	}
	x.compare(t, r2, c.ID)

	// Browsing.
	l := c.Parts[0].List
	r.Whole = false
	top, _, err := r.Folder(t.Context(), l, "", 100)
	if names := paths(top); err != nil || names != "a a.txt big empty na\xffme text ä" {
		t.Errorf("%q %v", names, err)
	}
	if in, _, _ := r.Folder(t.Context(), l, "a", 100); paths(in) != "a/many a/one" {
		t.Errorf("%q", paths(in))
	}
	if in, partial, _ := r.Folder(t.Context(), l, "a/many", 1000); len(in) != 1000 || !partial {
		t.Error(len(in), partial)
	}
	for p := range x {
		if f, ok, err := r.Find(t.Context(), l, p); err != nil || !ok || f.Path != p {
			t.Fatalf("%q was not found: %v", p, err)
		}
	}
	for _, p := range []Path{"b", "a/man", "a/many/9999", "zz", "a/one/x"} {
		if _, ok, err := r.Find(t.Context(), l, p); ok || err != nil {
			t.Errorf("%q: %v %v", p, ok, err)
		}
	}
}

func paths(l []File) string {
	out := []string{}
	for _, f := range l {
		out = append(out, string(f.Path))
	}
	return strings.Join(out, " ")
}

// Damage of any kind is noticed and never becomes content.
func TestDamage(t *testing.T) {
	k, s, s2 := keys(t), store(), store()
	x := tree{"": nil, "a": noise(4, 3<<20), "b": []byte("hello")}
	one, two := &Target{Store: s, Index: NewMemory()}, &Target{Store: s2, Index: NewMemory()}
	c := x.save(t, k, one, two)
	clean := map[string][]byte{}
	for n, b := range s.m {
		clean[n] = b
	}
	for name := range clean {
		for i := range 40 {
			b := bytes.Clone(clean[name])
			at := i * (len(b) - 1) / 39
			b[at] ^= 0x10
			s.m[name] = b
			r := must(k.Read(Source{s, one.Index}))(t)
			err := func() error {
				c, err := r.Copy(t.Context(), c.ID)
				if err != nil {
					return err
				}
				return r.Walk(t.Context(), c.Parts[0].List, "", func(f File) (bool, error) {
					var b bytes.Buffer
					err := r.File(t.Context(), f, &b)
					if err == nil && !bytes.Equal(b.Bytes(), x[f.Path]) {
						t.Errorf("%s: wrong content after damage at %d", name, at)
					}
					return true, err
				})
			}()
			if err != nil && !errors.Is(err, ErrDamaged) {
				t.Errorf("%s: %v", name, err)
			}
			r.Close()
		}
		s.m[name] = clean[name]
	}
	// The second target helps.
	for n := range s.m {
		if strings.HasPrefix(n, "packs/") {
			delete(s.m, n)
		}
	}
	r := must(k.Read(Source{s, one.Index}, Source{s2, two.Index}))(t)
	defer r.Close()
	trouble := 0
	r.Trouble = func(i int, _ ID, err error) {
		if i != 0 || !errors.Is(err, ErrAbsent) {
			t.Error(i, err)
		}
		trouble++
	}
	x.compare(t, r, c.ID)
	if trouble == 0 {
		t.Error("not told")
	}
	other := must(keys(t).Read(Source{s2, two.Index}))(t)
	defer other.Close()
	if _, err := other.Copy(t.Context(), c.ID); !errors.Is(err, ErrDamaged) {
		t.Error("another key opened a copy", err)
	}
}

// One failing target does not disturb the other, and catches up later.
func TestTargetFails(t *testing.T) {
	k, s, s2 := keys(t), store(), store()
	x := tree{"": nil, "a": noise(5, 30<<20)}
	good, bad := &Target{Store: s, Index: NewMemory()}, &Target{Store: s2, Index: NewMemory()}
	puts := 0
	s2.fail = func(op, _ string) error {
		if puts++; puts > 2 {
			return errors.New("the line is cut")
		}
		return nil
	}
	x.save(t, k, good, bad)
	if good.Err() != nil || bad.Err() == nil {
		t.Fatal(good.Err(), bad.Err())
	}
	if ids := must(Copies(t.Context(), s2))(t); len(ids) != 0 {
		t.Fatal("an unfinished copy can be seen")
	}
	s2.fail = nil
	c := x.save(t, k, good, bad)
	if c.New == 0 || c.New >= 30<<20 {
		t.Errorf("%d new bytes: what had arrived must not be sent again", c.New)
	}
	r := must(k.Read(Source{s2, bad.Index}))(t)
	defer r.Close()
	x.compare(t, r, c.ID)

	s.fail = func(string, string) error { return errors.New("no") }
	w := must(k.Write(t.Context(), &Target{Store: s, Index: NewMemory()}))(t)
	if _, _, err := w.Content(bytes.NewReader(noise(6, 60<<20))); err == nil {
		t.Error("goes on without a target")
	} else if !errors.Is(err, ErrTargets) {
		t.Error(err)
	}
	w.Abort()

	ctx, cancel := context.WithCancel(t.Context())
	s.fail = nil
	w = must(k.Write(ctx, &Target{Store: s, Index: NewMemory()}))(t)
	cancel()
	if _, _, err := w.Content(bytes.NewReader(noise(7, 20<<20))); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
	w.Abort()
}

func TestBKP06_Clean(t *testing.T) {
	k, s := keys(t), store()
	to := &Target{Store: s, Index: NewMemory()}
	a := tree{"": nil, "old": noise(8, 20<<20), "kept": noise(9, 1<<20)}
	b := tree{"": nil, "kept": a["kept"], "new": noise(10, 5<<20)}
	first := a.save(t, k, to)
	second := b.save(t, k, to)
	now := time.Now()
	del := func(c Copy) { _ = s.Delete(t.Context(), "copies/"+c.ID) }

	// Nothing goes while a copy needs it.
	if o := must(k.Clean(t.Context(), to, []string{first.ID, second.ID}, now))(t); o.Freed != 0 {
		t.Fatalf("%+v", o)
	}
	del(first)
	_, before := s.count("")
	o := must(k.Clean(t.Context(), to, []string{second.ID}, now))(t)
	if o.Later == 0 {
		t.Errorf("packs must stay for a while: %+v", o)
	}
	o = must(k.Clean(t.Context(), to, []string{second.ID}, now.Add(25*time.Hour)))(t)
	if _, after := s.count(""); after > before-19<<20 || o.Packs == 0 {
		t.Errorf("%+v, %d of %d bytes are left", o, after, before)
	}
	idx := NewMemory()
	for _, src := range []Source{{s, to.Index}, {s, idx}} {
		r := must(k.Read(src))(t)
		if src.Index == Index(idx) {
			if _, err := r.Learn(t.Context(), src); err != nil {
				t.Fatal(err)
			}
		}
		b.compare(t, r, second.ID)
		r.Close()
	}
	// The next copy uses nothing that is gone.
	third := a.save(t, k, to)
	r := must(k.Read(Source{s, to.Index}))(t)
	defer r.Close()
	a.compare(t, r, third.ID)

	// If a list cannot be read, nothing is removed.
	n, _ := s.count("")
	for name := range s.m {
		if strings.HasPrefix(name, "lists/") {
			s.m[name] = noise(1, len(s.m[name]))
		}
	}
	if _, err := k.Clean(t.Context(), to, []string{second.ID}, now.Add(99*time.Hour)); err == nil {
		t.Error("cleaned without knowing what is needed")
	}
	if left, _ := s.count(""); left != n {
		t.Error("something was removed")
	}
}

// Targets that delete by age: old packs are not used for new copies.
func TestFresh(t *testing.T) {
	k, s := keys(t), store()
	x := tree{"": nil, "a": noise(11, 2<<20)}
	to := &Target{Store: s, Index: NewMemory()}
	x.save(t, k, to)
	to.Fresh = func(time.Time) bool { return false }
	if c := x.save(t, k, to); c.New < 2<<20 {
		t.Errorf("%d", c.New)
	}
}

func TestDeep(t *testing.T) {
	k, s := keys(t), store()
	to := &Target{Store: s, Index: NewMemory()}
	w := must(k.Write(t.Context(), to))(t)
	id := must(w.Piece(Contents, []byte("x")))(t)
	f := File{Path: "huge", Kind: "file", Size: 300_000, Pieces: slices.Repeat([]ID{id}, 300_000)}
	l := w.List()
	if err := l.Add(f); err != nil {
		t.Fatal(err)
	}
	c := Copy{ID: NewCopyID(time.Now()), Parts: []Part{{List: must(l.End())(t)}}}
	if err := w.Finish(c); err != nil {
		t.Fatal(err)
	}
	must(k.Clean(t.Context(), to, []string{c.ID}, time.Now().Add(48*time.Hour)))(t)
	r := must(k.Read(Source{s, to.Index}))(t)
	defer r.Close()
	got, ok, err := r.Find(t.Context(), c.Parts[0].List, "huge")
	if err != nil || !ok || !got.Deep {
		t.Fatal(got, err)
	}
	ids, err := r.Pieces(t.Context(), got)
	if err != nil || len(ids) != 300_000 || ids[299_999] != id {
		t.Fatal(len(ids), err)
	}
}

func FuzzOpen(f *testing.F) {
	k, _ := KeysFrom(make([]byte, 40))
	r, _ := k.Read()
	f.Add([]byte("x"))
	f.Fuzz(func(t *testing.T, b []byte) {
		_, _ = r.c.unpack(b)
		_, _ = parseLeaf(b, func(File) (bool, error) { return true, nil })
		_, _ = OpenKeys(b, Secret{})
		_, _ = ParseWords(string(b))
	})
}

func BenchmarkWrite(b *testing.B) {
	k := keys(b)
	x := bytes.Repeat(noise(1, 1<<20), 1)
	text := bytes.Repeat([]byte("package main // some text, as in source files\n"), 1<<15)
	b.SetBytes(int64(len(x) + len(text)))
	for i := range b.N {
		x[i%len(x)]++
		w, _ := k.Write(b.Context(), &Target{Store: store(), Index: NewMemory()})
		_, _, _ = w.Content(bytes.NewReader(x))
		_, _, _ = w.Content(bytes.NewReader(text))
		w.Abort()
	}
}

// A copy goes on from one place to a second one without being opened by it.
func TestBKP02_Forward(t *testing.T) {
	k, a, b := keys(t), store(), store()
	from, to := &Target{Store: a, Index: NewMemory()}, &Target{Store: b, Index: NewMemory()}
	x := tree{"": nil, "d": nil, "d/big": noise(5, 6<<20), "one": []byte("one")}
	c := x.save(t, k, from)
	if err := k.Forward(t.Context(), Source{Store: a, Index: from.Index}, to, c.ID); err != nil {
		t.Fatal(err)
	}
	r := must(k.Read(Source{Store: b, Index: to.Index}))(t)
	x.compare(t, r, c.ID)
	r.Close()

	// The next one brings only what is new.
	before, _ := b.count("packs/")
	y := tree{"": nil, "d": nil, "d/big": x["d/big"], "one": []byte("another")}
	c2 := y.save(t, k, from)
	if err := k.Forward(t.Context(), Source{Store: a, Index: from.Index}, to, c2.ID); err != nil {
		t.Fatal(err)
	}
	if n, _ := b.count("packs/"); n != before+1 {
		t.Errorf("%d packs came with one small change", n-before)
	}

	// A target that fails has no copy that only looks finished.
	bad := store()
	bad.fail = func(op, name string) error {
		if op == "put" && strings.HasPrefix(name, "packs/") {
			return errors.New("full")
		}
		return nil
	}
	if err := k.Forward(t.Context(), Source{Store: a, Index: from.Index}, &Target{Store: bad, Index: NewMemory()}, c.ID); err == nil {
		t.Error("a full target was accepted")
	}
	if n, _ := bad.count("copies/"); n != 0 {
		t.Error("a copy without its pieces is listed")
	}
}
