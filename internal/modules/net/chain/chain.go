// Package chain tests a connection link by link: the name, the way, the door,
// the encryption and the service behind it (NET-02). It runs where the
// connection begins: in the Session Worker as the person's own account, or
// beside a container in its network.
//
// It must not become a weapon or a tool for reading. One call knows one target
// and one port, no answer leaves it except a status and a reason, redirections
// are not followed, and no program is started. Every address is judged after the
// name was resolved, and the same address is then used.
package chain

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

// Steps of the chain.
const (
	Name    = "name"
	Way     = "way"
	Door    = "door"
	TLS     = "tls"
	Service = "service"
)

// States of a link.
const (
	Good = "good"
	Note = "note" // works, but something is worth knowing
	Bad  = "bad"
)

// Reasons.
const (
	Missing    = "missing"     // there is no such name, or it has no address
	NoAnswer   = "no-answer"   // the name server does not answer
	Differ     = "differ"      // name servers say different things
	NoWay      = "no-way"      // the system knows no way there
	NoEcho     = "no-echo"     // does not answer the test for the delay (NET-02-E1)
	Refused    = "refused"     // the other side says that nobody listens
	Silent     = "silent"      // nothing comes back
	Half       = "half"        // only one family of addresses works
	Broken     = "broken"      // no encrypted connection
	Expired    = "expired"     // the certificate
	Early      = "early"       // not valid yet
	OtherName  = "other-name"  // the certificate belongs to another name
	Unknown    = "unknown"     // the certificate comes from somebody unknown
	Soon       = "soon"        // the certificate ends within 14 days
	Closed     = "closed"      // ends the connection at once
	Other      = "other"       // speaks something else
	Quiet      = "quiet"       // is open and says nothing
	Error      = "error"       // the service answers with an error of its own
	Secured    = "secured"     // expects an encrypted connection
	Redirected = "redirected"  // leads to another address
	SignIn     = "sign-in"     // asks for a sign-in, which is right
	Forbidden  = "not-allowed" // may not be tested
)

const (
	whole     = 14 * time.Second // the specification gives 15
	nameTime  = 4 * time.Second
	echoTime  = 1200 * time.Millisecond
	doorTime  = 4 * time.Second
	tlsTime   = 3 * time.Second
	talkTime  = 3 * time.Second
	addresses = 4 // tried at most, two of each family
)

// In is one test.
type In struct {
	Host string `json:"host"` // a name or an address
	Port int    `json:"port"`
	// Speak is what is expected behind the door: web, webs (encrypted), ssh, mail,
	// postgres, mysql, redis, tls or any.
	Speak string `json:"speak"`
	// Spare are ports of this server that are never tested: those of NOVA and of
	// container engines.
	Spare []int `json:"spare"`
	// Short only looks up the name and knocks.
	Short bool `json:"short,omitempty"`
}

// Said is what one name server answers.
type Said struct {
	Server    string   `json:"server"`
	Addresses []string `json:"addresses"`
	Why       string   `json:"why,omitempty"`
}

// Tried is one address of the target.
type Tried struct {
	Address string `json:"address"`
	// From is the address of this side, which tells the way that is taken.
	From string `json:"from,omitempty"`
	Card string `json:"card,omitempty"`
	// EchoMs is the delay, or -1 if the target does not answer this test.
	EchoMs float64 `json:"echoMs"`
	// Door: open, refused, silent, no-way or not-allowed.
	Door   string `json:"door"`
	TookMs int64  `json:"tookMs"`
}

// Certificate that was shown.
type Certificate struct {
	Names  []string `json:"names"`
	Issuer string   `json:"issuer"`
	End    string   `json:"end"`
	Days   int      `json:"days"`
}

type Link struct {
	Step   string `json:"step"`
	State  string `json:"state"`
	Why    string `json:"why,omitempty"`
	TookMs int64  `json:"tookMs"`
	// Status of a web service, and Leads the host to which it passes on.
	Status int    `json:"status,omitempty"`
	Leads  string `json:"leads,omitempty"`
	Speaks string `json:"speaks,omitempty"` // what the service really is
}

