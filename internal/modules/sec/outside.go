package sec

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/sec/fw"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
)

// The look from outside (SEC-03) needs a place outside. NOVA has no checking
// point of its maker, and other servers are linked in a later stage. What works
// honestly today: the person runs a short command on another own computer or
// server and pastes what it says. Nothing about this server leaves it except
// its address, which the person carries over.

const (
	stateLook = "outside"
	lookLasts = 2 * time.Hour
)

// usual are the doors that robots try first.
var usual = []int{21, 22, 23, 25, 80, 110, 139, 143, 443, 445, 1433, 1521, 2049, 2222, 2375, 2376, 3000, 3306, 3389, 5000, 5432, 5601, 5900, 5984, 6379, 6443, 8000, 8080, 8081, 8443, 8888, 9000, 9090, 9092, 9200, 10250, 11211, 15672, 27017}

const (
	rangeUsual = "usual"
	rangeAll   = "all"
)

// trial is one look from outside, from the command to the result.
type trial struct {
	Mark      string   `json:"mark"`
	At        string   `json:"at"`
	Range     string   `json:"range"`
	Addresses []string `json:"addresses"`
	Ports     []int    `json:"ports"`
	Result    *Outside `json:"result,omitempty"`
}

// Outside is the result with its comparison.
type Outside struct {
	At    string `json:"at"`
	Range string `json:"range"`
	// Families that answered at least once. For another one the result says
	// nothing: that computer may have no such connection at all.
	Addresses []Seen  `json:"addresses"`
	Doors     []Found `json:"doors"`
}

type Seen struct {
	Address  string `json:"address"`
	Answered bool   `json:"answered"`
}

// Found is one door with what was expected and what was seen.
type Found struct {
	Address string     `json:"address"`
	Port    int        `json:"port"`
	Open    bool       `json:"open"`
	HTTP    int        `json:"http,omitempty"` // it answered like a website
	Program string     `json:"program"`
	Kind    ports.Kind `json:"kind"`
	// Expected is open, closed or unknown, by the rules of this server.
	Expected string `json:"expected"`
	// Verdict: fine, unexpected (open against the rules), danger (open as the
	// rules say, but nobody should reach it), stranger (something answers that
	// is not on this server), shielded (something in between closes it).
	Verdict string `json:"verdict"`
}

const (
	fine       = "fine"
	unexpected = "unexpected"
	danger     = "danger"
	stranger   = "stranger"
	shielded   = "shielded"
)

type beginIn struct {
	Range string `json:"range"`
	// Address replaces the addresses that the server knows, for example behind
	// a router.
	Address string `json:"address,omitempty"`
}

type Begun struct {
	Command   string   `json:"command"`
	Addresses []string `json:"addresses"`
	Ports     int      `json:"ports"`
	Until     string   `json:"until"`
}

type finishIn struct {
	Text string `json:"text"`
}

type OutsideState struct {
	Result *Outside `json:"result,omitempty"`
	// Addresses are the ones of this server in the internet.
	Addresses []string `json:"addresses"`
}

// outer are the addresses of the server in the internet, as far as it knows.
func (m *Module) outer(c *core.Ctx) ([]string, error) {
	f, err := m.recent(c, time.Minute)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, l := range f.Cards {
		if l.Inner() {
			continue
		}
		six := false
		for _, n := range l.Nets {
			a := n.Addr().Unmap()
			if fw.IsPrivate(a) || !a.IsGlobalUnicast() || six && !a.Is4() {
				continue // of the newer family a card has several, and one is enough
			}
			six = six || !a.Is4()
			out = append(out, a.String())
		}
	}
	if len(out) == 0 {
		if at, ok := core.Use[func(*core.Ctx) (string, int)](m.k, "ins.address"); ok {
			if a, _ := at(c); allowedTarget(a) {
				out = append(out, a)
			}
		}
	}
	return out[:min(len(out), 4)], nil
}

// allowedTarget is an address of the internet or a name. It becomes part of a
// command, so nothing else may pass.
func allowedTarget(s string) bool {
	if a, err := netip.ParseAddr(s); err == nil {
		return a.Zone() == "" && a.IsGlobalUnicast() && !fw.IsPrivate(a)
	}
	return len(s) <= 253 && hostName.MatchString(s) && !strings.HasSuffix(s, ".local")
}

