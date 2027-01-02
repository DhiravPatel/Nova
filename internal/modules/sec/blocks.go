package sec

import (
	"cmp"
	"context"
	"encoding/json"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/sec/fw"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/modules/alr"
)

// Blocking attackers (SEC-06). Core counts failures by origin in memory and
// decides; the helper puts the origin into a table of the kernel with an end.

const (
	watchEvery  = 30 * time.Second
	window      = 10 * time.Minute
	longest     = 30 * 24 * time.Hour
	mostOrigins = 20000 // counted at the same time
	mostBlocks  = 50000

	serviceSSH  = "ssh"
	serviceNova = "nova"
	byHand      = "hand"

	// An attack: more failures in ten minutes, from at least so many networks.
	attackFailures = 200
	attackNetworks = 3
	// From so many origins single blocks do not help any more.
	manyOrigins = 100
	slowSeconds = 900

	stateGuard = "guard"
	stateMark  = "attempts"
)

// Watching says which doors are watched.
type Watching struct {
	SSH  bool `json:"ssh"`
	Nova bool `json:"nova"`
}

type count struct {
	at       []time.Time
	accounts int
}

type guard struct {
	mu       sync.Mutex
	watching Watching
	origins  map[string]map[netip.Prefix]*count // by service
	mark     secapi.AttemptsIn
	doormen  []secapi.Doorman
	usable   bool
	asked    bool // the helper has answered at least once
	trouble  string
	slow     time.Time // the whole service is limited until then
	attack   attack
	working  sync.Mutex // one change of the table at a time
}

type attack struct {
	failures, networks int
	since, seen        time.Time
}

func (g *guard) init() {
	g.watching = Watching{SSH: true, Nova: true}
	g.origins = map[string]map[netip.Prefix]*count{serviceSSH: {}, serviceNova: {}}
	g.doormen, g.usable = []secapi.Doorman{}, true
}

// origin is what is counted and blocked together: one address, or the /64 of
// the newer family, in which one machine has all addresses for itself.
func origin(a netip.Addr) (netip.Prefix, bool) {
	a = a.Unmap().WithZone("")
	if !a.IsValid() || !a.IsGlobalUnicast() || fw.IsPrivate(a) {
		return netip.Prefix{}, false
	}
	if a.Is4() {
		return netip.PrefixFrom(a, 32), true
	}
	p, err := a.Prefix(64)
	return p, err == nil
}

// add counts failures of one origin. The caller holds the lock.
func (g *guard) add(service string, n netip.Prefix, at []time.Time, accounts int, now time.Time) {
	m := g.origins[service]
	c := m[n]
	if c == nil {
		if len(m) >= mostOrigins {
			return
		}
		c = &count{}
		m[n] = c
	}
	for _, t := range at {
		if now.Sub(t) < window && !t.After(now.Add(time.Minute)) {
			c.at = append(c.at, t)
		}
	}
	// More than this many say nothing more.
	c.at = c.at[max(0, len(c.at)-200):]
	c.accounts = max(c.accounts, accounts)
}

type suspect struct {
	net                netip.Prefix
	service            string
	failures, accounts int
}

// judge forgets what is old, and gives the origins over the limit and the sum.
func (g *guard) judge(now time.Time, limit int) (out []suspect, failures, networks int) {
	for service, m := range g.origins {
		for n, c := range m {
			c.at = slices.DeleteFunc(c.at, func(t time.Time) bool { return now.Sub(t) >= window })
			if len(c.at) == 0 {
				delete(m, n)
				continue
			}
			failures += len(c.at)
			networks++
			if len(c.at) >= limit {
				out = append(out, suspect{n, service, len(c.at), c.accounts})
			}
		}
	}
	slices.SortFunc(out, func(a, b suspect) int { return cmp.Compare(b.failures, a.failures) })
	return out, failures, networks
}

func (m *Module) loadGuard(ctx context.Context) error {
	g := &m.guard
	g.mu.Lock()
	defer g.mu.Unlock()
	if s := m.state(ctx, stateGuard); s != "" {
		if err := json.Unmarshal([]byte(s), &g.watching); err != nil {
			return err
		}
	}
	if s := m.state(ctx, stateMark); s != "" {
		_ = json.Unmarshal([]byte(s), &g.mark) // otherwise the last minutes are read again
	}
	return nil
}

