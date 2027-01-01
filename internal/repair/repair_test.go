package repair

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/updater"
)

const (
	program = "/usr/bin/nova"
	unit    = "/usr/lib/systemd/system/nova-web.service"
	rules   = "/usr/lib/sysusers.d/nova.conf"
)

// bench is a server in a folder, whose package is a map.
type bench struct {
	t    *testing.T
	s    *Server
	pkg  map[string]string
	off  map[string]string
	gone map[string]bool
	disk string
	did  []string
	sick error
	none bool // the package can neither be found nor fetched
}

func (b *bench) Account(n string) bool { return !b.gone[n] }
func (b *bench) Enabled(_ context.Context, u string) string {
	if s := b.off[u]; s != "" {
		return s
	}
	return "enabled"
}
func (b *bench) Disk(...string) string { return b.disk }
func (b *bench) Unpack(_ context.Context, _ string, want []string, dir string) (map[string]string, error) {
	out := map[string]string{}
	for i, w := range want {
		if c, ok := b.pkg[w]; ok {
			p := filepath.Join(dir, string(rune('a'+i)))
			if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
				return nil, err
			}
			out[w] = p
		}
	}
	return out, nil
}
func (b *bench) Fetch(context.Context) error {
	b.did = append(b.did, "fetch")
	if b.none {
		return errors.New("no way out")
	}
	p := updater.PackageFile(b.s.Dirs, b.s.Version, "deb")
	return errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, nil, 0o600))
}
func (b *bench) MakeAccounts(context.Context) error { b.did = append(b.did, "accounts"); return nil }
func (b *bench) MakeFolders() error                 { b.did = append(b.did, "folders"); return nil }
func (b *bench) GiveBack() error                    { b.did = append(b.did, "give back"); return nil }
func (b *bench) Units(_ context.Context, unmask, enable []string) error {
	b.did = append(b.did, strings.TrimSpace("units "+strings.Join(append(unmask, enable...), ",")))
	return nil
}
func (b *bench) Restart(_ context.Context, u []string) error {
	if u == nil {
		u = []string{"all"}
	}
	b.did = append(b.did, "restart "+strings.Join(u, ","))
	return nil
}
func (b *bench) Healthy(context.Context) error { b.did = append(b.did, "health"); return b.sick }

func (b *bench) write(path, text string, mode os.FileMode) {
	b.t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o755), os.WriteFile(path, []byte(text), mode), os.Chmod(path, mode)); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bench) read(p string) string { x, _ := os.ReadFile(b.s.path(p)); return string(x) }

func place(t *testing.T) *bench {
	t.Helper()
	root := t.TempDir()
	d := paths.Dev(t.TempDir())
	b := &bench{t: t, off: map[string]string{}, gone: map[string]bool{}, pkg: map[string]string{program: "\x7fELF the program", unit: "[Service]\nUser=nova-web\n", rules: "u nova-web\n"}}
	b.s = &Server{Dirs: d, Version: "1.0.0", sys: b, root: root, uid: os.Getuid(), coreUID: func() (int, bool) { return os.Getuid(), true }, now: time.Now, wait: time.Millisecond}
	m := install.Manifest{Package: "nova-desktop"}
	rec := install.Record{Version: "1.0.0", Items: []install.Item{{Kind: "account", Name: "nova-web"}, {Kind: "unit", Name: "nova-web.service"}}}
	for _, p := range []string{program, unit, rules} {
		b.write(root+p, b.pkg[p], mode(p))
		sum, err := checksum(root + p)
		if err != nil {
			t.Fatal(err)
		}
		m.Files = append(m.Files, install.File{Path: p, SHA256: sum})
		rec.Items = append(rec.Items, install.Item{Kind: "file", Name: p, SHA256: sum})
	}
	for p, mode := range map[string]os.FileMode{d.Config: 0o755, d.State: 0o755, d.Core(): 0o700, filepath.Dir(d.TicketKey()): 0o700} {
		if err := errors.Join(os.MkdirAll(p, mode), os.Chmod(p, mode)); err != nil {
			t.Fatal(err)
		}
	}
	for _, k := range []string{d.MasterKey(), d.TicketKey(), d.TicketPublic()} {
		b.write(k, "key", 0o600)
	}
	x, _ := json.Marshal(m)
	b.write(filepath.Join(d.Lib, "manifest.json"), string(x), 0o644)
	b.pkg[filepath.Join(d.Lib, "manifest.json")] = string(x)
	if err := rec.Save(d); err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *bench) names(r Report) string {
	out := []string{}
	for _, f := range r.Findings {
		out = append(out, f.Kind+" "+filepath.Base(f.Name)+" "+f.Problem)
	}
	slices.Sort(out)
	return strings.Join(out, "; ")
}

func (b *bench) check() Report {
	b.t.Helper()
	r, err := b.s.Check(b.t.Context())
	if err != nil {
		b.t.Fatal(err)
	}
	return r
}