// command asks each door once with curl, which every usual system has. It
// prints only the doors that answered, and at the end how many it has asked.
func command(t trial) string {
	hosts := make([]string, 0, len(t.Addresses))
	for _, a := range t.Addresses {
		if strings.Contains(a, ":") {
			a = "[" + a + "]"
		}
		hosts = append(hosts, a)
	}
	list, at, wait := "$(seq 1 65535)", 60, 2
	if t.Range == rangeUsual {
		l := make([]string, 0, len(t.Ports))
		for _, p := range t.Ports {
			l = append(l, strconv.Itoa(p))
		}
		list, at, wait = strings.Join(l, " "), 8, 3
	}
	return fmt.Sprintf(`sh <<'NOVA'
for a in %s; do for p in %s; do echo "$a $p"; done; done |
xargs -n 2 -P %d sh -c 'r=$(curl -gs -o /dev/null --noproxy "*" --connect-timeout %d -m 6 -w "%%{time_connect} %%{http_code}" "http://$0:$1/")
set -- "$0" "$1" $r; case "$3" in *[1-9]*) echo "nova %s $1 $2 open $4";; esac'
echo "nova %s end"
NOVA`, strings.Join(hosts, " "), list, at, wait, t.Mark, t.Mark)
}

var resultLine = regexp.MustCompile(`^nova ([0-9a-f]{16}) (?:end|(\S{1,255}) (\d{1,5}) open (\d{3}))$`)

func (m *Module) lastTrial(ctx context.Context) *trial {
	var t trial
	if json.Unmarshal([]byte(m.state(ctx, stateLook)), &t) != nil {
		return nil
	}
	return &t
}

