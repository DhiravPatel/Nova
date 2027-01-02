package git

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

//go:embed hosts.txt
var hostKeys []byte

// Access is what a person has typed for one operation. It travels in the body
// of a call, stays in memory, and git asks for it through a private socket. It
// is never part of an address, an argument, a variable, a file or a log.
type Access struct {
	User   string `json:"user,omitempty"`
	Secret string `json:"secret,omitempty"` // password, token or passphrase of a key
	Keep   bool   `json:"keep,omitempty"`   // for an hour, in the memory of the worker
	// For is the host for which a stored secret was entered; only releases use
	// it, see talk.
	For string `json:"-"`
	// What a connection of NOVA brings (GIT-02); Core adds it, a browser cannot.
	// Key is the private half of a key: it answers ssh from memory and is never
	// a file. Host is the only one that may be asked. CA are certificates that
	// count for this host only.
	Key  string `json:"key,omitempty"`
	Host string `json:"host,omitempty"`
	CA   string `json:"ca,omitempty"`
}

// Typed tells whether only those fields are used that a person can fill in.
func (a Access) Typed() bool { return a.Key == "" && a.Host == "" && a.CA == "" }

type kept struct {
	Access
	until time.Time
}

const keepFor = time.Hour

func (m *Module) recall(host string) (Access, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k, ok := m.known[host]
	if ok && time.Now().After(k.until) {
		delete(m.known, host)
		return Access{}, false
	}
	return k.Access, ok
}

func (m *Module) keep(host string, a Access) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.known == nil {
		m.known = map[string]kept{}
	}
	m.known[host] = kept{a, time.Now().Add(keepFor)}
	time.AfterFunc(keepFor+time.Second, func() { m.recall(host) })
}

func (m *Module) drop(host string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.known, host)
}

// door answers the questions of one run of git.
type door struct {
	m      *Module
	at     Address
	have   Access
	dir    string // with the socket
	file   string // the script that git calls
	l      net.Listener
	mu     sync.Mutex
	asked  string // what was asked and could not be answered: password, passphrase
	tries  int
	given  bool
	shared bool // the answer came from memory
	keys   net.Listener
	conf   [][2]string // settings for this run, for example an own authority
}

// question of git or ssh.
type question struct {
	Key    string `json:"key"`
	Prompt string `json:"prompt"`
}

type reply struct {
	OK   bool   `json:"ok"`
	Text string `json:"text"`
}

var (
	askUser   = regexp.MustCompile(`^Username for '([^']+)'`)
	askPass   = regexp.MustCompile(`^Password for '([^']+)'`)
	askPhrase = regexp.MustCompile(`(?i)^Enter passphrase for (?:key )?`)
)