type Out struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	// Links as far as the test came. The last one that is bad is the cause.
	Links       []Link       `json:"links"`
	Servers     []Said       `json:"servers"`
	Addresses   []Tried      `json:"addresses"`
	Certificate *Certificate `json:"certificate,omitempty"`
	TookMs      int64        `json:"tookMs"`
}

// Works tells whether the door is open and nothing behind it is bad.
func (o Out) Works() bool {
	return len(o.Links) > 0 && !slices.ContainsFunc(o.Links, func(l Link) bool { return l.State == Bad })
}

// Cause is the first link that is bad, or nil.
func (o Out) Cause() *Link {
	for i := range o.Links {
		if o.Links[i].State == Bad {
			return &o.Links[i]
		}
	}
	return nil
}

// described are addresses at which providers describe a machine and hand out its
// keys, besides the whole range of addresses that count only on the cable.
var described = []netip.Addr{netip.MustParseAddr("fd00:ec2::254"), netip.MustParseAddr("100.100.100.200"), netip.MustParseAddr("168.63.129.16"),
	netip.MustParseAddr("192.0.0.192"), netip.MustParseAddr("fd20:ce::254")}

// embedded are networks of version 6 whose addresses stand for one of version 4.
var embedded = []struct {
	p  netip.Prefix
	at int
}{{netip.MustParsePrefix("64:ff9b::/96"), 12}, {netip.MustParsePrefix("64:ff9b:1::/48"), 12}, {netip.MustParsePrefix("2002::/16"), 2}, {netip.MustParsePrefix("::/96"), 12}}

// Allowed tells whether an address may be a target. Private networks and this
// server may, because people have to find out what is wrong there (NET-02).
// Groups of receivers and the description service of a provider may not.
func Allowed(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	if !a.IsValid() || a.IsUnspecified() || a.IsMulticast() || a.IsLinkLocalUnicast() || slices.Contains(described, a) {
		return false
	}
	if a.Is4() {
		b := a.As4()
		return b[0] != 0 && b[0] < 224
	}
	if a.IsLoopback() {
		return true
	}
	b := a.As16()
	for _, e := range embedded {
		if e.p.Contains(a) {
			return Allowed(netip.AddrFrom4([4]byte(b[e.at : e.at+4])))
		}
	}
	return true
}

// Host brings a name or an address into its form.
func Host(s string) (string, bool) {
	s = strings.ToLower(strings.TrimSuffix(strings.Trim(strings.TrimSpace(s), "[]"), "."))
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Unmap().String(), a.Zone() == ""
	}
	if s == "" || len(s) > 253 {
		return "", false
	}
	for l := range strings.SplitSeq(s, ".") {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' ||
			strings.ContainsFunc(l, func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_' }) {
			return "", false
		}
	}
	return s, true
}

// usual are ports that say what stands behind them.
var usual = map[int]string{22: "ssh", 25: "mail", 80: "web", 443: "webs", 465: "tls", 587: "mail", 636: "tls", 993: "tls", 995: "tls", 3000: "web", 3306: "mysql", 5000: "web", 5173: "web",
	5432: "postgres", 6379: "redis", 8000: "web", 8080: "web", 8443: "webs"}

var schemes = map[string]struct {
	port  int
	speak string
}{"http": {80, "web"}, "https": {443, "webs"}, "ws": {80, "web"}, "wss": {443, "webs"}, "ssh": {22, "ssh"}, "sftp": {22, "ssh"}, "smtp": {25, "mail"}, "smtps": {465, "tls"},
	"postgres": {5432, "postgres"}, "postgresql": {5432, "postgres"}, "mysql": {3306, "mysql"}, "mariadb": {3306, "mysql"}, "redis": {6379, "redis"}, "rediss": {6379, "tls"}}