// refusedSignIn counts a failure of NOVA's own sign-in page.
func (m *Module) refusedSignIn(_ context.Context, e core.Event) {
	s, _ := e.Data["ip"].(string)
	a, err := netip.ParseAddr(s)
	if err != nil {
		return
	}
	m.mu.Lock()
	if m.refused[a.String()] > 0 || len(m.refused) < 5000 {
		m.refused[a.String()]++
	}
	m.mu.Unlock()
	n, ok := origin(a)
	if !ok {
		return
	}
	g := &m.guard
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.watching.Nova {
		now := m.now()
		g.add(serviceNova, n, []time.Time{now}, 1, now)
	}
}

// watch reads what has happened at the SSH server and blocks who is over the
// limit.
func (m *Module) watch(ctx context.Context) {
	g := &m.guard
	c, cancel := m.system(ctx, "security.blocks.watch", "SEC-06")
	defer cancel()
	g.mu.Lock()
	in := g.mark
	g.mu.Unlock()
	now := m.now()
	if in.Since.IsZero() || now.Sub(in.Since) > window {
		in.Since = now.Add(-window)
		if in.After != "" {
			in.After = "" // after a long pause only the last minutes count
		}
	}
	a, err := core.Call[secapi.Attempts](c, c.Helper(), secapi.OpAttempts, in)
	g.mu.Lock()
	if err != nil {
		g.trouble = fault.From(err).Message
		g.mu.Unlock()
		m.k.Log.Debug("the sign-in records were not read", "err", err)
	} else {
		g.trouble = ""
		if g.watching.SSH {
			for _, f := range a.Failures {
				if n, ok := origin(f.From); ok {
					g.add(serviceSSH, n, f.At, f.Accounts, now)
				}
			}
		}
		g.mark = secapi.AttemptsIn{After: a.Mark, Since: now}
		b, _ := json.Marshal(g.mark)
		g.mu.Unlock()
		if err := m.setState(c, stateMark, string(b)); err != nil {
			m.k.Log.Warn("the mark of the sign-in records was not kept", "err", err)
		}
		m.noteUses(c, a.Uses)
	}
	m.act(c, now)
}

// act compares the counts with the limit and changes the table.
func (m *Module) act(c *core.Ctx, now time.Time) {
	g := &m.guard
	g.mu.Lock()
	l, failures, networks := g.judge(now, m.k.Settings.Int(setAfter))
	doormen := len(g.doormen) > 0
	if failures > attackFailures && networks >= attackNetworks {
		if g.attack.since.IsZero() {
			g.attack.since = now
		}
		g.attack.failures, g.attack.networks, g.attack.seen = failures, networks, now
	} else {
		g.attack = attack{}
	}
	sshOrigins, sshFailures := 0, 0
	for _, x := range g.origins[serviceSSH] {
		sshOrigins++
		sshFailures += len(x.at)
	}
	slow := !doormen && sshOrigins >= manyOrigins && sshFailures > attackFailures && g.slow.Sub(now) < 2*watchEvery
	g.mu.Unlock()

	never, err := m.never(c)
	if err != nil {
		m.k.Log.Error("nobody is blocked, because the exceptions are not known", "err", err)
		return
	}
	var add []suspect
	for _, x := range l {
		if x.service == serviceSSH && doormen {
			continue // another doorman has the SSH server in its care already
		}
		if why := never.why(x.net); why != "" {
			m.spare(c, x, why)
			continue
		}
		add = append(add, x)
	}
	if err := m.block(c, add, never); err != nil {
		m.k.Log.Warn("attackers were not blocked", "err", err)
	}
	if slow {
		m.slowDown(c, now, never)
	}
}

// slowDown limits new connections to SSH for everybody who is not known.
func (m *Module) slowDown(c *core.Ctx, now time.Time, never exceptions) {
	f, err := m.recent(c, 5*time.Minute)
	if err != nil || len(f.SSH) == 0 {
		return
	}
	if _, err := m.table(c, secapi.Block{Slow: f.SSH[:min(len(f.SSH), 10)], For: slowSeconds, Never: never.nets(), Known: []netip.Prefix{}}); err != nil {
		m.k.Log.Warn("the limit for SSH was not set", "err", err)
		return
	}
	m.guard.mu.Lock()
	m.guard.slow = now.Add(slowSeconds * time.Second)
	m.guard.mu.Unlock()
	m.k.Log.Info("new connections to SSH are limited, because of an attack from many addresses")
}

