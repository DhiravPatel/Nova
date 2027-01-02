package safety

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

type fake struct {
	armed  time.Duration
	log    []string
	proof  time.Time
	refuse bool
	bad    string
}

func (f *fake) Arm(_ context.Context, d time.Duration) error {
	if f.refuse {
		return errors.New("no timer")
	}
	f.armed = d
	return nil
}
func (f *fake) Disarm(context.Context) error { f.armed = 0; return nil }
func (f *fake) Unit(_ context.Context, n string, again bool) error {
	if n == f.bad {
		return errors.New("broken")
	}
	if again {
		n += " again"
	}
	f.log = append(f.log, n)
	return nil
}
func (f *fake) Proof(_ context.Context, after time.Time) (string, error) {
	if f.proof.After(after) {
		return "SSH by sam", nil
	}
	return "", nil
}

func keeper(t *testing.T) (*Keeper, *fake, *time.Time) {
	now := time.Now()
	f := &fake{}
	return &Keeper{Dir: filepath.Join(t.TempDir(), "s"), M: f, Now: func() time.Time { return now }}, f, &now
}

func code(err error) string {
	if err == nil {
		return ""
	}
	return fault.From(err).Code
}

func TestSVC11_T02_NobodyConfirms(t *testing.T) {
	k, f, now := keeper(t)
	ctx := context.Background()
	p := filepath.Join(t.TempDir(), "sshd_config")
	fresh := p + ".d"
	if err := os.WriteFile(p, []byte("Port 22\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	a, err := k.Keep(p)
	if err != nil {
		t.Fatal(err)
	}
	b, err := k.Keep(fresh)
	if err != nil {
		t.Fatal(err)
	}
	c, err := k.Begin(ctx, Change{What: "ssh.settings", Object: "ssh.service", Person: "sam", After: 2 * time.Minute, Steps: []Step{a, b, Again("ssh.service")}})
	if err != nil || f.armed != 2*time.Minute {
		t.Fatal(err, f.armed)
	}
	_ = os.WriteFile(p, []byte("Port 2222\n"), 0o600)
	_ = os.WriteFile(fresh, []byte("x"), 0o600)
	if _, err := k.Took(c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Begin(ctx, Change{What: "x", After: time.Minute, Steps: []Step{Runs("y")}}); code(err) != "SAFETY-BUSY" {
		t.Fatal(err)
	}
	// An old connection proves nothing.
	f.proof = now.Add(-time.Second)
	if _, err := k.Confirm(ctx, c.ID, "sam"); code(err) != "SAFETY-NO-PROOF" {
		t.Fatal(err)
	}
	*now = now.Add(2 * time.Minute)
	f.proof = *now
	if _, err := k.Confirm(ctx, c.ID, "sam"); code(err) != "SVC-11-E1" {
		t.Fatal(err)
	}
	if err := k.Settle(ctx, false); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(p)
	st, _ := os.Stat(p)
	if string(got) != "Port 22\n" || st.Mode().Perm() != 0o640 {
		t.Fatalf("%q %v", got, st.Mode())
	}
	if _, err := os.Stat(fresh); !os.IsNotExist(err) {
		t.Fatal("the new file is still there")
	}
	if strings.Join(f.log, ",") != "ssh.service again" || f.armed != 0 {
		t.Fatal(f.log, f.armed)
	}
	l, err := k.List()
	if err != nil || len(l) != 1 || l[0].State != Returned || l[0].Reason != "timer" || l[0].Steps[0].Content != nil {
		t.Fatalf("%+v %v", l, err)
	}
	if _, err := k.Confirm(ctx, c.ID, "sam"); code(err) != "SVC-11-E1" {
		t.Fatal(err)
	}
	// Twice is harmless.
	if err := k.Settle(ctx, false); err != nil || len(f.log) != 1 {
		t.Fatal(err, f.log)
	}
}

func TestSVC11_T01_T08_ConfirmAndReturn(t *testing.T) {
	k, f, now := keeper(t)
	ctx := context.Background()
	c, err := k.Begin(ctx, Change{What: "service.restart", Object: "ssh.service", After: time.Minute, Steps: []Step{Runs("ssh.service")}})
	if err != nil {
		t.Fatal(err)
	}
	f.proof = now.Add(time.Second)
	if _, err := k.Confirm(ctx, c.ID, "sam"); code(err) != "SAFETY-NOT-YET" {
		t.Fatal(err)
	}
	_, _ = k.Took(c.ID)
	if c, err = k.Confirm(ctx, c.ID, "sam"); err != nil || c.State != Confirmed || c.Proof != "SSH by sam" || f.armed != 0 {
		t.Fatalf("%+v %v", c, err)
	}
	if err := k.Settle(ctx, true); err != nil || len(f.log) != 0 {
		t.Fatal("a confirmed change was taken back", err, f.log)
	}
	c, err = k.Begin(ctx, Change{What: "service.restart", Object: "ssh.service", After: time.Minute, Steps: []Step{Runs("ssh.service")}})
	if err != nil {
		t.Fatal(err)
	}
	if c, err = k.Return(ctx, c.ID, "sam", "person"); err != nil || c.State != Returned || c.By != "sam" || len(f.log) != 1 {
		t.Fatalf("%+v %v", c, err)
	}
}

// SVC-11-T04
func TestSVC11_T04_StartOfTheMachine(t *testing.T) {
	k, f, _ := keeper(t)
	ctx := context.Background()
	if _, err := k.Begin(ctx, Change{What: "x", Object: "y", After: 10 * time.Minute, Steps: []Step{Runs("a.service"), Runs("bad.service"), Runs("b.service")}}); err != nil {
		t.Fatal(err)
	}
	f.bad = "bad.service"
	again := &Keeper{Dir: k.Dir, M: f, Now: k.Now} // another process
	if err := again.Settle(ctx, true); err == nil {
		t.Fatal("the broken step was not reported")
	}
	l, _ := k.List()
	if l[0].State != Broken || l[0].Reason != "start" || strings.Join(f.log, ",") != "a.service,b.service" || len(l[0].Outcome) != 1 {
		t.Fatalf("%+v %v", l[0], f.log)
	}
}

func TestSVC11_T05_NothingWithoutATimer(t *testing.T) {
	k, f, _ := keeper(t)
	ctx := context.Background()
	for _, d := range []time.Duration{0, 59 * time.Second, 11 * time.Minute} {
		if _, err := k.Begin(ctx, Change{What: "x", After: d, Steps: []Step{Runs("a")}}); code(err) != "INVALID" {
			t.Fatal(d, err)
		}
	}
	for _, s := range [][]Step{nil, {{Kind: "command", Name: "rm"}}} {
		if _, err := k.Begin(ctx, Change{What: "x", After: time.Minute, Steps: s}); err == nil {
			t.Fatal(s)
		}
	}
	f.refuse = true
	if _, err := k.Begin(ctx, Change{What: "x", After: time.Minute, Steps: []Step{Runs("a")}}); err == nil {
		t.Fatal("began without a timer")
	}
	if l, _ := k.List(); len(l) != 0 {
		t.Fatal(l)
	}
	for _, id := range []string{"", "../x", "lock", strings.Repeat("a", 23)} {
		if _, err := k.Return(ctx, id, "", ""); code(err) != "NOT-FOUND" {
			t.Fatal(id, err)
		}
	}
	link := filepath.Join(t.TempDir(), "l")
	_ = os.Symlink("/etc/hosts", link)
	if _, err := k.Keep(link); err == nil {
		t.Fatal("a link was kept")
	}
	if _, err := k.Keep("relative"); err == nil {
		t.Fatal("a relative path was kept")
	}
}

func TestSVC11_T03_Witness(t *testing.T) {
	for _, c := range []struct{ class, service, tty, seat, state, want string }{
		{"user", "sshd", "", "", "active", "SSH"}, {"user", "sshd", "pts/0", "", "online", "SSH"}, {"user", "sshd", "", "", "closing", ""},
		{"user", "login", "tty1", "seat0", "active", "console"}, {"user", "login", "ttyS0", "", "active", "console"}, {"user", "login", "hvc0", "", "active", "console"},
		{"user", "login", "pts/3", "", "active", ""}, {"background", "crond", "", "", "active", ""}, {"user", "su-l", "pts/0", "", "active", ""}, {"manager", "systemd-user", "", "", "active", ""},
		{"greeter", "gdm", "", "seat0", "active", ""},
	} {
		if got := witness(c.class, c.service, c.tty, c.seat, c.state); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
}

func TestSVC11_DamagedRecordHidesNothing(t *testing.T) {
	k, f, now := keeper(t)
	ctx := context.Background()
	c, err := k.Begin(ctx, Change{What: "service.restart", Object: "ssh.service", After: time.Minute, Steps: []Step{Runs("ssh.service")}})
	if err != nil {
		t.Fatal(err)
	}
	// Its name comes first in the folder.
	if err := os.WriteFile(filepath.Join(k.Dir, strings.Repeat("0", 24)+".json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	*now = now.Add(time.Minute)
	if err := k.Settle(ctx, false); err == nil {
		t.Error("the damage was not reported")
	}
	if x, err := k.read(c.ID); err != nil || x.State != Returned || len(f.log) != 1 {
		t.Fatalf("the change was not taken back: %+v %v %v", x, err, f.log)
	}
	if _, err := k.Begin(ctx, Change{What: "service.restart", After: time.Minute, Steps: []Step{Runs("ssh.service")}}); err == nil {
		t.Error("a change began although the records cannot be read")
	}
}

// Before NOVA is removed nothing may stay that only waits for a yes.
func TestSVC11_ReturnAllBeforeRemoval(t *testing.T) {
	k, f, _ := keeper(t)
	ctx := context.Background()
	if l, err := k.ReturnAll(ctx, "root"); err != nil || l != nil {
		t.Fatal(l, err)
	}
	if _, err := os.Stat(k.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("it made a folder", err)
	}
	p := filepath.Join(t.TempDir(), "sshd.conf")
	if err := os.WriteFile(p, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := k.Keep(p)
	if err != nil {
		t.Fatal(err)
	}
	s.UID = -1
	if _, err := k.Begin(ctx, Change{What: "security.ssh", Object: "ssh", After: time.Minute, Steps: []Step{s, Again("ssh.service")}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := k.ReturnAll(ctx, "root")
	if b, _ := os.ReadFile(p); err != nil || len(l) != 1 || l[0] != "ssh" || string(b) != "old" || f.armed != 0 || len(f.log) != 1 {
		t.Fatal(l, err, string(b), f.armed, f.log)
	}
	if l, err := k.ReturnAll(ctx, "root"); err != nil || l != nil {
		t.Fatal("twice", l, err)
	}
}