func (m *Module) begin(c *core.Ctx, in beginIn) (out Begun, err error) {
	if in.Range != rangeUsual && in.Range != rangeAll {
		return out, fault.Invalid("range", "Choose the usual ports or all.")
	}
	t := trial{At: core.FormatTime(m.now()), Range: in.Range, Addresses: []string{}, Ports: []int{}}
	if in.Address != "" {
		if !allowedTarget(in.Address) {
			return out, fault.Invalid("address", "Enter the address of this server in the internet, like 203.0.113.7 or server.example.com.")
		}
		t.Addresses = append(t.Addresses, in.Address)
	} else if t.Addresses, err = m.outer(c); err != nil {
		return out, err
	}
	if len(t.Addresses) == 0 {
		return out, fault.New(409, "SEC-NO-ADDRESS", "This server does not know its address in the internet.", "Enter it yourself. Your provider shows it.").With("field", "address")
	}
	if in.Range == rangeUsual {
		t.Ports = slices.Clone(usual)
		f, err := m.recent(c, time.Minute)
		if err != nil {
			return out, err
		}
		for _, d := range f.Doors {
			if d.Proto == "tcp" && d.Listens && !d.Inside && len(t.Ports) < 200 {
				t.Ports = append(t.Ports, d.Port)
			}
		}
		slices.Sort(t.Ports)
		t.Ports = slices.Compact(t.Ports)
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	t.Mark = hex.EncodeToString(b)
	if old := m.lastTrial(c); old != nil {
		t.Result = old.Result // stays until there is a new one
	}
	j, err := json.Marshal(t)
	if err != nil {
		return out, err
	}
	if err := m.setState(c, stateLook, string(j)); err != nil {
		return out, err
	}
	n := len(t.Ports)
	if in.Range == rangeAll {
		n = 65535
	}
	return Begun{Command: command(t), Addresses: t.Addresses, Ports: n, Until: core.FormatTime(m.now().Add(lookLasts))}, nil
}

func (m *Module) finish(c *core.Ctx, in finishIn) (*Outside, error) {
	t := m.lastTrial(c)
	if t == nil || t.Mark == "" || m.now().Sub(core.ParseTime(t.At)) > lookLasts {
		return nil, fault.New(409, "SEC-LOOK-OVER", "This look has expired.", "Make a new command and run it again.")
	}
	if len(in.Text) > 1<<20 {
		return nil, fault.Invalid("text", "This is too much text. Paste only what the command has said.")
	}
	type at struct {
		address string
		port    int
	}
	open := map[at]int{}
	end, foreign := false, false
	for l := range strings.Lines(in.Text) {
		x := resultLine.FindStringSubmatch(strings.Join(strings.Fields(l), " "))
		if x == nil {
			continue
		}
		if x[1] != t.Mark {
			foreign = true
			continue
		}
		if x[2] == "" {
			end = true
			continue
		}
		a := strings.Trim(x[2], "[]")
		p, _ := strconv.Atoi(x[3])
		if !slices.Contains(t.Addresses, a) || p < 1 || p > 65535 || t.Range == rangeUsual && !slices.Contains(t.Ports, p) {
			continue
		}
		open[at{a, p}], _ = strconv.Atoi(x[4])
	}
	switch {
	case !end && foreign:
		return nil, fault.Invalid("text", "This result belongs to an older command. Run the present one.")
	case !end:
		return nil, fault.Invalid("text", "The last line is missing. Wait until the command has ended, and copy everything.")
	case len(open) == 0:
		// Nothing at all answered: that computer may have no connection.
		return nil, fault.Spec("SEC-03-E1").WithDetail("No door answered. Either nothing is open, or that computer does not reach this server.")
	}
	f, err := m.look(c)
	if err != nil {
		return nil, err
	}
	out := &Outside{At: core.FormatTime(m.now()), Range: t.Range, Addresses: []Seen{}, Doors: []Found{}}
	for _, a := range t.Addresses {
		answered := false
		for x := range open {
			answered = answered || x.address == a
		}
		out.Addresses = append(out.Addresses, Seen{a, answered})
		if !answered {
			continue
		}
		four := true // of a name, the older family is asked first by most
		if ip, err := netip.ParseAddr(a); err == nil {
			four = ip.Is4()
		}
		seen := map[int]bool{}
		for _, d := range f.Doors {
			if d.Proto != "tcp" || t.Range == rangeUsual && !slices.Contains(t.Ports, d.Port) {
				continue
			}
			http, is := open[at{a, d.Port}]
			seen[d.Port] = is
			want := d.Reach.V6
			if four {
				want = d.Reach.V4
			}
			if want == "" {
				want = "unknown" // the address lies in front of the server
				if d.Reach.Who == fw.Everyone {
					want = "open"
				} else if d.Reach.Who != fw.Unsure {
					want = "closed"
				}
			}
			if d.Inside || !d.Listens {
				want = "closed"
			}
			x := Found{Address: a, Port: d.Port, Open: is, HTTP: http, Program: d.Program, Kind: ports.KindOf(d.Program, d.Port), Expected: want, Verdict: fine}
			switch {
			case is && (!d.Listens || d.Inside):
				x.Verdict = stranger
			case is && want == "closed":
				x.Verdict = unexpected
			case is && dangerous(x.Kind):
				x.Verdict = danger
			case !is && want == "open":
				x.Verdict = shielded
			case !is:
				continue // closed as expected
			}
			out.Doors = append(out.Doors, x)
		}
		for x, http := range open {
			if x.address == a && !seen[x.port] {
				out.Doors = append(out.Doors, Found{Address: a, Port: x.port, Open: true, HTTP: http, Kind: ports.KindOf("", x.port), Expected: "closed", Verdict: stranger})
			}
		}
	}
	slices.SortFunc(out.Doors, func(a, b Found) int {
		if a.Port != b.Port {
			return a.Port - b.Port
		}
		return strings.Compare(a.Address, b.Address)
	})
	j, err := json.Marshal(trial{At: t.At, Range: t.Range, Addresses: t.Addresses, Ports: []int{}, Result: out}) // the mark counts once
	if err != nil {
		return nil, err
	}
	if err := m.setState(c, stateLook, string(j)); err != nil {
		return nil, err
	}
	told := map[int]bool{}
	for _, d := range out.Doors {
		if (d.Verdict == unexpected || d.Verdict == danger) && !told[d.Port] {
			told[d.Port] = true
			if m.meant("tcp", d.Port) {
				continue // it stays in the result, and wakes nobody
			}
			c.EmitFor("exposure.found", doorObject("tcp", d.Port), core.Data{"port": d.Port, "service": d.Kind.ID, "program": d.Program, "expected": d.Expected})
		}
	}
	return out, nil
}

func doorObject(proto string, port int) core.Object {
	n := fmt.Sprintf("%d/%s", port, proto)
	return core.Object{Kind: "port", ID: n, Name: n}
}

func (m *Module) registerOutside() {
	core.Handle(m.k, core.Action{Name: "security.outside.get", Feature: "SEC-03", Permission: "security.read"}, func(c *core.Ctx, _ empty) (OutsideState, error) {
		out := OutsideState{}
		if t := m.lastTrial(c); t != nil {
			out.Result = t.Result
		}
		var err error
		out.Addresses, err = m.outer(c)
		return out, err
	})
	core.Handle(m.k, core.Action{Name: "security.outside.begin", Feature: "SEC-03"}, m.begin)
	core.Handle(m.k, core.Action{Name: "security.outside.finish", Feature: "SEC-03"}, m.finish)
}