// exception is a network that is never blocked, with its reason.
type exception struct {
	net netip.Prefix
	why string
}

type exceptions []exception

const (
	whyPerson = "person" // somebody signed in from there
	whySSH    = "ssh"    // somebody came in over SSH from there
	whyList   = "list"   // somebody has excepted it
)

func (l exceptions) why(n netip.Prefix) string {
	for _, x := range l {
		if x.net.Overlaps(n) {
			return x.why
		}
	}
	return ""
}

func (l exceptions) nets() []netip.Prefix {
	out := []netip.Prefix{}
	for _, x := range l {
		if len(out) < 1000 {
			out = append(out, x.net)
		}
	}
	return out
}

// never collects everybody who must not be blocked: the exceptions of people,
// and every address from which somebody came in during the last 30 days.
func (m *Module) never(ctx context.Context) (out exceptions, err error) {
	read := func(q, why string, args ...any) error {
		rows, err := m.k.DB().QueryContext(ctx, q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			if n, err := netip.ParsePrefix(s); err == nil {
				out = append(out, exception{n, why})
			} else if a, err := netip.ParseAddr(s); err == nil {
				if n, ok := origin(a); ok {
					out = append(out, exception{n, why})
				}
			}
		}
		return rows.Err()
	}
	if err := read(`SELECT net FROM sec_never`, whyList); err != nil {
		return nil, err
	}
	if p, ok := core.Use[people](m.k, "iam"); ok {
		for _, n := range p.NeverBlocked() {
			out = append(out, exception{n, whyList})
		}
		l, err := p.Known(ctx)
		if err != nil {
			return nil, err
		}
		for _, a := range l {
			if n, ok := origin(a); ok {
				out = append(out, exception{n, whyPerson})
			}
		}
	}
	return out, read(`SELECT DISTINCT origin FROM sec_use WHERE last > ? LIMIT 1000`, whySSH, core.FormatTime(m.now().AddDate(0, 0, -30)))
}

// spare notes that somebody known has failed often (SEC-06-E1).
func (m *Module) spare(c *core.Ctx, x suspect, why string) {
	_, err := m.k.Records.Exec(c, `INSERT INTO sec_spared VALUES (?,?,?,?,?,?) ON CONFLICT DO UPDATE SET
		service = excluded.service, at = excluded.at, failures = excluded.failures, accounts = excluded.accounts, why = excluded.why`,
		x.net.String(), x.service, core.FormatTime(m.now()), x.failures, x.accounts, why)
	if err != nil {
		m.k.Log.Warn("a spared network was not noted", "err", err)
	}
}

// table changes the table of the kernel. If it is missing, for example after a
// start of the server, everything is set again.
func (m *Module) table(c *core.Ctx, in secapi.Block) (secapi.Blocks, error) {
	out, err := core.Call[secapi.Blocks](c, c.Helper(), secapi.OpBlock, in)
	if err != nil {
		return out, err
	}
	if !out.Present && out.Usable && !in.Whole {
		l, err := m.active(c)
		if err != nil {
			return out, err
		}
		if len(l) > 0 {
			if out, err = core.Call[secapi.Blocks](c, c.Helper(), secapi.OpBlock, secapi.Block{Whole: true, Add: l, Never: in.Never, Slow: in.Slow, For: in.For, Known: in.Known}); err != nil {
				return out, err
			}
		}
	}
	g := &m.guard
	g.mu.Lock()
	defer g.mu.Unlock()
	g.usable, g.asked, g.doormen = out.Usable, true, append([]secapi.Doorman{}, out.Doormen...)
	return out, nil
}

func (m *Module) active(ctx context.Context) ([]secapi.Blocked, error) {
	now := m.now()
	rows, err := m.k.DB().QueryContext(ctx, `SELECT net, until FROM sec_block WHERE until > ? ORDER BY until DESC LIMIT ?`, core.FormatTime(now), mostBlocks)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []secapi.Blocked{}
	for rows.Next() {
		var n, until string
		if err := rows.Scan(&n, &until); err != nil {
			return nil, err
		}
		p, err := netip.ParsePrefix(n)
		// A clock that was set back must not turn an hour into years.
		s := int(min(core.ParseTime(until).Sub(now), longest) / time.Second)
		if err == nil && s > 0 {
			out = append(out, secapi.Blocked{Net: p, Seconds: s})
		}
	}
	return out, rows.Err()
}

