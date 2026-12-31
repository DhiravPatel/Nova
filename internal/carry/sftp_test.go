package carry

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/nova-desktop/nova/internal/vault"
)

// server is another server with SFTP. It serves the folder dir.
type server struct {
	dir     string
	key     ssh.Signer
	conf    *ssh.ServerConfig
	addr    *net.TCPAddr
	logins  atomic.Int32
	connect atomic.Int32
	// cut ends the next connection after so many bytes have arrived.
	cut atomic.Int64
	// mute stops answering, without closing.
	mute atomic.Bool
}

type fragile struct {
	net.Conn
	left int64
}

func (c *fragile) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if c.left -= int64(n); c.left < 0 {
		c.Close()
		return 0, io.EOF
	}
	return n, err
}

func signer(t *testing.T) (ssh.Signer, string) {
	t.Helper()
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s, err := ssh.NewSignerFromKey(k)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ssh.MarshalPrivateKey(k, "")
	if err != nil {
		t.Fatal(err)
	}
	return s, string(pem.EncodeToMemory(b))
}

func shell(t *testing.T, kex ...string) (*server, Place) {
	t.Helper()
	s := &server{dir: t.TempDir()}
	s.key, _ = signer(t)
	user, private := signer(t)
	s.conf = &ssh.ServerConfig{Config: ssh.Config{KeyExchanges: kex}, MaxAuthTries: 3,
		PasswordCallback: func(m ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
			s.logins.Add(1)
			if m.User() == "nova" && string(p) == "password-1" {
				return nil, nil
			}
			return nil, errors.New("no")
		},
		PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
			if bytes.Equal(k.Marshal(), user.PublicKey().Marshal()) {
				return nil, nil
			}
			return nil, errors.New("no")
		}}
	s.conf.AddHostKey(s.key)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	s.addr = l.Addr().(*net.TCPAddr)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			s.connect.Add(1)
			if n := s.cut.Swap(0); n > 0 {
				c = &fragile{c, n}
			}
			go s.serve(c)
		}
	}()
	return s, Place{Kind: SFTP, Host: "127.0.0.1", Port: s.addr.Port, User: "nova", PrivateKey: private, Prefix: "copies/one",
		HostKey: string(ssh.MarshalAuthorizedKey(s.key.PublicKey()))}
}

func (s *server) serve(c net.Conn) {
	defer c.Close()
	if s.mute.Load() {
		_, _ = io.Copy(io.Discard, c)
		return
	}
	conn, chans, reqs, err := ssh.NewServerConn(c, s.conf)
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(reqs)
	for n := range chans {
		ch, in, err := n.Accept()
		if err != nil {
			return
		}
		go func() {
			for r := range in {
				_ = r.Reply(r.Type == "subsystem" && string(r.Payload[4:]) == "sftp", nil)
			}
		}()
		go func() {
			defer ch.Close()
			if f, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(s.dir)); err == nil {
				_ = f.Serve()
			}
		}()
	}
}

func (s *server) files(t *testing.T) (out []string) {
	t.Helper()
	_ = filepath.WalkDir(s.dir, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			out = append(out, strings.TrimPrefix(p, s.dir))
		}
		return nil
	})
	return out
}

