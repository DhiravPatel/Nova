package pkg

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed" // the key of Docker
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// The container engine (CTR-02): Docker from its publisher or Podman from the
// system. Everything is fixed here: the names of the packages, the address of
// the source, the key that is valid only for this source, and the settings. A
// wish chooses the engine, names ranges to avoid and repeats the packages that
// may go. Nothing is removed that was not repeated, and what goes wrong is
// taken back. The data of an engine are never touched.

//go:embed docker.asc
var dockerKey string

const (
	brokerUnit  = "nova-broker.service"
	dockerPrint = "9DC858229FC7DD38854AE2D88D81803C0EBFCD88"
	dockerFile  = "/etc/docker/daemon.json"
	podmanFile  = "/etc/containers/containers.conf.d/90-nova.conf"
	podmanDrop  = "/etc/systemd/system/podman.socket.d/50-nova.conf"
	engineNeed  = 1 << 30
	testImage   = "docker.io/library/hello-world:latest"
)

var (
	dockerPackages = []string{"docker-ce", "docker-ce-cli", "containerd.io", "docker-buildx-plugin", "docker-compose-plugin"}
	// What Docker itself asks to remove first. These packages use the same
	// files and the same data.
	dockerOlder = []string{"docker.io", "docker-doc", "docker-compose", "docker-compose-v2", "docker-buildx", "podman-docker", "containerd", "runc"}
	// netavark and aardvark-dns let containers find each other by name.
	// netavark calls iptables, which podman only recommends.
	podmanPackages = []string{"podman", "netavark", "aardvark-dns", "iptables"}
)

// podmanSocket lets the Engine Broker's account, and nobody else, use the
// engine. The folder is made again at every start of the system.
const podmanSocket = `# Written by NOVA. It is removed together with the engine.
[Socket]
SocketGroup=nova-engine
SocketMode=0660
ExecStartPre=/usr/bin/install -d -m 0750 -o root -g nova-engine /run/podman
`

type engines struct {
	*helper
	one      sync.Mutex
	packages func(ctx context.Context) (map[string]string, error)
	bring    func(ctx context.Context, names []string) ([]string, error)
	dismiss  func(ctx context.Context, names []string) error
	ask      func(ctx context.Context, argv ...string) (string, error)
	run      func(ctx context.Context, limit time.Duration, argv ...string) (string, error)
	service  func(ctx context.Context, method, unit string, on bool) error
	active   func(ctx context.Context, unit string) bool
	routes   func() ([]netip.Prefix, error)
}

func registerEngine(h *helper, r *ops.Registry) { realEngines(h).register(r) }

func realEngines(h *helper) *engines {
	return &engines{helper: h, packages: outside.Packages, bring: outside.Fetch,
		dismiss: func(ctx context.Context, names []string) error { return outside.Dismiss(ctx, names, false) },
		ask:     func(ctx context.Context, argv ...string) (string, error) { return outside.Ask(ctx, argv) },
		run: func(ctx context.Context, limit time.Duration, argv ...string) (string, error) {
			return outside.Run(ctx, limit, outside.As{}, argv...)
		},
		service: engineService, active: engineActive, routes: routes}
}

func (e *engines) register(r *ops.Registry) {
	ops.Handle(r, pkgapi.OpEngineLook, func(c *ops.Call, in pkgapi.EngineAvoid) (pkgapi.EngineLook, error) { return e.look(c, in) })
	ops.Stream(r, pkgapi.OpEngineInstall, func(c *ops.Call, in pkgapi.EngineIn, s *rpc.Stream) error {
		return e.install(c, in, func(x pkgapi.EngineStep) error { return s.Send(x) })
	})
	ops.Stream(r, pkgapi.OpEngineRemove, func(c *ops.Call, in pkgapi.EngineRef, s *rpc.Stream) error {
		return e.remove(c, in, func(x pkgapi.EngineStep) error { return s.Send(x) })
	})
}

// ---- Looking --------------------------------------------------------------------

// engineOffer is how one engine gets onto this system.
type engineOffer struct {
	pkgapi.EngineChoice
	names []string
	suite string // of the publisher's source; empty: from the system's own
}