// length doubles for everybody who comes back within 30 days.
func length(first time.Duration, times int) time.Duration {
	d := first
	for i := 1; i < times && d < longest; i++ {
		d *= 2
	}
	return min(d, longest)
}

// block puts origins into the table. It also runs with an empty list, to look
// whether the table is still there.
func (m *Module) block(c *core.Ctx, l []suspect, never exceptions) error {
	g := &m.guard
	g.working.Lock()
	defer g.working.Unlock()
	now := m.now()
	first := time.Duration(m.k.Settings.Int(setLength)) * time.Minute
	in := secapi.Block{Add: []secapi.Blocked{}, Release: []netip.Prefix{}, Never: never.nets()}
	times := map[netip.Prefix]int{}
	var fresh []suspect
	for _, x := range l {
		if len(in.Add) == 1000 {
			break // the others follow with the next look
		}
		var until string
		n := 0
		_ = m.k.DB().QueryRowContext(c, `SELECT until, times FROM sec_block WHERE net = ?`, x.net.String()).Scan(&until, &n)
		if until != "" && core.ParseTime(until).After(now) {
			continue // failures from just before the block
		}
		times[x.net] = n + 1
		fresh = append(fresh, x)
		in.Add = append(in.Add, secapi.Blocked{Net: x.net, Seconds: int(length(first, n+1) / time.Second)})
	}
	out, err := m.table(c, in)
	if err != nil || !out.Usable {
		return err
	}
	for _, x := range fresh {
		if slices.ContainsFunc(out.Left, func(p netip.Prefix) bool { return p.Overlaps(x.net) }) {
			m.spare(c, x, whySSH) // the helper knows an open connection from there
			continue
		}
		until := now.Add(length(first, times[x.net]))
		if err := m.noteBlock(c, x, until, times[x.net], "", ""); err != nil {
			return err
		}
		g.mu.Lock()
		delete(g.origins[x.service], x.net)
		g.mu.Unlock()
		c.EmitFor("attacker.blocked", netObject(x.net), core.Data{"origin": shortNet(x.net), "service": x.service, "until": core.FormatTime(until), "failures": x.failures})
	}
	return nil
}

func (m *Module) noteBlock(ctx context.Context, x suspect, until time.Time, times int, by, reason string) error {
	_, err := m.k.Records.Exec(ctx, `INSERT INTO sec_block VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET service = excluded.service, at = excluded.at, until = excluded.until,
		times = excluded.times, by_name = excluded.by_name, reason = excluded.reason, failures = excluded.failures, accounts = excluded.accounts`,
		x.net.String(), x.service, core.FormatTime(m.now()), core.FormatTime(until), times, by, reason, x.failures, x.accounts)
	return err
}

// shortNet leaves out the length of a single address.
func shortNet(n netip.Prefix) string {
	if n.IsSingleIP() {
		return n.Addr().String()
	}
	return n.String()
}

func netObject(n netip.Prefix) core.Object {
	return core.Object{Kind: "network", ID: n.String(), Name: shortNet(n)}
}

