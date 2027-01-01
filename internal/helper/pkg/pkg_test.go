package pkg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	"github.com/nova-desktop/nova/internal/paths"
)

// tape answers with recordings. The first line whose words all occur in the
// call wins; what is not on the tape fails the test.
type tape struct {
	t     *testing.T
	lines []answer
	calls []string
}
type answer struct {
	words, text string
	fails       bool
}

func (p *tape) answer(argv []string) (string, error) {
	call := strings.Join(argv, " ")
	p.calls = append(p.calls, call)
	for _, l := range p.lines {
		if !slices.ContainsFunc(strings.Fields(l.words), func(w string) bool { return !strings.Contains(call, w) }) {
			if l.fails {
				return l.text, &outside.ExitError{Err: errors.New("exit status 1")}
			}
			return l.text, nil
		}
	}
	p.t.Errorf("not on the tape: %s", call)
	return "", errors.New("not on the tape")
}
func (p *tape) ask(_ context.Context, argv ...string) (string, error) { return p.answer(argv) }
func (p *tape) run(_ context.Context, _ time.Duration, _ string, argv ...string) (string, error) {
	return p.answer(argv)
}

// recorded takes one answer out of the file with the answers of a real
// Rocky Linux 9.9 (dnf 4.14).
func recorded(t *testing.T, file, call string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	_, s, ok := strings.Cut(string(b), "=== "+call+"\n")
	if !ok {
		t.Fatalf("not recorded: %s", call)
	}
	s, _, _ = strings.Cut(s, "\n=== ")
	if i := strings.LastIndex(s, "\n--- "); i >= 0 {
		s = s[:i]
	}
	return s
}