func (e *engines) offers(ctx context.Context) []engineOffer {
	_, code, _, id := e.root.osName()
	d := engineOffer{EngineChoice: pkgapi.EngineChoice{Kind: pkgapi.Docker}, names: dockerPackages}
	p := engineOffer{EngineChoice: pkgapi.EngineChoice{Kind: pkgapi.Podman}, names: podmanPackages}
	switch {
	case (id == "ubuntu" || id == "debian") && suiteRule.MatchString(code) && !strings.Contains(code, "/"):
		d.Source, d.suite = "https://download.docker.com/linux/"+id, code
		if said, err := e.ask(ctx, aptCache, "policy", "--", "podman"); err == nil {
			p.Version = candidate(said)
		}
		// The broker changes nothing in an older one (CTR-01-E2), such as the
		// 4.9 of Ubuntu 24.04.
		if major, _ := strconv.Atoi(strings.SplitN(p.Version, ".", 2)[0]); major < 5 {
			p.Why = "old" // or not offered at all
		}
	case id == "amzn": // Docker supports no packages for it; Amazon does
		d.names = []string{"docker"}
		p.Why = "system"
	default:
		d.Why, p.Why = "system", "system"
	}
	return []engineOffer{d, p}
}

var plainVersion = regexp.MustCompile(`^(?:\d+:)?(\d+(?:\.\d+)*)`)

// candidate is the version that apt would install.
func candidate(said string) string {
	for l := range strings.Lines(said) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), "Candidate: "); ok {
			if m := plainVersion.FindStringSubmatch(v); m != nil {
				return m[1]
			}
		}
	}
	return ""
}

func (e *engines) noteFile() string { return filepath.Join(pkgapi.Dir(e.d), "engine.json") }

func (e *engines) note() (*pkgapi.EngineNote, error) {
	b, err := os.ReadFile(e.noteFile())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil //nolint:nilnil // nothing was installed
	}
	if err != nil {
		return nil, err
	}
	n := &pkgapi.EngineNote{}
	return n, json.Unmarshal(b, n)
}