// Block is one line of the list.
type Block struct {
	Net      string `json:"net"`
	Service  string `json:"service"` // ssh, nova or hand
	At       string `json:"at"`
	Until    string `json:"until"`
	Times    int    `json:"times"`
	By       string `json:"by,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Failures int    `json:"failures"`
	Accounts int    `json:"accounts"`
}

type Spared struct {
	Net      string `json:"net"`
	Service  string `json:"service"`
	At       string `json:"at"`
	Failures int    `json:"failures"`
	Accounts int    `json:"accounts"`
	Why      string `json:"why"`
}

type Never struct {
	Net  string `json:"net"`
	Note string `json:"note"`
	By   string `json:"by,omitempty"`
	At   string `json:"at,omitempty"`
	// Fixed comes from the settings of the sign-in and is changed there.
	Fixed bool `json:"fixed"`
}

type Blocks struct {
	Blocks []Block `json:"blocks"`
	// Total may be more than the list shows.
	Total    int              `json:"total"`
	Spared   []Spared         `json:"spared"`
	Never    []Never          `json:"never"`
	Watching Watching         `json:"watching"`
	After    int              `json:"after"`
	Minutes  int              `json:"minutes"` // length of the first block
	Doormen  []secapi.Doorman `json:"doormen"`
	Usable   bool             `json:"usable"`
	// Trouble says why the sign-in records could not be read.
	Trouble  string `json:"trouble,omitempty"`
	Slow     string `json:"slow,omitempty"` // SSH is limited for strangers until then
	Failures int    `json:"failures"`       // in the last ten minutes
	Networks int    `json:"networks"`
	Mine     string `json:"mine,omitempty"`
}

type blocksIn struct {
	Search string `json:"search,omitempty"`
}

type blockIn struct {
	Net     string `json:"net"`
	Minutes int    `json:"minutes"`
	Reason  string `json:"reason"`
}

func (i blockIn) Object() core.Object { return core.Object{Kind: "network", ID: i.Net, Name: i.Net} }

type netIn struct {
	Net string `json:"net"`
}

func (i netIn) Object() core.Object { return core.Object{Kind: "network", ID: i.Net, Name: i.Net} }

type neverIn struct {
	Net  string `json:"net"`
	Note string `json:"note"`
	On   bool   `json:"on"`
}

func (i neverIn) Object() core.Object { return core.Object{Kind: "network", ID: i.Net, Name: i.Net} }

// oneOrigin reads an address, or the /64 that the list shows.
func oneOrigin(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	a, err := netip.ParseAddr(s)
	if err != nil {
		p, err := netip.ParsePrefix(s)
		if err != nil || p.Addr().Is4() && p.Bits() != 32 || p.Addr().Is6() && p.Bits() != 64 && p.Bits() != 128 {
			return p, fault.Invalid("net", "Enter one address, like 203.0.113.7.")
		}
		a = p.Addr()
	}
	n, ok := origin(a)
	if !ok {
		return n, fault.Invalid("net", "Private addresses are never blocked. Enter an address of the internet.")
	}
	return n, nil
}

func noteText(field, s string) error {
	if len([]rune(s)) > 200 || strings.ContainsFunc(s, func(r rune) bool { return r < ' ' }) {
		return fault.Invalid(field, "Write at most 200 characters in one line.")
	}
	return nil
}

func (m *Module) blocks(c *core.Ctx, in blocksIn) (Blocks, error) {
	g := &m.guard
	g.mu.Lock()
	out := Blocks{Blocks: []Block{}, Spared: []Spared{}, Never: []Never{}, Watching: g.watching, After: m.k.Settings.Int(setAfter), Minutes: m.k.Settings.Int(setLength),
		Doormen: slices.Clone(g.doormen), Usable: g.usable, Trouble: g.trouble}
	if g.slow.After(m.now()) {
		out.Slow = core.FormatTime(g.slow)
	}
	_, out.Failures, out.Networks = g.judge(m.now(), 1)
	asked := g.asked
	g.mu.Unlock()
	if !asked {
		// Nothing is known yet about other tools that do the same.
		never, err := m.never(c)
		if err != nil {
			return out, err
		}
		b, err := m.table(c, secapi.Block{Never: never.nets()})
		if err != nil {
			return out, err
		}
		out.Usable, out.Doormen = b.Usable, append([]secapi.Doorman{}, b.Doormen...)
	}
	if l := mine(c); len(l) > 0 {
		out.Mine = l[0].String()
	}
	now := core.FormatTime(m.now())
	if err := m.k.DB().QueryRowContext(c, `SELECT count(*) FROM sec_block WHERE until > ? AND instr(net, ?) > 0`, now, in.Search).Scan(&out.Total); err != nil {
		return out, err
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT net, service, at, until, times, by_name, reason, failures, accounts FROM sec_block WHERE until > ? AND instr(net, ?) > 0 ORDER BY at DESC, net LIMIT 500`, now, in.Search)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var b Block
		if err := rows.Scan(&b.Net, &b.Service, &b.At, &b.Until, &b.Times, &b.By, &b.Reason, &b.Failures, &b.Accounts); err != nil {
			return out, err
		}
		out.Blocks = append(out.Blocks, b)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	spared, err := m.k.DB().QueryContext(c, `SELECT net, service, at, failures, accounts, why FROM sec_spared WHERE at > ? ORDER BY at DESC LIMIT 50`, core.FormatTime(m.now().AddDate(0, 0, -7)))
	if err != nil {
		return out, err
	}
	defer spared.Close()
	for spared.Next() {
		var s Spared
		if err := spared.Scan(&s.Net, &s.Service, &s.At, &s.Failures, &s.Accounts, &s.Why); err != nil {
			return out, err
		}
		out.Spared = append(out.Spared, s)
	}
	if err := spared.Err(); err != nil {
		return out, err
	}
	never, err := m.k.DB().QueryContext(c, `SELECT net, note, at, by_name FROM sec_never ORDER BY at DESC`)
	if err != nil {
		return out, err
	}
	defer never.Close()
	for never.Next() {
		var n Never
		if err := never.Scan(&n.Net, &n.Note, &n.At, &n.By); err != nil {
			return out, err
		}
		out.Never = append(out.Never, n)
	}
	if p, ok := core.Use[people](m.k, "iam"); ok {
		for _, n := range p.NeverBlocked() {
			out.Never = append(out.Never, Never{Net: n.String(), Fixed: true})
		}
	}
	return out, never.Err()
}