// Parse reads what a person has typed or what comes from a failed action: a name,
// an address, either with a port, or a complete web address. What could be a
// secret (an account, a path, a query) is never kept.
func Parse(s string, port int) (In, error) {
	bad := fault.Invalid("target", "Enter a name or an address, with a port if you know it, such as db.example.com:5432.")
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 2000 || strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return In{}, bad
	}
	var in In
	host := s
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return In{}, bad
		}
		k, ok := schemes[strings.ToLower(u.Scheme)]
		if !ok {
			return In{}, bad
		}
		in.Port, in.Speak, host = k.port, k.speak, u.Host
	}
	if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err != nil {
		if h, p, err := net.SplitHostPort(host); err == nil {
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 65535 {
				return In{}, fault.Invalid("port", "Enter a port from 1 to 65535.")
			}
			host, in.Port = h, n
		}
	}
	h, ok := Host(host)
	if !ok {
		return In{}, bad
	}
	in.Host = h
	if port != 0 {
		in.Port = port
	}
	if in.Port == 0 {
		in.Port = 443
	}
	if in.Speak == "" {
		in.Speak = usual[in.Port]
	}
	if in.Speak == "" {
		in.Speak = "any"
	}
	return in, in.Check()
}

func (in In) Check() error {
	if h, ok := Host(in.Host); !ok || h != in.Host {
		return fault.Invalid("target", "Enter a name or an address.")
	}
	if in.Port < 1 || in.Port > 65535 {
		return fault.Invalid("port", "Enter a port from 1 to 65535.")
	}
	if !slices.Contains([]string{"web", "webs", "ssh", "mail", "postgres", "mysql", "redis", "tls", "any"}, in.Speak) {
		return fault.Invalid("speak", "This kind of service is not known.")
	}
	if len(in.Spare) > 20 {
		return fault.Invalid("spare", "These are too many ports.")
	}
	return nil
}

// Tester can be replaced in parts by tests.
type Tester struct {
	// Servers are the name servers to compare.
	Servers func() []string
	Roots   *x509.CertPool
	// Bare: there is no list of authorities here, as in a container, so it is not
	// judged who has made a certificate.
	Bare bool
	Now  func() time.Time
}

func (t *Tester) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

// Test goes the whole chain. The error is only for values that may not be used;
// everything that is wrong with the connection stands in the links.
func (t *Tester) Test(ctx context.Context, in In) (out Out, err error) {
	out = Out{Host: in.Host, Port: in.Port, Links: []Link{}, Servers: []Said{}, Addresses: []Tried{}}
	if err := in.Check(); err != nil {
		return out, err
	}
	begun := time.Now()
	defer func() { out.TookMs = time.Since(begun).Milliseconds() }()
	ctx, cancel := context.WithTimeout(ctx, whole)
	defer cancel()

	list, ok := t.name(ctx, in, &out)
	if !ok {
		return out, nil
	}
	own := Own()
	if slices.ContainsFunc(list, func(a netip.Addr) bool { return !Allowed(a) || here(a, own) && slices.Contains(in.Spare, in.Port) }) {
		// Also if only one of several is forbidden: a name that mixes them is
		// made by somebody who tries.
		return out, notAllowed()
	}
	list = pick(list)
	out.Addresses = make([]Tried, len(list))
	conns := make([]net.Conn, len(list))
	defer func() {
		for _, c := range conns {
			if c != nil {
				c.Close()
			}
		}
	}()
	var wg sync.WaitGroup
	for i, a := range list {
		wg.Go(func() { out.Addresses[i], conns[i] = knock(ctx, a, in.Port, !in.Short) })
	}
	wg.Wait()
	best := t.way(&out)
	if best < 0 || in.Short {
		return out, nil
	}
	t.talk(ctx, in, list[best], conns[best], &out)
	return out, nil
}

