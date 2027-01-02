// Package remote opens shells on other machines by SSH (TRM-10), as the
// account of the person.
//
// The identity of the other machine and the key are checked first by this
// package, which gets plain answers. The shell itself is the system's own ssh
// with a file of settings of its own, which trusts exactly the identity that
// was checked. The person's settings are only read to take over connections.
package remote

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
)

// Hop is one machine on the way.
type Hop struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	User string `json:"user"`
	// Key is "file:<name in ~/.ssh>", "kept:<identity>" or "ask" for a
	// password that the other machine asks for in the terminal.
	Key string `json:"key"`
}

// Target is a connection: one machine, perhaps through another one.
type Target struct {
	Hop
	Via *Hop `json:"via,omitempty"`
}

// Kept are the private keys out of the secret store that a target names, by
// identity. They come from Core and never go into a file.
type Kept map[string]string

const (
	Ask     = "ask"
	timeout = 12 * time.Second
	sshExe  = "/usr/bin/ssh"
	genExe  = "/usr/bin/ssh-keygen"
)

var (
	hostRule = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]{0,251}[A-Za-z0-9])?$`)
	userRule = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@-]{0,63}$`)
	fileRule = regexp.MustCompile(`^[A-Za-z0-9_@+=,-][A-Za-z0-9_.@+=, -]{0,120}$`)
	keptRule = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

func (h *Hop) Check() error {
	if h.Port == 0 {
		h.Port = 22
	}
	_, err := netip.ParseAddr(h.Host)
	switch {
	case (err != nil || strings.Contains(h.Host, "%")) && !hostRule.MatchString(h.Host):
		return fault.Invalid("host", "Write a name such as db.internal, or an address such as 10.0.0.7.")
	case h.Port < 1 || h.Port > 65535:
		return fault.Invalid("port", "Write a port from 1 to 65535.")
	case !userRule.MatchString(h.User):
		return fault.Invalid("user", "Write the name of the account on the other machine.")
	}
	if n, ok := strings.CutPrefix(h.Key, "file:"); ok && fileRule.MatchString(n) {
		return nil
	}
	if n, ok := strings.CutPrefix(h.Key, "kept:"); ok && keptRule.MatchString(n) {
		return nil
	}
	if h.Key == Ask {
		return nil
	}
	return fault.Invalid("key", "Choose a key from the secret store or from your key folder.")
}

func (t *Target) Check() error {
	if err := t.Hop.Check(); err != nil {
		return err
	}
	if t.Via == nil {
		return nil
	}
	if err := t.Via.Check(); err != nil {
		f := fault.From(err)
		return f.With("field", "via."+fmt.Sprint(f.Data["field"]))
	}
	if t.Via.Key == Ask {
		return fault.Invalid("via.key", "The machine on the way needs a key, because it cannot ask for a password.")
	}
	return nil
}

func (h Hop) addr() string { return net.JoinHostPort(h.Host, strconv.Itoa(h.Port)) }

// Remote keeps the identities of machines in Dir and reads the person's
// folder for SSH.
type Remote struct {
	Dir  string // of NOVA, for example ~/.local/state/nova/ssh
	Home string
}

func (r Remote) own() string { return filepath.Join(r.Dir, "known_hosts") }

// Key is a key that can be chosen.
type Key struct {
	ID     string `json:"id"` // for Hop.Key
	Name   string `json:"name"`
	Type   string `json:"type"`
	Public string `json:"public,omitempty"`
	// Locked: it has a password of its own, which ssh asks for.
	Locked bool `json:"locked,omitempty"`
}

const keyMax = 64 << 10

