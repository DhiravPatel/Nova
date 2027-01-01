package svc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

// Like the tests beside it, these use only units with an own mark and remove
// them. Values that lead elsewhere are tried without systemd in create_test.go.

func own(t *testing.T, files map[string]string) *actor {
	a := setup(t, files)
	a.watch = 2 * time.Second
	clean := func() {
		l, _ := filepath.Glob(unitFolder + "/" + mark + "*.d")
		for _, p := range l {
			os.RemoveAll(p)
		}
		l, _ = filepath.Glob(unitFolder + "/" + Mark + "test-*.service")
		for _, p := range l {
			sh2("systemctl", "disable", "--now", filepath.Base(p))
		}
		l, _ = filepath.Glob(unitFolder + "/" + Mark + "test-*")
		for _, p := range l {
			os.RemoveAll(p)
		}
	}
	clean()
	t.Cleanup(clean)
	return a
}

const starts = "\n[Install]\nWantedBy=multi-user.target\n"

func TestSVC03_T01_T02_T04(t *testing.T) {
	a := own(t, map[string]string{
		"on.service": service("/bin/sleep infinity", "") + starts, "static.service": service("/bin/sleep infinity", ""), "wake.timer": "[Timer]\nOnCalendar=2099-01-01\nUnit=" + mark + "static.service\n",
		"with.service":  service("/bin/sleep infinity", "") + starts + "Also=" + mark + "guard.service\n",
		"guard.service": service("/bin/sleep infinity", "") + starts,
	})
	ctx := context.Background()
	on := mark + "on.service"
	for _, x := range [][2]string{{WithServer, "enabled"}, {WithServer, "enabled"}, {WhenNeeded, "disabled"}, {WithServer, "enabled"}} {
		if r, err := a.enable(ctx, Enable{on, x[0]}); err != nil || sh2("systemctl", "is-enabled", on) != x[1] {
			t.Fatal(x, r, err, sh2("systemctl", "is-enabled", on))
		}
	}
	if s := state(t, "on.service"); s != "inactive" {
		t.Error("switching it on started it:", s)
	}
	if _, err := a.enable(ctx, Enable{on, Never}); code(err) != "SVC-NO-BLOCK" || sh2("systemctl", "is-enabled", on) != "enabled" {
		t.Error(err)
	}
	// E1 names those that start it.
	sh(t, "systemctl", "start", mark+"wake.timer")
	_, err := a.enable(ctx, Enable{mark + "static.service", WithServer})
	if code(err) != "SVC-03-E1" || !strings.Contains(fault.From(err).Next, mark+"wake.timer") {
		t.Error(err)
	}
	// One that is protected stays on, also if another one takes it along.
	if _, err := a.enable(ctx, Enable{mark + "with.service", WithServer}); err != nil {
		t.Fatal(err)
	}
	if err := a.write([]string{mark + "guard.service"}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"guard", "with"} {
		if _, err := a.enable(ctx, Enable{mark + n + ".service", WhenNeeded}); code(err) != "SVC-02-E3" || sh2("systemctl", "is-enabled", mark+"guard.service") != "enabled" {
			t.Error(n, err)
		}
	}
	for _, x := range []Enable{{on, ""}, {on, "sometimes"}, {"", Never}, {mark + "none.service", Never}, {"../x.service", Never}, {"multi-user.target", Never}, {mark + "*.service", Never}} {
		if _, err := a.enable(ctx, x); err == nil {
			t.Error("accepted", x)
		}
	}
	// Never, for a definition of a package. It lies in a folder that only
	// lasts until the next start.
	lib := "/run/systemd/system/" + mark + "pkg.service"
	if err := os.WriteFile(lib, []byte(service("/bin/sleep infinity", "")+starts), 0o644); err != nil {
		t.Fatal(err)
	}
	defer func() { os.Remove(lib); sh2("systemctl", "unmask", mark+"pkg.service") }()
	sh(t, "systemctl", "daemon-reload")
	pkg := mark + "pkg.service"
	r, err := a.enable(ctx, Enable{pkg, Never})
	if err != nil || r.Before != WhenNeeded || sh2("systemctl", "is-enabled", pkg) != "masked" {
		t.Fatal(r, err, sh2("systemctl", "is-enabled", pkg))
	}
	if r, err = a.enable(ctx, Enable{pkg, WithServer}); err != nil || r.Before != Never || sh2("systemctl", "is-enabled", pkg) != "enabled" {
		t.Fatal(r, err)
	}
	if _, err = a.enable(ctx, Enable{pkg, WhenNeeded}); err != nil {
		t.Fatal(err)
	}
}