func notAllowed() error {
	return fault.New(422, "NET-TARGET", "This target may not be tested.", "Addresses that describe a machine to its provider's tools, groups of receivers, and the ports of NOVA itself are left out. Choose another target.")
}

func here(a netip.Addr, own []netip.Addr) bool {
	a = a.Unmap().WithZone("")
	return a.IsLoopback() || slices.Contains(own, a)
}

// Own are the addresses of this machine.
func Own() (l []netip.Addr) {
	all, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	for _, x := range all {
		if p, err := netip.ParsePrefix(x.String()); err == nil {
			l = append(l, p.Addr().Unmap().WithZone(""))
		}
	}
	return l
}

// pick takes two addresses of each family, so that a half-working connection is
// seen and a name with hundreds of addresses is no list of targets.
func pick(l []netip.Addr) (out []netip.Addr) {
	n := [2]int{}
	for _, a := range l {
		k := 0
		if a.Is6() {
			k = 1
		}
		if n[k] < addresses/2 {
			n[k]++
			out = append(out, a)
		}
	}
	return out
}

func lookupWhy(err error) string {
	var d *net.DNSError
	if errors.As(err, &d) && d.IsNotFound {
		return Missing
	}
	return NoAnswer
}

func sorted(l []netip.Addr) []netip.Addr {
	out := []netip.Addr{}
	for _, a := range l {
		if a = a.Unmap().WithZone(""); !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, netip.Addr.Compare)
	return out
}

func texts(l []netip.Addr) []string {
	out := []string{}
	for _, a := range l[:min(len(l), 20)] {
		out = append(out, a.String())
	}
	return out
}

func (t *Tester) name(ctx context.Context, in In, out *Out) ([]netip.Addr, bool) {
	if a, err := netip.ParseAddr(in.Host); err == nil {
		return []netip.Addr{a}, true
	}
	ctx, cancel := context.WithTimeout(ctx, nameTime)
	defer cancel()
	begun := time.Now()
	link := Link{Step: Name, State: Good}
	var l []netip.Addr
	var err error
	var wg sync.WaitGroup
	wg.Go(func() { l, err = net.DefaultResolver.LookupNetIP(ctx, "ip", in.Host) })
	// With several name servers, programs get the answer of the one that is asked
	// by chance. That is what "it works sometimes" often means.
	if t.Servers != nil && strings.Contains(in.Host, ".") && !in.Short {
		servers := t.Servers()
		out.Servers = make([]Said, min(len(servers), 4))
		for i := range out.Servers {
			wg.Go(func() { out.Servers[i] = askServer(ctx, servers[i], in.Host) })
		}
	}
	wg.Wait()
	link.TookMs = time.Since(begun).Milliseconds()
	l = sorted(l)
	if err != nil || len(l) == 0 {
		link.State, link.Why = Bad, Missing
		if err != nil {
			link.Why = lookupWhy(err)
		}
		out.Links = append(out.Links, link)
		return nil, false
	}
	if differ(out.Servers) {
		link.State, link.Why = Note, Differ
	}
	out.Links = append(out.Links, link)
	return l, true
}

// differ: large sites give other addresses each time. Only if one server knows
// the name and another one does not, or if one leads inside and another one
// outside, something is wrong.
func differ(l []Said) bool {
	kind := ""
	for _, s := range l {
		k := Missing
		if s.Why == NoAnswer {
			k = NoAnswer
		} else if len(s.Addresses) > 0 {
			k = "outside"
			if a, err := netip.ParseAddr(s.Addresses[0]); err == nil && (a.IsPrivate() || a.IsLoopback()) {
				k = "inside"
			}
		}
		if kind != "" && k != kind {
			return true
		}
		kind = k
	}
	return false
}

func askServer(ctx context.Context, server, name string) Said {
	out := Said{Server: server, Addresses: []string{}}
	r := net.Resolver{PreferGo: true, StrictErrors: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, network, net.JoinHostPort(server, "53"))
	}}
	l, err := r.LookupNetIP(ctx, "ip", name+".")
	if err != nil {
		out.Why = lookupWhy(err)
		return out
	}
	out.Addresses = texts(sorted(l))
	return out
}