func (r Remote) read(name string) ([]byte, error) {
	if !fileRule.MatchString(name) {
		return nil, fault.NotFound()
	}
	root, err := os.OpenRoot(filepath.Join(r.Home, ".ssh"))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.OpenFile(name, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() || st.Size() > keyMax {
		return nil, fault.NotFound()
	}
	return io.ReadAll(io.LimitReader(f, keyMax))
}

// Keys lists the keys in the person's key folder. Only what is public leaves
// this function.
func (r Remote) Keys() []Key {
	out := []Key{}
	l, _ := os.ReadDir(filepath.Join(r.Home, ".ssh"))
	for _, e := range l {
		n := e.Name()
		if strings.HasSuffix(n, ".pub") || slices.Contains([]string{"known_hosts", "known_hosts.old", "config", "authorized_keys", "environment", "rc"}, n) || len(out) == 100 {
			continue
		}
		b, err := r.read(n)
		if err != nil || !bytes.Contains(b[:min(len(b), 200)], []byte("PRIVATE KEY-----")) {
			continue
		}
		k := Key{ID: "file:" + n, Name: n}
		if s, err := ssh.ParsePrivateKey(b); err == nil {
			k.Type, k.Public = s.PublicKey().Type(), PublicLine(s.PublicKey(), n)
		} else {
			var m *ssh.PassphraseMissingError
			if !errors.As(err, &m) {
				continue
			}
			k.Locked = true
			pub := m.PublicKey
			if pub == nil {
				if b, err := r.read(n + ".pub"); err == nil {
					pub, _, _, _, _ = ssh.ParseAuthorizedKey(b)
				}
			}
			if pub != nil {
				k.Type, k.Public = pub.Type(), PublicLine(pub, n)
			}
		}
		out = append(out, k)
	}
	return out
}

// PublicLine is a public key as the other machine wants it.
func PublicLine(k ssh.PublicKey, name string) string {
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))) + " " + strings.Map(func(r rune) rune {
		if r <= ' ' || r >= 0x7f {
			return '-'
		}
		return r
	}, name)
}

// Identity is what the other machine shows first.
type Identity struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	// State: known, new, changed or revoked.
	State string `json:"state"`
	Type  string `json:"type"`
	Print string `json:"print"` // SHA256:…
	// Key is the whole key, so that exactly this one is trusted later.
	Key string `json:"key"`
	// Before are the fingerprints that were known.
	Before []string `json:"before"`
	Via    bool     `json:"via,omitempty"`
}

// Checked is the result of a look at the way.
type Checked struct {
	Identities []Identity `json:"identities"` // in the order of the way
	// Key: accepted, refused, or later if ssh will ask something.
	Key    string `json:"key"`
	Public string `json:"public,omitempty"`
	Refuse string `json:"refusedBy,omitempty"`
}

// Ready reports whether every identity is known.
func (c Checked) Ready() bool {
	return !slices.ContainsFunc(c.Identities, func(i Identity) bool { return i.State != "known" })
}

var errStop = errors.New("stop")

// known asks ssh-keygen for the keys of a machine, because it understands
// hashed names and skips lines that cannot be read, exactly as ssh does.
func (r Remote) known(ctx context.Context, h Hop) (keys []ssh.PublicKey, revoked []ssh.PublicKey, err error) {
	name := knownhosts.Normalize(h.addr())
	for _, f := range []string{r.own(), filepath.Join(r.Home, ".ssh", "known_hosts"), filepath.Join(r.Home, ".ssh", "known_hosts2"), "/etc/ssh/ssh_known_hosts"} {
		if st, err := os.Stat(f); err != nil || !st.Mode().IsRegular() {
			continue
		}
		cmd := exec.CommandContext(ctx, genExe, "-F", name, "-f", f)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + r.Home}
		b, err := cmd.Output()
		var x *exec.ExitError
		if errors.As(err, &x) {
			continue // not in this file
		}
		if err != nil {
			return nil, nil, err
		}
		s := bufio.NewScanner(bytes.NewReader(b))
		s.Buffer(nil, 1<<20)
		for s.Scan() {
			mark, _, k, _, _, err := ssh.ParseKnownHosts(append(bytes.Clone(s.Bytes()), '\n'))
			switch {
			case err != nil || mark == "cert-authority":
			case mark == "revoked":
				revoked = append(revoked, k)
			default:
				keys = append(keys, k)
			}
		}
	}
	return keys, revoked, nil
}

func same(a, b ssh.PublicKey) bool { return bytes.Equal(a.Marshal(), b.Marshal()) }