func (m *Module) door(at Address, a Access) (*door, []string, error) {
	d := &door{m: m, at: at, have: a}
	if a.Host != "" && !strings.EqualFold(a.Host, at.Host) {
		return nil, nil, fault.New(409, "GIT-OTHER-HOST", "The repository leads to “"+at.Host+"” now, but the connection is for “"+a.Host+"”. Nothing was sent.", "Connect the new host if the change is right.").With("host", at.Host)
	}
	if a.Key != "" {
		if at.Kind != "ssh" {
			return nil, nil, fault.New(409, "GIT-KEY-NEEDS-SSH", "A key only works with an SSH address.", "Use the address that begins with git@ or ssh://.")
		}
	} else if a.Secret == "" && at.secret != "" {
		d.have = Access{User: at.User, Secret: at.secret}
	} else if a.Secret == "" {
		d.have, d.shared = m.recall(at.Kind + " " + at.Host)
	}
	if len(d.have.Secret) > 16<<10 || strings.ContainsAny(d.have.Secret+d.have.User, "\r\n\x00") {
		return nil, nil, fault.Invalid("secret", "Access data are a single line.")
	}
	if err := os.MkdirAll(m.State, 0o700); err != nil {
		return nil, nil, err
	}
	// The path of a socket has to be short, so it does not lie in State.
	dir, err := os.MkdirTemp("", "nova-git-")
	if err != nil {
		return nil, nil, err
	}
	var b [32]byte
	_, _ = rand.Read(b[:])
	key := hex.EncodeToString(b[:])
	d.dir, d.file = dir, filepath.Join(m.State, "ask-"+hex.EncodeToString(b[:6]))
	if d.l, err = net.Listen("unix", filepath.Join(dir, "s")); err != nil {
		d.close()
		return nil, nil, err
	}
	if err := os.WriteFile(d.file, []byte("#!/bin/sh\nexec "+quote(m.Self)+" git-askpass \"$1\"\n"), 0o700); err != nil {
		d.close()
		return nil, nil, err
	}
	go d.serve(key)
	known := filepath.Join(m.State, "hosts")
	if err := os.WriteFile(known, hostKeys, 0o600); err != nil {
		d.close()
		return nil, nil, err
	}
	ssh := program("ssh")
	if ssh == "" {
		ssh = "ssh"
	}
	env := []string{"GIT_ASKPASS=" + d.file, "SSH_ASKPASS=" + d.file, "SSH_ASKPASS_REQUIRE=force", "DISPLAY=:0",
		"NOVA_GIT_SOCKET=" + filepath.Join(dir, "s"), "NOVA_GIT_KEY=" + key, "GIT_SSH_VARIANT=ssh",
		"GIT_SSH_COMMAND=" + ssh + ` -o StrictHostKeyChecking=yes -o "GlobalKnownHostsFile=/etc/ssh/ssh_known_hosts ` + known + `" -o ConnectTimeout=20 -o ForwardAgent=no -o ForwardX11=no -o PermitLocalCommand=no -o ClearAllForwardings=yes -o ServerAliveInterval=20 -o NumberOfPasswordPrompts=1`}
	if a.Key != "" {
		// Only this key is offered: neither those of the account nor its settings
		// for ssh take part, so nothing wider is used by accident.
		pub, sock, err := d.agent(a.Key)
		if err != nil {
			d.close()
			return nil, nil, err
		}
		env[len(env)-1] += " -F none -o IdentitiesOnly=yes -o IdentityAgent=" + sock + " -o IdentityFile=" + pub
		env = append(env, "SSH_AUTH_SOCK="+sock)
	}
	if a.CA != "" && at.Kind == "https" {
		f := filepath.Join(dir, "ca")
		if err := os.WriteFile(f, []byte(a.CA), 0o600); err != nil {
			d.close()
			return nil, nil, err
		}
		d.conf = append(d.conf, [2]string{"http.https://" + at.Host + "/.sslCAInfo", f})
	}
	return d, env, nil
}

// agent answers the questions of ssh for one key, as ssh-agent does, from the
// memory of this process.
func (d *door) agent(key string) (pub, sock string, err error) {
	raw, err := ssh.ParseRawPrivateKey([]byte(key))
	if err != nil {
		return "", "", fault.New(409, "GIT-KEY", "The key of this connection cannot be read.", "Remove the connection and make a new one.")
	}
	signer, err := ssh.NewSignerFromKey(raw)
	if err != nil {
		return "", "", err
	}
	ring := agent.NewKeyring()
	if err := ring.Add(agent.AddedKey{PrivateKey: raw}); err != nil {
		return "", "", err
	}
	sock, pub = filepath.Join(d.dir, "a"), filepath.Join(d.dir, "k.pub")
	if err := os.WriteFile(pub, ssh.MarshalAuthorizedKey(signer.PublicKey()), 0o600); err != nil {
		return "", "", err
	}
	l, err := net.Listen("unix", sock)
	if err != nil {
		return "", "", err
	}
	d.keys = l
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(time.Minute))
				_ = agent.ServeAgent(readOnly{ring}, c)
			}()
		}
	}()
	return pub, sock, nil
}

// readOnly signs and lists; it takes no keys and gives none away.
type readOnly struct{ agent.Agent }

var errReadOnly = errors.New("only signing is possible")