func (m *Module) addBlock(c *core.Ctx, in blockIn) (Block, error) {
	n, err := oneOrigin(in.Net)
	if err != nil {
		return Block{}, err
	}
	if in.Minutes < 10 || in.Minutes > int(longest/time.Minute) {
		return Block{}, fault.Invalid("minutes", "Choose a time from 10 minutes to 30 days.")
	}
	if err := noteText("reason", in.Reason); err != nil {
		return Block{}, err
	}
	for _, a := range mine(c) {
		if n.Contains(a) {
			return Block{}, fault.Spec("SEC-06-E1").WithDetail("You use NOVA from this address at the moment.")
		}
	}
	never, err := m.never(c)
	if err != nil {
		return Block{}, err
	}
	if why := never.why(n); why != "" {
		return Block{}, fault.Spec("SEC-06-E1").With("why", why)
	}
	m.guard.working.Lock()
	defer m.guard.working.Unlock()
	b, err := m.table(c, secapi.Block{Add: []secapi.Blocked{{Net: n, Seconds: in.Minutes * 60}}, Never: never.nets()})
	if err != nil {
		return Block{}, err
	}
	if !b.Usable {
		return Block{}, fault.New(409, "SEC-NO-NFT", "This server has no program to write firewall rules.", "Install the package nftables.")
	}
	if len(b.Left) > 0 {
		return Block{}, fault.Spec("SEC-06-E1").With("why", whySSH)
	}
	until := m.now().Add(time.Duration(in.Minutes) * time.Minute)
	_, name := personOf(c)
	x := suspect{net: n, service: byHand}
	if err := m.noteBlock(context.WithoutCancel(c), x, until, 1, name, strings.TrimSpace(in.Reason)); err != nil {
		return Block{}, err
	}
	c.Note("until", core.FormatTime(until))
	c.EmitFor("attacker.blocked", netObject(n), core.Data{"origin": shortNet(n), "service": byHand, "until": core.FormatTime(until)})
	return Block{Net: n.String(), Service: byHand, At: core.Now(), Until: core.FormatTime(until), Times: 1, By: name, Reason: strings.TrimSpace(in.Reason)}, nil
}

func (m *Module) release(c *core.Ctx, n netip.Prefix) error {
	m.guard.working.Lock()
	defer m.guard.working.Unlock()
	if _, err := m.table(c, secapi.Block{Release: []netip.Prefix{n}, Never: []netip.Prefix{}}); err != nil {
		return err
	}
	r, err := m.k.Records.Exec(context.WithoutCancel(c), `DELETE FROM sec_block WHERE net = ? AND until > ?`, n.String(), core.FormatTime(m.now()))
	if err != nil {
		return err
	}
	if k, _ := r.RowsAffected(); k == 0 {
		return fault.NotFound()
	}
	g := &m.guard
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, l := range g.origins {
		delete(l, n)
	}
	return nil
}