func TestSVC06_Additions(t *testing.T) {
	a := own(t, map[string]string{
		"a.service": service("/bin/sleep infinity", "") + "Nice=5\n", "off.service": service("/bin/sleep infinity", ""), "vital.service": service("/bin/sleep infinity", ""),
		"polkit.service": service("/run/"+mark+"/polkitd infinity", ""),
	})
	ctx := context.Background()
	n := mark + "a.service"
	sh(t, "systemctl", "start", n)
	pid := func() string { return sh2("systemctl", "show", "--value", "-p", "MainPID", n) }
	show := func(k string) string { return sh2("systemctl", "show", "--value", "-p", k, n) }
	was := pid()
	w, err := a.change(ctx, "kim", Write{Unit: n, Text: "[Service]\nNice=7\nMemoryMax=100M", Now: true})
	if err != nil || !w.Restarted || pid() == was || show("Nice") != "7" || show("MemoryMax") != "104857600" {
		t.Fatal(w, err, show("Nice"), show("MemoryMax"))
	}
	now, err := a.addition(ctx, n)
	if err != nil || now.Text != "[Service]\nNice=7\nMemoryMax=100M\n" || len(now.Versions) != 1 || now.Versions[0].Person != "kim" {
		t.Fatal(now, err)
	}
	// E1, by the own examination and by that of the system.
	for text, want := range map[string]string{
		"[Service]\n\n# x\n\n\nRestart=always-on\n":         `Line 6: "always-on" is not allowed here.`,
		"[Service]\nNice=7\nRestart=always\nType=oneshot\n": "",
	} {
		_, err := a.change(ctx, "kim", Write{Unit: n, Text: text, Now: true, Seen: now.Print})
		if code(err) != "SVC-06-E1" || !strings.Contains(fault.From(err).Message, want) {
			t.Error(err)
		}
		t.Log(err, fault.From(err).Next, fault.From(err).Detail)
	}
	if _, err := a.change(ctx, "kim", Write{Unit: n, Text: "[Service]\nNice=1\n", Now: true}); code(err) != "SVC-CHANGED" {
		t.Error(err)
	}
	// E2: it dies, and the state from before is back.
	was = pid()
	began := time.Now()
	_, err = a.change(ctx, "kim", Write{Unit: n, Text: "[Service]\nWorkingDirectory=/none-such\n", Now: true, Seen: now.Print})
	if code(err) != "SVC-06-E2" || show("Nice") != "7" || show("ActiveState") != "active" || pid() == was {
		t.Fatal(err, show("Nice"), show("ActiveState"))
	}
	t.Log("reversed after", time.Since(began), fault.From(err).Detail)
	if now, _ = a.addition(ctx, n); !strings.Contains(now.Text, "Nice=7") || len(now.Versions) != 2 || fault.From(err).Data["version"] != now.Versions[0].ID {
		t.Fatal(now)
	}
	// With the next restart only, and then away.
	was = pid()
	if w, err = a.change(ctx, "kim", Write{Unit: n, Text: "[Service]\nNice=3\n", Seen: now.Print}); err != nil || w.Restarted || pid() != was {
		t.Fatal(w, err)
	}
	now, _ = a.addition(ctx, n)
	if _, err = a.change(ctx, "kim", Write{Unit: n, Now: true, Seen: now.Print}); err != nil || show("Nice") != "5" {
		t.Fatal(err, show("Nice"))
	}
	if _, err := os.Stat(unitFolder + "/" + n + ".d"); !os.IsNotExist(err) {
		t.Error("the folder stayed")
	}
	if w, err := a.change(ctx, "kim", Write{Unit: mark + "off.service", Text: "[Service]\nNice=3\n", Now: true}); err != nil || w.Restarted || state(t, "off.service") != "inactive" {
		t.Error("one that was off:", w, err)
	}
	// The service has full rights, so its program stays.
	for _, text := range []string{"[Service]\nExecStart=\nExecStart=/bin/sleep 1", "[Service]\nUser=nobody", "[Service]\nEnvironment=LD_PRELOAD=/tmp/x", "[Service]\nEnvironmentFile=/etc/shadow", "[Install]\nWantedBy=x.target"} {
		if _, err := a.change(ctx, "kim", Write{Unit: n, Text: text, Now: true}); code(err) != "SVC-06-E1" {
			t.Errorf("%q: %v", text, err)
		}
	}
	// A vital one: only now, with the timer, which puts the file back and has
	// it read.
	v := mark + "vital.service"
	if err := a.write([]string{v}); err != nil {
		t.Fatal(err)
	}
	sh(t, "systemctl", "start", v)
	nice := func() string { return sh2("systemctl", "show", "--value", "-p", "Nice", v) }
	if _, err := a.change(ctx, "kim", Write{Unit: v, Text: "[Service]\nNice=3\n", Minutes: 1}); code(err) != "SVC-VITAL-NOW" {
		t.Error(err)
	}
	w, err = a.change(ctx, "kim", Write{Unit: v, Text: "[Service]\nNice=3\n", Now: true, Minutes: 1})
	if err != nil || w.Change == nil || w.Change.State != "waiting" || nice() != "3" || w.Change.Steps[0].Content != nil {
		t.Fatal(w, err, nice())
	}
	for end := time.Now().Add(15 * time.Second); nice() != "0" && time.Now().Before(end); time.Sleep(200 * time.Millisecond) {
	}
	time.Sleep(500 * time.Millisecond)
	if nice() != "0" || state(t, "vital.service") != "active" {
		t.Error("the timer did not put it back:", nice(), state(t, "vital.service"))
	}
	if _, err := os.Stat(additionOf(v)); !os.IsNotExist(err) {
		t.Error("the file stayed")
	}
	// One of the core is never touched, by whatever name.
	if err := os.MkdirAll("/run/"+mark, 0o755); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll("/run/" + mark)
	if _, err := a.change(ctx, "kim", Write{Unit: mark + "polkit.service", Text: "[Service]\nNice=3\n", Now: true, Minutes: 1}); code(err) != "SVC-02-E3" {
		t.Error(err)
	}
}

