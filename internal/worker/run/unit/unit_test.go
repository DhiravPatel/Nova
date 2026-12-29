package unit

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The test program is its own keeper.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == "part" {
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
		defer stop()
		if err := Run(ctx, os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	if len(os.Args) == 3 && os.Args[1] == "serve" { // a small server for tests
		l, err := net.Listen("tcp", os.Args[2])
		if err != nil {
			os.Exit(3)
		}
		fmt.Println("listening")
		for {
			c, err := l.Accept()
			if err != nil {
				os.Exit(4)
			}
			_, _ = c.Read(make([]byte, 4096))
			_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok"))
			c.Close()
		}
	}
	os.Exit(m.Run())
}

func units(t *testing.T, plain bool) *Units {
	exe, _ := os.Executable()
	u := &Units{Root: t.TempDir(), Program: []string{exe, "part"}, Plain: plain}
	t.Cleanup(func() {
		for _, id := range u.List("") {
			_, _ = u.Stop(context.Background(), id)
		}
	})
	return u
}

func sh(id, script string) Spec {
	return Spec{ID: id, Title: id, Dir: "/", Command: []string{"/bin/sh", "-c", script}, Env: map[string]string{"PATH": "/usr/bin:/bin"}}
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("waited in vain for %s", what)
		}
	}
}

