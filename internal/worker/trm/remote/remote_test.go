package remote

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/nova-desktop/nova/internal/fault"
)

// machine is a stand-in for another server. It lets one key in, answers a
// shell with one line, and passes connections on.
type machine struct {
	t       *testing.T
	l       net.Listener
	host    string
	port    int
	allow   ssh.PublicKey
	mu      sync.Mutex
	key     ssh.Signer
	offered int
	asked   []string
}

func key(t *testing.T) (ssh.Signer, string) {
	t.Helper()
	_, k, _ := ed25519.GenerateKey(rand.Reader)
	s, err := ssh.NewSignerFromKey(k)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ssh.MarshalPrivateKey(k, "test")
	if err != nil {
		t.Fatal(err)
	}
	return s, string(pem.EncodeToMemory(b))
}

func newMachine(t *testing.T, allow ssh.PublicKey) *machine {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	m := &machine{t: t, l: l, host: "127.0.0.1", port: l.Addr().(*net.TCPAddr).Port, allow: allow}
	m.key, _ = key(t)
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go m.serve(c)
		}
	}()
	return m
}

func (m *machine) serve(c net.Conn) {
	defer c.Close()
	m.mu.Lock()
	k := m.key
	m.mu.Unlock()
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, p ssh.PublicKey) (*ssh.Permissions, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.offered++
		if m.allow != nil && bytes.Equal(p.Marshal(), m.allow.Marshal()) {
			return nil, nil
		}
		return nil, fmt.Errorf("no")
	}}
	cfg.AddHostKey(k)
	sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	defer sc.Close()
	go ssh.DiscardRequests(reqs)
	for n := range chans {
		switch n.ChannelType() {
		case "direct-tcpip":
			var d struct {
				Host string
				Port uint32
				From string
				FP   uint32
			}
			_ = ssh.Unmarshal(n.ExtraData(), &d)
			o, err := net.Dial("tcp", net.JoinHostPort(d.Host, strconv.Itoa(int(d.Port))))
			if err != nil {
				_ = n.Reject(ssh.ConnectionFailed, "no")
				continue
			}
			ch, r, _ := n.Accept()
			go ssh.DiscardRequests(r)
			go func() { _, _ = io.Copy(o, ch); o.Close() }()
			go func() { _, _ = io.Copy(ch, o); ch.Close() }()
		case "session":
			ch, r, _ := n.Accept()
			go func() {
				for q := range r {
					m.mu.Lock()
					m.asked = append(m.asked, q.Type)
					m.mu.Unlock()
					_ = q.Reply(q.Type == "pty-req" || q.Type == "shell", nil)
					if q.Type == "shell" {
						fmt.Fprintf(ch, "welcome %s\r\n", sc.User())
						_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ C uint32 }{7}))
						ch.Close()
					}
				}
			}()
		default:
			_ = n.Reject(ssh.UnknownChannelType, "no")
		}
	}
}

func (m *machine) hop(key string) Hop { return Hop{Host: m.host, Port: m.port, User: "ana", Key: key} }

func place(t *testing.T) Remote {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "nv-trm-r")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	_ = os.MkdirAll(filepath.Join(d, "home", ".ssh"), 0o700)
	return Remote{Dir: filepath.Join(d, "nova"), Home: filepath.Join(d, "home")}
}

