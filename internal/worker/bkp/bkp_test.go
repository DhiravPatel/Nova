package bkp

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/ticket"
	"github.com/nova-desktop/nova/internal/worker/fil"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// bed is a worker behind a real socket, with a home folder of its own.
type bed struct {
	testing.TB
	home, dir string
	sock      string
	issuer    *ticket.Issuer
}

func newBed(t testing.TB) *bed {
	t.Setenv("NOVA_DEV_ROOT", t.TempDir())
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	b := &bed{TB: t, home: root + "/home", dir: root + "/home/work"}
	b.put("work/.keep", "")
	os.Remove(b.dir + "/.keep")
	pub, key, _ := ed25519.GenerateKey(nil)
	b.issuer = ticket.NewIssuer(key)
	r := ops.New("worker")
	f := fil.NewFor(Name(b.home))
	f.Register(r)
	register(r, f)
	socks, err := os.MkdirTemp("/tmp", "nb")
	if err != nil {
		t.Fatal(err)
	}
	b.sock = socks + "/s"
	l, err := rpc.Listen(b.sock, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	srv := &rpc.Server{Allow: rpc.AllowUIDs(uint32(os.Getuid())), Handler: r.Handler(ticket.NewVerifier(pub, "worker", "me"), slog.New(slog.DiscardHandler))}
	go func() { defer close(done); _ = srv.Serve(ctx, l) }()
	t.Cleanup(func() {
		cancel()
		<-done
		os.RemoveAll(socks)
		if left, _ := filepath.Glob(desks() + "/work-*"); len(left) > 0 {
			t.Errorf("left behind: %v", left)
		}
	})
	return b
}

func (b *bed) put(p, text string) {
	b.Helper()
	p = filepath.Join(b.home, p)
	if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o755), os.WriteFile(p, []byte(text), 0o644)); err != nil {
		b.Fatal(err)
	}
}

func (b *bed) get(p string) string {
	x, err := os.ReadFile(filepath.Join(b.home, p))
	if err != nil {
		return "(" + word(err) + ")"
	}
	return string(x)
}

func (b *bed) open(op string, in any) *rpc.Call {
	b.Helper()
	p, _ := json.Marshal(in)
	tk, err := b.issuer.Issue(ticket.Claims{Audience: "worker", Op: op, Account: "me"}, p)
	if err != nil {
		b.Fatal(err)
	}
	c, err := rpc.Open(context.Background(), rpc.Unix(b.sock), rpc.Request{Op: op, Ticket: tk, Params: p})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(c.Close)
	return c
}

func (b *bed) do(op string, in, out any) error {
	b.Helper()
	raw, err := b.open(op, in).Result()
	if err == nil && out != nil {
		err = json.Unmarshal(raw, out)
	}
	return err
}

// got is one file as Core would store it.
type got struct {
	End
	data  []byte
	again int
}

type copied struct {
	entries []Entry
	files   map[Name]got
	left    []Left
}

func (c copied) why(p string) string {
	for _, l := range c.left {
		if string(l.Path) == p {
			return l.Why
		}
	}
	return ""
}

func (c copied) has(p string) bool {
	return slices.ContainsFunc(c.entries, func(e Entry) bool { return string(e.Path) == p })
}

// core plays the part of Core. during is called after the first bytes of a file.
func (b *bed) copy(in ReadIn, want func(Entry) bool, during func(Entry)) copied {
	b.Helper()
	c := b.open(OpRead, in)
	out := copied{files: map[Name]got{}}
	next := func() (rpc.Frame, ReadMsg) {
		f, err := c.Recv()
		if err != nil {
			b.Fatal(err)
		}
		var m ReadMsg
		if f.Message != nil {
			if err := json.Unmarshal(f.Message, &m); err != nil {
				b.Fatal(err)
			}
		}
		return f, m
	}
	for {
		_, m := next()
		if m.Done != nil {
			out.left = m.Done.Left
			if _, err := c.Result(); err != nil {
				b.Fatal(err)
			}
			return out
		}
		if m.Entries == nil {
			b.Fatal("a batch was expected")
		}
		out.entries = append(out.entries, m.Entries...)
		w := Want{Files: []int{}}
		for i, e := range m.Entries {
			if e.Kind == "file" && (want == nil || want(e)) {
				w.Files = append(w.Files, i)
			}
		}
		if err := c.Send(w); err != nil {
			b.Fatal(err)
		}
		for _, i := range w.Files {
			if _, x := next(); x.Begin == nil || *x.Begin != i {
				b.Fatalf("%+v", x)
			}
			var g got
			for told := false; ; {
				f, x := next()
				if f.Message == nil {
					g.data = append(g.data, f.Data...)
					if !told && during != nil {
						told = true
						during(m.Entries[i])
					}
					continue
				}
				if x.End == nil {
					b.Fatalf("%+v", x)
				}
				if x.End.Again {
					g.data, told = nil, false
					g.again++
					continue
				}
				g.End = *x.End
				break
			}
			out.files[m.Entries[i].Path] = g
		}
	}
}

func (b *bed) write(in WriteIn, es []Entry, data map[Name]string) (WriteOut, error) {
	b.Helper()
	c := b.open(OpWrite, in)
	for _, e := range es {
		if c.Send(WriteMsg{Entry: &e}) != nil {
			break
		}
		if e.Kind == "file" {
			_, _ = c.Write([]byte(data[e.Path]))
			_ = c.Send(WriteMsg{End: true})
		}
	}
	_ = c.Send(WriteMsg{Last: true})
	var out WriteOut
	f, err := c.Recv()
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(f.Message, &out); err != nil {
		b.Fatal(err)
	}
	_, err = c.Result()
	return out, err
}