func (readOnly) Add(agent.AddedKey) error   { return errReadOnly }
func (readOnly) Remove(ssh.PublicKey) error { return errReadOnly }
func (readOnly) RemoveAll() error           { return errReadOnly }
func (readOnly) Lock([]byte) error          { return errReadOnly }
func (readOnly) Unlock([]byte) error        { return errReadOnly }

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func (d *door) close() {
	if d.l != nil {
		d.l.Close()
	}
	if d.keys != nil {
		d.keys.Close()
	}
	if d.dir != "" {
		_ = os.RemoveAll(d.dir)
	}
	_ = os.Remove(d.file)
}

// own tells that NOVA has access data for this run. Then no helper from the
// settings of the server or of the person is asked or told anything. Without
// them the person's own helper may answer, as it does in their terminal.
func (d *door) own() bool { return d.have.Secret != "" }

// end closes the door and keeps the access data if they were right.
func (d *door) end(ok bool) {
	d.close()
	host := d.at.Kind + " " + d.at.Host
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case ok && d.given && d.have.Keep:
		d.m.keep(host, d.have)
	case !ok && d.shared && d.tries > 0:
		d.m.drop(host)
	}
}

func (d *door) serve(key string) {
	for {
		c, err := d.l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(10 * time.Second))
			var q question
			if json.NewDecoder(io.LimitReader(bufio.NewReader(c), 8192)).Decode(&q) != nil || q.Key != key {
				return
			}
			t, ok := d.answer(q.Prompt)
			_ = json.NewEncoder(c).Encode(reply{ok, t})
		}()
	}
}

// answer gives access data only to the host for which they were typed.
func (d *door) answer(prompt string) (string, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.tries++
	if d.tries > 6 {
		return "", false
	}
	mine := func(s string) bool {
		u, err := url.Parse(s)
		return err == nil && u.Scheme == "https" && d.at.Kind == "https" && strings.EqualFold(strings.TrimSuffix(u.Host, ":443"), d.at.Host)
	}
	if m := askUser.FindStringSubmatch(prompt); m != nil {
		if !mine(m[1]) {
			return "", false
		}
		if d.have.Secret == "" {
			d.asked = "password"
			return "", false
		}
		if d.have.User == "" {
			return "git", true // a token does not need a name
		}
		return d.have.User, true
	}
	if m := askPass.FindStringSubmatch(prompt); m != nil && mine(m[1]) {
		if d.have.Secret == "" {
			d.asked = "password"
			return "", false
		}
		d.given = true
		return d.have.Secret, true
	}
	if askPhrase.MatchString(prompt) && d.at.Kind == "ssh" {
		if d.have.Secret == "" || d.given {
			d.asked = "passphrase"
			return "", false
		}
		d.given = true
		return d.have.Secret, true
	}
	return "", false
}

// Askpass is the program that git and ssh call with their question.
func Askpass(prompt string, out io.Writer) error {
	c, err := net.DialTimeout("unix", os.Getenv("NOVA_GIT_SOCKET"), 5*time.Second) //nolint:gosec // set by NOVA for this process
	if err != nil {
		return errors.New("nobody can answer")
	}
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(10 * time.Second))
	if err := json.NewEncoder(c).Encode(question{os.Getenv("NOVA_GIT_KEY"), prompt}); err != nil {
		return err
	}
	var r reply
	if err := json.NewDecoder(io.LimitReader(c, 64<<10)).Decode(&r); err != nil || !r.OK {
		return errors.New("no answer")
	}
	_, err = fmt.Fprintln(out, r.Text)
	return err
}