// knock looks for the way, measures the delay and opens the door.
func knock(ctx context.Context, a netip.Addr, port int, echoes bool) (Tried, net.Conn) {
	out := Tried{Address: a.String(), EchoMs: -1}
	to := netip.AddrPortFrom(a, uint16(port)).String() //nolint:gosec // checked by In.Check
	// Connecting a datagram socket only looks for the way and sends nothing.
	u, err := net.Dial("udp", to)
	if err != nil {
		out.Door = NoWay
		return out, nil
	}
	if p, err := netip.ParseAddrPort(u.LocalAddr().String()); err == nil {
		out.From = p.Addr().Unmap().WithZone("").String()
		out.Card = cardOf(p.Addr())
	}
	u.Close()
	var wg sync.WaitGroup
	if echoes {
		wg.Go(func() {
			if d, ok := echo(ctx, a, echoTime); ok {
				out.EchoMs = float64(d.Microseconds()) / 1000
			}
		})
	}
	begun := time.Now()
	d := net.Dialer{Timeout: doorTime, KeepAlive: -1}
	c, err := d.DialContext(ctx, "tcp", to)
	wg.Wait()
	out.TookMs = time.Since(begun).Milliseconds()
	out.Door = doorWord(err)
	return out, c
}

func doorWord(err error) string {
	switch {
	case err == nil:
		return "open"
	case errors.Is(err, syscall.ECONNREFUSED), errors.Is(err, syscall.ECONNRESET):
		return Refused
	case errors.Is(err, syscall.ENETUNREACH), errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.EADDRNOTAVAIL), errors.Is(err, syscall.EACCES), errors.Is(err, syscall.EPERM):
		return NoWay
	}
	return Silent
}

func cardOf(a netip.Addr) string {
	a = a.Unmap().WithZone("")
	l, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, c := range l {
		addrs, _ := c.Addrs()
		for _, x := range addrs {
			if p, err := netip.ParsePrefix(x.String()); err == nil && p.Addr().Unmap().WithZone("") == a {
				return c.Name
			}
		}
	}
	return ""
}

// way judges what the knocking has shown, and returns the address to talk with.
func (t *Tester) way(out *Out) int {
	way, door := Link{Step: Way, State: Good}, Link{Step: Door, State: Good}
	best, refused, silent, echoes, none := -1, 0, 0, false, 0
	for i, x := range out.Addresses {
		if x.EchoMs >= 0 {
			echoes = true
			way.TookMs = max(way.TookMs, int64(x.EchoMs))
		}
		switch x.Door {
		case "open":
			if best < 0 || x.TookMs < out.Addresses[best].TookMs {
				best = i
			}
		case Refused:
			refused++
		case NoWay:
			none++
		default:
			silent++
		}
		door.TookMs = max(door.TookMs, x.TookMs)
	}
	switch {
	case none == len(out.Addresses):
		way.State, way.Why = Bad, NoWay
		out.Links = append(out.Links, way)
		return -1
	case !echoes:
		way.State, way.Why = Note, NoEcho
	}
	out.Links = append(out.Links, way)
	switch {
	case best >= 0:
		door.TookMs = out.Addresses[best].TookMs
		if refused+silent+none > 0 {
			door.State, door.Why = Note, Half
		}
	case refused > 0:
		door.State, door.Why = Bad, Refused
	default:
		door.State, door.Why = Bad, Silent
	}
	out.Links = append(out.Links, door)
	return best
}