func (b *bed) back(in WriteIn, c copied) WriteOut {
	b.Helper()
	data := map[Name]string{}
	var es []Entry
	for _, e := range c.entries {
		if g, ok := c.files[e.Path]; ok {
			e = g.Entry
			data[e.Path] = string(g.data)
		}
		es = append(es, e)
	}
	out, err := b.write(in, es, data)
	if err != nil || out.FailedN > 0 {
		b.Fatal(err, out.Failed)
	}
	return out
}

func file(p, text string) (Entry, string) {
	return Entry{Path: Name(p), Kind: "file", Mode: 0o640, Size: int64(len(text)), MTime: 1700000000123456789}, text
}

func files(kv ...string) ([]Entry, map[Name]string) {
	var es []Entry
	data := map[Name]string{}
	for i := 0; i < len(kv); i += 2 {
		e, s := file(kv[i], kv[i+1])
		es, data[e.Path] = append(es, e), s
	}
	return es, data
}

// tree describes everything below a folder.
func tree(t testing.TB, dir string) string {
	var b strings.Builder
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		i, err := e.Info()
		if err != nil {
			return err
		}
		what := ""
		if i.Mode().IsRegular() {
			x, _ := os.ReadFile(p)
			what = string(x)
		} else if i.Mode()&fs.ModeSymlink != 0 {
			what, _ = os.Readlink(p)
		}
		fmt.Fprintf(&b, "%q %v %d %q\n", strings.TrimPrefix(p, dir), i.Mode(), i.ModTime().UnixNano(), what)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func noStage(t testing.TB, dir string) {
	t.Helper()
	_ = filepath.WalkDir(dir, func(p string, _ fs.DirEntry, _ error) error {
		if strings.HasPrefix(filepath.Base(p), safefs.TempPrefix) {
			t.Errorf("left behind: %s", p)
		}
		return nil
	})
}

func TestBKP03_OrderIsBefore(t *testing.T) {
	b := newBed(t)
	r := rand.New(rand.NewPCG(1, 2))
	parts := []string{"a", "a-b", "a.b", "a b", "a0", "ab", "b", "!", "ä", "zz", "A1", "~", "-"}
	for range 400 {
		p := ""
		for range 1 + r.IntN(5) {
			p += "/" + parts[r.IntN(len(parts))]
		}
		if r.IntN(2) == 0 {
			_ = os.MkdirAll(b.dir+p, 0o755)
		} else if os.MkdirAll(filepath.Dir(b.dir+p), 0o755) == nil {
			if f, err := os.OpenFile(b.dir+p, os.O_CREATE, 0o644); err == nil {
				f.Close()
			}
		}
	}
	c := b.copy(ReadIn{ScanIn: ScanIn{Dir: Name(b.dir)}}, func(Entry) bool { return false }, nil)
	var have, all []Name
	for _, e := range c.entries {
		have = append(have, e.Path)
	}
	_ = filepath.WalkDir(b.dir, func(p string, _ fs.DirEntry, _ error) error {
		all = append(all, Name(strings.TrimPrefix(strings.TrimPrefix(p, b.dir), "/")))
		return nil
	})
	slices.SortFunc(all, order)
	if len(all) < 300 || !slices.Equal(have, all) {
		t.Fatalf("%d of %d entries, or another order", len(have), len(all))
	}
}

func TestBKP03_RoundTrip(t *testing.T) {
	b := newBed(t)
	r := rand.New(rand.NewPCG(3, 4))
	big := make([]byte, 700_001)
	for i := range big {
		big[i] = byte(r.Uint32())
	}
	b.put("work/big", string(big))
	b.put("work/empty", "")
	b.put("work/.env.local", "A=1")
	b.put("work/sub/deep/run.sh", "#!/bin/sh")
	os.Chmod(b.dir+"/sub/deep/run.sh", 0o755)
	os.Symlink("../nowhere", b.dir+"/sub/link")
	os.Symlink("/etc", b.dir+"/sub/etc")
	os.Mkdir(b.dir+"/hollow", 0o700)
	os.Chtimes(b.dir+"/sub/deep/run.sh", time.Time{}, time.Unix(1_600_000_000, 987654321))
	os.Chtimes(b.dir+"/hollow", time.Time{}, time.Unix(1_500_000_000, 0))
	os.Chmod(b.dir+"/sub/deep", 0o555)
	defer os.Chmod(b.dir+"/sub/deep", 0o755)
	c := b.copy(ReadIn{ScanIn: ScanIn{Dir: Name(b.dir)}}, nil, nil)
	out := b.back(WriteIn{To: Name(b.home + "/a/b/new"), How: "new"}, c)
	defer os.Chmod(b.home+"/a/b/new/sub/deep", 0o755)
	was := tree(t, b.dir)
	if y := tree(t, b.home+"/a/b/new"); was != y {
		t.Errorf("before\n%.2000s\nafter\n%.2000s", was, y)
	}
	if out.Files != 6 || out.Bytes != int64(len(big))+12 || !slices.Equal(out.Names, []Name{Name(b.home + "/a/b/new")}) || out.Aside != "" {
		t.Errorf("%+v", out)
	}
	if _, err := b.write(WriteIn{To: Name(b.dir), How: "new"}, nil, nil); fault.From(err).Code != "BKP-EXISTS" {
		t.Error(err)
	}
	// In place: what is the same is not set aside.
	if out := b.back(WriteIn{To: Name(b.dir), How: "replace"}, c); out.Aside != "" || len(out.Steps) != 0 || out.Files != 6 {
		t.Errorf("%+v", out)
	}
	// Beside: the whole folder gets another name.
	out = b.back(WriteIn{To: Name(b.dir), How: "beside", Label: "2026-12-30"}, c)
	defer os.Chmod(b.home+"/work (from 2026-12-30)/sub/deep", 0o755)
	if !slices.Equal(out.Names, []Name{Name(b.dir + " (from 2026-12-30)")}) || was != tree(t, string(out.Names[0])) {
		t.Errorf("%+v", out)
	}
	noStage(t, b.home)
}

func TestBKP01_LeftOut(t *testing.T) {
	b := newBed(t)
	for _, p := range []string{"web/package.json", "web/node_modules/x/i.js", "loose/node_modules/x/i.js", "web/.next/cache/x", "web/.next/server/x",
		"py/.venv/pyvenv.cfg", "py/.venv/lib/x", "other/venv/notes.txt", "py/__pycache__/a.pyc", "rust/Cargo.toml", "rust/target/debug/x", "plain/target/x", "plain/dist/x",
		".git/node_modules/x", ".git/package.json", "web/.env", "web/dist/index.html", "tag/CACHEDIR.TAG", "tag/x", "fake/CACHEDIR.TAG", "chosen/x/y", ".nova-part-00/x", "kept/dist/.git/HEAD", "kept/package.json"} {
		b.put("work/"+p, "12345")
	}
	pkg := `{"scripts":{"build":"tsc && vite build"},"devDependencies":{"vite":"5"}}`
	b.put("work/web/package.json", pkg)
	b.put("work/kept/package.json", pkg)
	b.put("work/kept/.gitignore", "dist")
	b.put("work/tag/CACHEDIR.TAG", cacheTag+"\n# made by a test\n")
	syscall.Mkfifo(b.dir+"/pipe", 0o600)
	b.put("work/secret", "x")
	os.Chmod(b.dir+"/secret", 0)
	b.put("work/closed/x", "x")
	os.Chmod(b.dir+"/closed", 0)
	defer os.Chmod(b.dir+"/closed", 0o755)
	in := ScanIn{Dir: Name(b.dir), Skip: []Name{"chosen/x"}}
	c := b.copy(ReadIn{ScanIn: in}, nil, nil)
	want := map[string]string{"web/node_modules": "dependencies", "loose/node_modules": "", "web/.next/cache": "cache", "web/.next/server": "", "py/.venv": "dependencies",
		"other/venv": "", "py/__pycache__": "cache", "rust/target": "build", "plain/target": "", "plain/dist": "", ".git/node_modules": "", "web/.env": "", "web/dist": "",
		"tag": "cache", "fake": "", "chosen/x": "chosen", "pipe": "special", ".nova-part-00": "cache", "kept/dist": ""}
	if os.Getuid() != 0 {
		want["secret"], want["closed"] = "denied", "denied"
	}
	for p, why := range want {
		if c.why(p) != why || c.has(p) != (why == "") {
			t.Errorf("%s: %q, copied %v", p, c.why(p), c.has(p))
		}
	}
	var s ScanOut
	if err := b.do(OpScan, in, &s); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.Left, c.left) || s.Partial || s.Files != len(c.files) {
		t.Errorf("%+v\n%+v", s, c.left)
	}
	for _, l := range s.Left {
		if l.Path == "py/.venv" && (l.Files != 2 || l.Bytes != 10) {
			t.Errorf("%+v", l)
		}
	}
	// Git ignores it, and a script creates it.
	b.put("work/web/.gitignore", "node_modules\n/dist/\n")
	if c := b.copy(ReadIn{ScanIn: in}, nil, nil); c.why("web/dist") != "build" {
		t.Error("the result of vite was copied")
	}
	in.All = true
	c = b.copy(ReadIn{ScanIn: in}, nil, nil)
	if !c.has("web/node_modules/x/i.js") || !c.has("tag/x") || c.has("chosen/x") || c.has(".nova-part-00") {
		t.Errorf("%+v", c.left)
	}
	if err := b.do(OpScan, ScanIn{Dir: Name(b.dir), Skip: []Name{"../x"}}, nil); err == nil {
		t.Error("a path outside was accepted")
	}
	// A list that is too long is summed up.
	var l lefts
	for range mostLeft + 5 {
		l.add(Left{Path: "x", Why: "denied", Bytes: 2, Files: 1})
	}
	if a := l.all(); len(a) != mostLeft+1 || a[mostLeft] != (Left{Why: "denied", Bytes: 10, Files: 5}) {
		t.Errorf("%d %+v", len(a), a[len(a)-1])
	}
}