func (r Remote) identify(ctx context.Context, h Hop, k ssh.PublicKey, keys, revoked []ssh.PublicKey) Identity {
	i := Identity{Host: h.Host, Port: h.Port, State: "new", Type: k.Type(), Print: ssh.FingerprintSHA256(k), Key: base64.StdEncoding.EncodeToString(k.Marshal()), Before: []string{}}
	for _, o := range keys {
		if same(o, k) {
			i.State = "known"
		}
		i.Before = append(i.Before, ssh.FingerprintSHA256(o))
	}
	if i.State != "known" && len(keys) > 0 {
		i.State = "changed"
	}
	if slices.ContainsFunc(revoked, func(o ssh.PublicKey) bool { return same(o, k) }) {
		i.State = "revoked"
	}
	return i
}

func algorithms(of []ssh.PublicKey) []string {
	all := []string{ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
	var first, rest []string
	for _, a := range all {
		if slices.ContainsFunc(of, func(k ssh.PublicKey) bool { return kindOf(a) == k.Type() }) {
			first = append(first, a)
		} else {
			rest = append(rest, a)
		}
	}
	return append(first, rest...)
}

func kindOf(algo string) string {
	if strings.HasPrefix(algo, "rsa-") {
		return ssh.KeyAlgoRSA
	}
	return algo
}

// signer returns the key of a hop. later: it is locked or there is none.
func (r Remote) signer(h Hop, kept Kept) (s ssh.Signer, later bool, err error) {
	if h.Key == Ask {
		return nil, true, nil
	}
	gone := fault.New(409, "TRM-SSH-KEY-GONE", "This key no longer exists.", "Choose another key for this connection.")
	var b []byte
	if n, ok := strings.CutPrefix(h.Key, "file:"); ok {
		if b, err = r.read(n); err != nil {
			return nil, false, gone
		}
	} else if v := kept[strings.TrimPrefix(h.Key, "kept:")]; v != "" {
		b = []byte(v)
	} else {
		return nil, false, gone
	}
	s, err = ssh.ParsePrivateKey(b)
	var m *ssh.PassphraseMissingError
	if errors.As(err, &m) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, fault.New(409, "TRM-SSH-KEY-DAMAGED", "This key cannot be read.", "Choose another key for this connection.")
	}
	return s, false, nil
}

// Look goes the way once: whom it meets there, and whether the key fits. It
// stops at the first machine that is not known, and no key is used before the
// identity of the machine is.
func (r Remote) Look(ctx context.Context, t Target, kept Kept) (out Checked, err error) {
	out.Identities = []Identity{}
	if err := t.Check(); err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dial := func(addr string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
	}
	if t.Via != nil {
		c, ok, err := r.meet(ctx, *t.Via, kept, dial, &out)
		if c != nil {
			defer c.Close()
		}
		if err != nil || !ok {
			return out, err
		}
		if out.Key == "later" {
			return out, fault.New(409, "TRM-SSH-VIA-LOCKED", "The key for the machine on the way has a password of its own.", "Choose a key without one for this machine, for example one from the secret store.")
		}
		out.Identities[0].Via = true
		dial = func(addr string) (net.Conn, error) { return c.DialContext(ctx, "tcp", addr) }
	}
	c, _, err := r.meet(ctx, t.Hop, kept, dial, &out)
	if c != nil {
		c.Close()
	}
	return out, err
}

