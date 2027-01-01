package broker

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/broker/looker"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
)

// Networks of containers (CTR-20).

type networkRow struct {
	ID, Name, Driver, Created string
	Internal                  bool
	Labels                    map[string]string
	IPAM                      struct {
		Config []struct{ Subnet string }
	}
}

// The engine's own networks.
var builtIn = []string{"bridge", "host", "none", "podman"}

func (e *engine) networkRows(ctx context.Context) ([]networkRow, error) {
	var l []networkRow
	return l, e.plainly(e.read(ctx, "/networks", nil, &l))
}

func (n networkRow) release() *api.Release {
	if a := n.Labels[api.LabelApp]; a != "" && n.Name == ownThings+a {
		return &api.Release{App: a}
	}
	return nil
}

func (b *broker) networksList(c *ops.Call, in api.ImagesIn) ([]api.Net, error) {
	out := []api.Net{}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	rows, err := e.networkRows(c)
	if err != nil {
		return out, err
	}
	crew, err := e.crew(c, false)
	if err != nil {
		return out, err
	}
	full := map[string]body{}
	for _, m := range crew {
		if x, _, err := e.one(c, m.ID); err == nil {
			full[m.ID] = x
		}
	}
	if err := c.Err(); err != nil {
		return out, err
	}
	for _, n := range rows {
		x := api.Net{ID: n.ID, Name: n.Name, Driver: n.Driver, Internal: n.Internal, Ranges: []string{}, Project: n.Labels[composeProject], Owner: n.Labels[api.LabelProject],
			Common: n.Name == "bridge" || n.Name == "podman", Server: n.Driver == "host", Release: n.release(), At: moment(n.Created), Members: []api.Member{}}
		for _, r := range n.IPAM.Config {
			x.Ranges = append(x.Ranges, r.Subnet)
		}
		for _, m := range crew {
			at, in2 := m.NetworkSettings.Networks[n.Name]
			if !in2 && (m.HostConfig.NetworkMode != n.Name || n.Driver != "host") {
				continue
			}
			y := api.Member{User: m.user(in.Engine), Address: cmp.Or(at.IPAddress, at.GlobalIPv6Address), Aliases: []string{}, Ports: []int{}, Release: m.release()}
			b := full[m.ID]
			if !x.Common && !x.Server {
				y.Aliases = append(y.Aliases, y.Name)
				for _, a := range b.NetworkSettings.Networks[n.Name].Aliases {
					if !slices.Contains(y.Aliases, a) && !strings.HasPrefix(m.ID, a) {
						y.Aliases = append(y.Aliases, a)
					}
				}
			}
			for p := range b.Config.ExposedPorts {
				if s, proto, _ := strings.Cut(p, "/"); proto != "udp" {
					if n, _ := strconv.Atoi(s); n > 0 {
						y.Ports = append(y.Ports, n)
					}
				}
			}
			slices.Sort(y.Ports)
			x.Members = append(x.Members, y)
		}
		out = append(out, x)
	}
	slices.SortFunc(out, func(a, b api.Net) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

var networkRule = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,62}$`)

var privateRanges = []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("172.16.0.0/12"), netip.MustParsePrefix("192.168.0.0/16"), netip.MustParsePrefix("fc00::/7")}

// checkRange accepts private addresses that nobody uses yet. Anything else
// would take a way away from the server.
func checkRange(s string, rows []networkRow, used []api.UsedRange) (netip.Prefix, error) {
	bad := func(m string) (netip.Prefix, error) { return netip.Prefix{}, fault.Invalid("range", m) }
	p, err := netip.ParsePrefix(s)
	if err != nil || p != p.Masked() {
		return bad("Write a range such as 172.30.0.0/24.")
	}
	if !slices.ContainsFunc(privateRanges, func(r netip.Prefix) bool { return r.Overlaps(p) && r.Bits() <= p.Bits() }) {
		return bad("Use a private range, such as 172.30.0.0/24.")
	}
	if p.Addr().Is4() && (p.Bits() > 29 || p.Bits() < 12) || p.Addr().Is6() && (p.Bits() > 120 || p.Bits() < 48) {
		return bad("Choose a range between /12 and /29.")
	}
	taken := func(by string) error {
		f := fault.Spec("CTR-20-E1").With("range", s).With("by", by)
		f.Message = "This address range is already used by “" + by + "”."
		f.Next = "Leave the field empty, so that the engine chooses a free range."
		return f
	}
	for _, n := range rows {
		for _, r := range n.IPAM.Config {
			if q, err := netip.ParsePrefix(r.Subnet); err == nil && q.Overlaps(p) {
				return p, taken(n.Name)
			}
		}
	}
	for _, u := range used {
		if q, err := netip.ParsePrefix(u.Range); err == nil && q.Bits() > 0 && q.Masked().Overlaps(p) {
			return p, taken(u.By)
		}
	}
	return p, nil
}

// ownRanges are addresses that the broker sees by itself.
func ownRanges() []api.UsedRange {
	var out []api.UsedRange
	l, _ := net.Interfaces()
	for _, i := range l {
		if strings.HasPrefix(i.Name, "br-") || strings.HasPrefix(i.Name, "docker") || strings.HasPrefix(i.Name, "veth") || i.Flags&net.FlagLoopback != 0 {
			continue // of the engine, which was asked
		}
		a, _ := i.Addrs()
		for _, x := range a {
			out = append(out, api.UsedRange{Range: x.String(), By: i.Name})
		}
	}
	return out
}

func (b *broker) networkMake(c *ops.Call, in api.NetMakeIn) (out api.NetRef, err error) {
	if !networkRule.MatchString(in.Name) || slices.Contains(builtIn, in.Name) || in.Name == "default" || in.Name == "container" {
		return out, fault.Invalid("name", "Use letters, digits, dots, dashes and underscores, beginning with a letter or a digit.")
	}
	if strings.HasPrefix(in.Name, ownThings) {
		return out, fault.Invalid("name", "Names that begin with “nova-” belong to NOVA.")
	}
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return out, err
	}
	done, err := b.turns.take(c, "network:"+in.Engine) // names are not unique for the engine
	if err != nil {
		return out, err
	}
	defer done()
	rows, err := e.networkRows(c)
	if err != nil {
		return out, err
	}
	if slices.ContainsFunc(rows, func(n networkRow) bool { return n.Name == in.Name }) {
		return out, fault.New(409, "CTR-NETWORK-TAKEN", "A network of this name exists already.", "Choose another name.").With("name", in.Name)
	}
	top := obj{"Name": in.Name, "Driver": "bridge", "Internal": in.Internal, "Labels": map[string]string{}}
	if in.Project != "" {
		top["Labels"] = map[string]string{api.LabelProject: in.Project}
	}
	if in.Range != "" {
		p, err := checkRange(in.Range, rows, append(ownRanges(), in.Used...))
		if err != nil {
			return out, err
		}
		top["IPAM"] = obj{"Driver": "default", "Config": []obj{{"Subnet": p.String()}}}
		if p.Addr().Is6() {
			top["EnableIPv6"] = true
		}
	}
	id, err := e.createNetwork(c, top)
	return api.NetRef{Engine: in.Engine, ID: id, Name: in.Name}, err
}

func (e *engine) createNetwork(ctx context.Context, top obj) (string, error) {
	body, _ := json.Marshal(top)
	var made struct{ ID string }
	err := e.ask(ctx, http.MethodPost, "/networks/create", nil, body, &made)
	var r *refusal
	if errors.As(err, &r) {
		switch {
		case strings.Contains(r.message, "address pools"):
			return "", fault.New(507, "CTR-NETWORKS-FULL", "The container engine has no address left for another network.", "Remove networks that are not used, or give the engine more addresses in its settings.").WithDetail(short(r.message))
		case strings.Contains(strings.ToLower(r.message), "overlaps"):
			f := fault.Spec("CTR-20-E1").WithDetail(short(r.message))
			f.Next = "Leave the field empty, so that the engine chooses a free range."
			return "", f
		}
	}
	return made.ID, e.plainly(err)
}

// network reads one that a person has chosen by its name.
func (e *engine) network(ctx context.Context, r api.NetRef) (n networkRow, err error) {
	if !identity.MatchString(r.ID) {
		return n, fault.Invalid("id", "This is not the identity of a network.")
	}
	if err = e.read(ctx, "/networks/"+r.ID, nil, &n); absent(err) {
		return n, fault.New(404, "CTR-NETWORK-ABSENT", "This network does not exist any more.", "Look at the list again.")
	} else if err != nil {
		return n, e.plainly(err)
	}
	if n.Name != r.Name {
		return n, fault.New(409, "CTR-RENAMED", "This network has another name now.", "Look at the list again.")
	}
	if slices.Contains(builtIn, n.Name) {
		return n, fault.New(409, "CTR-NETWORK-OWN", "This network belongs to the container engine itself.", "Use a network of your own.")
	}
	if rel := n.release(); rel != nil {
		return n, fault.New(409, "CTR-NETWORK-RELEASE", "This network belongs to an application of the Deployment Center.", "It is made and removed together with the application.").With("app", rel.App)
	}
	return n, nil
}

func (b *broker) networkDrop(c *ops.Call, in api.NetRef) (out nothing, err error) {
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return out, err
	}
	n, err := e.network(c, in)
	if err != nil {
		return out, err
	}
	return out, e.dropNetwork(c, in.Engine, n)
}

func (e *engine) dropNetwork(c context.Context, kind string, n networkRow) error {
	crew, err := e.crew(c, false)
	if err != nil {
		return err
	}
	users := []api.User{}
	for _, m := range crew {
		if _, ok := m.NetworkSettings.Networks[n.Name]; ok || m.HostConfig.NetworkMode == n.Name {
			users = append(users, m.user(kind))
		}
	}
	used := func() *fault.Fault {
		f := fault.Spec("CTR-20-E2").With("users", users)
		f.Message = "Containers are still connected with this network."
		if len(users) == 1 {
			f.Message = "The container “" + users[0].Name + "” is still connected with this network."
		}
		f.Next = "Disconnect or remove them first."
		return f
	}
	if len(users) > 0 { // stopped ones too: they would not start any more
		return used()
	}
	err = e.drop(c, "/networks/"+n.ID, nil)
	var r *refusal
	if errors.As(err, &r) && (r.status == http.StatusConflict || r.status == http.StatusForbidden) {
		return used().WithDetail(short(r.message))
	}
	if absent(err) {
		return nil
	}
	return e.plainly(err)
}

func (b *broker) networkJoin(c *ops.Call, in api.JoinIn) (out nothing, err error) {
	if in.Container.Engine != in.Engine {
		return out, fault.Invalid("container", "The container and the network belong to different engines.")
	}
	for _, a := range in.Aliases {
		if !networkRule.MatchString(a) {
			return out, fault.Invalid("aliases", "A name has letters, digits, dots and dashes.")
		}
	}
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return out, err
	}
	n, err := e.network(c, in.NetRef)
	if err != nil {
		return out, err
	}
	x, raw, err := e.changeable(c, in.Container)
	if err != nil {
		return out, err
	}
	if m := raw2mode(raw); m == "host" || m == "none" || strings.HasPrefix(m, "container:") {
		return out, fault.New(409, "CTR-NETWORK-MODE", "This container has no networks of its own.", "Change its settings first, so that it uses a network.").With("mode", m)
	}
	_, member := x.NetworkSettings.Networks[n.Name]
	if in.Leave {
		if !member {
			return out, nil
		}
		raw, _ := json.Marshal(obj{"Container": x.ID})
		return out, e.plainly(e.ask(c, http.MethodPost, "/networks/"+n.ID+"/disconnect", nil, raw, nil))
	}
	if member {
		return out, nil
	}
	// The guard judges the container as it will be: with one network more.
	top := obj{"HostConfig": obj{"NetworkMode": n.Name}, "NetworkingConfig": obj{"EndpointsConfig": obj{n.Name: obj{}}}}
	judged, _ := json.Marshal(top)
	l := slices.DeleteFunc(e.scene(c, in.Rules).wanted(judged, nil, ownerOf(x.Config.Labels), nil), func(f guard.Finding) bool {
		return f.Rule != guard.ForeignNetwork && f.Rule != guard.HostNetwork && f.Rule != guard.Unknown
	})
	if err := decide(l, in.Who); err != nil {
		return out, err
	}
	end := obj{}
	if len(in.Aliases) > 0 {
		end["Aliases"] = in.Aliases
	}
	body, _ := json.Marshal(obj{"Container": x.ID, "EndpointConfig": end})
	err = e.ask(c, http.MethodPost, "/networks/"+n.ID+"/connect", nil, body, nil)
	return out, e.plainly(err)
}

func raw2mode(raw json.RawMessage) string {
	var x struct{ HostConfig struct{ NetworkMode string } }
	_ = json.Unmarshal(raw, &x)
	return x.HostConfig.NetworkMode
}

// networkTest goes the way from one container to another one, from inside the
// network of the first (CTR-20-T02). Nothing is installed in it: NOVA's tool
// runs beside it and sees only its network.
func (b *broker) networkTest(c *ops.Call, in api.NetTestIn) (out api.NetTestOut, err error) {
	out.Steps, out.Common = []looker.Step{}, []string{}
	if in.Port < 1 || in.Port > 65535 {
		return out, fault.Invalid("port", "Enter a port from 1 to 65535.")
	}
	if in.From.Engine != in.To.Engine {
		return out, fault.Invalid("to", "The two containers belong to different engines.")
	}
	e, err := b.writable(c, in.From.Engine)
	if err != nil {
		return out, err
	}
	from, rawFrom, err := e.same(c, in.From)
	if err != nil {
		return out, err
	}
	to, rawTo, err := e.same(c, in.To)
	if err != nil {
		return out, err
	}
	if from.State.Status != "running" {
		return out, fault.New(409, "CTR-NOT-RUNNING", "“"+from.Name+"” is not running, so nothing can be tried from there.", "Start it first.").With("container", from.Name)
	}
	hosts := []string{to.Name}
	for n, x := range from.NetworkSettings.Networks {
		if y, ok := to.NetworkSettings.Networks[n]; ok {
			out.Common = append(out.Common, n)
			hosts = append(hosts, y.IPAddress, y.GlobalIPv6Address)
			hosts = append(hosts, y.Aliases...)
		}
		_ = x
	}
	slices.Sort(out.Common)
	out.NoNames = !slices.ContainsFunc(out.Common, func(n string) bool { return !slices.Contains(builtIn, n) })
	// Only the other container may be tried: this is no tool for looking
	// around in the network of the server.
	host := cmp.Or(in.Host, to.Name)
	if !slices.Contains(hosts, host) {
		if !networkRule.MatchString(host) {
			return out, fault.Invalid("host", "This is not the name of a container.")
		}
		out.Steps = append(out.Steps, looker.Step{Step: "name", Why: "not-found"})
		return out, nil
	}
	if raw2mode(rawFrom) == "host" || raw2mode(rawTo) == "host" {
		return out, fault.New(422, "CTR-NETWORK-MODE", "One of them uses the network of the server directly.", "Names of containers do not work there. Use the address of the server.")
	}
	id, err := e.tool(c, "", "container:"+from.ID, nil)
	if err != nil {
		return out, e.plainly(err)
	}
	defer func() { _ = e.endTool(c, id) }()
	o, err := e.work(c, id, "reach", looker.In{To: host, Port: in.Port}, nil, nil)
	if err != nil {
		return out, e.plainly(err)
	}
	if err := fileFault(o); err != nil {
		return out, err
	}
	out.Steps = o.Steps
	return out, nil
}