func (e *engines) setNote(n *pkgapi.EngineNote) error {
	if n == nil {
		if err := os.Remove(e.noteFile()); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := e.folder(); err != nil {
		return err
	}
	b, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return pkgapi.Write(e.noteFile(), b, 0o600)
}

func older(have map[string]string) []string {
	return slices.DeleteFunc(slices.Clone(dockerOlder), func(n string) bool { _, ok := have[n]; return !ok })
}

func present(kind string, have map[string]string) bool {
	n := "docker-ce"
	if kind == pkgapi.Podman {
		n = "podman"
	}
	_, ok := have[n]
	_, amazon := have["docker"]
	return ok || kind == pkgapi.Docker && amazon
}

func (e *engines) look(ctx context.Context, in pkgapi.EngineAvoid) (out pkgapi.EngineLook, err error) {
	avoid, err := pkgapi.Ranges(in.Avoid)
	if err != nil {
		return out, err
	}
	have, err := e.packages(ctx)
	if err != nil {
		return out, err
	}
	out = pkgapi.EngineLook{Choices: []pkgapi.EngineChoice{}, Older: []pkgapi.Exact{}, Free: e.free(), Need: engineNeed, Usual: pkgapi.UsualRange.String(), Used: []string{}}
	out.System, _, _, _ = e.root.osName()
	for _, o := range e.offers(ctx) {
		if present(o.Kind, have) {
			o.Why = "there"
		}
		out.Choices = append(out.Choices, o.EngineChoice)
	}
	for _, n := range older(have) {
		out.Older = append(out.Older, pkgapi.Exact{Name: n})
	}
	for l := range strings.Lines(e.root.read("/proc/meminfo")) {
		if w := strings.Fields(l); len(w) > 1 && w[0] == "MemTotal:" {
			n, _ := strconv.ParseInt(w[1], 10, 64)
			out.Memory = n << 10
		}
	}
	used, err := e.used()
	if err != nil {
		return out, err
	}
	used = append(used, avoid...)
	for _, p := range used {
		if p.Overlaps(pkgapi.UsualRange) && !slices.Contains(out.Used, p.String()) {
			out.Used = append(out.Used, p.String())
		}
	}
	if p, ok := pkgapi.FreeRange(used); ok {
		out.Range = p.String()
	}
	for _, x := range [][2]string{{"ufw.service", "ufw"}, {"firewalld.service", "firewalld"}, {"nftables.service", "nftables"}} {
		if e.active(ctx, x[0]) && (x[1] != "ufw" || strings.Contains(e.root.read("/etc/ufw/ufw.conf"), "ENABLED=yes")) {
			out.Firewall = x[1]
			break
		}
	}
	out.Made, err = e.note()
	if out.Made != nil {
		out.Made.Before = nil // may hold secrets of a proxy
	}
	return out, err
}

// used are the ranges that this server reaches now: its routes, without those
// of an engine, and the name servers, which may lie behind the usual route.
func (e *engines) used() ([]netip.Prefix, error) {
	l, err := e.routes()
	if err != nil {
		return nil, err
	}
	for s := range strings.Lines(e.root.read("/etc/resolv.conf") + "\n" + e.root.read("/run/systemd/resolve/resolv.conf")) {
		if w := strings.Fields(s); len(w) > 1 && w[0] == "nameserver" {
			if a, err := netip.ParseAddr(w[1]); err == nil && a.Is4() && !a.IsLoopback() {
				l = append(l, netip.PrefixFrom(a, 32))
			}
		}
	}
	return l, nil
}

// ---- Settings -------------------------------------------------------------------

// dockerSettings adds what is missing. Choices of somebody else stay.
func dockerSettings(before []byte, r netip.Prefix, fresh, swarm bool) ([]byte, error) {
	set := map[string]any{}
	if len(bytes.TrimSpace(before)) > 0 {
		if err := json.Unmarshal(before, &set); err != nil {
			return nil, fault.New(409, "CTR-ENGINE-SETTINGS", "The settings file "+dockerFile+" cannot be read.", "Repair or remove it first.").WithDetail(err.Error())
		}
	}
	add := func(name string, v any) {
		if _, ok := set[name]; !ok {
			set[name] = v
		}
	}
	// Without a limit one talkative container fills the disk.
	if _, ok := set["log-driver"]; !ok {
		set["log-driver"] = "json-file"
		add("log-opts", map[string]string{"max-size": "10m", "max-file": "3"})
	}
	if !swarm { // both together do not start
		add("live-restore", true) // containers go on while the engine is updated
	}
	a := r.Addr().As4()
	base := func(third byte, bits int) map[string]any {
		return map[string]any{"base": netip.PrefixFrom(netip.AddrFrom4([4]byte{a[0], a[1], third, 0}), bits).String(), "size": 24}
	}
	add("default-address-pools", []any{base(64, 18), base(128, 17)})
	if fresh {
		add("bip", netip.PrefixFrom(netip.AddrFrom4([4]byte{a[0], a[1], 0, 1}), 24).String())
	}
	b, err := json.MarshalIndent(set, "", "  ")
	return append(b, '\n'), err
}

func podmanSettings(r netip.Prefix) []byte {
	a := r.Addr().As4()
	at := func(third byte, bits int) string {
		return `"` + netip.PrefixFrom(netip.AddrFrom4([4]byte{a[0], a[1], third, 0}), bits).String() + `"`
	}
	return []byte("# Written by NOVA. It is removed together with the engine.\n[containers]\nlog_driver = \"k8s-file\"\nlog_size_max = 10485760\n\n" +
		"[network]\nnetwork_backend = \"netavark\"\ndefault_subnet = " + at(0, 24) + "\ndefault_subnet_pools = [{\"base\" = " + at(64, 18) + ", \"size\" = 24}, {\"base\" = " + at(128, 17) + ", \"size\" = 24}]\n")
}

func sumOf(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func (e *engines) place(file string, b []byte) error {
	p := e.root.path(file)
	if st, err := os.Lstat(p); err == nil && !st.Mode().IsRegular() {
		return fault.New(409, "CTR-ENGINE-SETTINGS", file+" is not an ordinary file.", "Look at it in Files first.")
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return pkgapi.Write(p, b, 0o644)
}

// ---- Installing -------------------------------------------------------------------

func (e *engines) turn() (func(), error) {
	if !e.one.TryLock() {
		return nil, fault.New(409, "BUSY", "An engine is being installed or removed right now.", "Wait until this is finished.")
	}
	if pkgapi.Live(e.d) {
		e.one.Unlock()
		return nil, busy()
	}
	return e.one.Unlock, nil
}

func (e *engines) install(ctx context.Context, in pkgapi.EngineIn, send func(pkgapi.EngineStep) error) (err error) {
	if in.Kind != pkgapi.Docker && in.Kind != pkgapi.Podman {
		return fault.Invalid("kind", "Choose Docker or Podman.")
	}
	avoid, err := pkgapi.Ranges(in.Avoid)
	if err != nil {
		return err
	}
	free, err := e.turn()
	if err != nil {
		return err
	}
	defer free()
	l := e.offers(ctx)
	o := l[slices.IndexFunc(l, func(o engineOffer) bool { return o.Kind == in.Kind })]
	if o.Why != "" {
		return fault.New(409, "CTR-ENGINE-SYSTEM", "This engine is not offered for this system in a version that NOVA can work with.", "Choose the other engine.").With("why", o.Why)
	}
	have, err := e.packages(ctx)
	if err != nil {
		return err
	}
	if n, err := e.note(); err != nil {
		return err
	} else if n != nil && !n.Ready {
		// The last one was cut off, for example by a loss of power.
		if err := e.takeBack(ctx, n); err != nil {
			return err
		}
		if have, err = e.packages(ctx); err != nil {
			return err
		}
	}
	if present(in.Kind, have) {
		return fault.New(409, "CTR-ENGINE-THERE", "This engine is installed already.", "Connect it instead.")
	}
	gone := []string{}
	if in.Kind == pkgapi.Docker {
		gone = older(have)
	}
	want := slices.Sorted(slices.Values(in.Replace))
	if !slices.Equal(want, slices.Sorted(slices.Values(gone))) {
		if len(gone) == 0 {
			return fault.Invalid("replace", "These packages are not installed any more. Look again.")
		}
		f := fault.Spec("CTR-02-E1").With("packages", gone)
		f.Message = `An older package called "` + gone[0] + `" is installed.`
		return f
	}
	if n := e.free(); n >= 0 && n < engineNeed {
		f := fault.New(507, "CTR-ENGINE-ROOM", "The engine needs "+mb(engineNeed)+", and "+mb(n)+" are free.", "Make room first. Images need more on top.")
		return f.With("need", engineNeed).With("free", n)
	}
	used, err := e.used()
	if err != nil {
		return err
	}
	r, ok := pkgapi.FreeRange(append(used, avoid...))
	if !ok {
		return fault.Spec("CTR-02-E2")
	}
	n := &pkgapi.EngineNote{Kind: in.Kind, At: e.now().UTC(), Packages: []string{}, Replaced: gone, Range: r.String(), Settings: dockerFile}
	if in.Kind == pkgapi.Podman {
		n.Settings = podmanFile
	}
	if before, err := os.ReadFile(e.root.path(n.Settings)); err == nil {
		s := string(before)
		n.Before = &s
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	text := podmanSettings(r)
	if in.Kind == pkgapi.Docker {
		before := ""
		if n.Before != nil {
			before = *n.Before
		}
		if text, err = dockerSettings([]byte(before), r, !e.root.exists("/var/lib/docker/network"), e.root.exists("/var/lib/docker/swarm/docker-state.json")); err != nil {
			return err
		}
	}
	n.Sum = sumOf(text)
	if err := e.setNote(n); err != nil {
		return err
	}
	step := func(s string) error { return errors.Join(ctx.Err(), send(pkgapi.EngineStep{Step: s})) }
	defer func() {
		if err == nil {
			return
		}
		_ = send(pkgapi.EngineStep{Step: pkgapi.StepBack})
		if left := e.takeBack(context.WithoutCancel(ctx), n); left != nil {
			f := fault.From(err)
			err = fault.New(500, "CTR-ENGINE-LEFT", f.Message+" What was begun could not be taken back completely.", "Look at the packages of this server.").WithDetail(f.Detail + "\n" + left.Error())
		}
	}()

	if o.suite != "" {
		if err := step(pkgapi.StepSource); err != nil {
			return err
		}
		if n.Source, err = e.source(ctx, o); err != nil {
			return err
		}
		if err := e.setNote(n); err != nil {
			return err
		}
	}
	if len(gone) > 0 {
		// Everything is here before the older engine stops, so that the gap is
		// short and a silent source changes nothing.
		if err := step(pkgapi.StepFetch); err != nil {
			return err
		}
		if said0, err := e.run(ctx, 15*time.Minute, append([]string{aptGet, "--quiet", "--yes", "-o", "DPkg::Lock::Timeout=120", "--no-install-recommends", "--download-only", "install"}, o.names...)...); err != nil {
			return cannot(said(said0, err))
		}
	}
	// The first start of the engine already finds them.
	if err := step(pkgapi.StepSettings); err != nil {
		return err
	}
	if err := e.place(n.Settings, text); err != nil {
		return err
	}
	if in.Kind == pkgapi.Podman {
		if err := e.place(podmanDrop, []byte(podmanSocket)); err != nil {
			return err
		}
	}
	if len(gone) > 0 {
		if err := step(pkgapi.StepOlder); err != nil {
			return err
		}
		if err := e.dismiss(ctx, gone); err != nil {
			return told(err, "The older packages could not be removed, because others need them.")
		}
	}
	if err := step(pkgapi.StepPackages); err != nil {
		return err
	}
	came, err := e.bring(ctx, o.names)
	n.Packages = came
	if n.Packages == nil {
		n.Packages = []string{}
	}
	if err := errors.Join(told(err, "The packages of the engine could not be installed."), e.setNote(n)); err != nil {
		return err
	}
	if err := step(pkgapi.StepStart); err != nil {
		return err
	}
	for _, u := range engineUnits(in.Kind) {
		if err := e.service(ctx, "RestartUnit", u, true); err != nil {
			return told(err, "The engine did not start.")
		}
	}
	if err := step(pkgapi.StepTest); err != nil {
		return err
	}
	done := pkgapi.EngineDone{Kind: in.Kind, Range: n.Range, Packages: n.Packages, Left: []pkgapi.Folder{}}
	if done.Version, done.Untested, err = e.test(ctx, in.Kind); err != nil {
		return err
	}
	// The Engine Broker joins the group of the engine when it starts.
	_ = e.service(ctx, "TryRestartUnit", brokerUnit, true)
	n.Ready = true
	if err := e.setNote(n); err != nil {
		return err
	}
	return send(pkgapi.EngineStep{Step: pkgapi.StepDone, Done: &done})
}

// engineUnits are started with the machine. The second of Podman starts
// containers again that shall always run.
func engineUnits(kind string) []string {
	if kind == pkgapi.Podman {
		return []string{"podman.socket", "podman-restart.service"}
	}
	// The socket first: a service that finds an old one of a removed package
	// does not start.
	return []string{"docker.socket", "docker.service"}
}

func told(err error, message string) error {
	var f *fault.Fault
	if err == nil || errors.As(err, &f) || errors.Is(err, context.Canceled) {
		return err
	}
	return fault.New(502, "CTR-ENGINE-FAILED", message, "Everything was put back. Read the details.").WithDetail(complaint(said("", err)))
}

// source adds Docker's source. Its key is part of NOVA and is trusted for
// these packages only.
func (e *engines) source(ctx context.Context, o engineOffer) (string, error) {
	f, err := e.f()
	if err != nil {
		return "", err
	}
	l, err := f.sources0()
	if err != nil {
		return "", err
	}
	for _, p := range l {
		if !slices.Contains(p.all, o.Source) || !slices.Contains(p.Suites, o.suite) {
			continue
		}
		if p.On {
			return "", nil // somebody else's, so it stays when the engine goes
		}
		if _, err := e.turnSource(ctx, p.ID, true); err != nil {
			return "", err
		}
		// A new source is read when it is added. This one was off, so nothing
		// is known of its packages yet.
		said, err := f.refresh(ctx)
		if i := slices.IndexFunc(said.Silent, func(s pkgapi.Silent) bool { return strings.HasPrefix(s.Address, strings.TrimSuffix(o.Source, "/")) }); err == nil && i >= 0 {
			err = fault.New(502, "PKG-NO-ANSWER", "The source of the engine does not answer.", "Check the connection of the server.").WithDetail(said.Silent[i].Detail)
		}
		return p.ID, err
	}
	s, err := e.addSource(ctx, pkgapi.SourceIn{Name: "Docker", Address: o.Source, Suites: []string{o.suite}, Parts: []string{"stable"}, Key: dockerKey, Print: dockerPrint,
		Only: append(slices.Clone(o.names), "docker-ce-rootless-extras", "docker-model-plugin")})
	return s.Source.ID, err
}

var realVersion = regexp.MustCompile(`^[0-9A-Za-z.+~-]{1,60}$`)

// test starts a tiny container and removes it.
func (e *engines) test(ctx context.Context, kind string) (version string, untested bool, err error) {
	program := "/usr/bin/" + kind
	v, err := e.run(ctx, time.Minute, program, "version", "--format", "{{.Server.Version}}")
	if kind == pkgapi.Podman {
		v, err = e.run(ctx, time.Minute, program, "version", "--format", "{{.Client.Version}}")
	}
	if err != nil {
		return "", false, told(err, "The engine does not answer.")
	}
	if v = strings.TrimSpace(v); !realVersion.MatchString(v) {
		v = ""
	}
	_, err = e.run(ctx, 2*time.Minute, program, "image", "inspect", "--format", "{{.Id}}", testImage)
	had := err == nil
	if !had {
		if _, err := e.run(ctx, 2*time.Minute, program, "pull", "--quiet", testImage); err != nil {
			return v, true, nil //nolint:nilerr // the engine works, the registry does not answer
		}
	}
	_, err = e.run(ctx, 2*time.Minute, program, "run", "--rm", testImage)
	if !had {
		_, _ = e.run(ctx, time.Minute, program, "image", "rm", testImage)
	}
	return v, false, told(err, "The engine runs, but it could not start a container.")
}

// ---- Taking back -------------------------------------------------------------------

// takeBack undoes an installation that did not come to its end.
func (e *engines) takeBack(ctx context.Context, n *pkgapi.EngineNote) error {
	err := e.clear(ctx, n)
	if err != nil {
		return err
	}
	if len(n.Replaced) > 0 {
		have, err := e.packages(ctx)
		if err != nil {
			return err
		}
		if l := slices.DeleteFunc(slices.Clone(n.Replaced), func(p string) bool { _, ok := have[p]; return ok }); len(l) > 0 {
			if _, err := e.bring(ctx, l); err != nil {
				return err
			}
			// Without this it was never gone, and its containers go on.
			for _, u := range engineUnits(pkgapi.Docker) {
				if !slices.Contains(l, "docker.io") {
					break
				}
				if err := e.service(ctx, "RestartUnit", u, true); err != nil {
					return err
				}
			}
		}
	}
	return e.setNote(nil)
}

// clear removes the packages, NOVA's settings and the source.
func (e *engines) clear(ctx context.Context, n *pkgapi.EngineNote) error {
	have, err := e.packages(ctx)
	if err != nil {
		return err
	}
	// Names come from a file that only root can write; still only packages of
	// this list and what came with them go.
	l := slices.DeleteFunc(slices.Clone(n.Packages), func(p string) bool { _, ok := have[p]; return !ok })
	if len(l) > 0 {
		for _, u := range engineUnits(n.Kind) {
			_ = e.service(ctx, "StopUnit", u, false)
		}
		if err := e.dismiss(ctx, l); err != nil {
			return err
		}
	}
	// Settings that somebody changed since then stay.
	if b, err := os.ReadFile(e.root.path(n.Settings)); err == nil && sumOf(b) == n.Sum {
		if n.Before != nil {
			err = e.place(n.Settings, []byte(*n.Before))
		} else {
			err = os.Remove(e.root.path(n.Settings))
		}
		if err != nil {
			return err
		}
	}
	if n.Kind == pkgapi.Podman {
		if err := os.Remove(e.root.path(podmanDrop)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if n.Source != "" {
		if _, err := e.turnSource(ctx, n.Source, false); err != nil && fault.From(err).Code != "PKG-NO-SOURCE" {
			return err
		}
	}
	return nil
}

var containerID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// remove takes away the engine that NOVA installed. Images, volumes and
// containers stay on the disk.
func (e *engines) remove(ctx context.Context, in pkgapi.EngineRef, send func(pkgapi.EngineStep) error) error {
	if in.Kind != pkgapi.Docker && in.Kind != pkgapi.Podman {
		return fault.Invalid("kind", "Choose Docker or Podman.")
	}
	free, err := e.turn()
	if err != nil {
		return err
	}
	defer free()
	n, err := e.note()
	if err != nil {
		return err
	}
	if n == nil || n.Kind != in.Kind {
		return fault.New(409, "CTR-ENGINE-FOREIGN", "NOVA did not install this engine, so it does not remove it.", "Remove its packages in Packages, if nothing needs it any more.")
	}
	if err := send(pkgapi.EngineStep{Step: pkgapi.StepStop}); err != nil {
		return err
	}
	// They would go on without their engine.
	program := "/usr/bin/" + in.Kind
	said, err := e.run(ctx, time.Minute, program, "ps", "--quiet", "--no-trunc")
	if err != nil && e.root.exists(program) {
		return told(err, "The engine does not answer, so its containers cannot be stopped first.")
	}
	ids := slices.DeleteFunc(strings.Fields(said), func(s string) bool { return !containerID.MatchString(s) })
	for l := range slices.Chunk(ids, 50) {
		if _, err := e.run(ctx, 10*time.Minute, append([]string{program, "stop", "--time", "30"}, l...)...); err != nil {
			return told(err, "Not all containers could be stopped.")
		}
	}
	if err := send(pkgapi.EngineStep{Step: pkgapi.StepPackages}); err != nil {
		return err
	}
	ctx = context.WithoutCancel(ctx) // half an engine is worse than none
	if err := e.clear(ctx, n); err != nil {
		return told(err, "The packages of the engine could not be removed.")
	}
	if err := e.setNote(nil); err != nil {
		return err
	}
	done := pkgapi.EngineDone{Kind: in.Kind, Packages: n.Packages, Left: []pkgapi.Folder{}}
	for _, dir := range map[string][]string{pkgapi.Docker: {"/var/lib/docker", "/var/lib/containerd"}, pkgapi.Podman: {"/var/lib/containers"}}[in.Kind] {
		if s, ok := e.root.measure(dir); ok {
			done.Left = append(done.Left, s)
		}
	}
	return send(pkgapi.EngineStep{Step: pkgapi.StepDone, Done: &done})
}

// ---- systemd ------------------------------------------------------------------------

func engineActive(ctx context.Context, unit string) bool {
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return false
	}
	defer b.Close()
	u, err := b.Get(ctx, unit, true)
	return err == nil && u.Active == "active"
}

// engineService starts or stops one of the units above, now and with the
// machine.
func engineService(ctx context.Context, method, unit string, on bool) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return err
	}
	defer b.Close()
	call := func(m string, args ...any) error {
		return b.Conn().Object("org.freedesktop.systemd1", "/org/freedesktop/systemd1").CallWithContext(ctx, "org.freedesktop.systemd1.Manager."+m, 0, args...).Err
	}
	if err := call("Reload"); err != nil {
		return err
	}
	res, err := b.Act(ctx, method, unit)
	if !on {
		if err == nil || units.Missing(err) {
			err = call("DisableUnitFiles", []string{unit}, false)
		}
		var d dbus.Error
		if errors.As(err, &d) {
			return nil // it is not there
		}
		return err
	}
	if err != nil {
		return err
	}
	if res != "done" {
		return errors.New(unit + ": " + res)
	}
	if unit == brokerUnit { // it has its own way to start
		return nil
	}
	return call("EnableUnitFiles", []string{unit}, false, false)
}

// uniq joins ranges that the kernel names more than once.
func uniq(l []netip.Prefix) []netip.Prefix {
	m := map[netip.Prefix]bool{}
	for _, p := range l {
		m[p] = true
	}
	return slices.SortedFunc(maps.Keys(m), func(a, b netip.Prefix) int { return a.Addr().Compare(b.Addr()) })
}