func (r Remote) meet(ctx context.Context, h Hop, kept Kept, dial func(string) (net.Conn, error), out *Checked) (*ssh.Client, bool, error) {
	out.Key, out.Public = "later", ""
	sign, later, err := r.signer(h, kept)
	if err != nil {
		return nil, false, err
	}
	keys, revoked, err := r.known(ctx, h)
	if err != nil {
		return nil, false, err
	}
	far := func(err error) error {
		return fault.New(502, "TRM-SSH-UNREACHABLE", "“"+h.addr()+"” cannot be reached from this server.", "Check the address and the port, and whether the other machine lets this server in.").WithDetail(err.Error())
	}
	conn, err := dial(h.addr())
	if err != nil {
		return nil, false, far(err)
	}
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	met := false
	cfg := &ssh.ClientConfig{User: h.User, HostKeyAlgorithms: algorithms(keys), ClientVersion: "SSH-2.0-NOVA", Timeout: timeout,
		HostKeyCallback: func(_ string, _ net.Addr, k ssh.PublicKey) error {
			i := r.identify(ctx, h, k, keys, revoked)
			out.Identities = append(out.Identities, i)
			met = true
			if i.State != "known" || later {
				return errStop
			}
			return nil
		}}
	if sign != nil {
		cfg.Auth = []ssh.AuthMethod{ssh.PublicKeys(sign)}
	}
	sc, chans, reqs, err := ssh.NewClientConn(conn, h.addr(), cfg)
	if err == nil {
		out.Key = "accepted"
		return ssh.NewClient(sc, chans, reqs), true, nil
	}
	conn.Close()
	if !met {
		return nil, false, far(err)
	}
	if i := out.Identities[len(out.Identities)-1]; i.State != "known" {
		return nil, false, nil
	}
	if later {
		return nil, true, nil
	}
	var ne net.Error
	if ctx.Err() != nil || errors.As(err, &ne) || errors.Is(err, io.EOF) && !strings.Contains(err.Error(), "authenticate") {
		return nil, false, far(err)
	}
	out.Key, out.Refuse, out.Public = "refused", h.User+"@"+h.addr(), PublicLine(sign.PublicKey(), "nova")
	return nil, false, nil
}

// Trust remembers the identity that the person has compared.
func (r Remote) Trust(host string, port int, key string) error {
	h := Hop{Host: host, Port: port, User: "x", Key: Ask}
	if err := h.Check(); err != nil {
		return err
	}
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil {
		return fault.Invalid("key", "This is not a key.")
	}
	k, err := ssh.ParsePublicKey(raw)
	if err != nil {
		return fault.Invalid("key", "This is not a key.")
	}
	if err := os.MkdirAll(r.Dir, 0o700); err != nil {
		return err
	}
	name := knownhosts.Normalize(h.addr())
	old, err := os.ReadFile(r.own())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var b bytes.Buffer
	for l := range strings.Lines(string(old)) {
		if first, _, _ := strings.Cut(l, " "); first != name {
			b.WriteString(l)
		}
	}
	b.WriteString(knownhosts.Line([]string{name}, k) + "\n")
	tmp := r.own() + ".new"
	if err := os.WriteFile(tmp, b.Bytes(), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, r.own())
}

// Forget removes an identity that only NOVA remembers.
func (r Remote) Forget(host string, port int) error {
	name := knownhosts.Normalize(Hop{Host: host, Port: port}.addr())
	old, err := os.ReadFile(r.own())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	var b bytes.Buffer
	for l := range strings.Lines(string(old)) {
		if first, _, _ := strings.Cut(l, " "); first != name {
			b.WriteString(l)
		}
	}
	return os.WriteFile(r.own(), b.Bytes(), 0o600)
}