func TestBKP02_SFTP(t *testing.T) {
	srv, p := shell(t)
	open := serve(t, newCarrier(quick(nil).site))
	behave(t, New(open, p))
	if n := srv.connect.Load(); n > 20 {
		t.Error("connections are not used again:", n)
	}
	for _, f := range srv.files(t) {
		if strings.Contains(f, ".nova-part-") {
			t.Error("left:", f)
		}
	}
	// What a cut connection left long ago is cleaned up, something new is not.
	dir := filepath.Join(srv.dir, "copies/one/index")
	for _, n := range []string{"old", "new"} {
		if err := os.WriteFile(filepath.Join(dir, ".nova-part-"+n), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().Add(-72 * time.Hour)
	_ = os.Chtimes(filepath.Join(dir, ".nova-part-old"), old, old)
	if got := names(t, New(open, p), "index/"); len(got) != 1 {
		t.Error(got)
	}
	if _, err := os.Stat(filepath.Join(dir, ".nova-part-old")); !os.IsNotExist(err) {
		t.Error("the old part is still there")
	}
	if _, err := os.Stat(filepath.Join(dir, ".nova-part-new")); err != nil {
		t.Error(err)
	}
}

func TestBKP02_LookAtSFTP(t *testing.T) {
	srv, p := shell(t)
	open := serve(t, newCarrier(quick(nil).site))
	first := p
	first.HostKey, first.User, first.PrivateKey = "", "", ""
	l, err := Visit(t.Context(), open, first)
	if err != nil || l.HostKey != strings.TrimSpace(p.HostKey) || l.Fingerprint != ssh.FingerprintSHA256(srv.key.PublicKey()) || l.Up != 0 || len(srv.files(t)) != 0 {
		t.Fatalf("%+v %v", l, err)
	}
	first.User, first.Password = "nova", "password-1"
	code(t, New(open, first).Put(t.Context(), "a", nil), "INVALID")
	if srv.logins.Load() != 0 {
		t.Error("the password was sent to an unknown server")
	}
	first.HostKey = l.HostKey
	l, err = Visit(t.Context(), open, first)
	if err != nil || !l.Deletes || l.Up <= 0 || l.Down <= 0 || l.Lock != "" || l.Free <= 0 || l.Total < l.Free || l.HostKey != first.HostKey {
		t.Fatalf("%+v %v", l, err)
	}
	if f := srv.files(t); len(f) != 0 {
		t.Error("left:", f)
	}
}

func TestBKP02_SFTPFailures(t *testing.T) {
	srv, p := shell(t)
	open := serve(t, newCarrier(quick(nil).site))
	s := New(open, p)
	big := random(2 << 20)

	srv.cut.Store(1 << 20)
	if err := s.Put(t.Context(), "x/big", big); err != nil {
		t.Fatal("a cut connection:", err)
	}
	if b, err := s.Get(t.Context(), "x/big", 0, -1); err != nil || !bytes.Equal(b, big) || srv.connect.Load() != 2 {
		t.Error(len(b), err, srv.connect.Load())
	}

	if os.Getuid() != 0 { // rights do not stop root
		dir := filepath.Join(srv.dir, "copies/one/x")
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		if err := s.Delete(t.Context(), "x/big"); !errors.Is(err, vault.ErrKept) {
			t.Error(err)
		}
		code(t, s.Put(t.Context(), "x/other", nil), "BKP-NO-WRITE")
		_ = os.Chmod(dir, 0o000)
		code(t, s.List(t.Context(), "", nil), "BKP-NO-READ")
		_ = os.Chmod(dir, 0o700)
	}

	q := p
	q.PrivateKey, q.Password = "", "wrong"
	code(t, New(open, q).Put(t.Context(), "a", nil), "BKP-LOGIN")
	if n := srv.logins.Load(); n != 1 {
		t.Error("a refused password was tried", n, "times")
	}
	q.Password = "password-1"
	if err := New(open, q).Put(t.Context(), "a", nil); err != nil {
		t.Error(err)
	}

	before := srv.logins.Load()
	other, _ := signer(t)
	q.HostKey = string(ssh.MarshalAuthorizedKey(other.PublicKey()))
	if f := code(t, New(open, q).Put(t.Context(), "a", nil), "BKP-HOST-KEY"); f.Data["fingerprint"] != ssh.FingerprintSHA256(srv.key.PublicKey()) {
		t.Error(f.Data)
	}
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	third, _ := ssh.NewSignerFromKey(k)
	q.HostKey = string(ssh.MarshalAuthorizedKey(third.PublicKey())) // a kind that the server no longer has
	code(t, New(open, q).Put(t.Context(), "a", nil), "BKP-HOST-KEY")
	if srv.logins.Load() != before {
		t.Error("the password was sent to the wrong server")
	}
	q = p
	q.PrivateKey = "nonsense"
	code(t, New(open, q).Put(t.Context(), "a", nil), "INVALID")

	l := quick(nil)
	l.stall = 50 * time.Millisecond
	srv.mute.Store(true)
	_, err := Visit(t.Context(), serve(t, newCarrier(l.site)), p)
	code(t, err, "BKP-TIMEOUT")
	srv.mute.Store(false)

	srv, p = shell(t, ssh.InsecureKeyExchangeDH14SHA1)
	_, err = Visit(t.Context(), serve(t, newCarrier(quick(nil).site)), p)
	code(t, err, "BKP-OLD-SSH")
}