func TestBKP03_T_FilesThatChange(t *testing.T) {
	b := newBed(t)
	text := strings.Repeat("x", 3<<20)
	for _, n := range []string{"calm", "gone", "grows", "once", "shrinks"} {
		b.put("work/"+n, text)
	}
	seen := map[Name]int{}
	c := b.copy(ReadIn{ScanIn: ScanIn{Dir: Name(b.dir)}}, nil, func(e Entry) {
		p := b.dir + "/" + string(e.Path)
		seen[e.Path]++
		switch {
		case e.Path == "once" && seen[e.Path] == 1, e.Path == "grows":
			f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
			f.WriteString("more")
			f.Close()
		case e.Path == "shrinks":
			os.Truncate(p, int64(1000/seen[e.Path]))
		case e.Path == "calm":
			os.Remove(b.dir + "/gone")
		}
	})
	for n, want := range map[Name]End{"calm": {}, "gone": {Error: "gone"}, "grows": {Changed: true}, "once": {}, "shrinks": {}} {
		g := c.files[n]
		if g.Error != want.Error || (n != "shrinks" && g.Changed != want.Changed) {
			t.Errorf("%s: %+v", n, g.End)
		}
		if g.Error == "" && g.Entry.Size != int64(len(g.data)) {
			t.Errorf("%s: %d bytes for %d", n, len(g.data), g.Entry.Size)
		}
	}
	if c.files["once"].again != 1 || !strings.HasSuffix(string(c.files["once"].data), "more") {
		t.Error("the second try was not sent")
	}
	// The next copy wants exactly what has changed or was not certain.
	time.Sleep(tick)
	var want []string
	b.copy(ReadIn{ScanIn: ScanIn{Dir: Name(b.dir)}}, func(e Entry) bool {
		if c.files[e.Path].Entry.Version != e.Version {
			want = append(want, string(e.Path))
		}
		return false
	}, nil)
	want = slices.DeleteFunc(want, func(s string) bool { return s == "shrinks" })
	if !slices.Equal(want, []string{"grows"}) {
		t.Error(want)
	}
}