// Prepare writes the settings for one shell into dir and returns the command.
// The identities of looked are the only ones that it will accept.
func (r Remote) Prepare(dir, run string, t Target, kept Kept, looked Checked) (args []string, err error) {
	if err := t.Check(); err != nil {
		return nil, err
	}
	if !looked.Ready() {
		return nil, errors.New("remote: an identity is not known")
	}
	if strings.ContainsAny(dir+run+r.Home, "\"\n\\") {
		return nil, errors.New("remote: this folder cannot be used")
	}
	d := filepath.Join(dir, "ssh")
	if err := os.MkdirAll(d, 0o700); err != nil {
		return nil, err
	}
	known, ring := "", agent.NewKeyring()
	for _, i := range looked.Identities {
		raw, err := base64.StdEncoding.DecodeString(i.Key)
		if err != nil {
			return nil, err
		}
		k, err := ssh.ParsePublicKey(raw)
		if err != nil {
			return nil, err
		}
		known += knownhosts.Line([]string{knownhosts.Normalize(Hop{Host: i.Host, Port: i.Port}.addr())}, k) + "\n"
	}
	sock, held := filepath.Join(run, filepath.Base(dir)+".key"), false
	path := func(p string) string { return `"` + strings.ReplaceAll(p, "%", "%%") + `"` }
	var b strings.Builder
	host := func(alias string, n int, h Hop) error {
		fmt.Fprintf(&b, "Host %s\n  HostName %s\n  Port %d\n  User %s\n", alias, h.Host, h.Port, h.User)
		switch name, file := strings.CutPrefix(h.Key, "file:"); {
		case h.Key == Ask:
			b.WriteString("  PubkeyAuthentication no\n  PreferredAuthentications keyboard-interactive,password\n")
		case file:
			fmt.Fprintf(&b, "  PreferredAuthentications publickey\n  IdentityAgent none\n  IdentityFile %s\n", path(filepath.Join(r.Home, ".ssh", name)))
		default:
			id := strings.TrimPrefix(h.Key, "kept:")
			raw, err := ssh.ParseRawPrivateKey([]byte(kept[id]))
			if err != nil {
				return fault.New(409, "TRM-SSH-KEY-DAMAGED", "This key cannot be read.", "Choose another key for this connection.")
			}
			s, err := ssh.NewSignerFromKey(raw)
			if err != nil {
				return err
			}
			if err := ring.Add(agent.AddedKey{PrivateKey: raw}); err != nil {
				return err
			}
			held = true
			pub := filepath.Join(d, fmt.Sprintf("key%d.pub", n))
			if err := os.WriteFile(pub, []byte(PublicLine(s.PublicKey(), "nova")+"\n"), 0o600); err != nil {
				return err
			}
			fmt.Fprintf(&b, "  PreferredAuthentications publickey\n  IdentityFile %s\n  IdentityAgent %s\n", path(pub), path(sock))
		}
		return nil
	}
	if t.Via != nil {
		if err := host("nova-via", 1, *t.Via); err != nil {
			return nil, err
		}
	}
	if err := host("nova-target", 2, t.Hop); err != nil {
		return nil, err
	}
	if t.Via != nil {
		b.WriteString("  ProxyJump nova-via\n")
	}
	kf := filepath.Join(d, "known")
	b.WriteString("Host *\n" +
		"  IdentitiesOnly yes\n  StrictHostKeyChecking yes\n  GlobalKnownHostsFile /dev/null\n  UserKnownHostsFile " + path(kf) + "\n" +
		"  UpdateHostKeys no\n  CheckHostIP no\n  VerifyHostKeyDNS no\n  CanonicalizeHostname no\n" +
		"  ForwardAgent no\n  ForwardX11 no\n  ClearAllForwardings yes\n  PermitLocalCommand no\n  ControlMaster no\n  ControlPath none\n" +
		"  ServerAliveInterval 30\n  ServerAliveCountMax 4\n  ConnectTimeout 15\n  NumberOfPasswordPrompts 3\n  LogLevel ERROR\n")
	cf := filepath.Join(d, "config")
	if err := errors.Join(os.WriteFile(kf, []byte(known), 0o600), os.WriteFile(cf, []byte(b.String()), 0o600)); err != nil {
		return nil, err
	}
	if held {
		if err := lend(ring, sock); err != nil {
			return nil, err
		}
	}
	return []string{sshExe, "-tt", "-F", cf, "nova-target"}, nil
}

// lend answers questions for signatures on a socket for a short time. The key
// itself cannot be read there and is never on the disk.
func lend(ring agent.Agent, sock string) error {
	_ = os.Remove(sock)
	l, err := net.Listen("unix", sock)
	if err != nil {
		return err
	}
	if err := os.Chmod(sock, 0o600); err != nil {
		l.Close()
		return err
	}
	end := time.Now().Add(time.Minute)
	time.AfterFunc(time.Minute, func() {
		l.Close()
		_ = ring.RemoveAll()
	})
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			_ = c.SetDeadline(end)
			go func() {
				defer c.Close()
				_ = agent.ServeAgent(only{ring}, c)
			}()
		}
	}()
	return nil
}