func texts(t *testing.T, u *Units, id string) string {
	d, _ := u.Dir(id)
	l, err := Tail(d, 1000)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, x := range l {
		b.WriteString(x.S + " " + x.T + "\n")
	}
	return b.String()
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

// Stopping ends the program with everything that it started, also what
// ignores a polite question or went into the background.
func TestPRJ04_T01_StopEndsAll(t *testing.T) {
	for _, plain := range modes() {
		t.Run(fmt.Sprint("plain=", plain), func(t *testing.T) {
			u := units(t, plain)
			d := t.TempDir()
			script := `(trap '' TERM; echo $$ >/dev/null; sleep 300) & echo $! > ` + d + `/a; `
			if runtime.GOOS == "linux" {
				script += `setsid sh -c 'sleep 301 & echo $! > ` + d + `/b' & sleep 0.3; `
			}
			s, err := u.Start(context.Background(), sh("one", script+"echo up; sleep 302"))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := u.Start(context.Background(), sh("one", "true")); !errors.Is(err, ErrRunning) {
				t.Fatalf("second start: %v", err)
			}
			until(t, "ready", func() bool { s = u.State("one"); return s.Phase == Ready })
			t.Logf("unit %q", s.Unit)
			if !plain && s.Unit == "" {
				t.Fatal("not a unit of systemd")
			}
			var pids []int
			for _, n := range []string{"a", "b"} {
				if b, err := os.ReadFile(filepath.Join(d, n)); err == nil {
					p, _ := strconv.Atoi(strings.TrimSpace(string(b)))
					pids = append(pids, p)
				}
			}
			at := time.Now()
			if s, err = u.Stop(context.Background(), "one"); err != nil || s.Phase != Ended || s.Reason != ByStop {
				t.Fatal(s, err)
			}
			t.Logf("stopped after %v", time.Since(at))
			for _, p := range pids {
				if alive(p) {
					t.Errorf("%d still runs", p)
				}
			}
		})
	}
}

// modes: with the person's systemd where there is one, and without.
func modes() []bool {
	if _, err := os.Stat("/run/user/" + strconv.Itoa(os.Getuid()) + "/bus"); err == nil {
		return []bool{false, true}
	}
	return []bool{true}
}

func TestPRJ04_T03_CrashesThreeTimes(t *testing.T) {
	u := units(t, true)
	if _, err := u.Start(context.Background(), sh("crash", "echo last words >&2; exit 7")); err != nil {
		t.Fatal(err)
	}
	var s State
	until(t, "the end", func() bool { s = u.State("crash"); return s.Phase == Ended })
	if s.Reason != ByCrash || s.Code != 7 || s.Restarts != 2 {
		t.Fatalf("%+v", s)
	}
	if out := texts(t, u, "crash"); strings.Count(out, "e last words") != 3 || !strings.Contains(out, "n ended crash 7") {
		t.Fatal(out)
	}
}

func TestPRJ04_LogHidesSecretsAndFollows(t *testing.T) {
	u := units(t, true)
	d := t.TempDir()
	_ = os.WriteFile(d+"/.env", []byte("API_TOKEN=\"zebra-crossing-9271\"\nPLAIN=hello\n"), 0o600)
	s := sh("log", `echo "token is $API_TOKEN, $PLAIN"; printf '\033[31mred\033[0m\n'; i=0; while [ $i -lt 60000 ]; do echo "line $i ---------------------------------------------------------------------------------------------"; i=$((i+1)); done; echo finished`)
	s.EnvFile, s.Once = d+"/.env", true
	if _, err := u.Start(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	dir, _ := u.Dir("log")
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	last, all := int64(0), ""
	_ = Follow(ctx, dir, -1, 1000, func(l []Line) error {
		for _, x := range l {
			if x.N <= last {
				t.Fatal("not in order")
			}
			last = x.N
			if x.N < 6 {
				all += x.T + "\n"
			}
			if strings.HasPrefix(x.T, "ended") {
				cancel()
			}
		}
		return nil
	})
	if last < 60000 {
		t.Fatalf("only %d lines", last)
	}
	if strings.Contains(all, "zebra") {
		t.Fatal("a secret is in the log")
	}
	n := int64(0)
	for _, f := range []string{"log", "log.1"} {
		if st, err := os.Stat(filepath.Join(dir, f)); err == nil {
			n += st.Size()
		}
	}
	if n > 2*logMax {
		t.Fatalf("log of %d bytes", n)
	}
}

func TestPRJ14_T03_RealPort(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("ports of programs are only read on Linux")
	}
	exe, _ := os.Executable()
	u := units(t, true)
	s := sh("port", "")
	s.Command, s.Port, s.Health = []string{exe, "serve", "0.0.0.0:39481"}, 39480, "/"
	if _, err := u.Start(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	var st State
	until(t, "ready", func() bool { st = u.State("port"); return st.Phase == Ready })
	if st.Port != 39481 || !slices.Contains(st.Listen, Listen{39481, true}) {
		t.Fatalf("%+v", st)
	}
	if h := Holders(); !slices.ContainsFunc(h, func(h Holder) bool { return h.Port == 39481 && h.Pid == st.Pid }) {
		t.Fatal(h)
	}
}

// A program that needs more than its limit is stopped, and the reason is known.
func TestRUN03_T03_Memory(t *testing.T) {
	if modes()[0] {
		t.Skip("limits need the person's own systemd")
	}
	u := units(t, false)
	s := sh("mem", "head -c 300000000 /dev/zero | tail | wc -c")
	s.Once, s.Memory = true, 64<<20
	s.Command = []string{"/bin/sh", "-c", "exec python3 -c 'x=bytearray(400*1024*1024); print(len(x))'"}
	if _, err := u.Start(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	st, err := u.Wait(context.Background(), "mem", nil)
	if err != nil || st.Reason != ByMemory {
		t.Fatalf("%+v %v\n%s", st, err, texts(t, u, "mem"))
	}
}

func TestPRJ01_SandboxKeepsOtherProjects(t *testing.T) {
	if !CanConfine() {
		t.Skip("no Landlock here")
	}
	u := units(t, true)
	mine, other := t.TempDir(), t.TempDir()
	_ = os.WriteFile(other+"/secret", []byte("treasure"), 0o600)
	_ = os.WriteFile(mine+"/t.py", []byte(`import socket, os
socket.socketpair(); socket.socket(socket.AF_INET)
try: socket.socket(socket.AF_UNIX); print("unix open")
except OSError as e: print("unix refused")
try: open("/proc/`+strconv.Itoa(os.Getpid())+`/environ").read(); print("environ open")
except OSError as e: print("environ refused")
`), 0o600)
	s := sh("box", "cat "+other+"/secret; ls "+other+"; echo x > "+other+"/new; ln "+other+"/secret "+mine+"/l; echo fine > "+mine+"/ok; cat "+mine+"/ok; python3 "+mine+"/t.py")
	s.Once, s.Sandbox = true, &Sandbox{Read: []string{"/usr", "/bin", "/lib", "/etc", "/proc"}, Write: []string{mine, "/dev"}, Must: true}
	if _, err := u.Start(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Wait(context.Background(), "box", nil); err != nil {
		t.Fatal(err)
	}
	out := texts(t, u, "box")
	if strings.Contains(out, "treasure") || !strings.Contains(out, "o fine") || !strings.Contains(out, "o unix refused") || !strings.Contains(out, "o environ refused") {
		t.Fatal(out)
	}
	for _, f := range []string{other + "/new", mine + "/l"} {
		if _, err := os.Lstat(f); err == nil {
			t.Fatal(f, "was made")
		}
	}
}

func TestParseEnv(t *testing.T) {
	n, v := ParseEnv(strings.NewReader("# c\nA=1\nexport B = \"two\\nlines\" # note\nC='x # y'\nD=plain # note\n9=no\nE\nF=$(rm -rf /)\n"))
	want := map[string]string{"A": "1", "B": "two\nlines", "C": "x # y", "D": "plain", "F": "$(rm -rf /)"}
	if len(n) != len(want) {
		t.Fatal(n)
	}
	for k, x := range want {
		if v[k] != x {
			t.Errorf("%s = %q", k, v[k])
		}
	}
}

func FuzzParseEnv(f *testing.F) {
	f.Add("A='\nB=\"\\\"\n")
	f.Fuzz(func(t *testing.T, s string) {
		n, v := ParseEnv(strings.NewReader(s))
		for _, k := range n {
			if !EnvName(k) || strings.ContainsRune(v[k], 0) {
				t.Fatal(k)
			}
		}
	})
}