func TestSVC09_Timer(t *testing.T) {
	a := own(t, map[string]string{"x.service": service("/bin/true", ""), "x.timer": "[Timer]\nOnBootSec=100h\nRandomizedDelaySec=1h\n"})
	ctx := context.Background()
	n := mark + "x.timer"
	sh(t, "systemctl", "start", n)
	look := func() units.Clock {
		b, err := units.OpenRoot(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Close()
		c, err := b.Timer(ctx, n)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if c := look(); len(c.After) != 1 || c.After[0].Base != "OnBootUSec" || c.After[0].Time != 100*time.Hour || c.Spread != time.Hour {
		t.Fatalf("%+v", c)
	}
	yes := true
	if _, err := a.clock(ctx, "kim", Clock{Unit: n, Calendar: []string{"*-*-* 03:00:00", "Mon 05:30"}, CatchUp: &yes}); err != nil {
		t.Fatal(err)
	}
	c := look()
	if len(c.Calendar) != 2 || len(c.After) != 0 || !c.Persistent || c.Next.IsZero() {
		t.Fatalf("%+v", c)
	}
	if _, err := a.clock(ctx, "kim", Clock{Unit: n, Every: 90}); err != nil {
		t.Fatal(err)
	}
	if c = look(); len(c.Calendar) != 0 || len(c.After) != 2 || !c.Persistent || time.Until(c.Next) < 89*time.Minute || time.Until(c.Next) > 151*time.Minute {
		t.Fatalf("%+v %v", c, time.Until(c.Next))
	}
	if _, err := a.clock(ctx, "kim", Clock{Unit: n, Reset: true}); err != nil {
		t.Fatal(err)
	}
	if c = look(); len(c.After) != 1 || c.Persistent {
		t.Fatalf("%+v", c)
	}
	for _, x := range []Clock{{Unit: mark + "x.service", Every: 5}, {Unit: mark + "none.timer", Every: 5}, {Unit: n, Calendar: []string{"25:00"}}} {
		if _, err := a.clock(ctx, "kim", x); err == nil {
			t.Error("accepted", x)
		}
	}
}

func TestSVC05_CreateAndRemove(t *testing.T) {
	a := own(t, nil)
	ctx := context.Background()
	out := "/run/" + mark + "env"
	defer os.Remove(out)
	in := good()
	in.Name, in.Env = "test-a", map[string]string{"WORD": "a \"b\" $c `d` \\e\nf %h"}
	in.Command = []string{"/bin/sh", "-c", `printf '%s' "$WORD" > "$STATE_DIRECTORY/word"; exec sleep infinity`}
	c, err := a.create(ctx, in)
	if err != nil || c.Result != "done" {
		t.Fatal(c, err)
	}
	u := c.Unit
	time.Sleep(300 * time.Millisecond)
	if s := sh2("systemctl", "is-active", u) + " " + sh2("systemctl", "is-enabled", u); s != "active enabled" {
		t.Fatal(s, sh2("journalctl", "-u", u, "-n", "20"))
	}
	if b, _ := os.ReadFile("/var/lib/private/" + Mark + "test-a/word"); string(b) != in.Env["WORD"] {
		t.Errorf("the variable became %q", b)
	}
	defer os.RemoveAll("/var/lib/private/" + Mark + "test-a")
	defer os.Remove("/var/lib/" + Mark + "test-a")
	if st, err := os.Stat(envFile(u)); err != nil || st.Mode().Perm() != 0o600 {
		t.Error(st, err)
	}
	if b, _ := os.ReadFile(c.File); strings.Contains(string(b), "$c") {
		t.Error("a value is in the definition")
	}
	if _, err := a.create(ctx, in); code(err) != "SVC-EXISTS" {
		t.Error(err)
	}
	// Strict protection, as a person's account.
	strict := good()
	strict.Name, strict.Protect, strict.Command = "test-b", "strict", []string{"/bin/sleep", "infinity"}
	if l, err := accounts.Here().People(); err == nil && len(l) > 0 {
		strict.Kind, strict.Account, strict.Dir = OwnAccount, l[0].Name, l[0].Home
	} else if _, why, _ := accounts.Here().Usable("www-data"); why == accounts.System || why == accounts.NoShell {
		strict.Kind, strict.Account, strict.Dir = SystemAccount, "www-data", "/var/tmp"
	}
	t.Log(strict.Kind, strict.Account)
	if c, err = a.create(ctx, strict); err != nil || c.Result != "done" {
		t.Fatal(c, err, sh2("journalctl", "-u", c.Unit, "-n", "20"))
	}
	t.Log(sh2("systemctl", "show", "-p", "User,ActiveState,ProtectSystem", c.Unit))
	// Only what carries the mark, in its name and inside.
	fake := Mark + "test-fake.service"
	if err := os.WriteFile(filepath.Join(unitFolder, fake), []byte(service("/bin/sleep infinity", "")), 0o644); err != nil {
		t.Fatal(err)
	}
	sh(t, "systemctl", "daemon-reload")
	for _, n := range []string{fake, mark + "a.service", "nova-core.service", "../" + u, "ssh.service", "", Mark + ".service"} {
		if Marked(n, filepath.Join(unitFolder, n)) {
			t.Fatal("would remove", n)
		}
	}
	if err := a.remove(ctx, fake); code(err) != "SVC-NOT-OURS" {
		t.Error(err)
	}
	for _, n := range []string{u, c.Unit} {
		if err := a.remove(ctx, n); err != nil {
			t.Error(err)
		}
	}
	l, _ := filepath.Glob(unitFolder + "/" + Mark + "test-[ab]*")
	w, _ := filepath.Glob(unitFolder + "/multi-user.target.wants/" + Mark + "test-*")
	if len(l)+len(w) > 0 || sh2("systemctl", "is-active", u) != "inactive" {
		t.Error("something stayed:", l, w)
	}
}

// Everything up to the last call, which is replaced: this machine stays on.
func TestSVC13_Power(t *testing.T) {
	a := own(t, nil)
	lock := filepath.Join(t.TempDir(), "lock")
	a.locks = []string{lock}
	var did []string
	a.last = func(_ context.Context, action string) error { did = append(did, action); return nil }
	ctx := context.Background()
	if l, err := a.hindrances(ctx); err != nil || slices.ContainsFunc(l, func(h Hindrance) bool { return h.Who == "nova test" }) {
		t.Fatal(l, err)
	} else if len(l) > 0 {
		t.Skip("something holds this machine at the moment: ", l)
	}
	for _, x := range []string{"", "reboot", "halt", "restart; rm"} {
		if _, err := a.power(ctx, Power{Action: x}); code(err) != "INVALID" {
			t.Error(x, err)
		}
	}
	if _, err := a.power(ctx, Power{Action: "restart", Look: true}); err != nil || len(did) > 0 {
		t.Fatal(err, did)
	}
	hold := exec.Command("systemd-inhibit", "--what=shutdown", "--mode=block", "--who=nova test", "--why=a test", "sleep", "60")
	if err := hold.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	_, err := a.power(ctx, Power{Action: "restart"})
	_ = hold.Process.Kill()
	_ = hold.Wait()
	sh2("pkill", "-f", "systemd-inhibit --what=shutdown --mode=block --who=nova test")
	if code(err) != "SVC-13-E1" || len(did) > 0 || !strings.Contains(fault.From(err).Next, "nova test") {
		t.Fatal(err, did)
	}
	if err := os.WriteFile(lock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	p := exec.Command("python3", "-c", "import fcntl,time\nf=open('"+lock+"','r+')\nfcntl.lockf(f,fcntl.LOCK_EX)\nprint('held',flush=True)\ntime.sleep(60)")
	pipe, _ := p.StdoutPipe()
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	_, _ = pipe.Read(make([]byte, 4))
	_, err = a.power(ctx, Power{Action: "off"})
	_ = p.Process.Kill()
	_ = p.Wait()
	if code(err) != "SVC-13-E1" || len(did) > 0 {
		t.Fatal(err, did)
	}
	for _, x := range []string{"restart", "off"} {
		if _, err := a.power(ctx, Power{Action: x}); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(did, []string{"restart", "off"}) {
		t.Error(did)
	}
}