func TestBKP03_Rate(t *testing.T) {
	b := newBed(t)
	b.put("work/a", strings.Repeat("x", 1<<20))
	at := time.Now()
	b.copy(ReadIn{ScanIn: ScanIn{Dir: Name(b.dir)}, Rate: 4 << 20}, nil, nil)
	if d := time.Since(at); d < 200*time.Millisecond || d > 2*time.Second {
		t.Error(d)
	}
}

func openDB(t testing.TB, p, mode string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+p+"?_pragma=busy_timeout(5000)&_pragma=journal_mode("+mode+")&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	return db
}

func must(t testing.TB, db *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(q, args...); err != nil {
		t.Fatal(q, err)
	}
}

// sums opens the content of a copy.
func sums(t testing.TB, data []byte) (rows, sum int64) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "x.db")
	os.WriteFile(p, data, 0o600)
	db := openDB(t, p, "DELETE")
	if err := db.QueryRow("SELECT count(*), sum(v) FROM acc").Scan(&rows, &sum); err != nil {
		t.Fatal(err)
	}
	var ok string
	if err := db.QueryRow("PRAGMA integrity_check").Scan(&ok); err != nil || ok != "ok" {
		t.Fatal(ok, err)
	}
	return rows, sum
}

func fill(t testing.TB, db *sql.DB, n int) {
	must(t, db, "CREATE TABLE acc (id INTEGER PRIMARY KEY, v INTEGER, pad TEXT)")
	must(t, db, "WITH RECURSIVE c(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM c WHERE i<?) INSERT INTO acc SELECT i, 100, hex(randomblob(100)) FROM c", n)
}

// While a program moves amounts between rows, every copy shows the same sum.
func TestBKP03_T_DatabaseInUse(t *testing.T) {
	for _, mode := range []string{"WAL", "DELETE"} {
		t.Run(mode, func(t *testing.T) {
			b := newBed(t)
			p := b.dir + "/shop.db"
			db := openDB(t, p, mode)
			fill(t, db, 5000)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan int)
			go func() {
				n := 0
				for ; ctx.Err() == nil; n++ {
					tx, err := db.Begin()
					if err == nil {
						_, err = tx.Exec("UPDATE acc SET v=v-7 WHERE id%50=?", n%50)
						_, err2 := tx.Exec("UPDATE acc SET v=v+7 WHERE id%50=?", (n+1)%50)
						err = errors.Join(err, err2, tx.Commit())
					}
					if err != nil {
						t.Error(err)
						break
					}
					time.Sleep(time.Millisecond)
				}
				done <- n
			}()
			for range 4 {
				c := b.copy(ReadIn{ScanIn: ScanIn{Dir: Name(b.dir)}}, nil, nil)
				g := c.files["shop.db"]
				if g.Entry.Method != "sqlite" || g.Error != "" || g.Tables["acc"] != 5000 {
					t.Fatalf("%+v", g.End)
				}
				if rows, sum := sums(t, g.data); rows != 5000 || sum != 500_000 {
					t.Errorf("%d rows, sum %d", rows, sum)
				}
				if len(c.entries) != 2 {
					t.Errorf("%+v", c.entries)
				}
			}
			cancel()
			if n := <-done; n < 4 {
				t.Errorf("the program could write only %d times", n)
			}
		})
	}
}

// The locked ways themselves, without the way around them.
func TestBKP03_LiveCopy(t *testing.T) {
	defer func(n int64) { wholeSize = n }(wholeSize)
	for _, x := range []struct {
		mode  string
		whole int64
		pause time.Duration
	}{{"WAL", 1 << 30, 0}, {"DELETE", 1 << 30, 0}, {"DELETE", 0, 0}, {"DELETE", 0, 300 * time.Millisecond}} {
		wholeSize = x.whole
		dir, _ := filepath.EvalSymlinks(t.TempDir())
		db := openDB(t, dir+"/a.db", x.mode)
		fill(t, db, 6000)
		must(t, db, "UPDATE acc SET pad=zeroblob(2000)")
		d, err := safefs.Open(Name(dir))
		if err != nil {
			t.Fatal(err)
		}
		stop, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				case <-time.After(x.pause):
				}
				if _, err := db.Exec("UPDATE acc SET v = v + CASE id%2 WHEN 0 THEN 1 ELSE -1 END WHERE id <= 1000"); err != nil {
					t.Error(err)
					return
				}
			}
		}()
		st, _ := d.Lstat("a.db")
		at := time.Now()
		if err := live(context.Background(), d, "a.db", dir+"/copy", x.mode == "WAL", st.Size); err != nil {
			t.Errorf("%+v: %v", x, err)
		} else if raw, _ := os.ReadFile(dir + "/copy"); len(raw) > 0 {
			if rows, sum := sums(t, raw); rows != 6000 || sum != 600_000 {
				t.Errorf("%+v: %d %d", x, rows, sum)
			}
		}
		t.Logf("%s, whole below %d: %v for %d bytes", x.mode, x.whole, time.Since(at).Round(time.Millisecond), st.Size)
		close(stop)
		<-done
		db.Close()
		d.Close()
	}
}

