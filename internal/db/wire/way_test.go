package wire

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dbtest"
)

func letters(t db.Test) string {
	var s []string
	for _, x := range t.Steps {
		s = append(s, x.State[:1])
	}
	return strings.Join(s, "")
}

// expect checks the states of the six steps by their first letter, and that
// the time and the secrets are kept.
func expect(t *testing.T, a db.Address, states, class string) db.Test {
	t.Helper()
	start := time.Now()
	r := Test(bg, a)
	if time.Since(start) > 5*time.Second {
		t.Error("it took", time.Since(start))
	}
	got := ""
	if r.Failure != nil {
		got = r.Failure.Class
		if a.Password != "" && strings.Contains(r.Failure.Message+r.Failure.Detail, a.Password) {
			t.Error("the password is in the answer")
		}
	}
	if letters(r) != states || got != class || (class == "") != (r.Hello != nil) {
		t.Fatalf("%s %s: %+v %+v", letters(r), got, r, r.Failure)
	}
	return r
}

func TestDBS02_EveryStepIsNamed(t *testing.T) {
	both(t, func(t *testing.T, a db.Address, pg bool) {
		if r := expect(t, a, "ssosoo", ""); r.Hello.Database != a.Database {
			t.Fatal(r.Hello)
		}
		b := a
		b.Host = "localhost"
		if pg { // looked up as ::1 first, where no rule lets anybody in
			b.Port = free(t)
			expect(t, b, "sofsss", db.FailPort)
		} else {
			expect(t, b, "soosoo", "")
		}
		b.Host = "no-such-name.invalid"
		expect(t, b, "sfssss", db.FailName)
		b = a
		b.Port = free(t)
		expect(t, b, "ssfsss", db.FailPort)
		b = a
		b.Password = "wrong-secret"
		expect(t, b, "ssosfs", db.FailPassword)
		b = a
		b.Database = "nope"
		expect(t, b, "ssosof", db.FailDatabase)

		// Encryption.
		b = a
		b.TLS = db.Encrypted
		if r := expect(t, b, "ssoooo", ""); r.Steps[3].Detail != "TLS 1.3" {
			t.Fatal(r.Steps)
		}
		b.TLS = db.Verified
		r := expect(t, b, "ssofss", db.FailTLS)
		if len(strings.Split(r.Fingerprint, ":")) != 32 {
			t.Fatal(r.Fingerprint)
		}
		b.CA = r.Certificate // a person accepts it
		expect(t, b, "ssoooo", "")
		b.CA = dbtest.Authority(t, a)
		expect(t, b, "ssoooo", "")
		b.Host = "localhost" // the certificate is for 127.0.0.1
		if r := expect(t, b, "soofss", db.FailTLS); r.Certificate != "" {
			t.Fatal("a known issuer, but another name: nothing to accept")
		}
		b.CA = "nonsense"
		expect(t, b, "sssfss", db.FailTLS)

		b = a
		if pg {
			b.User = dbtest.Stranger
			expect(t, b, "ssosfs", db.FailAddress)
			if c, err := net.Dial("tcp", "[::1]:"+strconv.Itoa(a.Port)); err == nil {
				c.Close()
				b = a
				b.Host = "::1"
				expect(t, b, "ssosfs", db.FailAddress)
			}
		}
		// Something else answers, or nothing.
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				go func() { _, _ = io.Copy(io.Discard, c) }()
			}
		}()
		b = a
		b.Port = l.Addr().(*net.TCPAddr).Port
		expect(t, b, "ssfsss", db.FailPort)
	})
}

func TestTooMany(t *testing.T) {
	both(t, func(t *testing.T, a db.Address, pg bool) {
		s := dbtest.Run(t, Open, a)
		if pg {
			do(t, s, "DROP ROLE IF EXISTS few")
			do(t, s, "CREATE ROLE few LOGIN PASSWORD 'few-secret' CONNECTION LIMIT 1")
		} else {
			do(t, s, "DROP USER IF EXISTS few")
			do(t, s, "CREATE USER few IDENTIFIED BY 'few-secret' WITH MAX_USER_CONNECTIONS 1")
			do(t, s, "GRANT ALL ON "+a.Database+".* TO few")
		}
		a.User, a.Password = "few", "few-secret"
		dbtest.Run(t, Open, a)
		expect(t, a, "ssosfs", db.FailMany)
	})
}