// refused explains why a transfer did not work.
func (d *door) refused(msg string) error {
	at := d.at
	has := func(l ...string) bool {
		return slices.ContainsFunc(l, func(s string) bool { return strings.Contains(msg, s) })
	}
	d.mu.Lock()
	asked := d.asked
	d.mu.Unlock()
	switch {
	case has("REMOTE HOST IDENTIFICATION HAS CHANGED"):
		return fault.New(409, "GIT-HOST-CHANGED", "The identity of “"+at.Host+"” is not the one from before.", "Somebody may be listening. Ask the operator of the host; NOVA does not go around this.").With("host", at.Host).WithDetail(tail(msg))
	case has("Host key verification failed", "host key is known for"):
		return fault.Spec("GIT-01-E2").With("host", at.Host).With("user", at.User)
	case has("Could not resolve host", "Name or service not known", "Temporary failure in name resolution", "nodename nor servname"):
		return fault.New(502, "GIT-NO-HOST", "The host “"+at.Host+"” was not found.", "Look at the address and at the connection of the server.").WithDetail(tail(msg))
	case has("Connection refused", "Connection timed out", "Failed to connect", "Couldn't connect", "Network is unreachable", "No route to host", "Operation timed out", "Connection reset", "Operation too slow", "early EOF", "unexpected disconnect"):
		return fault.New(502, "GIT-NETWORK", "The connection to “"+at.Host+"” failed.", "Try again in a moment.").WithDetail(tail(msg))
	case has("SSL certificate problem", "server certificate verification failed", "certificate"):
		return fault.New(502, "GIT-CERTIFICATE", "The certificate of “"+at.Host+"” is not valid.", "Ask the operator of the host.").WithDetail(tail(msg))
	case has("transport '", "not allowed"):
		return fault.New(409, "GIT-PROTOCOL", "Only https and SSH are possible.", "Use another address.").WithDetail(tail(msg))
	case has("The requested URL returned error: 403", "Write access to repository not granted", "deploy key", "denied to"):
		f := fault.New(403, "GIT-NO-WRITE", "You are signed in at “"+at.Host+"”, but you may not write there.", "Use your own access instead of the key of the server.")
		return f.With("host", at.Host).With("need", needOf(at)).With("user", at.User).WithDetail(tail(msg))
	case d.have.Key != "" && has("Permission denied ("):
		return fault.New(403, "GIT-KEY-UNKNOWN", "“"+at.Host+"” does not know this key yet.", "Add the public key at the place that is shown, then test again.").With("host", at.Host).WithDetail(tail(msg))
	case d.have.Key != "" && has("not found", "does not exist", "not appear to be a git repository", "access rights", "could not be found"):
		// The host knows the key and lets it in, but not to this repository.
		return fault.Spec("GIT-02-E1").With("host", at.Host).WithDetail(tail(msg))
	case asked != "", has("Authentication failed", "Permission denied", "could not read Username", "could not read Password", "not found", "does not exist", "Repository not found", "HTTP 401", "error: 401", "error: 404", "access rights", "terminal prompts disabled", "not appear to be a git repository"):
		need := asked
		if need == "" {
			need = needOf(at)
		}
		d.mu.Lock()
		wrong := d.given
		d.mu.Unlock()
		return fault.Spec("GIT-01-E1").With("host", at.Host).With("need", need).With("user", at.User).With("wrong", wrong).WithDetail(tail(msg))
	}
	return nil
}

func needOf(at Address) string {
	if at.Kind == "ssh" {
		return "key"
	}
	return "password"
}

// ---- Identity of SSH hosts -------------------------------------------------

type HostIn struct {
	Host        string `json:"host"` // name or name:port
	Fingerprint string `json:"fingerprint,omitempty"`
}

type HostKey struct {
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
	line        string
}

type HostOut struct {
	Host string    `json:"host"`
	Keys []HostKey `json:"keys"`
}

