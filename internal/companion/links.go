package companion

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

// link is a server that the person has signed in to. The file with the links
// can only be read by its owner.
type link struct {
	Name    string `json:"name"`
	Address string `json:"address"`
	Label   string `json:"label,omitempty"`
	Token   string `json:"token"`
	Until   string `json:"until,omitempty"`
	CA      string `json:"ca,omitempty"` // a file
}

func (l *link) production() bool { return strings.Contains(strings.ToLower(l.Label), "prod") }

func (l *link) called() string {
	if l.Label == "" {
		return l.Name
	}
	return l.Name + " (" + l.Label + ")"
}

type links struct {
	Servers []*link `json:"servers"`
	Default string  `json:"default,omitempty"`
}

func (l *links) find(name string) *link {
	i := slices.IndexFunc(l.Servers, func(x *link) bool { return strings.EqualFold(x.Name, name) })
	if i < 0 {
		return nil
	}
	return l.Servers[i]
}

func (e *Env) file() (string, error) {
	if e.Dir == "" {
		return "", errors.New("your home folder is not known, so linked servers cannot be stored; set HOME")
	}
	return filepath.Join(e.Dir, "servers.json"), nil
}

func (e *Env) load() (*links, error) {
	p, err := e.file()
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if errors.Is(err, os.ErrNotExist) {
		return &links{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil {
		return nil, err
	} else if runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0 {
		return nil, fault.New(403, "OPEN-FILE", "The file with your access tokens can be read by others.", "Run: chmod 600 "+p+" and create new tokens if other people use this computer.")
	}
	b, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return nil, err
	}
	var l links
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, fmt.Errorf("%s is damaged; remove it and sign in again", p)
	}
	return &l, nil
}

func (e *Env) store(l *links) error {
	p, err := e.file()
	if err != nil {
		return err
	}
	b, err := json.MarshalIndent(l, "", " ")
	if err != nil {
		return err
	}
	return e.write(p, b)
}

// write replaces a file as a whole, readable only for its owner.
func (e *Env) write(p string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".new-*") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), p)
}

// open chooses the server of this call.
func (r *run) open() error {
	if r.link != nil {
		return nil
	}
	name := r.o.server
	// A build system has no file with links.
	if t, a := r.Getenv("NOVA_TOKEN"), r.Getenv("NOVA_SERVER"); t != "" && strings.Contains(a, "://") && name == "" {
		address, err := cleanAddress(a)
		if err != nil {
			return err
		}
		return r.use(&link{Name: address, Address: address, Token: t, CA: r.Getenv("NOVA_CA")})
	} else if name == "" {
		name = a
	}
	all, err := r.load()
	if err != nil {
		return err
	}
	if len(all.Servers) == 0 {
		return fault.New(401, "NO-SERVER", "This companion is not signed in to any server.", "Run: nova sign-in https://your-server")
	}
	if name == "" {
		name = all.Default
	}
	if name == "" && len(all.Servers) == 1 {
		name = all.Servers[0].Name
	}
	var names []string
	for _, s := range all.Servers {
		names = append(names, s.called())
	}
	if name == "" {
		return misuse("Add --server and one of: "+strings.Join(names, ", ")+". For one that is not in production, `nova servers default NAME` saves the typing.", "Several servers are linked, so say which one is meant.")
	}
	l := all.find(name)
	if l == nil {
		return misuse("Linked are: "+strings.Join(names, ", ")+".", "There is no linked server “%s”.", name)
	}
	return r.use(l)
}

func (r *run) use(l *link) (err error) {
	r.link = l
	r.api, err = newClient(l.Address, l.CA, l.Token, r.Version)
	return err
}