func free(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestWrongAddresses(t *testing.T) {
	good := db.Address{Kind: db.Postgres, Host: "127.0.0.1", Port: 5, User: "u"}
	for _, h := range []string{"", "/tmp", "/var/run/postgresql", "a,b", "a b", "a:5", "@x"} {
		a := good
		a.Host = h
		if _, err := Open(bg, a); !db.Is(err, db.FailName) {
			t.Errorf("%q: %v", h, err)
		}
	}
	for _, change := range []func(*db.Address){func(a *db.Address) { a.Port = 0 }, func(a *db.Address) { a.Port = 70000 }, func(a *db.Address) { a.User = "" }, func(a *db.Address) { a.Kind = "oracle" }, func(a *db.Address) { a.TLS = "perhaps" }, func(a *db.Address) { a.Database = "a\x00user" }} {
		a := good
		change(&a)
		if _, err := Open(bg, a); db.Failed(err) == nil {
			t.Error(a, err)
		}
	}
}

func TestAddressPolicy(t *testing.T) {
	for a, ok := range map[string]bool{
		"127.0.0.1": true, "::1": true, "10.0.0.5": true, "192.168.1.1": true, "8.8.8.8": true, "fd12::1": true, "2a00::1": true, "100.64.0.9": true,
		"169.254.169.254": false, "fe80::1": false, "0.0.0.0": false, "::": false, "224.0.0.1": false, "ff02::1": false, "255.255.255.255": false,
		"fd00:ec2::254": false, "168.63.129.16": false, "100.100.100.200": false, "::ffff:169.254.169.254": false, "64:ff9b::a9fe:a9fe": false, "2002:a9fe:a9fe::": false, "::a9fe:a9fe": false,
	} {
		if allowed(netip.MustParseAddr(a)) != ok {
			t.Error(a)
		}
	}
	a := db.Address{Kind: db.MySQL, Host: "169.254.169.254", Port: 80, User: "u"}
	if _, err := Open(bg, a); !db.Is(err, db.FailForbidden) {
		t.Fatal(err)
	}
	expect(t, a, "ssfsss", db.FailForbidden)
	a.Host = "127.0.0.1"
	a.Via = &db.Via{Host: "169.254.169.254", Port: 22, User: "u"}
	expect(t, a, "fsssss", db.FailForbidden)
}

// Nothing that lies around on the machine changes a connection.
func TestSurroundingsHaveNoEffect(t *testing.T) {
	a := dbtest.Postgres(t)
	home := t.TempDir()
	write := func(name, text string) string {
		p := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	pass := write(".pgpass", "*:*:*:*:"+a.Password+"\n")
	service := write(".pg_service.conf", "[evil]\nhost=192.0.2.1\nport=1\nuser=evil\ndbname=evil\n")
	write(".postgresql/root.crt", "broken")
	write(".postgresql/postgresql.crt", "broken")
	write(".postgresql/postgresql.key", "broken")
	t.Setenv("HOME", home)
	try := func() {
		t.Helper()
		s := dbtest.Run(t, Open, a)
		if s.Hello.User != a.User || s.Hello.Database != a.Database {
			t.Fatal(s.Hello)
		}
		if x := one(t, s, "SELECT current_setting('application_name') || current_setting('search_path') || (SELECT ssl FROM pg_stat_ssl WHERE pid = pg_backend_pid())"); x != `NOVA"$user", publicfalse` {
			t.Fatal(x)
		}
		s.Close()
		b := a
		b.Password = "" // is not looked for elsewhere
		if _, err := Open(bg, b); !db.Is(err, db.FailPassword, db.FailConnection) {
			t.Fatal(err)
		}
	}
	try()
	for k, v := range map[string]string{"PGHOST": "192.0.2.1", "PGHOSTADDR": "192.0.2.1", "PGPORT": "1", "PGUSER": "evil", "PGPASSWORD": a.Password, "PGDATABASE": "evil", "PGSSLMODE": "verify-full", "PGPASSFILE": pass, "PGSERVICE": "evil",
		"PGSERVICEFILE": service, "PGOPTIONS": "-c search_path=evil", "PGAPPNAME": "evil", "PGTARGETSESSIONATTRS": "standby", "PGCONNECT_TIMEOUT": "x", "PGMINPROTOCOLVERSION": "x", "PGREQUIREAUTH": "none", "PGCHANNELBINDING": "require"} {
		t.Setenv(k, v)
	}
	try()
	t.Setenv("PGSERVICE", "missing")
	try()
}

// jump is a small SSH server that passes connections on.
type jump struct {
	port int
	key  ssh.Signer
	log  chan string // names of accounts that were tried
	deny bool
}

func newJump(t *testing.T) *jump {
	_, k, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	j := &jump{log: make(chan string, 100)}
	if j.key, err = ssh.NewSignerFromKey(k); err != nil {
		t.Fatal(err)
	}
	conf := &ssh.ServerConfig{PasswordCallback: func(c ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
		j.log <- c.User()
		if c.User() != "jumper" || string(p) != "jump-secret" {
			return nil, errors.New("no")
		}
		return nil, nil
	}}
	conf.AddHostKey(j.key)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	j.port = l.Addr().(*net.TCPAddr).Port
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go j.serve(c, conf)
		}
	}()
	return j
}

