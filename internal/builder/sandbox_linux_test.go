package builder

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/builder/relocate"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/run/unpack"
)

// These tests need systemd and root rights. They install the units of the
// package under names of their own, with this test program in place of `nova`,
// and take them away again. testdata/linux.sh runs them in the Linux machine.

const (
	bldBin = "/usr/local/bin/bldt-part"
	bldDir = "/run/systemd/system"
)

func systemctl(t testing.TB, args ...string) string {
	t.Helper()
	b, err := exec.Command("/usr/bin/systemctl", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("systemctl %v: %v\n%s", args, err, b)
	}
	return string(b)
}

type machine struct {
	front net.Listener // plays NOVA's front door
	open  net.Listener // a program that listens on every address
}

func (m *machine) dial(kind string) rpc.Dialer { return rpc.Unix("/run/bldt/" + kind + ".sock") }

// install writes the units: the two of the package, one that is paused for
// want of memory and one whose border was forgotten.
func install(t *testing.T) *machine {
	from := os.Getenv("BLD_UNITS")
	if from == "" || os.Getuid() != 0 {
		t.Skip("needs systemd, root rights and the units: testdata/linux.sh")
	}
	m := &machine{}
	var err error
	if m.front, err = net.Listen("tcp4", "127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	if m.open, err = net.Listen("tcp4", "0.0.0.0:0"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.front.Close(); m.open.Close() })
	exe, _ := os.Executable()
	b, err := os.ReadFile(exe)
	if err == nil {
		err = os.WriteFile(bldBin, b, 0o755)
	}
	if err != nil {
		t.Fatal(err)
	}
	port := m.front.Addr().(*net.TCPAddr).Port
	env := fmt.Sprintf("\nEnvironment=BLD_CORE=0 BLD_SLICE=bldt.slice BLD_DIR=/run/bldt-builder BLD_PORT=%d\n", port)
	names := strings.NewReplacer(
		// The machine is shared, and a build comes last there as well.
		"CPUWeight=20", "CPUWeight=200", "Nice=10", "Nice=0",
		"/usr/bin/nova builder-border", bldBin+" bld-border", "/usr/bin/nova builder", bldBin+" bld-serve",
		"nova-builder", "bldt-builder", "novabuild.slice", "bldt.slice", "/run/nova/", "/run/bldt/", "Slice=nova.slice", "Slice=system.slice",
		"=nova-core", "=root", "EnvironmentFile=-/etc/nova/environment", "", "\n[Service]\n", "\n[Service]"+env)
	units := []string{}
	put := func(name, text string) {
		units = append(units, name)
		if err := os.WriteFile(filepath.Join(bldDir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	text := map[string]string{}
	for _, n := range []string{"nova-builder.socket", "nova-builder@.service", "nova-builder-narrow.socket", "nova-builder-narrow@.service", "nova-builder-border.service", "novabuild.slice"} {
		b, err := os.ReadFile(filepath.Join(from, n))
		if err != nil {
			t.Fatal(err)
		}
		text[n] = names.Replace(string(b))
		put(names.Replace(n), text[n])
	}
	for kind, change := range map[string]func(string) string{
		"paused": func(s string) string { return strings.Replace(s, "BLD_CORE=0", "BLD_PAUSE=1 BLD_CORE=0", 1) },
		"open":   func(s string) string { return regexp.MustCompile(`(?m)^IPAddressDeny=.*$`).ReplaceAllString(s, "") },
		// Another account than the one of Core.
		"stranger": func(s string) string { return strings.Replace(s, "BLD_CORE=0", "BLD_CORE=12345", 1) },
	} {
		put("bldt-"+kind+".socket", strings.ReplaceAll(text["nova-builder.socket"], "/run/bldt/builder.sock", "/run/bldt/"+kind+".sock"))
		put("bldt-"+kind+"@.service", strings.Replace(change(text["nova-builder@.service"]), "User=novabld-", "User=bld"+kind[:2]+"-", 1))
	}
	sockets := slices.DeleteFunc(slices.Clone(units), func(s string) bool { return !strings.HasSuffix(s, ".socket") })
	t.Cleanup(func() {
		_ = exec.Command("/usr/bin/systemctl", append([]string{"stop", "bldt*@*.service", "bldt.slice"}, sockets...)...).Run()
		for _, u := range units {
			os.Remove(filepath.Join(bldDir, u))
		}
		for _, d := range []string{"/run/bldt", "/run/bldt-builder", "/run/systemd/system.control/bldt.slice.d", bldBin} {
			os.RemoveAll(d)
		}
		_ = exec.Command("/usr/bin/systemctl", "daemon-reload").Run()
	})
	systemctl(t, "daemon-reload")
	systemctl(t, append([]string{"start"}, sockets...)...)
	return m
}

// tryPy opens addresses and tells what became of it.
const tryPy = `
import socket,sys
for a in sys.argv[1:]:
    h,p=a.rsplit(":",1)
    s=socket.socket(socket.AF_INET6 if ":" in h else socket.AF_INET); s.settimeout(0.7)
    try: s.connect((h,int(p))); print("OPEN",a)
    except OSError as e: print("closed" if not isinstance(e,ConnectionRefusedError) else "OPEN(refused)",a)
`

func one(t *testing.T, dial rpc.Dialer, in release.BuildIn, src Sources) (*seen, error) {
	t.Helper()
	s := &seen{}
	if src.Source == nil {
		src.Source = bytesOf(archive(t, file("try.py", tryPy)), true)
	}
	b, err := Build(t.Context(), dial, in, src, s.take, &s.result, &s.store)
	if err == nil {
		t.Logf("%+v %+v\n%s", b, s.ends, s.text.String())
	} else {
		t.Logf("%v\n%s", err, s.text.String())
	}
	return s, err
}

func value(t *testing.T, text, key string) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)\|` + key + `=(.*)$`).FindStringSubmatch(text)
	if m == nil {
		t.Fatalf("%s is missing in\n%s", key, text)
	}
	return m[1]
}

func TestLinuxSandbox(t *testing.T) {
	m := install(t)
	// A folder of the server that no list knows, open for everybody.
	if err := os.MkdirAll("/bldt-data", 0o755); err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll("/bldt-data")
	if err := os.WriteFile("/bldt-data/x", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	var uids []string
	mine, err := own()
	if err != nil {
		t.Fatal(err)
	}
	here := ""
	for _, a := range mine {
		if a.Is4() && !a.IsLoopback() {
			here = a.String()
			break
		}
	}
	openPort := m.open.Addr().(*net.TCPAddr).Port
	frontPort := m.front.Addr().(*net.TCPAddr).Port

	t.Run("border", func(t *testing.T) {
		in := input(
			`echo uid=$(id -u); ls /home /root /var/lib/nova /bldt-data 2>&1; ls /etc /var /run | tr '\n' ' '; echo; echo x > /etc/x; echo x > /usr/x; echo x > /tmp/bldt-left; echo x > /dev/shm/bldt-left; echo fine > /dev/stderr; [ -s "$K" ] && echo "K is $K"; stat -f -c %T "$K"; true`,
			`(setsid sh -c 'sleep 4242 & sleep 4243' &) ; nohup setsid sleep 4244 >/dev/null 2>&1 & sleep 0.3; echo left=$(ps -e -o args | grep -c '[s]leep 424')`,
			`echo left=$(ps -e -o args | grep -c '[s]leep 424'); ps -e -o pid,args`,
			`g=/sys/fs/cgroup$(cut -d: -f3 /proc/self/cgroup); echo max=$(cat $g/memory.max); echo max > $g/memory.max; echo 0 > $(dirname $g)/main/cgroup.procs; echo max=$(cat $g/memory.max); echo pids=$(cat $g/pids.max); unshare -Ur true; true`,
			fmt.Sprintf(`python3 try.py 127.0.0.1:%d 127.0.0.1:%d %s:%d 127.0.0.53:%d 127.0.0.53:53 ::1:22 0.0.0.0:%d 10.0.0.1:80 192.168.0.1:80 100.64.0.1:80 169.254.169.254:80 172.17.0.1:%d fd00:ec2::254:80; python3 try.py 1.1.1.1:443 registry.npmjs.org:443`, frontPort, openPort, here, openPort, openPort, openPort, openPort),
		)
		in.Hand = &unit.Hand{Files: map[string]string{"K": "keepthissecret"}}
		s, err := one(t, m.dial("builder"), in, Sources{})
		if err != nil {
			t.Fatal(err)
		}
		out := s.text.String()
		step := func(n int) string {
			var l []string
			for x := range strings.Lines(out) {
				if strings.HasPrefix(x, fmt.Sprintf("s%d|", n)) {
					l = append(l, x)
				}
			}
			return strings.Join(l, "")
		}
		uids = append(uids, value(t, out, "uid"))
		if n, _ := strconv.Atoi(uids[0]); !dynamic(n) {
			t.Error("the account is", n)
		}
		for _, want := range []string{"s1|fine", "tmpfs", "K is /dev/shm/nova-build/K", "cannot create /etc/x", "cannot create /usr/x"} {
			if !strings.Contains(step(1), want) {
				t.Errorf("%q is missing", want)
			}
		}
		if n := strings.Count(step(1), "ermission denied") + strings.Count(step(1), "No such file"); n < 4 {
			t.Error("a folder of the server could be read")
		}
		if value(t, step(2), "left") == "0" || value(t, step(3), "left") != "0" {
			t.Error("programs live on in the next step")
		}
		if n := strings.Count(step(4), "max=268435456\n"); n != 2 || !strings.Contains(step(4), "pids=2048\n") || !strings.Contains(step(4), "unshare failed") || strings.Contains(step(3), "bld-serve") {
			t.Error("a step can change its limits or look into the Builder")
		}
		if o := step(5); strings.Count(o, "closed ") != 13 || strings.Count(o, "|OPEN ") != 2 {
			t.Error("the network is not as it should be")
		}
	})
	if len(uids) == 0 {
		return
	}
	t.Run("nothing stays", func(t *testing.T) {
		time.Sleep(time.Second)
		for _, p := range []string{"/var/tmp/*bldt-builder*", "/tmp/systemd-private-*-bldt*", "/var/tmp/systemd-private-*-bldt*", "/dev/shm/*bldt*", "/dev/shm/nova-build", "/sys/fs/cgroup/bldt.slice/*@*"} {
			if l, _ := filepath.Glob(p); len(l) > 0 {
				t.Errorf("%v is still there", l)
			}
		}
		b, _ := exec.Command("/usr/bin/pgrep", "-u", uids[0]).Output()
		c, _ := exec.Command("/usr/bin/pgrep", "-f", "sleep 424").Output()
		if len(b)+len(c) > 0 {
			t.Errorf("programs are left: %s %s", b, c)
		}
		if s := systemctl(t, "list-units", "--all", "--no-legend", "--plain", "bldt-builder@*"); strings.TrimSpace(s) != "" {
			t.Error(s)
		}
	})
	t.Run("another account each time", func(t *testing.T) {
		got := make(chan string, 3)
		for range cap(got) {
			go func() {
				var s seen
				_, err := Build(t.Context(), m.dial("builder"), input(`sleep 1; echo uid=$(id -u); ls /tmp /var/tmp /dev/shm; ps -e | wc -l`), Sources{Source: bytesOf(archive(t, file("a", "a")), true)}, s.take, io.Discard, nil)
				got <- fmt.Sprint(s.text.String(), err)
			}()
		}
		for range cap(got) {
			x := <-got
			u := regexp.MustCompile(`uid=[0-9]+`).FindString(x)
			if u == "" || strings.Contains(x, "bldt-left") || strings.HasSuffix(x, "refused") || slices.Contains(uids, u[4:]) {
				t.Errorf("the sandbox was used before: %v, %s", uids, x)
				continue
			}
			uids = append(uids, u[4:])
		}
		t.Log(uids)
	})
	for name, c := range map[string]struct {
		in     release.BuildIn
		code   string
		change func(*release.BuildIn)
	}{
		"memory": {input("echo first", `python3 -c "x=bytearray(600<<20); print('too much')"`), "DEP-05-E1", nil},
		"time":   {input(`(setsid sleep 4245 &); sleep 4246`), "DEP-05-E2", func(i *release.BuildIn) { i.Limit = 2 * time.Second }},
		"disk":   {input(`mkdir d; for i in 1 2 3 4 5 6 7 8; do head -c 10000000 /dev/zero > d/$i; sleep 0.4; done; sleep 20`), "BUILD-DISK", func(i *release.BuildIn) { i.DiskMB = 40 }},
		"file":   {input(`head -c 90000000 /dev/zero > /tmp/one`), "BUILD-DISK", func(i *release.BuildIn) { i.DiskMB = 40 }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if c.change != nil {
				c.change(&c.in)
			}
			s, err := one(t, m.dial("builder"), c.in, Sources{})
			var f *fault.Fault
			if !errors.As(err, &f) || f.Code != c.code || strings.Contains(s.text.String(), "too much") {
				t.Errorf("%v, not %s; %+v", err, c.code, s.ends)
			}
		})
	}
	t.Run("paused", func(t *testing.T) {
		t.Parallel()
		s, err := one(t, m.dial("paused"), input(`for i in 1 2 3 4 5 6 7 8 9 10; do date +%s; sleep 0.1; done`), Sources{})
		if err != nil {
			t.Fatal(err)
		}
		if len(s.ends) != 1 || s.ends[0].Ms < 2500 {
			t.Errorf("the build was not paused: %+v", s.ends)
		}
	})
	t.Run("open border", func(t *testing.T) {
		t.Parallel()
		_, err := one(t, m.dial("open"), input(`echo never`), Sources{})
		var f *fault.Fault
		if !errors.As(err, &f) || f.Code != "BUILD-SANDBOX" || !strings.Contains(f.Detail, "can be reached") {
			t.Error(err)
		}
	})
	t.Run("stranger", func(t *testing.T) {
		t.Parallel()
		if _, err := one(t, m.dial("stranger"), input(`echo never`), Sources{}); err == nil {
			t.Error("another account than the one of Core may build")
		}
	})
	t.Run("narrow", func(t *testing.T) {
		t.Parallel()
		in := input(
			fmt.Sprintf(`python3 try.py 127.0.0.1:%d 127.0.0.1:%d %s:%d 1.1.1.1:443 10.0.0.1:80`, frontPort, openPort, here, openPort),
			`python3 udp.py`,
			`curl -sS -m 20 -o /dev/null -w 'npm=%{http_code}\n' https://registry.npmjs.org/left-pad; curl -sS -m 20 -o /dev/null -w 'pypi=%{http_code}\n' https://pypi.org/simple/six/; curl -sS -m 5 https://example.org/; curl -sS --noproxy '*' -m 5 https://registry.npmjs.org/; true`)
		in.Packages = true
		s, err := one(t, m.dial("builder-narrow"), in, Sources{Source: bytesOf(archive(t, file("try.py", tryPy), file("udp.py", `
import socket
def t(n,f):
    try: f(); print("OPEN",n)
    except OSError as e: print("closed",n,e)
t("udp",lambda: socket.socket(socket.AF_INET,socket.SOCK_DGRAM))
t("udp6",lambda: socket.socket(socket.AF_INET6,socket.SOCK_DGRAM))
t("mptcp",lambda: socket.socket(socket.AF_INET,socket.SOCK_STREAM,262))
t("fast open",lambda: socket.socket().sendto(b"x",0x20000000,("1.1.1.1",443)))
t("fast open message",lambda: socket.socket().sendmsg([b"x"],[],0x20000000,("1.1.1.1",443)))
`)), true)})
		if err != nil {
			t.Fatal(err)
		}
		out := s.text.String()
		if strings.Contains(out, "OPEN") || strings.Count(out, "|closed ") != 10 || value(t, out, "npm") != "200" || value(t, out, "pypi") != "200" || strings.Count(out, "curl: ") != 2 {
			t.Error("the network is not as narrow as it should be")
		}
	})
	t.Run("wrong socket", func(t *testing.T) {
		t.Parallel()
		in := input(`echo never`)
		in.Packages = true
		if _, err := one(t, m.dial("builder"), in, Sources{}); err == nil {
			t.Error("a narrow build ran with the whole internet")
		}
	})
	if n := os.Getenv("BLD_NODE"); n != "" {
		for _, narrow := range []bool{false, true} {
			t.Run(fmt.Sprint("node, narrow ", narrow), func(t *testing.T) {
				t.Parallel()
				in := input("npm install --no-audit --no-fund", "npm run build")
				in.Plan.Runtimes = []release.Runtime{{Lang: "node", Version: "22"}}
				in.Plan.Style, in.Plan.Start, in.Plan.Output = release.Static, "", "dist"
				in.Plan.Store, in.KeepMB, in.Packages = true, 200, narrow
				in.MemoryMB, in.DiskMB, in.Limit = 700, 1000, 50*time.Second
				kind := "builder"
				if narrow {
					kind = "builder-narrow"
				}
				s, err := one(t, m.dial(kind), in, Sources{Runtimes: map[string]Opener{"node": fromFile(n)}, Source: bytesOf(archive(t,
					file("package.json", `{"name":"x","private":true,"scripts":{"build":"vite build"},"devDependencies":{"vite":"6"}}`),
					file("index.html", `<!doctype html><title>x</title><script type="module" src="/main.js"></script>`), file("main.js", "document.title = 'built'\n")), true)})
				if err != nil {
					t.Fatal(err)
				}
				if c := contents(t, s.result.Bytes()); c["index.html"] == "" || len(s.tools) != 2 || s.store.Len() < 1<<20 {
					t.Errorf("%d files, %+v, store %d", len(c), s.tools, s.store.Len())
				}
			})
		}
	}
	if n := os.Getenv("BLD_PYTHON"); n != "" {
		t.Run("python", func(t *testing.T) {
			t.Parallel()
			in := input("python3 -m venv .venv", ".venv/bin/pip install six==1.17.0", `.venv/bin/python -c "import six; print('six='+six.__version__)"`)
			in.Plan.Runtimes = []release.Runtime{{Lang: "python", Version: "3.13"}}
			in.MemoryMB, in.DiskMB, in.Limit = 500, 1000, 50*time.Second
			s, err := one(t, m.dial("builder"), in, Sources{Runtimes: map[string]Opener{"python": fromFile(n)}})
			if err != nil {
				t.Fatal(err)
			}
			moved(t, s.result.Bytes(), n)
		})
	}
}

