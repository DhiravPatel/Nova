package git

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/nova-desktop/nova/internal/fault"
)

func newPair(t *testing.T) (string, ssh.PublicKey) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	p, _ := ssh.NewPublicKey(pub)
	return string(pem.EncodeToMemory(b)), p
}

// sshHost is a code host with one key for one repository.
func sshHost(t *testing.T, m *Module, allowed ssh.PublicKey, root, only string, write bool) (addr string, offered *[]string) {
	t.Helper()
	_, hostPriv, _ := ed25519.GenerateKey(rand.Reader)
	signer, _ := ssh.NewSignerFromKey(hostPriv)
	offered = &[]string{}
	conf := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		*offered = append(*offered, ssh.FingerprintSHA256(k))
		if string(k.Marshal()) == string(allowed.Marshal()) {
			return &ssh.Permissions{}, nil
		}
		return nil, fmt.Errorf("unknown key")
	}}
	conf.AddHostKey(signer)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	_, port, _ := net.SplitHostPort(l.Addr().String())
	old := hostKeys
	hostKeys = append(append([]byte{}, old...), []byte("\n[127.0.0.1]:"+port+" "+string(ssh.MarshalAuthorizedKey(signer.PublicKey())))...)
	t.Cleanup(func() { hostKeys = old })
	serve := func(c net.Conn) {
		defer c.Close()
		_, chans, reqs, err := ssh.NewServerConn(c, conf)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(reqs)
		for n := range chans {
			ch, rs, err := n.Accept()
			if err != nil {
				return
			}
			go func() {
				defer ch.Close()
				for r := range rs {
					if r.Type != "exec" {
						_ = r.Reply(false, nil)
						continue
					}
					_ = r.Reply(true, nil)
					end := func(code byte) { _, _ = ch.SendRequest("exit-status", false, []byte{0, 0, 0, code}) }
					verb, path, _ := strings.Cut(string(r.Payload[4:]), " ")
					if path = strings.Trim(path, "'/"); path != only {
						fmt.Fprintln(ch.Stderr(), "ERROR: Repository not found.")
						end(1)
						return
					}
					if verb == "git-receive-pack" && !write {
						fmt.Fprintln(ch.Stderr(), "ERROR: The key you are authenticating with has been marked as read only.")
						end(1)
						return
					}
					x := exec.Command(m.Git, strings.TrimPrefix(verb, "git-"), filepath.Join(root, path))
					x.Env = []string{"HOME=" + m.Home, "PATH=/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM=1"}
					in, _ := x.StdinPipe()
					x.Stdout, x.Stderr = ch, ch.Stderr()
					go func() { _, _ = io.Copy(in, ch); in.Close() }()
					if x.Run() != nil {
						end(1)
						return
					}
					end(0)
					return
				}
			}()
		}
	}
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go serve(c)
		}
	}()
	return "ssh://git@127.0.0.1:" + port + "/", offered
}

// A key of NOVA opens exactly one repository, lies in no file, and no other key
// of the account is offered.
func TestGIT02_T01_T02_Key(t *testing.T) {
	if program("ssh") == "" {
		t.Skip("no ssh here")
	}
	m := module(t)
	root := t.TempDir()
	src := repo(t, m, map[string]string{"a.txt": "1\n"})
	sh(t, m, root, "clone", "-q", "--bare", src, root+"/one.git")
	key, pub := newPair(t)
	base, offered := sshHost(t, m, pub, root, "one.git", false)
	in := TestIn{Address: base + "one.git", Access: Access{Key: key}}
	o := must[TestOut](t)(m.Test(bg, in))
	if o.Branches != 1 || o.CanWrite {
		t.Fatalf("%+v", o)
	}
	for _, x := range *offered {
		if x != ssh.FingerprintSHA256(pub) {
			t.Fatal("another key was offered")
		}
	}
	in.Write = true
	if _, err := m.Test(bg, in); code(err) != "GIT-NO-WRITE" {
		t.Fatalf("%+v", fault.From(err))
	}
	in.Write, in.Address = false, base+"two.git"
	if _, err := m.Test(bg, in); code(err) != "GIT-02-E1" {
		t.Fatalf("%+v", fault.From(err))
	}
	other, _ := newPair(t)
	in.Address, in.Access.Key = base+"one.git", other
	if _, err := m.Test(bg, in); code(err) != "GIT-KEY-UNKNOWN" {
		t.Fatalf("%+v", fault.From(err))
	}
	in.Access.Key = "-----BEGIN nonsense"
	_, err := m.Test(bg, in)
	if b, _ := json.Marshal(fault.From(err)); code(err) != "GIT-KEY" || strings.Contains(string(b), "nonsense") {
		t.Fatalf("%s", b)
	}
	c := must[Cloned](t)(m.Clone(bg, CloneIn{Address: base + "one.git", Parent: "p", Name: "x", Access: Access{Key: key}}, nil))
	if get(t, string(c.Path), "a.txt") != "1\n" {
		t.Fatal("not there")
	}
	// Nothing of the key is on the disk.
	for _, dir := range []string{m.Home, os.TempDir()} {
		_ = filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
			if err != nil || e.IsDir() && dir != m.Home && p != dir && !strings.HasPrefix(e.Name(), "nova-git-") {
				return filepath.SkipDir
			}
			if i, err := e.Info(); err == nil && i.Mode().IsRegular() && i.Size() < 1<<20 {
				if b, _ := os.ReadFile(p); strings.Contains(string(b), strings.Split(key, "\n")[2]) {
					t.Errorf("%s holds the key", p)
				}
			}
			return nil
		})
	}
}