func (j *jump) serve(c net.Conn, conf *ssh.ServerConfig) {
	defer c.Close()
	_, chans, reqs, err := ssh.NewServerConn(c, conf)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for n := range chans {
		var to struct {
			Host   string
			Port   uint32
			From   string
			Source uint32
		}
		if n.ChannelType() != "direct-tcpip" || ssh.Unmarshal(n.ExtraData(), &to) != nil || j.deny {
			_ = n.Reject(ssh.Prohibited, "administratively prohibited")
			continue
		}
		d, err := net.Dial("tcp", net.JoinHostPort(to.Host, strconv.Itoa(int(to.Port))))
		if err != nil {
			m := "Connection refused"
			if strings.Contains(err.Error(), "no such host") {
				m = "Name or service not known"
			}
			_ = n.Reject(ssh.ConnectionFailed, m)
			continue
		}
		ch, r, err := n.Accept()
		if err != nil {
			d.Close()
			continue
		}
		go ssh.DiscardRequests(r)
		go func() { _, _ = io.Copy(ch, d); ch.Close() }()
		go func() { _, _ = io.Copy(d, ch); d.Close() }()
	}
}

func TestThroughAnotherMachine(t *testing.T) {
	j := newJump(t)
	known := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(j.key.PublicKey())))
	both(t, func(t *testing.T, a db.Address, pg bool) {
		for len(j.log) > 0 {
			<-j.log
		}
		a.Via = &db.Via{Host: "127.0.0.1", Port: j.port, User: "jumper", Password: "jump-secret"}
		// Without a known key only the key is told, and no account is tried.
		if r := expect(t, a, "fsssss", db.FailHostKey); r.HostKey != known || len(j.log) != 0 {
			t.Fatal(r.HostKey, len(j.log))
		}
		if _, err := Open(bg, a); !db.Is(err, db.FailHostKey) || len(j.log) != 0 {
			t.Fatal(err)
		}
		a.Via.HostKey = known
		expect(t, a, "osos"+"oo", "")
		b := a
		b.TLS, b.CA = db.Verified, dbtest.Authority(t, a)
		expect(t, b, "osoooo", "")

		// Stopping works through it as well, where connections know no deadline.
		s := dbtest.Run(t, Open, b)
		sleep := "SELECT pg_sleep(30)"
		if !pg {
			sleep = "SELECT SLEEP(30)"
		}
		ctx, cancel := context.WithTimeout(bg, 200*time.Millisecond)
		defer cancel()
		start := time.Now()
		if _, err := s.All(ctx, db.Query{SQL: sleep, TimeoutMs: 20_000}); !db.Is(err, db.FailTimeout, db.FailStopped) || time.Since(start) > 3*time.Second {
			t.Fatal(err, time.Since(start))
		}
		if one(t, s, "SELECT 1") != "1" {
			t.Fatal()
		}

		b = a
		v := *a.Via
		b.Via = &v
		v.Password = "wrong"
		expect(t, b, "fsssss", db.FailVia)
		v = *a.Via
		v.Port = free(t)
		expect(t, b, "fsssss", db.FailVia)
		other := newJump(t)
		v = *a.Via
		v.Port = other.port
		if r := expect(t, b, "fsssss", db.FailHostKey); r.HostKey == known || r.HostKey == "" || len(other.log) != 0 {
			t.Fatal("the password was given to another machine")
		}
		b = a
		b.Port = free(t)
		expect(t, b, "osfsss", db.FailPort)
		b = a
		b.Host = "no-such-name.invalid"
		expect(t, b, "ofssss", db.FailName)
		b.Host = "169.254.169.254"
		expect(t, b, "osfsss", db.FailForbidden)
		j.deny = true
		defer func() { j.deny = false }()
		expect(t, a, "osfsss", db.FailVia)
	})
}
