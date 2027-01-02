package updater

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/paths"
)

type shop struct {
	t        *testing.T
	d        paths.Dirs
	versions ed25519.PrivateKey
	notices  ed25519.PrivateKey
	files    map[string][]byte
	asked    []string
	url      string
}

func newShop(t *testing.T) *shop {
	t.Helper()
	s := &shop{t: t, d: paths.Dev(t.TempDir()), files: map[string][]byte{}}
	pv, kv, _ := ed25519.GenerateKey(nil)
	pn, kn, _ := ed25519.GenerateKey(nil)
	s.versions, s.notices = kv, kn
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.asked = append(s.asked, r.URL.String()+" "+r.UserAgent())
		b, ok := s.files[strings.TrimPrefix(r.URL.Path, "/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	s.url = srv.URL
	b64 := base64.StdEncoding.EncodeToString
	for _, dir := range []string{s.d.Lib, s.d.Config, Dir(s.d)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := install.WriteJSON(filepath.Join(s.d.Lib, "release.json"), install.Release{Repository: srv.URL, Channel: "stable",
		Built: time.Now().Add(-48 * time.Hour), VersionsKey: b64(pv), NoticesKey: b64(pn)}, 0o644); err != nil {
		t.Fatal(err)
	}
	return s
}

func (s *shop) pack(version string) Package {
	b := []byte("package " + version)
	h := sha256.Sum256(b)
	p := "deb/" + version + ".deb"
	s.files[p] = b
	return Package{Format: "deb", Arch: runtime.GOARCH, Path: p, Size: int64(len(b)), SHA256: hex.EncodeToString(h[:])}
}

func (s *shop) publish(serial int64, created time.Time, versions ...Version) []byte {
	l := List{Head: Head{Serial: serial, Created: created, Expires: created.Add(30 * 24 * time.Hour)}, Versions: versions}
	return s.sign(KindVersions, "versions", l, s.versions)
}

func (s *shop) sign(kind, name string, l any, k ed25519.PrivateKey) []byte {
	p, _ := json.Marshal(l)
	b, _ := json.Marshal(Sign(kind, p, k))
	s.files["lists/"+name+".json"] = b
	return b
}

func (s *shop) version(v string) Version {
	return Version{Version: v, Channel: "stable", Share: 100, Packages: []Package{s.pack(v)}}
}

func TestUPD01_T01_LearnsAboutVersions(t *testing.T) {
	s := newShop(t)
	s.publish(1, time.Now(), s.version("1.0.0"), s.version("1.1.0"), s.version("1.2.0"))
	if err := Fetch(t.Context(), s.d, "1.0.0", Versions); err != nil {
		t.Fatal(err)
	}
	st, err := LoadStatus(s.d)
	if err != nil {
		t.Fatal(err)
	}
	if o := st.Offer("1.0.0", "stable"); o == nil || o.Version != "1.2.0" {
		t.Fatalf("offered %+v", o)
	}
	if o := st.Offer("1.2.0", "stable"); o != nil {
		t.Fatalf("offered %+v to the newest", o)
	}
	if len(s.asked) != 1 || s.asked[0] != "/lists/versions.json nova/1.0.0 (stable)" {
		t.Fatalf("more was sent than version and channel: %q", s.asked)
	}
}

func TestUPD01_T04_OldForgedAndExpiredListsAreRefused(t *testing.T) {
	s := newShop(t)
	now := time.Now()
	older := s.publish(4, now.Add(-time.Hour), s.version("1.0.0"))
	newer := s.publish(5, now, s.version("1.1.0"))
	rel, _ := install.LoadRelease(s.d)
	if err := Accept(s.d, rel, Versions, newer); err != nil {
		t.Fatal(err)
	}
	if err := Accept(s.d, rel, Versions, older); !errors.Is(err, ErrOld) {
		t.Fatalf("an older list: %v", err)
	}
	if err := Accept(s.d, rel, Versions, s.publish(6, now.Add(-72*time.Hour))); !errors.Is(err, ErrOld) {
		t.Fatalf("a list from before the build: %v", err)
	}
	expired := List{Head: Head{Serial: 7, Created: now.Add(time.Second), Expires: now.Add(-time.Second)}}
	if err := Accept(s.d, rel, Versions, s.sign(KindVersions, "versions", expired, s.versions)); !errors.Is(err, ErrExpired) {
		t.Fatalf("an expired list: %v", err)
	}
	l := List{Head: Head{Serial: 9, Created: now.Add(time.Minute), Expires: now.Add(time.Hour)}}
	for name, b := range map[string][]byte{
		"another key":  s.sign(KindVersions, "versions", l, s.notices),
		"another kind": s.sign(KindNotices, "versions", l, s.versions),
		"changed":      bytes.Replace(s.sign(KindVersions, "versions", l, s.versions), []byte(`"payload":"ey`), []byte(`"payload":"fy`), 1),
		"nonsense":     []byte("{}"),
	} {
		if err := Accept(s.d, rel, Versions, b); !errors.Is(err, ErrSignature) {
			t.Errorf("%s: %v", name, err)
		}
	}
	st, _ := LoadStatus(s.d)
	if st.SeenVersions.Serial != 5 || st.List.Find("1.1.0") == nil || st.VersionsError == "" {
		t.Fatalf("the good list was lost: %+v", st)
	}
}

func TestStepsOfAReleaseAndSmallestVersion(t *testing.T) {
	st := Status{Share: 40, List: &List{Versions: []Version{
		{Version: "2.0.0", Channel: "stable", Share: 25}, {Version: "3.0.0", Channel: "stable", Share: 100, From: "2.0.0"},
		{Version: "1.5.0", Channel: "stable", Share: 41}, {Version: "9.0.0", Channel: "nightly", Share: 100}}}}
	if o := st.Offer("1.0.0", "stable"); o == nil || o.Version != "1.5.0" {
		t.Fatalf("%+v", o)
	}
	st.List.Versions[0].Critical = true
	if o := st.Offer("1.0.0", "stable"); o.Version != "2.0.0" {
		t.Fatalf("a critical correction goes to everyone at once: %+v", o)
	}
}

func TestReplacementOfAKeyIsAnnouncedByTheOther(t *testing.T) {
	s := newShop(t)
	pub, key, _ := ed25519.GenerateKey(nil)
	s.sign(KindNotices, "notices", Notices{Head: Head{Serial: 1, Created: time.Now(), Expires: time.Now().Add(time.Hour), NewVersionsKey: base64.StdEncoding.EncodeToString(pub)}}, s.notices)
	s.sign(KindVersions, "versions", List{Head: Head{Serial: 1, Created: time.Now(), Expires: time.Now().Add(time.Hour)}}, key)
	if err := Fetch(t.Context(), s.d, "1.0.0", Versions); !errors.Is(err, ErrSignature) {
		t.Fatalf("a key that was not announced: %v", err)
	}
	if err := Fetch(t.Context(), s.d, "1.0.0", NoticesAsked); err != nil {
		t.Fatal(err)
	}
	if err := Fetch(t.Context(), s.d, "1.0.0", Versions); err != nil {
		t.Fatal(err)
	}
}

func TestOnlyEncryptedAddresses(t *testing.T) {
	s := newShop(t)
	if err := os.WriteFile(filepath.Join(s.d.Config, "update.json"), []byte(`{"repository":"http://mirror.example"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Fetch(t.Context(), s.d, "1.0.0", Versions); err == nil || !strings.Contains(err.Error(), "not encrypted") {
		t.Fatal(err)
	}
}

func TestCompare(t *testing.T) {
	order := []string{"nonsense", "0.9.9", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.2", "1.0.0-alpha.10", "1.0.0-beta", "1.0.0", "1.0.1", "1.2.0", "1.10.0", "2.0.0"}
	for i := range order {
		for j := range order {
			if c := Compare(order[i], order[j]); (c < 0) != (i < j) || (c == 0) != (i == j) {
				t.Errorf("%s and %s: %d", order[i], order[j], c)
			}
		}
	}
	for _, v := range []string{"", "1", "1.2", "01.2.3", "1.2.3-", "1.2.3-a/b", "-1.0.0", "1.2.3; rm"} {
		if ValidVersion(v) {
			t.Errorf("%q is accepted", v)
		}
	}
}

// errCut stands for a power cut: nothing after it happens.
var errCut = errors.New("power cut")

// fake is a server whose package, records and running version are plain
// values, so that every state after an interruption can be looked at.
type fake struct {
	installed, running string
	records            string // which version wrote them last
	copies             map[string]string
	sick               map[string]bool
	trialFails         map[string]bool
	calls, cutAt       int
	healthy            int
	sickAfter          int
	crashing           string // this version ends again and again between two looks
	crashes            int
	away               atomic.Bool
	log                []string
	counts             map[string]Counts
	carryFails         bool
}

func (f *fake) Count(_ context.Context, records string) (Counts, error) {
	c, ok := f.counts[filepath.Base(records)]
	if !ok {
		c = f.counts["then"]
	}
	return c, nil
}

func (f *fake) act(name string) {
	f.log = append(f.log, name)
	if f.calls++; f.calls == f.cutAt {
		panic(errCut)
	}
}
func (f *fake) Format() string               { return "deb" }
func (f *fake) Free() (int64, error)         { return 1 << 30, nil }
func (f *fake) Answers(context.Context) bool { return !f.away.Load() } // asked by another goroutine
func (f *fake) Crashes(context.Context) (int, error) {
	if f.crashing != "" && f.running == f.crashing {
		f.crashes++
	}
	return f.crashes, nil
}
func (f *fake) SaveSelf(to string) error {
	f.act("save")
	return os.WriteFile(to, []byte("program"), 0o700)
}
func (f *fake) CopyLive(_ context.Context, to string) error {
	f.act("copy")
	return os.MkdirAll(to, 0o700)
}
func (f *fake) Extract(_ context.Context, pkg, to string) error {
	f.act("extract")
	b, err := os.ReadFile(pkg)
	if err != nil {
		return err
	}
	_ = os.MkdirAll(filepath.Dir(to), 0o755)
	return os.WriteFile(to, bytes.TrimPrefix(b, []byte("package ")), 0o600)
}
func (f *fake) Trial(_ context.Context, program, _ string) error {
	f.act("trial")
	b, err := os.ReadFile(program)
	if err == nil && f.trialFails[string(b)] {
		err = errors.New("the records cannot be read")
	}
	return err
}
func (f *fake) Install(_ context.Context, pkg string) error {
	f.act("install")
	b, err := os.ReadFile(pkg)
	if err != nil {
		return err
	}
	f.installed = strings.TrimPrefix(string(b), "package ")
	f.act("installed")
	return nil
}
func (f *fake) start() {
	// A version changes the form of the records and refuses newer ones.
	if Compare(f.records, f.installed) > 0 {
		f.running = ""
		return
	}
	f.running, f.records = f.installed, f.installed
}
func (f *fake) Restart(_ context.Context, between func() error) error {
	f.act("stop")
	f.away.Store(true)
	f.running = ""
	err := between()
	f.act("start")
	f.start()
	f.away.Store(f.running == "")
	f.act("started")
	return err
}
func (f *fake) CopyStopped(to string) error {
	f.act("copy stopped")
	f.copies[to] = f.records
	return os.MkdirAll(to, 0o700)
}
func (f *fake) Restore(from, _ string) error {
	f.act("restore")
	r, ok := f.copies[from]
	if !ok {
		return errors.New("no copy")
	}
	f.records = r
	f.act("restored")
	return nil
}
func (f *fake) Carry(_ context.Context, present string, tunnel bool) error {
	_, ok := f.copies[present]
	f.act(fmt.Sprintf("carry %v %v", ok, tunnel))
	if f.carryFails {
		return errors.New("the records have another form")
	}
	return nil
}
func (f *fake) Healthy(_ context.Context, v string, _ time.Duration) error {
	f.healthy++
	if f.running != v {
		return fmt.Errorf("version %q answers instead of %s", f.running, v)
	}
	if f.sick[v] && f.healthy > f.sickAfter {
		return errors.New("it does not answer")
	}
	return nil
}

func world(t *testing.T) (*shop, *fake, *exchange) {
	t.Helper()
	s := newShop(t)
	s.publish(1, time.Now(), s.version("1.0.0"), s.version("2.0.0"))
	if err := Fetch(t.Context(), s.d, "1.0.0", Versions); err != nil {
		t.Fatal(err)
	}
	f := &fake{installed: "1.0.0", running: "1.0.0", records: "1.0.0", copies: map[string]string{}, sick: map[string]bool{}, trialFails: map[string]bool{}}
	return s, f, &exchange{d: s.d, own: "1.0.0", m: f, log: slog.New(slog.DiscardHandler), step: time.Millisecond}
}

func (x *exchange) phaseNow(t *testing.T) State {
	t.Helper()
	st, err := LoadState(x.d)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// watched shortens the time of watching without changing its limits.
func quick(x *exchange, f *fake) context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for ctx.Err() == nil {
			if st, _ := LoadState(x.d); st.Phase == Watched {
				time.Sleep(50 * time.Millisecond)
				cancel()
			}
			time.Sleep(time.Millisecond)
		}
	}()
	return ctx
}

func TestUPD02_T01_Update(t *testing.T) {
	_, f, x := world(t)
	err := x.run(quick(x, f), Task{Do: "install", Version: "2.0.0", WatchMin: 2})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	st := x.phaseNow(t)
	if st.Phase != Watched || f.running != "2.0.0" || st.Records == "" || f.copies[st.Records] != "1.0.0" {
		t.Fatalf("%+v %+v", st, f)
	}
	// The time of watching is over.
	x.st.WatchEnds = time.Now()
	if err := x.keep(); err != nil {
		t.Fatal(err)
	}
	s, _ := LoadStatus(x.d)
	if p := s.Previous; p == nil || p.Version != "1.0.0" || fits(p.File, Package{Size: 13, SHA256: sum("package 1.0.0")}) != nil {
		t.Fatalf("the version before is not stored: %+v", s.Previous)
	}
	if _, err := os.Stat(file(x.d, "program")); err == nil {
		t.Fatal("the mark of an unfinished update is still there")
	}
}

func sum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func TestUPD02_T02_TrialFails(t *testing.T) {
	_, f, x := world(t)
	f.trialFails["2.0.0"] = true
	if err := x.run(t.Context(), Task{Do: "install", Version: "2.0.0", WatchMin: 5}); err == nil {
		t.Fatal("no error")
	}
	if st := x.phaseNow(t); st.Phase != Failed || st.Code != "UPD-02-E1" || f.running != "1.0.0" || strings.Contains(strings.Join(f.log, " "), "install") {
		t.Fatalf("%+v %v", st, f.log)
	}
}

func TestUPD02_T03_ReturnsByItself(t *testing.T) {
	for name, after := range map[string]int{"at once": 0, "while it is watched": 5} {
		t.Run(name, func(t *testing.T) {
			_, f, x := world(t)
			f.sick["2.0.0"], f.sickAfter = true, after
			err := x.run(t.Context(), Task{Do: "install", Version: "2.0.0", WatchMin: 2})
			if err == nil || !strings.Contains(err.Error(), "NOVA returned to the version before.") {
				t.Fatal(err)
			}
			if st := x.phaseNow(t); st.Phase != Returned || st.Code != "UPD-02-E2" || st.Reason != "it does not answer" || f.running != "1.0.0" || f.installed != "1.0.0" || f.records != "1.0.0" {
				t.Fatalf("%+v %+v", st, f)
			}
		})
	}
}

func TestUPD02_T03_EndsBetweenTheLooks(t *testing.T) {
	_, f, x := world(t)
	f.crashing = "2.0.0"
	err := x.run(quick(x, f), Task{Do: "install", Version: "2.0.0", WatchMin: 2})
	if err == nil || x.st.Phase != Returned || f.running != "1.0.0" || !strings.Contains(x.st.Reason, "ended by themselves 3 times") {
		t.Fatalf("%v %+v %s", err, x.st, f.running)
	}
}

func TestUPD02_T06_UnfittingValues(t *testing.T) {
	_, _, x := world(t)
	for _, n := range []int{0, 1, 61} {
		if err := x.run(t.Context(), Task{Do: "install", Version: "2.0.0", WatchMin: n}); err == nil {
			t.Fatal(n)
		}
	}
}

func TestUPD02_T09_GoBack(t *testing.T) {
	for _, reads := range []bool{true, false} {
		_, f, x := world(t)
		_ = x.run(quick(x, f), Task{Do: "install", Version: "2.0.0", WatchMin: 2})
		x.st.WatchEnds = time.Now()
		if err := x.keep(); err != nil {
			t.Fatal(err)
		}
		f.trialFails["1.0.0"] = !reads
		f.records = "2.0.0"
		if reads {
			f.records = "1.0.0" // the form is the same in both
		}
		y := &exchange{d: x.d, own: "2.0.0", m: f, log: x.log, step: time.Millisecond}
		f.log = nil
		if err := y.run(quick(y, f), Task{Do: "back", Version: "1.0.0", WatchMin: 2}); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if restored := strings.Contains(strings.Join(f.log, " "), "restored"); f.running != "1.0.0" || restored == reads {
			t.Fatalf("running %s, old records used: %v", f.running, restored)
		}
	}
}

func TestChangedPackageIsRefused(t *testing.T) {
	s, f, x := world(t)
	s.files["deb/2.0.0.deb"] = []byte("package 6.6.6")
	if err := x.run(t.Context(), Task{Do: "install", Version: "2.0.0", WatchMin: 5}); err == nil || f.installed != "1.0.0" || len(f.log) != 0 {
		t.Fatal(err, f.log)
	}
	if l, _ := filepath.Glob(file(x.d, "packages/2*")); len(l) != 0 {
		t.Fatalf("the changed package stayed: %v", l)
	}
}

func TestNoUpdateWithoutAWayBack(t *testing.T) {
	s, f, x := world(t)
	delete(s.files, "deb/1.0.0.deb")
	if err := x.run(t.Context(), Task{Do: "install", Version: "2.0.0", WatchMin: 5}); err == nil || !strings.Contains(err.Error(), "way back") || len(f.log) != 0 {
		t.Fatal(err, f.log)
	}
}

// TestPowerCutAnywhere cuts the power at every single step, also during the
// return, and starts the machine again. Afterwards one whole version runs
// with the records that belong to it.
func TestPowerCutAnywhere(t *testing.T) {
	for _, sick := range []bool{false, true} {
		for cut := 1; ; cut++ {
			_, f, x := world(t)
			f.sick["2.0.0"] = sick
			f.cutAt = cut
			ctx := quick(x, f)
			was := cutShort(func() { _ = x.run(ctx, Task{Do: "install", Version: "2.0.0", WatchMin: 2}) })
			if !was {
				break
			}
			for restarts := 0; was; restarts++ {
				switch restarts {
				case 0:
					f.cutAt = f.calls + 2 // and once more while it recovers
				case 1:
					f.cutAt = 0
				}
				f.running = ""
				y := &exchange{d: x.d, own: "1.0.0", m: f, log: x.log, step: time.Millisecond}
				was = cutShort(func() {
					if _, err := os.Stat(file(x.d, "program")); err == nil {
						if err := y.settle(context.Background(), true); err != nil {
							t.Errorf("cut %d: settle: %v", cut, err)
						}
					}
					f.start()
					if _, err := os.Stat(file(x.d, "program")); err == nil {
						_ = y.resume(quick(y, f))
					}
				})
			}
			st := x.phaseNow(t)
			if f.running != f.installed || f.records != f.running || (f.running == "2.0.0") != (st.Phase == Watched) {
				t.Fatalf("sick %v, cut %d (%s): %+v, state %+v", sick, cut, f.log[cut-1], f, st)
			}
			if cut > 100 {
				t.Fatal("no end")
			}
		}
	}
}

func cutShort(fn func()) (cut bool) {
	defer func() {
		if v := recover(); v != nil {
			if v != errCut { //nolint:errorlint // the same value
				panic(v)
			}
			cut = true
		}
	}()
	fn()
	return false
}

func TestCpio(t *testing.T) {
	var b bytes.Buffer
	add := func(name, body string) {
		fmt.Fprintf(&b, "070701%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X", 1, 0o100755, 0, 0, 1, 0, len(body), 0, 0, 0, 0, len(name)+1, 0)
		b.WriteString(name + "\x00")
		for b.Len()%4 != 0 {
			b.WriteByte(0)
		}
		b.WriteString(body)
		for b.Len()%4 != 0 {
			b.WriteByte(0)
		}
	}
	add("./usr/lib/x", "12345")
	add("./usr/bin/nova", "the program")
	add("TRAILER!!!", "")
	var out bytes.Buffer
	if err := fromCpio(bytes.NewReader(b.Bytes()), "/usr/bin/nova", &out); err != nil || out.String() != "the program" {
		t.Fatal(err, out.String())
	}
	if err := fromCpio(bytes.NewReader(b.Bytes()), "/usr/bin/other", io.Discard); err == nil {
		t.Fatal("a missing file is not reported")
	}
}

func FuzzCpio(f *testing.F) {
	f.Add([]byte("070701"))
	f.Fuzz(func(_ *testing.T, b []byte) { _ = fromCpio(bytes.NewReader(b), "/usr/bin/nova", io.Discard) })
}

func FuzzList(f *testing.F) {
	pub, key, _ := ed25519.GenerateKey(nil)
	good, _ := json.Marshal(Sign(KindVersions, []byte(`{"serial":1}`), key))
	f.Add(good)
	f.Add([]byte("{}"))
	f.Fuzz(func(t *testing.T, b []byte) {
		var l List
		if open(KindVersions, b, []ed25519.PublicKey{pub}, &l) == nil && l.Serial != 1 {
			t.Fatal("something was accepted that was not signed")
		}
	})
}

func FuzzCompare(f *testing.F) {
	f.Add("1.0.0", "1.0.0-a.1")
	f.Fuzz(func(t *testing.T, a, b string) {
		if x, y := Compare(a, b), Compare(b, a); (x < 0) != (y > 0) || (x == 0) != (y == 0) {
			t.Fatalf("%q %q: %d %d", a, b, x, y)
		}
	})
}