func TestBKP03_DatabaseAtRest(t *testing.T) {
	b := newBed(t)
	db := openDB(t, b.dir+"/a.db", "WAL")
	fill(t, db, 300)
	names := func() string {
		l, _ := filepath.Glob(b.dir + "/*")
		return strings.Join(l, " ")
	}
	version := func() string {
		time.Sleep(tick)
		for _, e := range b.copy(ReadIn{ScanIn: ScanIn{Dir: Name(b.dir)}}, func(Entry) bool { return false }, nil).entries {
			if e.Path == "a.db" {
				return e.Version
			}
		}
		return ""
	}
	try := func(want int64) {
		t.Helper()
		files, was := names(), b.get("work/a.db")
		c := b.copy(ReadIn{ScanIn: ScanIn{Dir: Name(b.dir)}}, nil, nil)
		g := c.files["a.db"]
		if g.Entry.Method != "sqlite" || g.Error != "" || g.Tables["acc"] != want {
			t.Fatalf("%+v", g.End)
		}
		sums(t, g.data)
		if names() != files || b.get("work/a.db") != was {
			t.Errorf("something was changed: %s, before %s", names(), files)
		}
	}
	try(300)
	v := version()
	must(t, db, "INSERT INTO acc VALUES (1000,1,'')") // only in the log
	if version() == v {
		t.Error("a change in the log was not noticed")
	}
	v = version()
	if version() != v {
		t.Error("the version changes by itself")
	}
	try(301)
	// The program has crashed and the index of the log is gone.
	wal, main := b.get("work/a.db-wal"), b.get("work/a.db")
	db.Close()
	try(301) // closed, no log
	b.put("work/a.db", main)
	b.put("work/a.db-wal", wal)
	try(301)
	os.Remove(b.dir + "/a.db-wal")

	// It has crashed in the middle of a change, without a write-ahead log.
	os.Remove(b.dir + "/a.db")
	db = openDB(t, b.dir+"/a.db", "DELETE")
	fill(t, db, 3000)
	must(t, db, "PRAGMA cache_size=5")
	tx, _ := db.Begin()
	if _, err := tx.Exec("UPDATE acc SET v=0, pad=hex(randomblob(100))"); err != nil {
		t.Fatal(err)
	}
	main, journal := b.get("work/a.db"), b.get("work/a.db-journal")
	tx.Rollback()
	db.Close()
	b.put("work/a.db", main)
	b.put("work/a.db-journal", journal)
	c := b.copy(ReadIn{ScanIn: ScanIn{Dir: Name(b.dir)}}, nil, nil)
	if rows, sum := sums(t, c.files["a.db"].data); rows != 3000 || sum != 300_000 || c.files["a.db"].Error != "" {
		t.Errorf("%d %d %+v", rows, sum, c.files["a.db"].End)
	}
	if b.get("work/a.db") != main || b.get("work/a.db-journal") != journal {
		t.Error("the original was repaired")
	}
}

func TestBKP03_E1_DatabaseRefuses(t *testing.T) {
	b := newBed(t)
	db := openDB(t, b.dir+"/a.db", "DELETE")
	fill(t, db, 500)
	db.Close()
	raw := []byte(b.get("work/a.db"))
	for i := 4096; i < len(raw); i++ {
		raw[i] = 0xee
	}
	b.put("work/a.db", string(raw))
	b.put("work/b", "x")
	c := b.copy(ReadIn{ScanIn: ScanIn{Dir: Name(b.dir)}}, nil, nil)
	g := c.files["a.db"]
	if g.Error != "database-damaged" || g.Entry.Method != "" || !bytes.Equal(g.data, raw) || string(c.files["b"].data) != "x" {
		t.Errorf("%+v", g.End)
	}
	// Somebody holds the lock; nothing is written, so the bytes are sound.
	os.Remove(b.dir + "/a.db")
	db = openDB(t, b.dir+"/a.db", "DELETE")
	fill(t, db, 500)
	must(t, db, "PRAGMA locking_mode=EXCLUSIVE")
	must(t, db, "UPDATE acc SET v=1")
	c = b.copy(ReadIn{ScanIn: ScanIn{Dir: Name(b.dir)}}, func(e Entry) bool { return e.Path == "a.db" }, nil)
	if g := c.files["a.db"]; g.Error != "" || g.Entry.Method != "sqlite" || g.Tables["acc"] != 500 {
		t.Errorf("%+v", g.End)
	}
}

func TestBKP06_Count(t *testing.T) {
	b := newBed(t)
	db := openDB(t, b.dir+"/a.db", "WAL")
	fill(t, db, 500)
	must(t, db, `CREATE TABLE "o""dd" (x)`)
	db.Close()
	try := func(data string, size int) (out CountOut, err error) {
		c := b.open(OpCount, CountIn{Size: int64(size)})
		_, _ = c.Write([]byte(data))
		_ = c.CloseSend()
		f, err := c.Recv()
		if err != nil {
			return out, err
		}
		return out, json.Unmarshal(f.Message, &out)
	}
	good := b.get("work/a.db")
	if out, err := try(good, len(good)); err != nil || !out.OK || out.Tables["acc"] != 500 || len(out.Tables) != 2 {
		t.Errorf("%+v %v", out, err)
	}
	bad := good[:8192] + strings.Repeat("\xee", 4096) + good[12288:]
	for _, x := range []string{bad, "this is no database", good[:len(good)-8192]} {
		if out, err := try(x, len(x)); err != nil || out.OK || out.Detail == "" {
			t.Errorf("%+v %v", out, err)
		}
	}
	if _, err := try("abc", 10); fault.From(err).Code != "BKP-STREAM" {
		t.Error(err)
	}
	if _, err := try("", 1<<60); fault.From(err).Code != "BKP-NO-SPACE" {
		t.Error(err)
	}
}