func TestINS15_T01_PutsBackWhatIsMissingOrDamaged(t *testing.T) {
	b := place(t)
	_ = os.Remove(b.s.path(program))
	b.write(b.s.path(rules), strings.Repeat("\x00", 11), 0o644)
	if err := os.Chmod(b.s.path(unit), 0o666); err != nil {
		t.Fatal(err)
	}
	if got := b.names(b.check()); got != "file nova missing; file nova.conf damaged; rights nova-web.service rights" {
		t.Fatal(got)
	}
	d, err := b.s.Files(t.Context(), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if r := b.check(); len(r.Findings) != 0 || len(r.Kept) != 1 {
		t.Fatalf("%+v", r)
	}
	if got := strings.Join(b.did, "; "); got != "fetch; restart all; health" {
		t.Fatal(got)
	}
	if k, _ := os.ReadFile(filepath.Join(d.Kept, rules)); len(k) != 11 || len(d.PutBack) != 3 {
		t.Fatalf("the replaced file is not kept: %+v", d)
	}
	if l, err := Last(b.s.Dirs); err != nil || l.ID != d.ID || len(l.PutBack) != 3 {
		t.Fatalf("%v %+v", err, l)
	}
}

func TestINS15_T03_EditedByHandIsAskedFor(t *testing.T) {
	b := place(t)
	mine := "[Service]\nUser=nova-web\nNice=5\n"
	b.write(b.s.path(unit), mine, 0o644)
	r := b.check()
	if len(r.Findings) != 1 || !r.Findings[0].Choice || r.Findings[0].Problem != "edited" {
		t.Fatalf("%+v", r)
	}
	d, err := b.s.Files(t.Context(), Options{})
	if err != nil || len(d.Left) != 1 || len(b.did) != 0 || b.read(unit) != mine {
		t.Fatalf("%v %+v %v", err, d, b.did)
	}
	d, err = b.s.Files(t.Context(), Options{Put: []string{unit}})
	if err != nil || b.read(unit) != b.pkg[unit] || strings.Join(d.Restart, " ") != "nova-web.service" {
		t.Fatalf("%v %+v", err, d)
	}
	if k, _ := os.ReadFile(filepath.Join(d.Kept, unit)); string(k) != mine {
		t.Fatal("the edited version is lost")
	}
}

func TestINS15_T04_FailingDisk(t *testing.T) {
	b := place(t)
	_ = os.Remove(b.s.path(program))
	b.disk = "sda counted 3 errors"
	_, err := b.s.Files(t.Context(), Options{})
	if fault.From(err).Code != "INS-15-E3" || len(b.did) != 0 {
		t.Fatalf("%v %v", err, b.did)
	}
}

func TestINS15_T05_WaitsForAnUpdate(t *testing.T) {
	b := place(t)
	if err := os.MkdirAll(updater.Dir(b.s.Dirs), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(updater.Dir(b.s.Dirs), "state.json")
	if err := install.WriteJSON(file, updater.State{ID: "1", Phase: updater.Switching}, 0o644); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	var say bytes.Buffer
	if _, err := b.s.Files(ctx, Options{Say: &say}); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(say.String(), "being updated") {
		t.Fatalf("%v %s", err, say.String())
	}
	if err := install.WriteJSON(file, updater.State{ID: "1", Phase: updater.Kept}, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Files(t.Context(), Options{}); err != nil {
		t.Fatal(err)
	}
}

func TestINS15_T06_NothingIsWrong(t *testing.T) {
	b := place(t)
	d, err := b.s.Files(t.Context(), Options{})
	if err != nil || len(d.PutBack)+len(d.Found)+len(b.did) != 0 {
		t.Fatalf("%v %+v %v", err, d, b.did)
	}
	if l, _ := Last(b.s.Dirs); l.ID != "" {
		t.Fatal("a repair that did nothing is reported")
	}
}

func TestINS15_AccountsFoldersAndUnits(t *testing.T) {
	b := place(t)
	b.gone["nova-web"], b.off["nova-web.service"] = true, "masked"
	if err := os.Chmod(b.s.Dirs.Core(), 0o755); err != nil {
		t.Fatal(err)
	}
	d, err := b.s.Files(t.Context(), Options{})
	if err != nil || strings.Join(b.did, "; ") != "accounts; folders; give back; restart all; health" || len(d.Left) != 1 {
		t.Fatalf("%v %+v %v", err, d, b.did)
	}
	b.did, b.gone = nil, nil
	_ = os.Chmod(b.s.Dirs.Core(), 0o700)
	b.off["nova-web.service"] = "disabled"
	if _, err := b.s.Files(t.Context(), Options{}); err != nil || strings.Join(b.did, "; ") != "units nova-web.service; restart nova-web.service; health" {
		t.Fatalf("%v %v", err, b.did)
	}
}

func TestINS15_MasterKeyIsNeverMade(t *testing.T) {
	b := place(t)
	_ = os.Remove(b.s.Dirs.MasterKey())
	b.gone["nova-web"] = true
	d, err := b.s.Files(t.Context(), Options{})
	if err != nil || slices.Contains(b.did, "folders") || len(d.Left) != 1 || d.Left[0].Kind != Key {
		t.Fatalf("%v %+v %v", err, d, b.did)
	}
}

func TestINS15_ManifestComesBackOnlyIfItFitsTheRecord(t *testing.T) {
	b := place(t)
	m := filepath.Join(b.s.Dirs.Lib, "manifest.json")
	good := b.pkg[m]
	b.s.root = "" // this file is named with its full path
	for _, p := range []string{program, unit, rules} {
		delete(b.pkg, p)
	}
	rec, _ := install.LoadRecord(b.s.Dirs)
	keep := rec.Items[:0]
	for _, it := range rec.Items {
		if it.Kind != "file" {
			keep = append(keep, it)
		}
	}
	other := filepath.Join(t.TempDir(), "x.conf")
	b.write(other, "x\n", 0o644)
	sum, _ := checksum(other)
	rec.Items = append(keep, install.Item{Kind: "file", Name: other, SHA256: sum})
	if err := rec.Save(b.s.Dirs); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Files(t.Context(), Options{}); fault.From(err).Code != "INS-NO-PACKAGE" {
		t.Fatalf("a manifest of another version was placed: %v", err)
	}
	x, _ := json.Marshal(install.Manifest{Files: []install.File{{Path: other, SHA256: sum}}})
	b.pkg[m] = string(x)
	if _, err := b.s.Files(t.Context(), Options{}); err != nil {
		t.Fatal(err)
	}
	if now, _ := os.ReadFile(m); string(now) == good || len(b.check().Findings) != 0 {
		t.Fatal("the manifest was not put back")
	}
}

func TestINS15_ForeignPackageIsRefused(t *testing.T) {
	b := place(t)
	_ = os.Remove(b.s.path(program))
	b.pkg[program] = "\x7fELF something else"
	_, err := b.s.Files(t.Context(), Options{From: "/tmp/other.deb"})
	if f := fault.From(err); f.Code != "INS-NO-PACKAGE" || !strings.Contains(f.Detail, "differs from the install record") {
		t.Fatal(err)
	}
	if b.read(program) != "" || len(b.did) != 0 {
		t.Fatal("something was changed")
	}
	if l, _ := os.ReadDir(Dir(b.s.Dirs)); len(l) != 0 {
		t.Fatalf("left behind: %v", l)
	}
}

func TestINS15_T07_UnfittingValues(t *testing.T) {
	b := place(t)
	b.write(b.s.path("/etc/passwd"), "root\n", 0o644)
	for _, p := range []string{"/etc/passwd", program, "", "../x"} {
		if _, err := b.s.Files(t.Context(), Options{Put: []string{p}}); fault.From(err).Code != "INVALID" {
			t.Errorf("%q: %v", p, err)
		}
	}
	rec, _ := install.LoadRecord(b.s.Dirs)
	rec.Items = []install.Item{{Kind: "file", Name: "../../etc/passwd", SHA256: "x"}, {Kind: "file", Name: "/usr/../etc/shadow", SHA256: "x"}}
	if err := rec.Save(b.s.Dirs); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Check(t.Context()); fault.From(err).Code != "INS-NO-RECORD" {
		t.Fatal(err)
	}
}

func TestINS15_ALinkInTheWayIsNotFollowed(t *testing.T) {
	b := place(t)
	victim := filepath.Join(t.TempDir(), "victim")
	b.write(victim, "precious", 0o644)
	_ = os.Remove(b.s.path(rules))
	if err := os.Symlink(victim, b.s.path(rules)); err != nil {
		t.Fatal(err)
	}
	if _, err := b.s.Files(t.Context(), Options{}); err != nil {
		t.Fatal(err)
	}
	if x, _ := os.ReadFile(victim); string(x) != "precious" || b.read(rules) != b.pkg[rules] {
		t.Fatal("the link was followed")
	}
}

func TestINS15_T09_ReplacedFilesStaySevenDays(t *testing.T) {
	b := place(t)
	now := time.Now()
	fresh, old := now.Add(-6*24*time.Hour).UTC().Format(stamp), now.Add(-8*24*time.Hour).UTC().Format(stamp)
	for _, n := range []string{fresh, old, "other"} {
		_ = os.MkdirAll(filepath.Join(Dir(b.s.Dirs), n), 0o755)
	}
	b.s.forget()
	l, _ := os.ReadDir(Dir(b.s.Dirs))
	if len(l) != 2 || l[0].Name() != fresh {
		t.Fatalf("%v", l)
	}
}

func TestINS15_FailedHealthIsReported(t *testing.T) {
	b := place(t)
	_ = os.Remove(b.s.path(program))
	b.sick = errors.New("no answer")
	d, err := b.s.Files(t.Context(), Options{})
	if err == nil || d.Problems == "" {
		t.Fatalf("%v %+v", err, d)
	}
}