// scan asks a host for its keys. ssh itself says where a short name leads.
func (m *Module) scan(ctx context.Context, host string) ([]HostKey, error) {
	if !hostRule.MatchString(host) || strings.HasPrefix(host, "-") {
		return nil, fault.Invalid("host", "This is not the name of a host.")
	}
	name, port := host, ""
	if h, p, err := net.SplitHostPort(host); err == nil {
		name, port = h, p
	}
	name = strings.Trim(name, "[]")
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	ssh, keyscan := program("ssh"), program("ssh-keyscan")
	if ssh == "" || keyscan == "" {
		return nil, fault.New(409, "GIT-NO-SSH", "The program “ssh” is not installed on this server.", "An administrator can install the package “openssh-client”.")
	}
	args := []string{"-G"}
	if port != "" {
		args = append(args, "-p", port)
	}
	c := exec.CommandContext(ctx, ssh, append(args, "--", name)...)
	c.Env, c.Dir = m.environment(), "/"
	if out, err := c.Output(); err == nil {
		for l := range strings.Lines(string(out)) {
			switch k, v, _ := strings.Cut(strings.TrimSpace(l), " "); k {
			case "hostname":
				if hostRule.MatchString(v) || net.ParseIP(v) != nil {
					name = v
				}
			case "port":
				if n, err := strconv.Atoi(v); err == nil && n > 0 && n < 65536 {
					port = v
				}
			}
		}
	}
	if port == "" {
		port = "22"
	}
	c = exec.CommandContext(ctx, keyscan, "-T", "10", "-p", port, "--", name)
	c.Env, c.Dir = m.environment(), "/"
	out, err := c.Output()
	if err != nil && len(out) == 0 {
		return nil, fault.New(502, "GIT-NETWORK", "The host “"+host+"” does not answer.", "Look at the address and try again.")
	}
	want := name
	if port != "22" {
		want = "[" + name + "]:" + port
	}
	keys := []HostKey{}
	for l := range strings.Lines(string(out)) {
		f := strings.Fields(l)
		if len(f) != 3 || strings.HasPrefix(l, "#") {
			continue
		}
		b, err := base64.StdEncoding.DecodeString(f[2])
		if err != nil || !regexp.MustCompile(`^[a-z0-9@.-]+$`).MatchString(f[1]) {
			continue
		}
		h := sha256.Sum256(b)
		keys = append(keys, HostKey{f[1], "SHA256:" + base64.RawStdEncoding.EncodeToString(h[:]), want + " " + f[1] + " " + f[2]})
	}
	if len(keys) == 0 {
		return nil, fault.New(502, "GIT-NETWORK", "The host “"+host+"” does not answer.", "Look at the address and try again.")
	}
	slices.SortFunc(keys, func(a, b HostKey) int { return strings.Compare(a.Type, b.Type) })
	return keys, nil
}

// trust stores the key that a person has compared. The host is asked again, so
// that nothing but the shown key is ever written.
func (m *Module) trust(ctx context.Context, in HostIn) error {
	keys, err := m.scan(ctx, in.Host)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(keys, func(k HostKey) bool { return k.Fingerprint == in.Fingerprint })
	if i < 0 {
		return fault.New(409, "GIT-HOST-CHANGED", "The host shows another identity than a moment ago.", "Do not go on. Ask its operator.")
	}
	dir := filepath.Join(m.Home, ".ssh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	d, err := safefs.Open(safefs.Name(dir))
	if err != nil {
		return err
	}
	defer d.Close()
	f, _, err := d.OpenFlags("known_hosts", os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return safefs.Fault(err, "known_hosts")
	}
	defer f.Close()
	line := keys[i].line + "\n"
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, st.Size()-1); err == nil && last[0] != '\n' {
			line = "\n" + line
		}
	}
	_, err = f.WriteString(line)
	return err
}

// PublicKey can be given to a code host.
type PublicKey struct {
	File string `json:"file"`
	Text string `json:"text"`
}

func (m *Module) publicKeys() []PublicKey {
	out := []PublicKey{}
	d, err := safefs.Open(safefs.Name(filepath.Join(m.Home, ".ssh")))
	if err != nil {
		return out
	}
	defer d.Close()
	_ = d.Each(func(e safefs.Entry) error {
		if e.Kind != safefs.File || !strings.HasSuffix(string(e.Name), ".pub") || len(out) > 20 {
			return nil
		}
		f, st, err := d.OpenFile(e.Name)
		if err != nil {
			return nil
		}
		defer f.Close()
		b, _ := io.ReadAll(io.LimitReader(f, 16<<10))
		t := strings.TrimSpace(string(b))
		// Only what looks like a public key is ever shown.
		if st.Size < 16<<10 && regexp.MustCompile(`^(ssh-|ecdsa-|sk-)[a-z0-9@.-]+ [A-Za-z0-9+/=]+( [^\n]*)?$`).MatchString(t) {
			out = append(out, PublicKey{e.Name.Display(), clean(t)})
		}
		return nil
	})
	return out
}