func (b *bed) undo(steps []filapi.Step) {
	b.Helper()
	var out filapi.Undone
	if err := b.do("fil.undo", filapi.UndoIn{Steps: steps}, &out); err != nil || len(out.Left) > 0 || out.Done != len(steps) {
		b.Fatalf("%+v %v", out, err)
	}
}

func TestBKP07_Beside(t *testing.T) {
	b := newBed(t)
	b.put("work/report.txt", "new")
	b.put("work/docs/a", "new")
	es, data := files("docs/a", "old", "docs/b", "old", "free.txt", "f", "report.txt", "old")
	es = append([]Entry{{Path: "docs", Kind: "folder", Mode: 0o750, MTime: 1e18}}, es...)
	in := WriteIn{To: Name(b.dir), How: "beside", Label: "2026-12-30"}
	out, err := b.write(in, es, data)
	if err != nil || out.FailedN > 0 || out.Files != 4 {
		t.Fatalf("%+v %v", out, err)
	}
	at := Name(b.dir)
	if !slices.Equal(out.Names, []Name{at + "/docs (from 2026-12-30)", at + "/free.txt", at + "/report (from 2026-12-30).txt"}) {
		t.Error(out.Names)
	}
	if b.get("work/report.txt") != "new" || b.get("work/docs/a") != "new" || b.get("work/report (from 2026-12-30).txt") != "old" || b.get("work/docs (from 2026-12-30)/b") != "old" {
		t.Error("wrong content")
	}
	if i, _ := os.Stat(b.dir + "/docs (from 2026-12-30)"); i.Mode().Perm() != 0o750 || i.ModTime().UnixNano() != 1e18 {
		t.Error(i.Mode(), i.ModTime())
	}
	if out, err = b.write(in, es, data); err != nil || out.Names[2] != at+"/report (from 2026-12-30) (2).txt" {
		t.Error(out.Names, err)
	}
	b.undo(out.Steps)
	if b.get("work/report (from 2026-12-30) (2).txt") != "(gone)" {
		t.Error("not undone")
	}
	// Only the chosen file is topmost; missing folders are made.
	es, data = files("docs/x/y", "1", "docs/a", "old")
	in.Label = ""
	if out, err = b.write(in, es, data); err != nil || !slices.Equal(out.Names, []Name{at + "/docs/a (from a copy)", at + "/docs/x/y"}) {
		t.Error(out, err)
	}
	in.Label = "a/b"
	if _, err := b.write(in, es, data); err == nil {
		t.Error("a label with a slash")
	}
	noStage(t, b.home)
}

func TestBKP07_T_Replace(t *testing.T) {
	b := newBed(t)
	b.put("work/one.txt", "new one")
	b.put("work/dir/changed", "new")
	b.put("work/dir/only-here", "new")
	b.put("work/dir/was-file/x", "new")
	os.Symlink("/etc/hosts", b.dir+"/dir/link")
	before := tree(t, b.home+"/work/dir")
	es, data := files("dir/added/x", "old", "dir/changed", "old", "dir/link", "old", "dir/was-file", "old", "one.txt", "old one")
	es = append([]Entry{{Path: "dir", Kind: "folder", Mode: 0o700}, {Path: "dir/added", Kind: "folder", Mode: 0o711, MTime: 5e17}}, es...)
	out, err := b.write(WriteIn{To: Name(b.dir), How: "replace"}, es, data)
	if err != nil || out.FailedN > 0 || out.Files != 5 {
		t.Fatalf("%+v %v", out, err)
	}
	for p, want := range map[string]string{"one.txt": "old one", "dir/changed": "old", "dir/only-here": "new", "dir/was-file": "old", "dir/link": "old", "dir/added/x": "old"} {
		if g := b.get("work/" + p); g != want {
			t.Errorf("%s: %q", p, g)
		}
	}
	if x, _ := os.ReadFile("/etc/hosts"); string(x) == "old" {
		t.Error("written through a link")
	}
	// The replaced things are in the trash: the file and one gathering.
	var l filapi.TrashList
	if err := b.do("fil.trash-list", filapi.TrashListIn{Roots: out.Roots}, &l); err != nil || len(l.Entries) != 2 {
		t.Fatalf("%+v %v", l, err)
	}
	ids := map[string]Name{}
	for _, e := range l.Entries {
		ids[e.ID] = e.Path
	}
	if ids[out.Aside] == "" {
		t.Error(out.Aside, ids)
	}
	for _, e := range l.Entries {
		if e.Path == Name(b.dir+"/one.txt") {
			continue
		}
		if g := b.get(strings.TrimPrefix(string(e.Root), b.home) + "/files/" + e.ID + "/dir/was-file/x"); !strings.Contains(string(e.Path), "work (replaced ") || g != "new" {
			t.Errorf("%+v %q", e, g)
		}
	}
	b.undo(out.Steps)
	mt := func(s string) string { // folders have another time now
		l := strings.Split(s, "\n")
		for i := range l {
			if f := strings.Fields(l[i]); len(f) == 4 {
				l[i] = f[0] + f[1] + f[3]
			}
		}
		return strings.Join(l, "\n")
	}
	if g := tree(t, b.home+"/work/dir"); mt(g) != mt(before) || b.get("work/one.txt") != "new one" {
		t.Errorf("undone\n%s\nbefore\n%s", g, before)
	}
	noStage(t, b.home)
}