func (m *Module) registerBlocks() {
	core.Handle(m.k, core.Action{Name: "security.blocks.list", Feature: "SEC-06", Permission: "security.read", Risk: core.View}, m.blocks)
	core.Handle(m.k, core.Action{Name: "security.blocks.add", Feature: "SEC-06"}, m.addBlock)
	core.Handle(m.k, core.Action{Name: "security.blocks.release", Feature: "SEC-06"}, func(c *core.Ctx, in netIn) (empty, error) {
		n, err := oneOrigin(in.Net)
		if err != nil {
			return empty{}, err
		}
		return empty{}, m.release(c, n)
	})
	core.Handle(m.k, core.Action{Name: "security.blocks.never", Feature: "SEC-06"}, func(c *core.Ctx, in neverIn) (empty, error) {
		n, err := netip.ParsePrefix(strings.TrimSpace(in.Net))
		if err != nil {
			a, err := netip.ParseAddr(strings.TrimSpace(in.Net))
			if err != nil || a.Zone() != "" {
				return empty{}, fault.Invalid("net", "Enter an address or a network, like 203.0.113.0/24.")
			}
			n = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
		}
		n = n.Masked()
		if n.Addr().Is4In6() || n.Addr().Is4() && n.Bits() < 16 || n.Addr().Is6() && n.Bits() < 32 {
			return empty{}, fault.Invalid("net", "This would except a large part of the internet. Enter a smaller network, like 203.0.113.0/24.")
		}
		if err := noteText("note", in.Note); err != nil {
			return empty{}, err
		}
		c.Note("on", in.On)
		if !in.On {
			r, err := m.k.Records.Exec(c, `DELETE FROM sec_never WHERE net = ?`, n.String())
			if err != nil {
				return empty{}, err
			}
			if k, _ := r.RowsAffected(); k == 0 {
				return empty{}, fault.NotFound()
			}
			return empty{}, nil
		}
		var k int
		if err := m.k.DB().QueryRowContext(c, `SELECT count(*) FROM sec_never`).Scan(&k); err != nil {
			return empty{}, err
		}
		if k >= 500 {
			return empty{}, fault.Invalid("net", "There are too many exceptions. Remove old ones first.")
		}
		_, name := personOf(c)
		if _, err := m.k.Records.Exec(c, `INSERT INTO sec_never VALUES (?,?,?,?) ON CONFLICT DO UPDATE SET note = excluded.note`, n.String(), strings.TrimSpace(in.Note), core.FormatTime(m.now()), name); err != nil {
			return empty{}, err
		}
		// Who is excepted now is released at once.
		l, err := m.active(c)
		if err != nil {
			return empty{}, err
		}
		for _, b := range l {
			if n.Overlaps(b.Net) {
				if err := m.release(c, b.Net); err != nil {
					return empty{}, err
				}
			}
		}
		return empty{}, nil
	})
	core.Handle(m.k, core.Action{Name: "security.blocks.watch", Feature: "SEC-06"}, func(c *core.Ctx, in Watching) (Watching, error) {
		b, err := json.Marshal(in)
		if err != nil {
			return in, err
		}
		if err := m.setState(c, stateGuard, string(b)); err != nil {
			return in, err
		}
		c.Note("ssh", in.SSH)
		c.Note("nova", in.Nova)
		g := &m.guard
		g.mu.Lock()
		defer g.mu.Unlock()
		g.watching = in
		if !in.SSH {
			clear(g.origins[serviceSSH])
		}
		if !in.Nova {
			clear(g.origins[serviceNova])
		}
		return in, nil
	})
}

const (
	ruleDoor   = "door-open-to-the-internet"
	ruleAttack = "sustained-attack-on-the-sign-in"
)

// underAttack answers the alerts from memory.
func (m *Module) underAttack(context.Context) ([]alr.Condition, error) {
	g := &m.guard
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.attack.since.IsZero() {
		return []alr.Condition{}, nil
	}
	return []alr.Condition{{Rule: ruleAttack, Object: core.Object{Kind: "sign-in", ID: "sign-in", Name: "Sign-in"}, Value: float64(g.attack.failures), Since: g.attack.since,
		Detail: "There were " + itoa(g.attack.failures) + " failed sign-ins from " + itoa(g.attack.networks) + " addresses within ten minutes."}}, nil
}