// cleanAddress accepts only ways on which a token cannot be read.
func cleanAddress(s string) (string, error) {
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Path != "" && u.Path != "/" {
		return "", misuse("Write it like https://nova.example.com or http://localhost:8443.", "This is not the address of a server.")
	}
	local := u.Hostname() == "localhost"
	if a, err := netip.ParseAddr(u.Hostname()); err == nil {
		local = a.IsLoopback()
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !local) {
		return "", misuse("Use https, or open the SSH tunnel and use http://localhost:8443.", "Over this address everybody on the way could read your access token.")
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

var nameForm = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N}._-]{0,59}$`)

func (r *run) signIn(args []string) error {
	f := r.flags("sign-in")
	name := f.String("name", "", "")
	from := f.String("token-from", "", "")
	ca := f.String("ca", "", "")
	rest, err := r.parse(f, args)
	if err != nil {
		return err
	}
	if len(rest) > 1 {
		return misuse("Write: nova "+commands["sign-in"].use, "One address is enough.")
	}
	address := "http://localhost:8443"
	if len(rest) == 1 {
		address = rest[0]
		if tokenForm.MatchString(address) {
			return misuse("Use --token-from - and paste it when you are asked. Revoke this one: it may be in the history of your shell.", "A token does not belong into the command line.")
		}
	} else if _, err := os.Stat("/var/lib/nova"); err != nil {
		return misuse("Write: nova sign-in https://nova.example.com", "Name the server.")
	}
	if address, err = cleanAddress(address); err != nil {
		return err
	}
	if *ca != "" {
		if *ca, err = filepath.Abs(*ca); err != nil {
			return err
		}
	}
	all, err := r.load()
	if err != nil {
		return err
	}
	l := &link{Address: address, CA: *ca}
	c, err := newClient(address, *ca, "", r.Version)
	if err != nil {
		return err
	}
	if *from != "" {
		if l.Token, err = r.secretFrom(*from, "Access token:"); err != nil {
			return err
		}
		if !tokenForm.MatchString(l.Token) {
			return misuse("Create one in NOVA under Account, Access tokens.", "This is not an access token of NOVA.")
		}
	} else if err := r.pair(c, l); err != nil {
		return err
	}
	c.token = l.Token
	r.api = c
	var a about
	if err := c.wish(r, "api.about", nil, nil, "", &a); err != nil {
		return err
	}
	l.Label = a.Label
	if l.Name = *name; l.Name == "" {
		l.Name = a.Server
	}
	if !nameForm.MatchString(l.Name) {
		l.Name, _, _ = net.SplitHostPort(strings.TrimPrefix(strings.TrimPrefix(address, "https://"), "http://") + ":")
		if !nameForm.MatchString(l.Name) {
			l.Name = "server"
		}
	}
	if x := all.find(l.Name); x != nil && x.Address != address {
		if *name != "" {
			return misuse("Choose another --name.", "“%s” is already the name of %s.", l.Name, x.Address)
		}
		base := l.Name
		for i := 2; all.find(l.Name) != nil; i++ {
			l.Name = fmt.Sprintf("%s-%d", base, i)
		}
	}
	all.Servers = append(slices.DeleteFunc(all.Servers, func(x *link) bool { return x.Name == l.Name }), l)
	if err := r.store(all); err != nil {
		return err
	}
	if r.programs() {
		return r.json(map[string]string{"server": l.Name, "address": l.Address, "person": a.Person})
	}
	r.say("Signed in to %s as %s.", l.called(), a.Person)
	if t, err := time.Parse(time.RFC3339, l.Until); err == nil {
		r.say("This ends on %s.", t.Local().Format("2 January 2006, 15:04"))
	}
	if len(all.Servers) > 1 {
		r.say("Add --server %s to your commands.", l.Name)
	}
	return nil
}

// secretFrom reads a secret that must not stand in the command line.
func (r *run) secretFrom(from, question string) (string, error) {
	if from == "-" {
		if r.Hidden != nil {
			fmt.Fprint(r.ErrOut, question+" ")
			s, err := r.Hidden()
			return strings.TrimSpace(s), err
		}
		b, err := io.ReadAll(io.LimitReader(r.In, 1<<20))
		return strings.TrimRight(string(b), "\r\n"), err
	}
	b, err := os.ReadFile(from)
	return strings.TrimRight(string(b), "\r\n"), err
}

// pair signs in through the browser. The secret stays here; only its digest
// and the code that the person types travel.
func (r *run) pair(c *client, l *link) error {
	if !r.People {
		return misuse("Put an access token into NOVA_TOKEN and the address into NOVA_SERVER, or use --token-from.", "A script cannot sign in through the browser.")
	}
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // never fails
	secret := base64.RawURLEncoding.EncodeToString(raw)
	proof := sha256.Sum256([]byte(secret))
	host, _ := os.Hostname()
	host, _, _ = strings.Cut(host, ".")
	if x := []rune(host); len(x) > 40 {
		host = string(x[:40])
	}
	var b struct {
		Code    string `json:"code"`
		Seconds int    `json:"seconds"`
		Path    string `json:"path"`
	}
	if err := c.wish(r, "iam.companion.begin", map[string]any{"proof": proof[:], "device": host}, nil, "", &b); err != nil {
		return err
	}
	if !strings.HasPrefix(b.Path, "/") {
		b.Path = "/"
	}
	fmt.Fprintf(r.ErrOut, "Open this page and type the code %s\n  %s\n", safe(b.Code), safe(l.Address+b.Path))
	_ = r.Browser(l.Address + b.Path) // the address stands there
	fmt.Fprintln(r.ErrOut, "Waiting for you there.")
	end := time.Now().Add(time.Duration(min(b.Seconds, 3600)) * time.Second)
	for time.Now().Before(end) {
		if err := r.pause(pairEvery); err != nil {
			return err
		}
		var t struct {
			State string `json:"state"`
			Token string `json:"token"`
			Until string `json:"until"`
		}
		err := c.wish(r, "iam.companion.take", map[string]string{"code": b.Code, "secret": secret}, nil, "", &t)
		if f := (*fault.Fault)(nil); errors.As(err, &f) && (f.Status == 429 || f.Code == "NO-ANSWER") {
			continue
		}
		if err != nil {
			return err
		}
		switch t.State {
		case "done":
			l.Token, l.Until = t.Token, t.Until
			return nil
		case "refused":
			return fault.New(403, "REFUSED", "You refused this companion in the browser.", "")
		}
	}
	return fault.New(408, "LATE", "Nobody has typed the code.", "Run the command again for a new one.")
}

var pairEvery = 2 * time.Second

func (r *run) signOut(args []string) error {
	rest, err := r.parse(r.flags("sign-out"), args)
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		return misuse("Write: nova sign-out --server NAME", "Name the server with --server.")
	}
	if err := r.open(); err != nil {
		return err
	}
	all, err := r.load()
	if err != nil {
		return err
	}
	// Ending the token on the server is tried first, because afterwards nobody
	// here knows it any more.
	var a about
	left := ""
	err = r.api.wish(r, "api.about", nil, nil, "", &a)
	if err == nil && a.Program != nil {
		left = a.Program.Name
		err = r.api.wish(r, "iam.tokens.revoke", map[string]string{"id": a.Program.ID, "name": a.Program.Name}, &a.Program.Name, newMark(), nil)
	}
	gone := err == nil
	if f := (*fault.Fault)(nil); errors.As(err, &f) && f.Status == 401 {
		gone = true // it has ended already
	}
	all.Servers = slices.DeleteFunc(all.Servers, func(x *link) bool { return x.Name == r.link.Name })
	if all.Default == r.link.Name {
		all.Default = ""
	}
	if err := r.store(all); err != nil {
		return err
	}
	_ = os.Remove(r.cacheFile())
	if r.programs() {
		return r.json(map[string]any{"server": r.link.Name, "revoked": gone})
	}
	r.say("This computer has forgotten %s.", r.link.Name)
	switch {
	case gone:
		r.say("The access token was revoked.")
	case left != "":
		r.say("The access token “%s” could not be revoked from here. Revoke it in NOVA under Account, Access tokens.", left)
	default:
		r.say("The server did not answer. Revoke the access token in NOVA under Account, Access tokens.")
	}
	return nil
}

func (r *run) servers(args []string) error {
	rest, err := r.parse(r.flags("servers"), args)
	if err != nil {
		return err
	}
	all, err := r.load()
	if err != nil {
		return err
	}
	if len(rest) > 0 {
		if rest[0] != "default" || len(rest) != 2 {
			return misuse("", "Write: nova %s", commands["servers"].use)
		}
		l := all.find(rest[1])
		if l == nil {
			return misuse("Run `nova servers` to see them.", "There is no linked server “%s”.", rest[1])
		}
		if l.production() {
			return misuse("Add --server "+l.Name+" to each command that is meant for it.", "“%s” is in production, so it is never meant silently.", l.Name)
		}
		all.Default = l.Name
		return r.store(all)
	}
	type row struct {
		Name    string `json:"name"`
		Address string `json:"address"`
		Label   string `json:"label"`
		Until   string `json:"until"`
		Default bool   `json:"default"`
	}
	out := []row{}
	for _, l := range all.Servers {
		out = append(out, row{l.Name, l.Address, l.Label, l.Until, l.Name == all.Default})
	}
	if !r.programs() && len(out) == 0 {
		r.say("No server is linked yet. Run: nova sign-in https://your-server")
		return nil
	}
	return r.show(out)
}