// A database that comes back must not read the log of the present one.
func TestBKP07_DatabaseComesBackWithoutForeignLog(t *testing.T) {
	b := newBed(t)
	db := openDB(t, b.dir+"/a.db", "WAL")
	fill(t, db, 100)
	c := b.copy(ReadIn{ScanIn: ScanIn{Dir: Name(b.dir)}}, nil, nil)
	must(t, db, "DELETE FROM acc WHERE id>10")
	out := b.back(WriteIn{To: Name(b.dir), How: "replace"}, c)
	for _, s := range []string{"-wal", "-shm"} {
		if b.get("work/a.db"+s) != "(gone)" {
			t.Error("still there: ", s)
		}
	}
	if rows, _ := sums(t, []byte(b.get("work/a.db"))); rows != 100 {
		t.Error(rows)
	}
	db.Close()
	if len(out.Steps) != 4 {
		t.Errorf("%+v", out.Steps)
	}
}

func TestBKP07_HostileEntries(t *testing.T) {
	b := newBed(t)
	b.put("outside/x", "mine")
	b.put("work/x", "mine")
	os.Symlink(b.home+"/outside", b.dir+"/door")
	es, data := files("../outside/x", "bad", "/etc/nova-x", "bad", "a/../../x", "bad", "a//b", "bad", "", "bad", "trap/x", "bad", "door/x", "bad", "twice", "2", "twice", "2", "good", "g")
	link := Entry{Path: "trap", Kind: "link", Link: Name(b.home + "/outside")}
	es = slices.Insert(es, 5, link)
	bits := Entry{Path: "suid", Kind: "file", Mode: 0o7755}
	es = append(es, bits, Entry{Path: "dev", Kind: "device"}, Entry{Path: "l", Kind: "link"}, Entry{Path: "sticky", Kind: "folder", Mode: 0o7777})
	short, _ := file("short", "123456")
	es, data["short"] = append(es, short), "123"
	out, err := b.write(WriteIn{To: Name(b.dir), How: "beside"}, es, data)
	if err != nil {
		t.Fatal(err)
	}
	why := map[Name]string{}
	for _, f := range out.Failed {
		why[f.Path] = f.Error
	}
	for p, w := range map[Name]string{"../outside/x": "path", "/etc/nova-x": "path", "a/../../x": "path", "a//b": "path", "": "path", "trap/x": "path", "twice": "duplicate", "dev": "kind", "l": "link", "short": "incomplete"} {
		if why[p] != w {
			t.Errorf("%q: %q instead of %q", p, why[p], w)
		}
	}
	if b.get("outside/x") != "mine" || b.get("work/x") != "mine" || b.get("work/twice") != "2" || b.get("work/good") != "g" || b.get("work/short") != "(gone)" {
		t.Error("wrong content")
	}
	// "door" is a link here, but only a folder on the way in the copy.
	if why["door/x"] != "taken" && why["door"] != "taken" {
		t.Errorf("%+v", out.Failed)
	}
	for _, n := range []string{"suid", "sticky"} {
		if i, err := os.Stat(b.dir + "/" + n); err != nil || i.Mode()&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
			t.Error(n, i, err)
		}
	}
	// In place of the link a real folder appears; the link goes to the trash.
	es, data = files("door/x", "good")
	if out, err = b.write(WriteIn{To: Name(b.dir), How: "replace"}, es, data); err != nil || out.FailedN > 0 || b.get("outside/x") != "mine" || b.get("work/door/x") != "good" || out.Aside == "" {
		t.Errorf("%+v %v", out, err)
	}
	if i, _ := os.Lstat(b.dir + "/door"); !i.IsDir() {
		t.Error("the link is still there")
	}
	noStage(t, b.home)
}