// only lets ssh list and sign, and nothing else.
type only struct{ agent.Agent }

var errNo = errors.New("not here")

func (only) Add(agent.AddedKey) error       { return errNo }
func (only) Remove(ssh.PublicKey) error     { return errNo }
func (only) RemoveAll() error               { return errNo }
func (only) Lock([]byte) error              { return errNo }
func (only) Unlock([]byte) error            { return errNo }
func (only) Signers() ([]ssh.Signer, error) { return nil, errNo }

// Found is a connection in the person's settings of ssh.
type Found struct {
	Name string `json:"name"`
	Target
	// Left tells what NOVA does not take over.
	Left []string `json:"left"`
}

var aliasRule = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,59}$`)

// Import reads the names out of ~/.ssh/config and asks ssh itself what each
// means.
func (r Remote) Import(ctx context.Context) ([]Found, error) {
	out := []Found{}
	b, err := r.read("config")
	if err != nil {
		return out, nil
	}
	var names []string
	for l := range strings.Lines(string(b)) {
		f := strings.FieldsFunc(l, func(c rune) bool { return c == ' ' || c == '\t' || c == '=' || c == '\r' || c == '\n' })
		if len(f) < 2 || !strings.EqualFold(f[0], "host") {
			continue
		}
		for _, n := range f[1:] {
			if aliasRule.MatchString(n) && !slices.Contains(names, n) && len(names) < 200 {
				names = append(names, n)
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for _, n := range names {
		x, jump, err := r.resolve(ctx, n)
		if err != nil {
			continue
		}
		if jump != "" {
			if strings.Contains(jump, ",") {
				x.Left = append(x.Left, "proxyjump")
			} else if v, _, err := r.hop(ctx, jump); err == nil && v.Key != Ask {
				x.Via = &v
			} else {
				x.Left = append(x.Left, "proxyjump")
			}
		}
		if x.Target.Check() == nil {
			out = append(out, x)
		}
	}
	return out, nil
}

func (r Remote) hop(ctx context.Context, spec string) (Hop, string, error) {
	user, rest, ok := strings.Cut(spec, "@")
	if !ok {
		user, rest = "", spec
	}
	host, port := rest, 0
	if h, p, err := net.SplitHostPort(rest); err == nil {
		host = h
		port, _ = strconv.Atoi(p)
	}
	if !hostRule.MatchString(host) {
		return Hop{}, "", errors.New("host")
	}
	x, jump, err := r.resolve(ctx, host)
	if user != "" {
		x.User = user
	}
	if port != 0 {
		x.Port = port
	}
	return x.Hop, jump, err
}

func (r Remote) resolve(ctx context.Context, name string) (x Found, jump string, err error) {
	x = Found{Name: name, Left: []string{}}
	cmd := exec.CommandContext(ctx, sshExe, "-G", "-F", filepath.Join(r.Home, ".ssh", "config"), "--", name)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=" + r.Home}
	cmd.WaitDelay = time.Second
	b, err := cmd.Output()
	if err != nil {
		return x, "", err
	}
	x.Key = Ask
	for l := range strings.Lines(string(b)) {
		k, v, _ := strings.Cut(strings.TrimSpace(l), " ")
		switch k {
		case "hostname":
			x.Host = v
		case "port":
			x.Port, _ = strconv.Atoi(v)
		case "user":
			x.User = v
		case "proxyjump":
			jump = v
		case "identityfile":
			if x.Key != Ask {
				continue
			}
			v = strings.TrimPrefix(strings.TrimPrefix(v, "~/.ssh/"), filepath.Join(r.Home, ".ssh")+"/")
			if _, err := r.read(v); err == nil {
				x.Key = "file:" + v
			}
		case "proxycommand", "localforward", "remoteforward", "dynamicforward", "remotecommand":
			if v != "none" && !slices.Contains(x.Left, k) {
				x.Left = append(x.Left, k)
			}
		}
	}
	return x, jump, nil
}