func look(t *testing.T, r Remote, to Target, k Kept) Checked {
	t.Helper()
	c, err := r.Look(context.Background(), to, k)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func trust(t *testing.T, r Remote, i Identity) {
	t.Helper()
	if err := r.Trust(i.Host, i.Port, i.Key); err != nil {
		t.Fatal(err)
	}
}

// First contact, the known machine, and a machine that identifies itself
// differently: there nothing is offered, not even the public key.
func TestTRM10_T02_Identity(t *testing.T) {
	r := place(t)
	s, private := key(t)
	m := newMachine(t, s.PublicKey())
	to, kept := Target{Hop: m.hop("kept:k1")}, Kept{"k1": private}
	c := look(t, r, to, kept)
	if len(c.Identities) != 1 || c.Identities[0].State != "new" || c.Identities[0].Print != ssh.FingerprintSHA256(m.key.PublicKey()) || m.offered != 0 {
		t.Fatalf("%+v offered %d", c, m.offered)
	}
	trust(t, r, c.Identities[0])
	if c = look(t, r, to, kept); !c.Ready() || c.Key != "accepted" {
		t.Fatalf("%+v", c)
	}
	m.mu.Lock()
	was := ssh.FingerprintSHA256(m.key.PublicKey())
	m.key, _ = key(t)
	m.offered = 0
	m.mu.Unlock()
	c = look(t, r, to, kept)
	if i := c.Identities[0]; i.State != "changed" || len(i.Before) != 1 || i.Before[0] != was || m.offered != 0 {
		t.Fatalf("%+v offered %d", c, m.offered)
	}
	if _, err := r.Prepare(r.Dir, r.Dir, to, kept, c); err == nil {
		t.Fatal("a changed identity was accepted")
	}
	// After the comparison the new one replaces the old one.
	trust(t, r, c.Identities[0])
	if c = look(t, r, to, kept); !c.Ready() {
		t.Fatalf("%+v", c)
	}
}

// What ssh itself knows counts as well, also with hashed names and when a key
// was called back.
func TestTRM10_KnownToSSH(t *testing.T) {
	r := place(t)
	m := newMachine(t, nil)
	file := filepath.Join(r.Home, ".ssh", "known_hosts")
	line := fmt.Sprintf("[%s]:%d %s", m.host, m.port, ssh.MarshalAuthorizedKey(m.key.PublicKey()))
	if err := os.WriteFile(file, []byte("# mine\nbroken line\n"+line), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(genExe, "-H", "-f", file).CombinedOutput(); err != nil {
		t.Skip(string(out))
	}
	b, _ := os.ReadFile(file)
	if bytes.Contains(b, []byte(m.host)) {
		t.Skip("names were not hashed")
	}
	if c := look(t, r, Target{Hop: m.hop(Ask)}, nil); !c.Ready() || c.Key != "later" {
		t.Fatalf("%+v", c)
	}
	if err := os.WriteFile(file, []byte("@revoked "+line), 0o600); err != nil {
		t.Fatal(err)
	}
	if c := look(t, r, Target{Hop: m.hop(Ask)}, nil); c.Ready() || c.Identities[0].State != "revoked" {
		t.Fatalf("%+v", c)
	}
}

func TestTRM10_T03_KeyRefused(t *testing.T) {
	r := place(t)
	_, private := key(t)
	s, _ := ssh.ParsePrivateKey([]byte(private))
	m := newMachine(t, nil)
	to, kept := Target{Hop: m.hop("kept:k1")}, Kept{"k1": private}
	trust(t, r, look(t, r, to, kept).Identities[0])
	c := look(t, r, to, kept)
	if c.Key != "refused" || c.Public != PublicLine(s.PublicKey(), "nova") || strings.Contains(c.Public, "PRIVATE") {
		t.Fatalf("%+v", c)
	}
	m.l.Close()
	_, err := r.Look(context.Background(), to, kept)
	if f := fault.From(err); f.Code != "TRM-SSH-UNREACHABLE" {
		t.Fatal(err)
	}
}

// The real ssh goes the way that was checked, directly and through a third
// machine. The private key is in no file and no argument.
func TestTRM10_T01_RealSSH(t *testing.T) {
	if _, err := os.Stat(sshExe); err != nil {
		t.Skip("no ssh")
	}
	s, private := key(t)
	for _, via := range []bool{false, true} {
		t.Run(fmt.Sprint(via), func(t *testing.T) {
			r := place(t)
			m, v := newMachine(t, s.PublicKey()), newMachine(t, s.PublicKey())
			to, kept := Target{Hop: m.hop("kept:k1")}, Kept{"k1": private}
			if via {
				h := v.hop("file:id_via")
				to.Via = &h
				if err := os.WriteFile(filepath.Join(r.Home, ".ssh", "id_via"), []byte(private), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for range 3 {
				if c := look(t, r, to, kept); !c.Ready() {
					trust(t, r, c.Identities[len(c.Identities)-1])
				}
			}
			c := look(t, r, to, kept)
			if c.Key != "accepted" || via && (len(c.Identities) != 2 || !c.Identities[0].Via) {
				t.Fatalf("%+v", c)
			}
			dir := filepath.Join(r.Dir, "shellid")
			args, err := r.Prepare(dir, r.Dir, to, kept, c)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, args[0], args[1:]...)
			cmd.Env = []string{"HOME=" + r.Home, "PATH=/usr/bin:/bin", "TERM=xterm", "SSH_AUTH_SOCK=/nonexistent"}
			cmd.Stdin = strings.NewReader("")
			out, err := cmd.CombinedOutput()
			if !strings.Contains(string(out), "welcome ana") || cmd.ProcessState.ExitCode() != 7 {
				t.Fatalf("%v: %s", err, out)
			}
			for _, a := range m.asked {
				if strings.Contains(a, "auth-agent") || strings.Contains(a, "x11") {
					t.Fatal("something was forwarded: ", a)
				}
			}
			secret := strings.Split(private, "\n")[2]
			_ = filepath.WalkDir(r.Dir, func(p string, d os.DirEntry, err error) error {
				if b, _ := os.ReadFile(p); bytes.Contains(b, []byte(secret)) {
					t.Errorf("the private key is in %s", p)
				}
				return nil
			})
			// The identity changes between the look and the shell.
			m.mu.Lock()
			m.key, _ = key(t)
			m.mu.Unlock()
			cmd = exec.CommandContext(ctx, args[0], args[1:]...)
			cmd.Env = []string{"HOME=" + r.Home, "PATH=/usr/bin:/bin"}
			if out, err := cmd.CombinedOutput(); err == nil || strings.Contains(string(out), "welcome") {
				t.Fatalf("ssh accepted another identity: %s", out)
			}
		})
	}
}

func TestTRM10_T06_HostileValues(t *testing.T) {
	good := Hop{Host: "db.internal", Port: 22, User: "ana", Key: Ask}
	if h := good; h.Check() != nil {
		t.Fatal(h.Check())
	}
	for _, h := range []string{"", "-oProxyCommand=x", "a b", "a\nProxyCommand x", "a;b", "$(id)", "a%h", "fe80::1%eth0", "a/b", "a\"b", strings.Repeat("a", 300)} {
		x := good
		if x.Host = h; x.Check() == nil {
			t.Errorf("host %q", h)
		}
	}
	for _, u := range []string{"", "-l", "a b", "a\nb", "a\"", "%r", "a;b"} {
		x := good
		if x.User = u; x.Check() == nil {
			t.Errorf("user %q", u)
		}
	}
	for _, k := range []string{"", "file:", "file:../x", "file:.hidden", "file:a/b", "file:a\nb", "file:a\"b", "file:%d", "kept:", "kept:a b", "other"} {
		x := good
		if x.Key = k; x.Check() == nil {
			t.Errorf("key %q", k)
		}
	}
	for _, p := range []int{-1, 65536} {
		x := good
		if x.Port = p; x.Check() == nil {
			t.Errorf("port %d", p)
		}
	}
	if (&Target{good, &good}).Check() == nil {
		t.Error("a password on the way")
	}
	r := place(t)
	if r.Trust("a\nb", 22, "x") == nil || r.Trust("a", 22, "!!") == nil || r.Trust("a", 22, "aGVsbG8=") == nil {
		t.Error("trusted nonsense")
	}
}

func TestTRM10_KeysAndImport(t *testing.T) {
	r := place(t)
	s, private := key(t)
	d := filepath.Join(r.Home, ".ssh")
	w := func(n, text string) {
		if err := os.WriteFile(filepath.Join(d, n), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	w("id_ed25519", private)
	w("notes", "nothing")
	w("config", "Host db\n  HostName 10.0.0.7\n  User ana\n  Port 2222\n  IdentityFile "+d+"/id_ed25519\n  ProxyJump gate\nHost gate\n  HostName gate.example\n  User door\n  IdentityFile "+d+"/id_ed25519\nHost odd\n  ProxyCommand touch "+r.Home+"/ran\n  User x\nHost *.wild !no\n  User y\n")
	_ = os.Symlink("/etc/passwd", filepath.Join(d, "id_link"))
	l := r.Keys()
	if len(l) != 1 || l[0].ID != "file:id_ed25519" || l[0].Public != PublicLine(s.PublicKey(), "id_ed25519") {
		t.Fatalf("%+v", l)
	}
	f, err := r.Import(context.Background())
	if err != nil || len(f) != 3 {
		t.Fatalf("%+v %v", f, err)
	}
	if db := f[0]; db.Name != "db" || db.Host != "10.0.0.7" || db.Port != 2222 || db.User != "ana" || db.Key != "file:id_ed25519" || db.Via == nil || db.Via.Host != "gate.example" || db.Via.User != "door" {
		t.Fatalf("%+v", f[0])
	}
	if odd := f[2]; len(odd.Left) != 1 || odd.Left[0] != "proxycommand" {
		t.Fatalf("%+v", odd)
	}
	if _, err := os.Stat(filepath.Join(r.Home, "ran")); err == nil {
		t.Fatal("the import ran a command")
	}
}

// An identity that could not be taken out is not reported as forgotten.
func TestTRM10_ForgetTellsFailures(t *testing.T) {
	r := Remote{Dir: t.TempDir()}
	if err := r.Forget("a.example", 22); err != nil {
		t.Error("nothing was known, which is fine:", err)
	}
	if err := os.Mkdir(r.own(), 0o700); err != nil { // cannot be read as a file
		t.Fatal(err)
	}
	if r.Forget("a.example", 22) == nil {
		t.Error("it says that the identity is forgotten")
	}
}