func (t *Tester) talk(ctx context.Context, in In, a netip.Addr, c net.Conn, out *Out) {
	if in.Speak == "webs" || in.Speak == "tls" {
		s := t.secure(ctx, in, c, out)
		if s == nil {
			return
		}
		c = s
	}
	begun := time.Now()
	ctx, cancel := context.WithTimeout(ctx, talkTime)
	defer cancel()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	end, _ := ctx.Deadline()
	_ = c.SetDeadline(end)
	l := Link{Step: Service, State: Good}
	switch in.Speak {
	case "web", "webs":
		web(ctx, in, c, &l)
	default:
		speak(in, c, &l)
	}
	l.TookMs = time.Since(begun).Milliseconds()
	out.Links = append(out.Links, l)
}

func (t *Tester) secure(ctx context.Context, in In, c net.Conn, out *Out) net.Conn {
	begun := time.Now()
	ctx, cancel := context.WithTimeout(ctx, tlsTime)
	defer cancel()
	cfg := &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"http/1.1"}} //nolint:gosec // judged below, because the reason is wanted; nothing secret is sent
	if _, err := netip.ParseAddr(in.Host); err != nil {
		cfg.ServerName = in.Host
	}
	s := tls.Client(c, cfg)
	l := Link{Step: TLS, State: Good}
	err := s.HandshakeContext(ctx)
	l.TookMs = time.Since(begun).Milliseconds()
	if err != nil {
		l.State, l.Why = Bad, Broken
		if ctx.Err() != nil {
			l.Why = Quiet
		}
		out.Links = append(out.Links, l)
		return nil
	}
	chain := s.ConnectionState().PeerCertificates
	if len(chain) > 0 {
		x := chain[0]
		now := t.now()
		crt := &Certificate{Names: []string{}, Issuer: printable(x.Issuer.Organization, x.Issuer.CommonName), End: x.NotAfter.UTC().Format(time.RFC3339), Days: int(x.NotAfter.Sub(now).Hours() / 24)}
		for _, n := range x.DNSNames[:min(len(x.DNSNames), 20)] {
			crt.Names = append(crt.Names, printable(nil, n))
		}
		out.Certificate = crt
		l.State, l.Why = t.judge(chain, in.Host, now)
	}
	out.Links = append(out.Links, l)
	return s
}

func (t *Tester) judge(chain []*x509.Certificate, host string, now time.Time) (state, why string) {
	x := chain[0]
	switch {
	case now.After(x.NotAfter):
		return Bad, Expired
	case now.Before(x.NotBefore):
		return Bad, Early
	case x.VerifyHostname(host) != nil:
		return Bad, OtherName
	}
	if t.Bare {
		return Good, ""
	}
	between := x509.NewCertPool()
	for _, c := range chain[1:] {
		between.AddCert(c)
	}
	if _, err := x.Verify(x509.VerifyOptions{Roots: t.Roots, Intermediates: between, CurrentTime: now}); err != nil {
		return Bad, Unknown
	}
	if x.NotAfter.Sub(now) < 14*24*time.Hour && x.NotAfter.Sub(x.NotBefore) > 30*24*time.Hour {
		return Note, Soon
	}
	return Good, ""
}

// printable takes what a stranger has written for a short text.
func printable(l []string, other string) string {
	s := other
	if len(l) > 0 && l[0] != "" {
		s = l[0]
	}
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || r == 0xfffd {
			return -1
		}
		return r
	}, s)
	if r := []rune(s); len(r) > 100 {
		s = string(r[:100])
	}
	return s
}