func TestBKP07_NothingHalf(t *testing.T) {
	b := newBed(t)
	b.put("work/a", "mine")
	was := tree(t, b.home)
	es, data := files("a", "old", "big", "x")
	es[1].Size = 1 << 60
	if _, err := b.write(WriteIn{To: Name(b.dir), How: "replace"}, es, data); fault.From(err).Code != "BKP-NO-SPACE" {
		t.Error(err)
	}
	// Core goes away in the middle.
	c := b.open(OpWrite, WriteIn{To: Name(b.dir), How: "replace"})
	_ = c.Send(WriteMsg{Entry: &es[0]})
	_ = c.Send(WriteMsg{Entry: &es[1]})
	_, _ = c.Write([]byte("ol"))
	time.Sleep(50 * time.Millisecond)
	c.Close()
	for range 100 {
		if l, _ := filepath.Glob(desks() + "/work-*"); len(l) == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The order of the messages is wrong.
	c = b.open(OpWrite, WriteIn{To: Name(b.dir), How: "replace"})
	_, _ = c.Write([]byte("x"))
	if _, err := c.Result(); fault.From(err).Code != "BKP-STREAM" {
		t.Error(err)
	}
	strip := func(s string) string { return strings.Split(s, "work")[0] + b.get("work/a") }
	if strip(tree(t, b.home)) != strip(was) || b.get("work/big") != "(gone)" {
		t.Error("something was changed")
	}
	noStage(t, b.home)
}

func TestBKP03_SweepAfterCrash(t *testing.T) {
	b := newBed(t)
	k, err := newDesk()
	if err != nil {
		t.Fatal(err)
	}
	stage := b.dir + "/" + string(safefs.TempName())
	os.MkdirAll(stage+"/x", 0o700)
	if err := k.remember(Name(stage)); err != nil {
		t.Fatal(err)
	}
	sweep()
	if _, err := os.Stat(stage); err != nil {
		t.Error("the work of somebody was swept away")
	}
	unix.Flock(int(k.lock.Fd()), unix.LOCK_UN) // as after a crash
	sweep()
	if _, err := os.Stat(stage); err == nil {
		t.Error("the stage is still there")
	}
	if _, err := os.Stat(k.dir); err == nil {
		t.Error("the folder is still there")
	}
	k.lock.Close()
}

// NOVA_BKP_MANY=200000 measures a large folder.
func TestBKP07_T_ManyFiles(t *testing.T) {
	n := 3000
	if s := os.Getenv("NOVA_BKP_MANY"); s != "" {
		fmt.Sscan(s, &n)
	}
	b := newBed(t)
	for i := range n {
		dir := fmt.Sprintf("%s/d%d/e%d", b.dir, i%50, i%1000)
		if i%2 == 0 {
			dir = b.dir + "/huge"
		}
		if i < 2000 {
			os.MkdirAll(dir, 0o755)
		}
		if err := os.WriteFile(fmt.Sprintf("%s/f%d.txt", dir, i), []byte(fmt.Sprint("content of ", i)), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	at := time.Now()
	lap := func(what string) { t.Logf("%s: %v", what, time.Since(at).Round(time.Millisecond)); at = time.Now() }
	s, err := scan(context.Background(), ScanIn{Dir: Name(b.dir)}, time.Minute)
	if err != nil || s.Files != n {
		t.Fatal(s.Files, err)
	}
	lap("scan")
	if c := b.copy(ReadIn{ScanIn: ScanIn{Dir: Name(b.dir)}}, func(Entry) bool { return false }, nil); len(c.entries) < n {
		t.Fatal(len(c.entries))
	}
	lap("list for a copy without changes")
	c := b.copy(ReadIn{ScanIn: ScanIn{Dir: Name(b.dir)}}, nil, nil)
	if len(c.files) != n {
		t.Fatal(len(c.files))
	}
	lap("read all")
	if out := b.back(WriteIn{To: Name(b.home + "/back"), How: "new"}, c); out.Files != n {
		t.Fatal(out.Files)
	}
	lap("write all")
	var u syscall.Rusage
	syscall.Getrusage(0, &u)
	t.Logf("most memory: %d", u.Maxrss)
}

// "exchange" leaves exactly what the copy has. What was there before is kept
// for seven days, whatever the trash is told, and can come back.
func TestBKP07_Exchange(t *testing.T) {
	b := newBed(t)
	b.put("work/keep", "new")
	b.put("work/only-here/x", "mine")
	os.Symlink("/etc/hosts", b.dir+"/link")
	es, data := files("keep", "old", "was/there", "old")
	es = []Entry{{Kind: "folder", Mode: 0o755}, es[0], {Path: "was", Kind: "folder", Mode: 0o700}, es[1]}
	out, err := b.write(WriteIn{To: Name(b.dir), How: "exchange"}, es, data)
	if err != nil || out.FailedN > 0 || out.Files != 2 || out.Aside == "" {
		t.Fatalf("%+v %v", out, err)
	}
	l, _ := os.ReadDir(b.dir)
	if len(l) != 2 || b.get("work/keep") != "old" || b.get("work/was/there") != "old" {
		t.Fatalf("%v", l)
	}
	noStage(t, b.home)

	// Made to look old, it stays while the promise holds, and only then goes.
	var tl filapi.TrashList
	if err := b.do("fil.trash-list", filapi.TrashListIn{Roots: out.Roots}, &tl); err != nil || len(tl.Entries) != 1 {
		t.Fatalf("%+v %v", tl, err)
	}
	note := string(tl.Entries[0].Root) + "/info/" + out.Aside + ".json"
	age := func(until time.Time) int {
		raw, err := os.ReadFile(note)
		if err != nil {
			t.Fatal(err)
		}
		in := map[string]any{}
		_ = json.Unmarshal(raw, &in)
		if in["until"] == nil {
			t.Fatalf("nothing is promised: %s", raw)
		}
		in["deletedAt"] = time.Now().AddDate(0, 0, -5).UTC()
		if !until.IsZero() {
			in["until"] = until.UTC()
		}
		raw, _ = json.Marshal(in)
		if err := os.WriteFile(note, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		var gone filapi.DeletedOut
		if err := b.do("fil.sweep", filapi.SweepIn{Roots: out.Roots, Days: 1, Percent: 30}, &gone); err != nil {
			t.Fatal(err)
		}
		if len(gone.Left) > 0 {
			t.Errorf("%+v", gone.Left)
		}
		return len(gone.Gone)
	}
	if n := age(time.Time{}); n != 0 {
		t.Fatal("the trash dropped what was promised to stay")
	}
	b.undo(out.Steps)
	if b.get("work/keep") != "new" || b.get("work/only-here/x") != "mine" || b.get("work/was/there") == "old" {
		t.Errorf("not as before:\n%s", tree(t, b.dir))
	}

	// A stream that breaks off changes nothing.
	before := tree(t, b.dir)
	c := b.open(OpWrite, WriteIn{To: Name(b.dir), How: "exchange"})
	_ = c.Send(WriteMsg{Entry: &es[0]})
	_ = c.Send(WriteMsg{Entry: &es[1]})
	_, _ = c.Write([]byte("ol"))
	c.Close()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if l, _ := filepath.Glob(b.home + "/" + safefs.TempPrefix + "*"); len(l) == 0 {
			break
		}
	}
	if g := tree(t, b.dir); g != before {
		t.Errorf("changed by half a stream:\n%s", g)
	}

	if out, err = b.write(WriteIn{To: Name(b.dir), How: "exchange"}, es, data); err != nil {
		t.Fatal(err)
	}
	tl = filapi.TrashList{}
	if err := b.do("fil.trash-list", filapi.TrashListIn{Roots: out.Roots}, &tl); err != nil || len(tl.Entries) == 0 {
		t.Fatalf("%+v %v", tl, err)
	}
	note = string(tl.Entries[0].Root) + "/info/" + out.Aside + ".json"
	if n := age(time.Now().Add(-time.Minute)); n != 1 {
		t.Errorf("%d entries went after the promise", n)
	}
}