func fromFile(p string) Opener {
	return func(context.Context) (io.ReadCloser, int64, error) {
		f, err := os.Open(p)
		if err != nil {
			return nil, 0, err
		}
		st, err := f.Stat()
		return f, st.Size(), err
	}
}

// moved does what the worker does with a result, and runs it.
func moved(t *testing.T, result []byte, python string) {
	t.Helper()
	d := t.TempDir()
	app, rt := filepath.Join(d, "app"), filepath.Join(d, "rt")
	for to, r := range map[string]io.Reader{app: bytes.NewReader(result), rt: nil} {
		if err := os.Mkdir(to, 0o755); err != nil {
			t.Fatal(err)
		}
		if r == nil {
			f, err := os.Open(python)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			r = f
		}
		if err := unpackTo(to, r, unpack.Limits{Bytes: 1 << 30, Files: 100_000}); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(relocate.Relocate(app, AppDir(release.Plan{}), app), relocate.Relocate(app, RuntimeDir("python"), rt)); err != nil {
		t.Fatal(err)
	}
	b, err := exec.Command(app+"/.venv/bin/python", "-c", "import six,sys; print(six.__file__, sys.version)").CombinedOutput()
	if err != nil || !strings.HasPrefix(string(b), app) {
		t.Errorf("%v: %s", err, b)
	}
	if b, err := exec.Command(app+"/.venv/bin/pip", "--version").CombinedOutput(); err != nil {
		t.Errorf("%v: %s", err, b)
	}
	t.Logf("moved: %s", b)
}