func web(ctx context.Context, in In, c net.Conn, l *Link) {
	used := false
	one := func(context.Context, string, string) (net.Conn, error) {
		if used {
			return nil, errors.New("only one connection")
		}
		used = true
		return c, nil
	}
	scheme, plain := "http", 80
	if in.Speak == "webs" {
		scheme, plain = "https", 443
	}
	at := in.Host
	if a, err := netip.ParseAddr(at); err == nil && a.Is6() {
		at = "[" + at + "]"
	}
	if in.Port != plain {
		at += ":" + strconv.Itoa(in.Port)
	}
	t := &http.Transport{DialContext: one, DialTLSContext: one, DisableKeepAlives: true, DisableCompression: true, MaxResponseHeaderBytes: 64 << 10}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, scheme+"://"+at+"/", nil)
	if err != nil {
		l.State, l.Why = Bad, Other
		return
	}
	req.Header.Set("User-Agent", "NOVA connection test")
	res, err := t.RoundTrip(req)
	if err != nil {
		l.State, l.Why = Bad, Other
		if ctx.Err() != nil {
			l.Why = Quiet
		} else if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) {
			l.Why = Closed
		}
		return
	}
	defer res.Body.Close()
	l.Status, l.Speaks = res.StatusCode, "web"
	switch s := res.StatusCode; {
	case s == http.StatusUnauthorized:
		l.Why = SignIn
	case s >= 500:
		l.State, l.Why = Bad, Error
	case s >= 400:
		b, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
		if scheme == "http" && (strings.Contains(string(b), "HTTPS port") || strings.Contains(string(b), "HTTPS server")) {
			l.State, l.Why = Bad, Secured
			return
		}
		l.State, l.Why = Note, Error
	case s >= 300 && s != http.StatusNotModified:
		if u, err := url.Parse(res.Header.Get("Location")); err == nil && u.Hostname() != "" && !strings.EqualFold(u.Hostname(), in.Host) {
			l.Why, l.Leads = Redirected, printable(nil, u.Hostname())
		}
	}
}

// speak waits for a greeting, and asks the harmless question of services that
// wait for one.
func speak(in In, c net.Conn, l *Link) {
	switch in.Speak {
	case "postgres":
		// The question whether the server speaks encrypted: length 8, code 80877103.
		_, _ = c.Write([]byte{0, 0, 0, 8, 4, 210, 22, 47})
	case "redis":
		_, _ = c.Write([]byte("PING\r\n"))
	case "any":
		_ = c.SetReadDeadline(time.Now().Add(1200 * time.Millisecond))
	}
	b := make([]byte, 256)
	n, err := c.Read(b)
	s := string(b[:n])
	l.Speaks = greeting(s, in.Speak)
	switch {
	case n == 0 && errors.Is(err, io.EOF), n == 0 && errors.Is(err, syscall.ECONNRESET):
		l.State, l.Why = Bad, Closed
	case n == 0:
		if l.State, l.Why = Bad, Quiet; in.Speak == "any" || in.Speak == "tls" {
			l.State = Good // many services wait for the first word
		}
	case in.Speak == "any" || in.Speak == "tls":
	case l.Speaks != in.Speak:
		l.State, l.Why = Bad, Other
	case l.Speaks == "redis" && strings.HasPrefix(s, "-NOAUTH"):
		l.Why = SignIn
	case l.Speaks == "redis" && strings.HasPrefix(s, "-"), l.Speaks == "mysql" && len(s) > 4 && s[4] == 0xff:
		l.State, l.Why = Bad, Error // is there, but does not want this side
	case l.Speaks == "mail" && !strings.HasPrefix(s, "220"):
		l.State, l.Why = Bad, Error
	}
}

func greeting(s, asked string) string {
	switch {
	case s == "":
		return ""
	case strings.HasPrefix(s, "SSH-"):
		return "ssh"
	case strings.HasPrefix(s, "HTTP/"):
		return "web"
	case asked == "postgres" && len(s) == 1 && (s == "S" || s == "N"):
		return "postgres"
	case len(s) > 5 && s[3] == 0 && (s[4] == 10 || s[4] == 0xff):
		return "mysql"
	case asked == "redis" && (strings.HasPrefix(s, "+PONG") || strings.HasPrefix(s, "-")):
		return "redis"
	case len(s) > 3 && s[0] >= '2' && s[0] <= '5' && s[1] >= '0' && s[1] <= '9' && s[2] >= '0' && s[2] <= '9' && (s[3] == ' ' || s[3] == '-'):
		return "mail"
	}
	return "other"
}
