package prv

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/preview"
)

const (
	grantLife = 30 * time.Second
	maxPasses = 30 // of one session
)

// grant is a one-time address that has not been used yet.
type grant struct {
	pass  *pass
	until time.Time
}

// pass is one open preview. The browser holds its token as a cookie on the
// preview's origin; Core keeps only a digest.
type pass struct {
	preview.Pass
	session, person string
	account         string
	digest          string
	at              time.Time
	inodes          []uint64 // the sockets that were permitted
	silent          bool     // nothing listened at the last look
	used            bool     // the browser has fetched it
	border          *borderT
}

func digest(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func newToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

// otherName is the local name that the desktop does not use. Cookies belong
// to a name and not to a port, so this is what keeps them apart.
func otherName(host string) (string, bool) {
	h := host
	if n, _, err := net.SplitHostPort(host); err == nil {
		h = n
	}
	switch strings.ToLower(strings.Trim(h, "[]")) {
	case "localhost", "::1":
		return "127.0.0.1", true
	case "127.0.0.1":
		return "localhost", true
	}
	return "", false
}

type openIn struct {
	Port  int    `json:"port"`
	Path  string `json:"path,omitempty"`
	Where string `json:"where,omitempty"` // window (start) or tab
	Name  string `json:"name,omitempty"`  // local or outside; empty: detected
	// Replace closes the preview of another port in this browser. Without it
	// the person is asked, because both would share one origin.
	Replace bool `json:"replace,omitempty"`
}

func (in *openIn) check() error {
	if in.Port < 1 || in.Port > 65535 {
		return fault.Invalid("port", "Enter a port from 1 to 65535.")
	}
	if in.Where == "" {
		in.Where = preview.Window
	}
	if in.Where != preview.Window && in.Where != preview.Tab {
		return fault.Invalid("where", "Choose a window or a tab.")
	}
	if in.Name == "" {
		in.Name = preview.NameLocal // accepted by all development servers
	}
	if in.Name != preview.NameLocal && in.Name != preview.NameOutside {
		return fault.Invalid("name", "Choose the outside name or the local one.")
	}
	if in.Path == "" {
		in.Path = "/"
	}
	// "//name" and "/\name" would lead to another server.
	bad := !strings.HasPrefix(in.Path, "/") || strings.HasPrefix(in.Path, "//") || strings.Contains(in.Path, `\`) || len(in.Path) > 4000 ||
		!utf8.ValidString(in.Path) || strings.HasPrefix(in.Path, preview.Prefix) || strings.ContainsFunc(in.Path, func(r rune) bool { return r < ' ' || r == 0x7f })
	if bad {
		return fault.Invalid("path", "Enter the part of the address that begins with one slash.")
	}
	return nil
}

type Open struct {
	ID string `json:"id"`
	// Address works once and for half a minute, only in this browser window.
	Address string `json:"address,omitempty"`
	Origin  string `json:"origin"` // of the messages that the frame sends
	Port    int    `json:"port"`
	Path    string `json:"path"`
	Where   string `json:"where"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Silent  bool   `json:"silent"` // nothing listens yet
	At      string `json:"at"`
}

func (p *pass) out() Open {
	return Open{ID: p.ID, Origin: "http://" + p.Host, Port: p.Port, Path: p.Path, Where: p.Where, Name: p.Name, Kind: p.Kind, Silent: p.silent, At: core.FormatTime(p.at)}
}

func silent(port int) *fault.Fault {
	f := fault.Spec("PRV-02-E1").With("port", port)
	f.Message = fmt.Sprintf("Nothing answers on port %d yet.", port)
	f.Next = "Start the program. The page tries again by itself."
	return f
}

// refusal turns a reason of closed into words.
func (m *Module) refusal(why string, port int, kind string) error {
	switch why {
	case "nova":
		return fault.New(403, "PRV-NOVA", fmt.Sprintf("Port %d belongs to NOVA itself and is never shown as a preview.", port), "Choose the port of your own program.")
	case "engine":
		return fault.New(403, "PRV-ENGINE", fmt.Sprintf("Port %d controls the container engine and is never shown as a preview.", port), "Choose the port of your own program.")
	case "foreign":
		f := fault.Spec("PRV-01-E1").WithStatus(403).With("port", port)
		f.Next = "Ask that person, or an administrator, for a preview."
		return f
	case "outer":
		return fault.New(409, "PRV-OUTER", fmt.Sprintf("Port %d answers only at a fixed address of the server's network.", port), "Let the program listen on 127.0.0.1 and open the preview again.")
	case "database":
		f := fault.Spec("PRV-02-E3").With("kind", kind).With("port", port)
		f.Message, f.Next = "This port is not a web page. It looks like a database.", "Use a program for databases, for example in the terminal."
		return f
	}
	return nil
}

type permit struct {
	address string
	inodes  []uint64
	kind    string
	silent  bool
}

// permitted looks at the port as it is now and decides for this person.
func (m *Module) permitted(c *core.Ctx, port int) (out permit, err error) {
	if r := m.reserved(port); r != "" {
		return out, m.refusal(r, port, "")
	}
	l, err := m.raw(c)
	if err != nil {
		return out, err
	}
	var hit *ports.Entry
	why := ""
	for i, e := range l.Entries {
		if e.Port != port {
			continue
		}
		out.inodes = append(out.inodes, e.Inodes...)
		// Two programs can share a number at different addresses. The preview
		// needs all of them to be permitted, so that no change of the kernel's
		// choice leads to a foreign one. An outer address is no obstacle.
		w := m.closed(c, l.UID, e)
		if w == "outer" {
			if why == "" {
				why = w
			}
			continue
		}
		if w != "" {
			return out, m.refusal(w, port, ports.KindOf(e.Program, port).ID)
		}
		if a, ok := ports.Local(e.Addresses, e.Only6); ok && (hit == nil || a.Is4()) {
			hit, out.address, out.kind = &l.Entries[i], a.String(), ports.KindOf(e.Program, port).ID
		}
	}
	slices.Sort(out.inodes)
	if hit == nil {
		if why != "" {
			return out, m.refusal(why, port, "")
		}
		out.silent = true
	}
	return out, nil
}

// inodes of a port as Core sees them without help.
func (m *Module) inodes(port int) ([]uint64, error) {
	l, err := m.table()
	if err != nil {
		return nil, err
	}
	var out []uint64
	for _, x := range l {
		if x.Port == port {
			out = append(out, x.Inode)
		}
	}
	slices.Sort(out)
	return out, nil
}

func (m *Module) open(c *core.Ctx, in openIn) (out Open, err error) {
	if err := in.check(); err != nil {
		return out, err
	}
	name, ok := otherName(c.Meta.Host)
	if !ok {
		// A public name needs a second name of its own, which comes with the
		// other ways of connecting (1.0).
		return out, fault.New(409, "PRV-NAME", "Previews need a second name, and this address has none.", "Open NOVA through the SSH tunnel at http://localhost.")
	}
	m.mu.Lock()
	off, proven := m.off, m.proven[c.Session.ID]
	m.mu.Unlock()
	if off != nil {
		return out, off.fault()
	}
	if !proven.covers(c) {
		return out, fault.New(409, "PRV-BORDER-UNTESTED", "The border between previews and NOVA has not been tested in this browser yet.", "NOVA does it by itself when you open a preview in the desktop.")
	}
	p, err := m.permitted(c, in.Port)
	if err != nil {
		return out, err
	}
	n := &pass{Pass: preview.Pass{ID: core.NewID(), Token: newToken(), Port: in.Port, Address: p.address, Host: net.JoinHostPort(name, strconv.Itoa(m.gate)),
		Desktop: c.Meta.Origin, Where: in.Where, Name: in.Name, Path: in.Path, Kind: p.kind, Owner: c.Person.ID},
		session: c.Session.ID, person: c.Person.ID, account: c.Person.Account, at: m.now(), inodes: p.inodes, silent: p.silent}
	n.digest = digest(n.Token)
	g := newToken()
	m.mu.Lock()
	var others []*pass
	same := 0
	for _, o := range m.passes {
		if o.session != n.session || o.border != nil {
			continue
		}
		if o.Port != n.Port {
			others = append(others, o)
		} else {
			same++
		}
	}
	if len(others) > 0 && !in.Replace {
		m.mu.Unlock()
		return out, fault.New(409, "PRV-ONE-AT-A-TIME", fmt.Sprintf("Port %d is open as a preview in this browser.", others[0].Port),
			"Close it first. Two previews would share cookies and storage.").With("port", others[0].Port).With("id", others[0].ID)
	}
	if same >= maxPasses {
		m.mu.Unlock()
		return out, fault.New(429, "PRV-TOO-MANY", "This page is already open many times.", "Close some of its previews.")
	}
	for _, o := range others {
		m.drop(o)
	}
	m.passes[n.ID] = n
	m.grants[digest(g)] = &grant{n, m.now().Add(grantLife)}
	m.mu.Unlock()
	if err := m.stillSignedIn(c, n); err != nil {
		return out, err
	}
	c.EmitFor("preview.opened", core.Object{Kind: "port", ID: strconv.Itoa(in.Port), Name: strconv.Itoa(in.Port), Project: projectID(m.project(c.Person, in.Port))},
		core.Data{"port": in.Port, "where": in.Where})
	out = n.out()
	out.Address = out.Origin + preview.Prefix + "open/" + g
	return out, nil
}

func projectID(p *Project) string {
	if p == nil {
		return ""
	}
	return p.ID
}

// stillSignedIn closes the moment between the check of the session and the
// entry in the list, in which the session may have ended.
func (m *Module) stillSignedIn(c *core.Ctx, p *pass) error {
	if _, _, err := m.k.IDs.Authenticate(c, c.Token(), c.Meta); err != nil {
		m.mu.Lock()
		m.drop(p)
		m.mu.Unlock()
		return err
	}
	return nil
}

// drop needs the lock.
func (m *Module) drop(p *pass) {
	delete(m.passes, p.ID)
	delete(m.tokens, p.digest)
	for d, g := range m.grants {
		if g.pass == p {
			delete(m.grants, d)
		}
	}
}

func (m *Module) sessionEnded(session string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, p := range m.passes {
		if p.session == session {
			m.drop(p)
		}
	}
	delete(m.proven, session)
	for id, t := range m.tests {
		if t.session == session {
			delete(m.tests, id)
		}
	}
}

func (m *Module) sweep() {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, g := range m.grants {
		if now.After(g.until) {
			m.drop(g.pass) // never fetched, so nobody has it
		}
	}
	for id, t := range m.tests {
		if now.Sub(t.at) > testLife {
			delete(m.tests, id)
		}
	}
}

func ended() error {
	return fault.New(401, "PRV-CLOSED", "This preview is closed.", "Open it again from NOVA.")
}

// redeem exchanges a one-time address for the preview's own cookie.
func (m *Module) redeem(ctx context.Context, in preview.RedeemIn) (preview.Pass, error) {
	m.mu.Lock()
	d := digest(in.Grant)
	g := m.grants[d]
	delete(m.grants, d) // gone with the first try, whatever comes of it
	var out preview.Pass
	if g == nil {
		m.mu.Unlock()
		return out, ended()
	}
	p := g.pass
	if m.now().After(g.until) || in.Host != p.Host || p.used {
		m.drop(p)
		m.mu.Unlock()
		return out, ended()
	}
	p.used = true
	if p.border == nil {
		m.tokens[p.digest] = p
	} else {
		m.drop(p)
		p.border.crossed["cookie"] = in.Desktop
	}
	out = p.Pass
	p.Token = "" // from here on only the browser and the gate have it
	m.mu.Unlock()
	if p.border == nil {
		if err := m.allowed(ctx, p); err != nil {
			return preview.Pass{}, err
		}
	}
	return out, nil
}

func (m *Module) allowed(ctx context.Context, p *pass) error {
	who, err := m.k.IDs.Person(ctx, p.person)
	if err == nil && who.State == "active" && who.Account == p.account && m.k.Allowed(who, "previews.open") {
		return nil
	}
	m.mu.Lock()
	m.drop(p)
	m.mu.Unlock()
	return ended()
}

// check is asked by the gate at least every second while a preview is used.
func (m *Module) check(ctx context.Context, in preview.CheckIn) (preview.Pass, error) {
	m.mu.Lock()
	p := m.tokens[digest(in.Token)]
	off := m.off
	m.mu.Unlock()
	if p == nil || p.Host != in.Host || off != nil {
		return preview.Pass{}, ended()
	}
	if err := m.allowed(ctx, p); err != nil {
		return preview.Pass{}, err
	}
	// Another program may have taken the port in the meantime, also one of
	// another person: then the whole decision is made again.
	now, err := m.inodes(p.Port)
	if err != nil {
		return preview.Pass{}, err
	}
	m.mu.Lock()
	same := slices.Equal(now, p.inodes)
	out := p.Pass
	m.mu.Unlock()
	if same {
		return out, nil
	}
	c, err := m.k.ForPerson(ctx, p.person, "previews.check", "PRV-02")
	if err != nil {
		return preview.Pass{}, ended()
	}
	n, err := m.permitted(c, p.Port)
	if err != nil {
		if f := fault.From(err); f.Status < 500 {
			m.mu.Lock()
			m.drop(p)
			m.mu.Unlock()
		}
		return preview.Pass{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.passes[p.ID] != p {
		return preview.Pass{}, ended()
	}
	p.inodes, p.Address, p.silent = n.inodes, n.address, n.silent
	if !n.silent {
		p.Kind = n.kind
	}
	return p.Pass, nil
}

type idIn struct {
	ID string `json:"id"`
}

func (m *Module) registerOpen() {
	core.Handle(m.k, core.Action{Name: "previews.open", Feature: "PRV-02"}, m.open)
	core.Handle(m.k, core.Action{Name: "previews.list", Feature: "PRV-02"}, func(c *core.Ctx, _ struct{}) ([]Open, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		out := []Open{}
		for _, p := range m.passes {
			if p.person == c.Person.ID && p.border == nil && p.used {
				out = append(out, p.out())
			}
		}
		slices.SortFunc(out, func(a, b Open) int { return strings.Compare(a.At+a.ID, b.At+b.ID) })
		return out, nil
	})
	core.Handle(m.k, core.Action{Name: "previews.close", Feature: "PRV-02"}, func(c *core.Ctx, in idIn) (struct{}, error) {
		m.mu.Lock()
		defer m.mu.Unlock()
		if p := m.passes[in.ID]; p != nil && p.person == c.Person.ID {
			m.drop(p)
		}
		return struct{}{}, nil // closing twice is no mistake
	})
	core.Internal(m.k, preview.OpRedeem, m.redeem)
	core.Internal(m.k, preview.OpCheck, m.check)
}