func put(t *testing.T, root, p, text string) {
	t.Helper()
	f := filepath.Join(root, p)
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func refusal(t *testing.T, err error, code string) *fault.Fault {
	t.Helper()
	if err == nil || fault.From(err).Code != code {
		t.Fatalf("got %v, wanted %s", err, code)
	}
	return fault.From(err)
}

func listed(l []pkgapi.Part) string {
	o := []string{}
	for _, x := range l {
		o = append(o, strings.Trim(x.Name+" "+x.From+">"+x.To, " "))
	}
	return strings.Join(o, "; ")
}

func TestVersions(t *testing.T) {
	for _, l := range [][]string{{"1.0~rc1", "1.0", "1.0-1", "1.0-1ubuntu1", "1.0a", "1.1", "1.10", "1:0.1"}} {
		for i := range l {
			for j := range l {
				got := newer(l[i], l[j])
				if (got > 0) != (i > j) || (got < 0) != (i < j) {
					t.Errorf("%s and %s: %d", l[i], l[j], got)
				}
			}
		}
	}
}

// Everything that could be an option, a path, a pattern or an instruction.
func TestHostileNames(t *testing.T) {
	for _, n := range []string{"", "-y", "--purge", "a b", "a;b", "a$(x)", "a`x`", "../a", "/tmp/a.deb", "./a", "a*", "a?", "a[b]", "a=1", "a/stable", "vim-", "a\n", "a\x00", "^a", "~nvim", "@group", "a|b", "ä", strings.Repeat("a", 200), "a:", "a:b:c", "(a)"} {
		if pkgapi.ValidName(n) {
			t.Errorf("%q counts as a name", n)
		}
	}
	for _, n := range []string{"g++", "libstdc++6", "libc6:i386", "python3.12", "NetworkManager", "java-21-openjdk", "0ad"} {
		if !pkgapi.ValidName(n) {
			t.Errorf("%q is a name", n)
		}
	}
	for _, v := range []string{"", "-1", "1 2", "1;2", "1/2", "*", "1\n", "$x", "1=2"} {
		if pkgapi.ValidVersion(v) {
			t.Errorf("%q counts as a version", v)
		}
	}
}

// No operation calls any program or writes anything with a hostile value.
func TestHostileOperations(t *testing.T) {
	p := &tape{t: t}
	h := &helper{d: paths.Dev(t.TempDir()), root: at(t.TempDir()), f: func() (family, error) { return &apt{s: p}, nil }, now: time.Now, free: func() int64 { return 1 << 40 },
		scan:  func(context.Context, []string) (*pkgapi.Running, error) { t.Error("scanned"); return nil, nil },
		begin: func(context.Context, string) error { t.Error("began"); return nil }}
	ctx := t.Context()
	for _, n := range []string{"-y", "a b", "../x", "a=1", "vim-", "a;reboot", "*"} {
		for _, do := range []string{"install", "update", "remove", "back"} {
			_, err := h.preview(ctx, pkgapi.PreviewIn{Do: do, Packages: []pkgapi.Exact{{Name: n, Version: "1"}}})
			refusal(t, err, "INVALID")
		}
		for _, w := range []string{"changes", "running", "search"} {
			_, err := h.look(ctx, pkgapi.LookIn{What: w, Names: []string{n}})
			refusal(t, err, "INVALID")
		}
		if !pkgapi.ValidVersion(n) {
			_, err := h.preview(ctx, pkgapi.PreviewIn{Do: "install", Packages: []pkgapi.Exact{{Name: "vim", Version: n}}})
			refusal(t, err, "INVALID")
		}
		_, err := h.apply(ctx, "x", pkgapi.ApplyIn{Plan: n, Do: "install"})
		refusal(t, err, "INVALID")
	}
	for _, in := range []pkgapi.PreviewIn{{Do: "upgrade", Packages: []pkgapi.Exact{{Name: "a"}}}, {Do: "install"}, {Do: "install", Packages: []pkgapi.Exact{{Name: "a"}}, Purge: true}, {Do: "remove", Packages: []pkgapi.Exact{{Name: "a"}}, Recommended: true}, {Do: "back", Packages: []pkgapi.Exact{{Name: "a"}}}} {
		_, err := h.preview(ctx, in)
		refusal(t, err, "INVALID")
	}
	_, err := h.preview(ctx, pkgapi.PreviewIn{Do: "install", Packages: make([]pkgapi.Exact, pkgapi.MostNames+1)})
	refusal(t, err, "INVALID")
	_, err = h.preview(ctx, pkgapi.PreviewIn{Do: "remove", Packages: []pkgapi.Exact{{Name: pkgapi.Own}}})
	refusal(t, err, "PKG-NOVA")
	_, err = h.apply(ctx, "x", pkgapi.ApplyIn{Plan: strings.Repeat("a", 24), Do: "install"})
	refusal(t, err, "PKG-PLAN-OLD")
	for _, w := range []string{"-o", "a b", "", "a*", strings.Repeat("x", 61), "a\n"} {
		_, err := h.look(ctx, pkgapi.LookIn{What: "search", Words: []string{w}})
		refusal(t, err, "INVALID")
	}
	_, err = h.look(ctx, pkgapi.LookIn{What: "passwd"})
	refusal(t, err, "INVALID")
	if len(p.calls) != 0 {
		t.Error(p.calls)
	}
}

const ubuntuSources = "Types: deb\nURIs: http://archive.ubuntu.com/ubuntu/\nSuites: noble noble-updates\nComponents: main universe\nSigned-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg\n\nTypes: deb\nURIs: http://security.ubuntu.com/ubuntu/\nSuites: noble-security\nComponents: main\nSigned-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg\n"

func debianRoot(t *testing.T) string {
	root := t.TempDir()
	put(t, root, "/etc/os-release", "PRETTY_NAME=\"Ubuntu 24.04.5 LTS\"\nVERSION_CODENAME=noble\nVERSION_ID=\"24.04\"\nID=ubuntu\n")
	put(t, root, "/etc/apt/sources.list.d/ubuntu.sources", ubuntuSources)
	return root
}

func row2(name, version, essential string) string {
	return "installed\tinstall\t" + name + "\tamd64\t" + version + "\t100\t" + essential + "\tno\toptional\tsomething\n"
}

// PKG-03: kinds, the order of distribution, and what is held back.
func TestPKG03_AptUpdates(t *testing.T) {
	offers := func(n, have, want, from string) string {
		return n + ":\n  Installed: " + have + "\n  Candidate: " + want + "\n  Version table:\n     " + want + " 500\n        500 http://archive.ubuntu.com/ubuntu noble-updates/main amd64 Packages\n" + from + " *** " + have + " 100\n        100 /var/lib/dpkg/status\n"
	}
	p := &tape{t: t, lines: []answer{
		{words: "dpkg-query", text: row2("curl", "8.5-1", "no") + row2("vim", "9.0-1", "no") + row2("zlib", "1.3-1", "no") + row2("same", "1", "no") + row2("nova-desktop", "1.0.0", "no") + strings.Replace(row2("kept", "1", "no"), "\tinstall", "\thold", 1)},
		// A correction came after the security update: it stays one (PKG-R1).
		{words: "apt-cache policy", text: offers("curl", "8.5-1", "8.5-3", "     8.5-2 500\n        500 http://security.ubuntu.com/ubuntu noble-security/main amd64 Packages\n") + offers("vim", "9.0-1", "9.1-1", "") + offers("zlib", "1.3-1", "1.3-2", "") + offers("same", "1", "1", "") + offers("nova-desktop", "1.0.0", "1.1.0", "") + offers("kept", "1", "2", "")},
		{words: "--simulate upgrade", text: "The following upgrades have been deferred due to phasing:\n  zlib\nThe following packages have been kept back:\n  vim\nInst curl [8.5-1] (8.5-3 Ubuntu:24.04/noble-updates [amd64])\n"},
		{words: "apt-cache show", text: "Package: curl\nVersion: 8.5-3\nArchitecture: amd64\nSize: 226000\nInstalled-Size: 534\nDescription-en: transfer data\n"},
	}}
	l, err := (&apt{s: p, at: at(debianRoot(t))}).updates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, u := range l {
		got = append(got, u.Name+" "+u.Kind+" "+u.Waits)
	}
	if want := []string{"curl security ", "vim version needs-more", "zlib repair steps", "kept version held"}; !slices.Equal(got, want) {
		t.Errorf("%q", got)
	}
	if l[0].Size != 226000 || l[0].Summary != "transfer data" || l[0].Source == "" {
		t.Errorf("%+v", l[0])
	}
}

// What is installed is named with its exact version, and nothing else.
func TestExactWords(t *testing.T) {
	plan := &pkgapi.Plan{Do: pkgapi.Install, Install: []pkgapi.Part{{Name: "nginx", To: "1.24-2"}}, Remove: []pkgapi.Part{{Name: "apache2", From: "2"}}}
	a := strings.Join((&apt{}).words(plan, pkgapi.ApplyIn{}, carry), " ")
	if !strings.HasSuffix(a, " install -- nginx=1.24-2 apache2-") || strings.Contains(a, "--no-remove") || !strings.Contains(a, "--force-confold") || strings.Contains(a, "allow-unauthenticated") {
		t.Error(a)
	}
	plan.Remove = nil
	if a = strings.Join((&apt{}).words(plan, pkgapi.ApplyIn{New: true}, carry), " "); !strings.Contains(a, "--no-remove") || !strings.Contains(a, "--force-confnew") {
		t.Error(a)
	}
	d := strings.Join((&dnf{}).words(&pkgapi.Plan{Do: pkgapi.Updates, Update: []pkgapi.Part{{Name: "expat", Arch: "aarch64", To: "2.5.0-9.el9_9.11"}}}, pkgapi.ApplyIn{}, carry), " ")
	if !strings.HasSuffix(d, "--assumeyes install expat-0:2.5.0-9.el9_9.11.aarch64") || strings.Contains(d, "nogpgcheck") {
		t.Error(d)
	}
}

func TestDnfTables(t *testing.T) {
	d := &dnf{}
	i, u, r := d.read(recorded(t, "dnf-change.txt", "dnf -C --assumeno --setopt=install_weak_deps=False install nginx"))
	if len(i) != 13 || len(u)+len(r) != 0 || i[0].Name != "nginx" || i[0].To != "2:1.20.1-32.el9_9.2.rocky.0.1" || i[0].Arch != "aarch64" {
		t.Errorf("%+v", i)
	}
	_, u, _ = d.read(recorded(t, "dnf-change.txt", "dnf -C --assumeno upgrade glibc-0:2.34-290.el9_9.3.aarch64 expat-0:2.5.0-9.el9_9.11.aarch64"))
	if len(u) != 4 || u[0].To != "2.5.0-9.el9_9.11" {
		t.Errorf("%+v", u)
	}
	// Long names push the rest onto the next line.
	_, _, r = d.read(recorded(t, "dnf-change.txt", "dnf -C --assumeno remove tar"))
	if len(r) != 1 || r[0].Name != "tar" || r[0].From != "2:1.34-13.el9_8" {
		t.Errorf("%+v", r)
	}
}

func rocky(t *testing.T) (*dnf, *tape) {
	p := &tape{t: t}
	root := t.TempDir()
	put(t, root, "/etc/os-release", "PRETTY_NAME=\"Rocky Linux 9.9 (Blue Onyx)\"\nVERSION_ID=\"9.9\"\nID=rocky\n")
	put(t, root, "/etc/yum.repos.d/rocky.repo", "[baseos]\nname=Rocky Linux $releasever - BaseOS\nmirrorlist=https://mirrors.rockylinux.org/mirrorlist?arch=$basearch&repo=BaseOS\ngpgcheck=1\nenabled=1\ngpgkey=file:///etc/pki/rpm-gpg/RPM-GPG-KEY-Rocky-9\n")
	return &dnf{s: p, at: at(root)}, p
}

func rpmRow(name, v, r string) string {
	return name + "\t0\t" + v + "\t" + r + "\taarch64\t1000\tsomething\n"
}

func TestPKG03_DnfUpdates(t *testing.T) {
	d, p := rocky(t)
	all := recorded(t, "dnf-look.txt", "dnf -q -C repoquery --upgrades --qf "+strings.TrimSpace(queryForm))
	newest := []string{} // what --latest-limit 1 leaves
	for l := range strings.Lines(all) {
		if !strings.Contains(l, "9_9.8|") && !(strings.Contains(l, "glibc") && strings.Contains(l, "290.el9_9.2|")) {
			newest = append(newest, strings.TrimSpace(l))
		}
	}
	p.lines = []answer{
		{words: "rpm --query", text: rpmRow("expat", "2.5.0", "9.el9_9.4") + rpmRow("glibc", "2.34", "290.el9_9") + rpmRow("glib2", "2.68.4", "28.el9") + rpmRow("curl-minimal", "7.76.1", "43.el9")},
		{words: "repoquery --latest-limit --upgrades", text: strings.Join(newest, "\n")},
		{words: "updateinfo list --security", text: recorded(t, "dnf-look.txt", "dnf -q -C updateinfo list --updates --security")},
		{words: "--assumeno upgrade", text: recorded(t, "dnf-change.txt", "dnf -C --assumeno upgrade glibc-0:2.34-290.el9_9.3.aarch64 expat-0:2.5.0-9.el9_9.11.aarch64"), fails: true},
	}
	l, err := d.updates(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]pkgapi.Update{}
	for _, u := range l {
		by[u.Name] = u
	}
	if u := by["expat"]; u.Kind != pkgapi.Security || u.Severity != "important" || u.To != "2.5.0-9.el9_9.11" || u.From != "2.5.0-9.el9_9.4" || u.Waits != "" || u.Size != 122130 || u.Source == "" {
		t.Errorf("%+v", u)
	}
	if u := by["glib2"]; u.Severity != "moderate" || u.Waits != "needs-more" {
		t.Errorf("%+v", u)
	}
	c := notices(recorded(t, "dnf-look.txt", "dnf -q -C updateinfo info --updates --security openssl-libs"))
	if len(c) == 0 || c[0].Version != "RLSA-2026:100686" || !slices.Contains(c[0].Holes, "CVE-2026-1965") || len(c[0].Holes) < 10 {
		t.Errorf("%+v", c)
	}
}

func TestDnfAnswers(t *testing.T) {
	d, p := rocky(t)
	p.lines = []answer{
		{words: "--assumeno install nosuchthing", text: recorded(t, "dnf-change.txt", "dnf -C install -y nosuchthing"), fails: true},
		{words: "--assumeno remove rpm", text: recorded(t, "dnf-look.txt", "dnf -q -C --assumeno remove rpm"), fails: true},
		{words: "rpm --query --all", text: rpmRow("rpm", "4.16.1.3", "43.el9_9")},
	}
	_, err := d.plan(t.Context(), pkgapi.PreviewIn{Do: pkgapi.Install, Packages: []pkgapi.Exact{{Name: "nosuchthing"}}})
	refusal(t, err, "PKG-UNKNOWN")
	_, err = d.plan(t.Context(), pkgapi.PreviewIn{Do: pkgapi.Remove, Packages: []pkgapi.Exact{{Name: "rpm"}}})
	refusal(t, err, "PKG-02-E2")
	// The progress of a real run.
	x := &runner{d: paths.Dev(t.TempDir()), r: &pkgapi.Run{Phase: pkgapi.Changing}, saved: time.Now().Add(time.Hour)}
	for l := range strings.Lines(recorded(t, "dnf-change.txt", "dnf -y --setopt=install_weak_deps=False install jq")) {
		x.line(strings.TrimRight(l, " \n"))
	}
	if x.r.Percent != 100 || !strings.HasPrefix(x.r.Now, "oniguruma") {
		t.Errorf("%d %s", x.r.Percent, x.r.Now)
	}
}

func TestTrouble(t *testing.T) {
	for s, code := range map[string]string{
		"E: Write error - write (28: No space left on device)":             "PKG-DISK-FULL",
		"E: You don't have enough free space in /var/cache/apt/archives/.": "PKG-DISK-FULL",
		"Error: Transaction test error:\n  installing package x needs 5MB more space on the / filesystem\n  At least 5MB more space needed on the / filesystem.": "PKG-DISK-FULL",
		"E: dpkg was interrupted, you must manually run 'dpkg --configure -a' to correct the problem.":                                                           "PKG-04-E2",
		"E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 1 (apt)":                                                                       "PKG-BUSY",
		"E: Failed to fetch http://x/y.deb  Temporary failure resolving 'x'":                                                                                     "PKG-NO-ANSWER",
		"Error: Cache-only enabled but no cache for 'baseos'":                                                                                                    "PKG-NO-LISTS",
		"E: Sub-process /usr/bin/dpkg returned an error code (1)":                                                                                                "PKG-FAILED",
	} {
		if f := trouble(s); f.Code != code {
			t.Errorf("%s: %s", s, f.Code)
		}
	}
	if x := tooSlow(context.DeadlineExceeded); x == nil || tooSlow(errors.New("x")) != nil {
		t.Error("a slow answer is not told apart")
	}
}

// PKG-01-E2: one of several sources does not answer, the others are used.
func TestPKG01_T03_AptRefresh(t *testing.T) {
	r := refreshed(`Hit:1 http://archive.ubuntu.com/ubuntu noble InRelease
Ign:2 https://packages.example.com/apt stable InRelease
Err:2 https://packages.example.com/apt stable InRelease
  Could not connect to packages.example.com:443 (192.0.2.1). - connect (111: Connection refused)
Get:3 https://old.example.com/deb noble InRelease [1000 B]
Err:3 https://old.example.com/deb noble InRelease
  The following signatures were invalid: EXPKEYSIG 1234567890ABCDEF Example
Reading package lists...
W: Failed to fetch https://packages.example.com/apt/dists/stable/InRelease  Could not connect to packages.example.com:443
W: An error occurred during the signature verification. The repository is not updated and the previous index files will be used. GPG error: https://old.example.com/deb noble InRelease: The following signatures were invalid: EXPKEYSIG 1234567890ABCDEF Example
`)
	if r.Sources != 3 || len(r.Silent) != 2 || r.Silent[0].Why != "key-expired" || r.Silent[1].Why != "no-answer" {
		t.Errorf("%+v", r)
	}
}

// PKG-08: what the lists say, and that switching off loses nothing.
func TestPKG08_Sources(t *testing.T) {
	root := debianRoot(t)
	old := "# from a guide\ndeb [arch=amd64] http://user:geheim@apt.example.com/debian focal main # my tool\ndeb-src http://apt.example.com/debian focal main\ndeb [trusted=yes] https://free.example.org/deb ./\n"
	put(t, root, "/etc/apt/sources.list.d/guide.list", old)
	a := &apt{s: &tape{t: t}, at: at(root)}
	l, err := a.sources0()
	if err != nil || len(l) != 4 {
		t.Fatal(len(l), err)
	}
	g, f := l[0], l[1]
	if strings.HasSuffix(g.File, "ubuntu.sources") {
		g, f = l[2], l[3]
	}
	if g.Address != "http://apt.example.com/debian" || !reflect.DeepEqual(g.Warnings, []string{"other-system", "not-encrypted", "key-for-everything"}) || g.Own {
		t.Errorf("%+v", g.Source)
	}
	if !slices.Contains(f.Warnings, "no-key") {
		t.Errorf("%+v", f.Source)
	}
	h := &helper{root: at(root), f: func() (family, error) { return a, nil }, now: time.Now}
	o, err := h.turnSource(t.Context(), g.ID, false)
	if err != nil || o.Source.On {
		t.Fatal(err)
	}
	if b := at(root).read(g.File); b == old || !strings.Contains(b, "geheim") {
		t.Error(b)
	}
	if o, err = h.addSource(t.Context(), pkgapi.SourceIn{Back: g.ID}); err != nil || !o.Source.On || at(root).read(g.File) != old {
		t.Errorf("not as before: %s %v", at(root).read(g.File), err)
	}
	// The one of the system itself stays.
	for _, p := range l {
		if p.Own {
			_, err := h.turnSource(t.Context(), p.ID, false)
			refusal(t, err, "PKG-SYSTEM-SOURCE")
		}
	}
	_, err = h.turnSource(t.Context(), "nothing", false)
	refusal(t, err, "PKG-NO-SOURCE")
}

func TestPKG08_T06_HostileSources(t *testing.T) {
	root := debianRoot(t)
	p := &tape{t: t}
	h := &helper{root: at(root), f: func() (family, error) { return &apt{s: p, at: at(root)}, nil }, now: time.Now}
	good := pkgapi.SourceIn{Name: "Example", Address: "https://apt.example.com/deb", Suites: []string{"stable"}, Parts: []string{"main"}, Key: "x"}
	for what, change := range map[string]func(*pkgapi.SourceIn){
		"http":       func(s *pkgapi.SourceIn) { s.Address = "http://apt.example.com/deb" },
		"file":       func(s *pkgapi.SourceIn) { s.Address = "file:///tmp/x" },
		"account":    func(s *pkgapi.SourceIn) { s.Address = "https://a:b@apt.example.com/deb" },
		"line":       func(s *pkgapi.SourceIn) { s.Address = "https://apt.example.com/deb\nTrusted: yes" },
		"space":      func(s *pkgapi.SourceIn) { s.Address = "https://apt.example.com/deb x" },
		"host":       func(s *pkgapi.SourceIn) { s.Address = "https://a\"b/deb" },
		"up":         func(s *pkgapi.SourceIn) { s.Address = "https://apt.example.com/../x" },
		"query":      func(s *pkgapi.SourceIn) { s.Address = "https://apt.example.com/x?y" },
		"suite":      func(s *pkgapi.SourceIn) { s.Suites = []string{"stable\nTrusted: yes"} },
		"no suite":   func(s *pkgapi.SourceIn) { s.Suites = nil },
		"part":       func(s *pkgapi.SourceIn) { s.Parts = []string{"[trusted=yes]"} },
		"name":       func(s *pkgapi.SourceIn) { s.Name = "a\nSigned-By: /x" },
		"empty name": func(s *pkgapi.SourceIn) { s.Name = " " },
		"only":       func(s *pkgapi.SourceIn) { s.Only = []string{"*"} },
		"key":        func(s *pkgapi.SourceIn) {},
		"back":       func(s *pkgapi.SourceIn) { s.Back = "x" },
	} {
		s := good
		change(&s)
		_, err := h.addSource(t.Context(), s)
		if f := refusal(t, err, "INVALID"); f.Data["field"] == "" {
			t.Error(what, f)
		}
	}
	s := good
	s.Suites = []string{"jammy"} // PKG-08-T03
	_, err := h.addSource(t.Context(), s)
	refusal(t, err, "PKG-08-E2")
	if n, _ := filepath.Glob(filepath.Join(root, "etc/apt/sources.list.d/*")); len(n) != 1 || len(p.calls) != 0 {
		t.Error(n, p.calls)
	}
}

// PKG-06: programs that use deleted files, by what they belong to.
func TestPKG06_Maps(t *testing.T) {
	files, gone := mapped(`7f00-7f01 r-xp 00000000 08:01 10 /usr/lib/x86_64-linux-gnu/libssl.so.3 (deleted)
7f02-7f03 r-xp 00000000 08:01 11 /usr/lib/x86_64-linux-gnu/libc.so.6
7f04-7f05 r--p 00000000 08:01 12 /usr/lib/locale/locale-archive (deleted)
7f06-7f07 r-xp 00000000 00:01 13 /memfd:jit (deleted)
7f08-7f09 r-xp 00000000 08:01 14 /lib/x86_64-linux-gnu/libz.so.1.dpkg-tmp (deleted)
`)
	if !slices.Equal(files, []string{"/usr/lib/x86_64-linux-gnu/libc.so.6"}) || !slices.Equal(gone, []string{"/usr/lib/x86_64-linux-gnu/libssl.so.3", "/usr/lib/x86_64-linux-gnu/libz.so.1"}) {
		t.Errorf("%q %q", files, gone)
	}
	nginx, shell := pkgapi.User{Kind: "service", Name: "nginx.service"}, pkgapi.User{Kind: "session", Name: "session-1.scope", UID: 1000}
	stale, users := judgeUses([]use{{user: nginx, program: "nginx", gone: gone}, {user: nginx, program: "nginx", gone: gone[:1]}, {user: shell, program: "bash", account: "robin", files: files}}, map[string]string{"/usr/lib/x86_64-linux-gnu/libssl.so.3": "libssl3"})
	if len(stale) != 1 || stale[0].Count != 2 || !slices.Equal(users["libssl3"], []pkgapi.User{nginx}) {
		t.Errorf("%+v %+v", stale, users)
	}
}

func TestPKG06_T04_Kernels(t *testing.T) {
	root := t.TempDir()
	put(t, root, "/proc/sys/kernel/osrelease", "6.8.0-31-generic\n")
	put(t, root, "/boot/vmlinuz-6.8.0-31-generic", "")
	put(t, root, "/boot/vmlinuz-6.8.0-100-generic", "")
	put(t, root, "/boot/vmlinuz-6.11.0-1-aws", "")
	r := &pkgapi.Running{}
	at(root).kernels(r)
	if r.Installed != "6.8.0-100-generic" || !r.Restart() {
		t.Errorf("%+v", r)
	}
	put(t, root, "/sys/kernel/livepatch/lkp_1/enabled", "1\n")
	r = &pkgapi.Running{}
	if at(root).kernels(r); r.Patched != "lkp_1" || r.Restart() {
		t.Errorf("%+v", r)
	}
}

// A run without a machine: what each end looks like.
type stage struct {
	busyFor int
	gone    []string
	quietAt bool
	calls   [][]string
	err     error
	onCall  func()
}

func (s *stage) running(context.Context) ([]string, error) { return []string{"nginx.service"}, nil }
func (s *stage) broken(_ context.Context, l []string) ([]string, error) {
	return slices.DeleteFunc(slices.Clone(l), func(n string) bool { return !slices.Contains(s.gone, n) }), nil
}
func (s *stage) known(context.Context) ([]string, error) { return []string{"nginx.service"}, nil }
func (s *stage) runs(context.Context, string) bool       { return false }
func (s *stage) stop(context.Context, string) error      { return nil }
func (s *stage) ports() ([]int, error)                   { return []int{80}, nil }
func (s *stage) ssh(context.Context) string              { return "ok" }
func (s *stage) busy() string {
	if s.busyFor--; s.busyFor >= 0 {
		return "unattended-upgrade"
	}
	return ""
}
func (s *stage) call(_ context.Context, argv []string, line, _ func(string)) error {
	s.calls = append(s.calls, argv)
	if s.onCall != nil {
		s.onCall()
	}
	if s.err != nil {
		line(s.err.Error())
	}
	return s.err
}

func TestRunEnds(t *testing.T) {
	for name, x := range map[string]struct {
		stage  stage
		sim    string
		result string
		code   string
	}{
		"worked":      {stage{busyFor: 2}, "Inst curl [8.5-1] (8.5-3 Ubuntu:24.04/noble-updates [amd64])\n", pkgapi.Worked, ""},
		"other":       {stage{}, "Inst curl [8.5-1] (8.5-4 Ubuntu:24.04/noble-updates [amd64])\n", pkgapi.Nothing, "PKG-CHANGED"},
		"more":        {stage{}, "Inst curl [8.5-1] (8.5-3 x [amd64])\nRemv vim [9]\n", pkgapi.Nothing, "PKG-CHANGED"},
		"broken":      {stage{gone: []string{"nginx.service"}}, "Inst curl [8.5-1] (8.5-3 x [amd64])\n", pkgapi.Partly, ""},
		"disk":        {stage{err: errors.New("E: No space left on device")}, "Inst curl [8.5-1] (8.5-3 x [amd64])\n", pkgapi.Nothing, "PKG-DISK-FULL"},
		"interrupted": {stage{err: errors.New("E: dpkg was interrupted")}, "Inst curl [8.5-1] (8.5-3 x [amd64])\n", pkgapi.Failed, "PKG-04-E2"},
	} {
		t.Run(name, func(t *testing.T) {
			p := &tape{t: t, lines: []answer{{words: "dpkg-query", text: row2("curl", "8.5-1", "no")}, {words: "apt-mark showauto"}, {words: "--simulate", text: x.sim}, {words: "systemctl"}}}
			s := x.stage
			s.onCall = func() {
				if s.err == nil && len(s.calls) == 2 {
					p.lines[0].text = row2("curl", "8.5-3", "no")
				}
			}
			d := paths.Dev(t.TempDir())
			if err := os.MkdirAll(pkgapi.Dir(d), 0o755); err != nil {
				t.Fatal(err)
			}
			root := at(debianRoot(t))
			r := &runner{d: d, f: &apt{s: p, at: root}, on: &s, root: root, pause: time.Millisecond, r: &pkgapi.Run{ID: "x", Do: pkgapi.Updates, Plan: pkgapi.Plan{Do: pkgapi.Updates, Update: []pkgapi.Part{{Name: "curl", From: "8.5-1", To: "8.5-3"}}}}}
			if err := r.run(t.Context()); err != nil {
				t.Fatal(err)
			}
			got, err := pkgapi.Load(d)
			if err != nil || got.Result != x.result || got.Code != x.code || got.Phase != pkgapi.Over {
				t.Fatalf("%+v %v", got, err)
			}
			if x.code == "PKG-CHANGED" && len(s.calls) != 0 {
				t.Error("something was done: ", s.calls)
			}
			if name == "worked" && listed(got.Parts) != "curl 8.5-1>8.5-3" {
				t.Error(listed(got.Parts))
			}
		})
	}
}

// PKG-R4, and the order of refusals before a run.
func TestApplyRefusals(t *testing.T) {
	p := &tape{t: t, lines: []answer{{words: "dpkg-query", text: row2("curl", "1", "no")}, {words: "systemctl"}}}
	root := at(debianRoot(t))
	h := &helper{d: paths.Dev(t.TempDir()), root: root, f: func() (family, error) { return &apt{s: p, at: root}, nil }, now: time.Now, free: func() int64 { return 400_000_000 }, begin: func(context.Context, string) error { return nil }}
	plan := func(p pkgapi.Plan) string {
		p.ID, p.Made = strings.Repeat("ab", 12), time.Now()
		if err := h.keep(&p); err != nil {
			t.Fatal(err)
		}
		return p.ID
	}
	id := plan(pkgapi.Plan{Do: pkgapi.Updates, Download: 300_000_000, Disk: 547_571_200})
	_, err := h.apply(t.Context(), "x", pkgapi.ApplyIn{Plan: id, Do: pkgapi.Updates})
	if f := refusal(t, err, "PKG-04-E3"); f.Message != "The update needs 900 MB, and 400 MB are free." {
		t.Error(f.Message)
	}
	id = plan(pkgapi.Plan{Do: pkgapi.Install, Install: []pkgapi.Part{{Name: "exim4", Asked: true}}, Remove: []pkgapi.Part{{Name: "mail-server"}}})
	_, err = h.apply(t.Context(), "x", pkgapi.ApplyIn{Plan: id, Do: pkgapi.Install})
	if f := refusal(t, err, "PKG-01-E1"); !strings.Contains(f.Message, "mail-server") {
		t.Error(f.Message)
	}
	_, err = h.apply(t.Context(), "x", pkgapi.ApplyIn{Plan: id, Do: pkgapi.Remove})
	refusal(t, err, "INVALID")
	if _, err = h.apply(t.Context(), "x", pkgapi.ApplyIn{Plan: id, Do: pkgapi.Install, Removes: true}); err != nil {
		t.Fatal(err)
	}
	_, err = h.apply(t.Context(), "x", pkgapi.ApplyIn{Do: pkgapi.Finish})
	refusal(t, err, "PKG-BUSY")
}
