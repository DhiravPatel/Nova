package builder

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/builder/relocate"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/run/unpack"
)

const (
	// StepRole is the role of the program in which each step begins.
	StepRole = "builder-step"
	// BorderRole prepares the network border with root rights.
	BorderRole = "builder-border"

	leastMemoryMB = 128
	longest       = 2 * time.Hour
	sourceFiles   = 300_000
	runtimeFiles  = 100_000
	storeFiles    = 1_000_000
)

type Options struct {
	// Dev builds without a border, below the folder for temporary files.
	Dev bool
	// Narrow: this process belongs to the unit whose steps reach only the
	// sources of packages.
	Narrow bool
	// Port is the one of NOVA's front door on 127.0.0.1.
	Port int
}

// spare tells how much memory the server has left. Tests replace it.
var spare = spareMemory

type part struct {
	Options
	log *slog.Logger
}

// Serve answers on a socket until ctx ends. It is for development; on a server
// systemd accepts the connections.
func Serve(ctx context.Context, l net.Listener, core uint32, log *slog.Logger, o Options) error {
	p := &part{Options: o, log: log}
	return p.serve(ctx, l, core, 8)
}

func (p *part) serve(ctx context.Context, l net.Listener, core uint32, calls int) error {
	srv := &rpc.Server{Allow: rpc.AllowUIDs(core), Log: p.log, MaxCalls: calls, Handler: p.handle}
	return srv.Serve(ctx, l)
}

// ServeOne carries out the one build that systemd has started this process for.
func ServeOne(ctx context.Context, core uint32, log *slog.Logger, o Options) error {
	c, err := inherited()
	if err != nil {
		return err
	}
	if err := harden(); err != nil {
		return err
	}
	return (&part{Options: o, log: log}).serve(ctx, &single{c: c}, core, 1)
}

// inherited is the connection that systemd has accepted.
func inherited() (net.Conn, error) {
	if pid, _ := strconv.Atoi(os.Getenv("LISTEN_PID")); pid != os.Getpid() || os.Getenv("LISTEN_FDS") != "1" {
		return nil, errors.New("the Builder is started by its socket")
	}
	os.Unsetenv("LISTEN_PID")
	os.Unsetenv("LISTEN_FDS")
	os.Unsetenv("LISTEN_FDNAMES")
	syscall.CloseOnExec(3)
	f := os.NewFile(3, "connection")
	defer f.Close()
	return net.FileConn(f)
}

// single is a listener with one connection.
type single struct {
	c    net.Conn
	once sync.Once
}

func (s *single) Accept() (c net.Conn, err error) {
	err = net.ErrClosed
	s.once.Do(func() { c, err = s.c, nil })
	return c, err
}
func (s *single) Close() error   { return nil }
func (s *single) Addr() net.Addr { return s.c.LocalAddr() }

// Step is the role StepRole.
func Step(args []string) error {
	var o order
	if len(args) != 1 || json.Unmarshal([]byte(args[0]), &o) != nil {
		return errors.New("usage: only the Builder calls this")
	}
	err := begin(o)
	fmt.Fprint(os.NewFile(3, "trouble"), err)
	return err
}

func (p *part) handle(ctx context.Context, _ rpc.Peer, r rpc.Request, s *rpc.Stream) (any, error) {
	if r.Op != release.OpBuild {
		return nil, fault.NotFound()
	}
	var in release.BuildIn
	if err := ops.Decode(r.Params, &in); err != nil {
		return nil, err
	}
	if err := check(in); err != nil {
		return nil, err
	}
	return p.build(ctx, in, s)
}

func check(in release.BuildIn) error {
	if err := in.Plan.Check(); err != nil {
		return err
	}
	switch {
	case !release.IDRule.MatchString(in.Release):
		return fault.Invalid("release", "This release does not exist.")
	case in.Plan.Style == release.Container:
		return fault.Invalid("style", "A container is built by the engine.")
	case in.MemoryMB < leastMemoryMB || in.MemoryMB > 1<<22:
		return fault.Invalid("memoryMB", "Give the build at least 128 MB.")
	case in.Limit <= 0 || in.Limit > longest:
		return fault.Invalid("limit", "Choose 1 to 120 minutes.")
	case in.DiskMB < 1 || in.DiskMB > 1<<22 || in.KeepMB < 0:
		return fault.Invalid("diskMB", "Give the build some space on the disk.")
	}
	langs := map[string]bool{}
	for _, r := range in.Plan.Runtimes {
		if langs[r.Lang] {
			return fault.Invalid("runtimes", "A language is named twice.")
		}
		langs[r.Lang] = true
	}
	names := []map[string]string{in.Env}
	if in.Hand != nil {
		names = append(names, in.Hand.Env, in.Hand.Files)
	}
	for _, m := range names {
		for k, v := range m {
			if !release.Variable(k) || strings.ContainsRune(v, 0) {
				return fault.Invalid("env", "The name of a variable consists of letters, digits and _.")
			}
		}
	}
	return nil
}

func broken(why string) *fault.Fault {
	return fault.New(503, "BUILD-SANDBOX", "The sandbox for builds is not closed, so nothing was built.", "Open the details. Another kernel or system, or building in a container, helps.").WithDetail(why)
}

func (p *part) build(ctx context.Context, in release.BuildIn, s *rpc.Stream) (_ *release.Built, err error) {
	b := &box{root: workRoot, border: !p.Dev, memory: int64(in.MemoryMB) << 20, disk: int64(in.DiskMB) << 20, spare: spare}
	if p.Dev {
		if b.root, err = os.MkdirTemp("", "nova-build-"); err != nil {
			return nil, err
		}
		if b.root, err = filepath.EvalSymlinks(b.root); err != nil {
			return nil, err
		}
		defer os.RemoveAll(b.root)
	} else {
		if in.Packages != p.Narrow {
			return nil, broken("this socket belongs to the other kind of network")
		}
		if p.Narrow && !canNarrow() {
			return nil, fault.New(501, "BUILD-NARROW", "The kernel of this server cannot limit a build to the sources of packages.", "Allow the whole internet for the build, or use Linux 6.7 or newer.")
		}
		if b.groups, err = newGroups(); err != nil {
			return nil, broken("control groups: " + err.Error())
		}
	}
	n := &news{s: s, first: keepFirst, last: keepLast}
	if in.Packages {
		w, err := openWay()
		if err != nil {
			return nil, err
		}
		defer w.close()
		b.port, b.env = w.port, w.env()
	}
	if b.border {
		if err := p.prove(ctx, b); err != nil {
			p.log.Error("the border is open", "err", err)
			return nil, broken(err.Error())
		}
	}
	for _, d := range []string{"", "app", "rt", "store", "home", "tmp"} {
		if err := os.Mkdir(b.dir(d), 0o700); err != nil && (d != "" || !p.Dev) {
			return nil, err
		}
	}
	if err := p.take(b, in, s); err != nil {
		return nil, err
	}
	app, err := inside(b.dir("app"), in.Plan.Dir)
	if err != nil {
		return nil, fault.New(422, "BUILD-FOLDER", "This commit does not contain the folder of the application.", "Check the folder in the settings of the application.").With("folder", in.Plan.Dir)
	}
	hand, err := p.prepare(b, in)
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(hand)

	if t := tools(ctx, b, in.Plan); len(t) > 0 {
		if err := n.send(release.News{Tools: t}); err != nil {
			return nil, err
		}
	}
	began := time.Now()
	if err := p.steps(ctx, b, in, app, n); err != nil {
		return nil, err
	}
	// Nothing of the steps runs any more, so the files stay as they are.
	if err := os.RemoveAll(hand); err != nil {
		return nil, err
	}
	return p.give(b, in, app, began, n, s)
}

// take receives the archives and unpacks them.
func (p *part) take(b *box, in release.BuildIn, s *rpc.Stream) error {
	want := []string{pieceSource}
	for _, r := range in.Plan.Runtimes {
		want = append(want, pieceRuntime+r.Lang)
	}
	left := b.disk
	for i := 0; ; i++ {
		x, err := nextPiece(s.Recv)
		if errors.Is(err, io.EOF) {
			if i < len(want) {
				return errOrder
			}
			return nil
		}
		if err != nil {
			return err
		}
		to, files := "", 0
		switch {
		case i < len(want) && x.Name == want[i]:
			if to, files = b.dir("app"), sourceFiles; i > 0 {
				to, files = b.dir("rt", strings.TrimPrefix(x.Name, pieceRuntime)), runtimeFiles
			}
		case i == len(want) && x.Name == pieceStore:
			to, files = b.dir("store"), storeFiles
		default:
			return errOrder
		}
		if err := os.MkdirAll(to, 0o700); err != nil {
			return err
		}
		if err := unpackTo(to, x, unpack.Limits{Bytes: left, Files: files}); err != nil {
			return archiveFault(err, x.Name, in.DiskMB)
		}
		used, _ := b.used()
		if left = b.disk - used; left <= 0 {
			return archiveFault(unpack.ErrTooLarge, x.Name, in.DiskMB)
		}
	}
}

func unpackTo(dir string, r io.Reader, l unpack.Limits) error {
	to, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer to.Close()
	if err := unpack.Tar(r, to, 0, l); err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, r) // what fills an archive up behind its end
	return err
}

func archiveFault(err error, name string, limitMB int) error {
	switch {
	case errors.Is(err, unpack.ErrUnsafe):
		return fault.New(422, "BUILD-UNSAFE", "The files to build contain a link or a name that leads out of their folder, so nothing was built.", "Open the details and remove this entry.").WithDetail(err.Error()).With("archive", name)
	case errors.Is(err, unpack.ErrTooLarge), errors.Is(err, syscall.ENOSPC):
		return diskFault("", limitMB)
	}
	return err
}

func diskFault(step string, limitMB int) *fault.Fault {
	return fault.New(507, "BUILD-DISK", fmt.Sprintf("The build was stopped, because it needed more than %d MB on the disk.", limitMB), "Allow more space, or empty the store of packages.").With("step", step).With("limitMB", limitMB)
}

// inside returns a folder below root after following all links.
func inside(root, name string) (string, error) {
	p, err := filepath.EvalSymlinks(filepath.Join(root, name))
	if err != nil {
		return "", err
	}
	if p != root && !strings.HasPrefix(p, root+"/") {
		return "", fs.ErrNotExist
	}
	if st, err := os.Stat(p); err != nil || !st.IsDir() {
		return "", fs.ErrNotExist
	}
	return p, nil
}

// prepare makes the environment of the steps. It returns the folder with the
// values that are handed over as files.
func (p *part) prepare(b *box, in release.BuildIn) (string, error) {
	bin := []string{}
	for _, r := range in.Plan.Runtimes {
		d := b.dir("rt", r.Lang)
		if st, err := os.Stat(d + "/bin"); err == nil && st.IsDir() {
			d += "/bin"
		}
		bin = append(bin, d)
	}
	bin = append(bin, "/usr/local/sbin", "/usr/local/bin", "/usr/sbin", "/usr/bin", "/sbin", "/bin")
	store := func(n string) string { return b.dir("store", n) }
	env := map[string]string{
		"LANG": "C.UTF-8", "CI": "1", "NO_COLOR": "1", "SHELL": "/bin/sh",
		"npm_config_cache": store("npm"), "npm_config_update_notifier": "false", "YARN_CACHE_FOLDER": store("yarn"),
		"COREPACK_HOME": store("corepack"), "COREPACK_ENABLE_DOWNLOAD_PROMPT": "0",
		"XDG_DATA_HOME":                 store("data"), // pnpm keeps its store there
		"PIP_CACHE_DIR":                 store("pip"),
		"PIP_NO_INPUT":                  "1",
		"PIP_PROGRESS_BAR":              "off",
		"UV_CACHE_DIR":                  store("uv"),
		"PYTHONUNBUFFERED":              "1",
		"PIP_DISABLE_PIP_VERSION_CHECK": "1",
	}
	for k, v := range in.Env {
		env[k] = v
	}
	folder := b.dir("hand")
	if b.border {
		// In memory only: what a person keeps secret never reaches the disk.
		folder = "/dev/shm/nova-build"
	}
	if h := in.Hand; h != nil {
		for k, v := range h.Env {
			env[k] = v
		}
		if len(h.Files) > 0 {
			if err := os.Mkdir(folder, 0o700); err != nil {
				return "", err
			}
			for k, v := range h.Files {
				env[k] = filepath.Join(folder, k)
				if err := os.WriteFile(env[k], []byte(v), 0o400); err != nil {
					return "", err
				}
			}
		}
	}
	for _, l := range b.env { // the way to the packages
		k, v, _ := strings.Cut(l, "=")
		env[k] = v
	}
	env["PATH"], env["HOME"], env["TMPDIR"] = strings.Join(bin, ":"), b.dir("home"), b.dir("tmp")
	env["USER"], env["LOGNAME"] = "nova-build", "nova-build"
	b.env = b.env[:0:0]
	for k, v := range env {
		b.env = append(b.env, k+"="+v)
	}
	slices.Sort(b.env)
	return folder, nil
}

// tools asks what is really there, before any foreign code has run.
func tools(ctx context.Context, b *box, p release.Plan) []release.Runtime {
	out := []release.Runtime{}
	add := func(name, version string) {
		if f := strings.Fields(version); len(f) > 0 && len(f[0]) < 40 {
			out = append(out, release.Runtime{Lang: name, Version: strings.TrimPrefix(f[0], "v")})
		}
	}
	for _, r := range p.Runtimes {
		switch r.Lang {
		case "node":
			add("node", b.ask(ctx, "node --version"))
			add("npm", b.ask(ctx, "npm --version"))
		case "python":
			add("python", strings.TrimPrefix(b.ask(ctx, "python3 -I --version"), "Python "))
			add("pip", strings.TrimPrefix(b.ask(ctx, "python3 -I -m pip --version"), "pip "))
		default:
			add(r.Lang, r.Version)
		}
	}
	return out
}

func (p *part) steps(ctx context.Context, b *box, in release.BuildIn, app string, n *news) error {
	var secret []string
	if h := in.Hand; h != nil {
		secret = append(secret, h.Hide...)
		for _, m := range []map[string]string{h.Env, h.Files} {
			for _, v := range m {
				secret = append(secret, v)
			}
		}
	}
	f := newForms(secret)
	c, cancel := context.WithTimeoutCause(ctx, in.Limit, errTime)
	defer cancel()
	for _, x := range in.Plan.Steps {
		if err := n.send(release.News{Begin: x.ID}); err != nil {
			return err
		}
		began := time.Now()
		l := n.log(x.ID, f)
		o, err := b.run(c, x.Command, app, l.read)
		l.close()
		if err != nil {
			return err
		}
		if err := n.send(release.News{End: &release.StepEnd{Step: x.ID, Code: o.code, Reason: o.reason, Ms: time.Since(began).Milliseconds()}}); err != nil {
			return err
		}
		if err := stepFault(o, x, in); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func stepFault(o outcome, x release.Step, in release.BuildIn) error {
	switch o.reason {
	case "":
		return nil
	case byMemory:
		return fault.Spec("DEP-05-E1").With("step", x.ID).With("limitMB", in.MemoryMB)
	case byTime:
		return fault.Spec("DEP-05-E2").With("step", x.ID).With("limitMs", in.Limit.Milliseconds())
	case byDisk:
		return diskFault(x.ID, in.DiskMB)
	case byStopped:
		return context.Canceled
	case byStart:
		return broken(o.detail).With("step", x.ID)
	}
	name := x.Title
	if name == "" {
		name = x.ID
	}
	return fault.New(422, "BUILD-STEP", fmt.Sprintf("The step “%s” ended with an error.", name), "Read the last lines of its log.").With("step", x.ID).With("code", o.code)
}

// give sends the results.
func (p *part) give(b *box, in release.BuildIn, app string, began time.Time, n *news, s *rpc.Stream) (*release.Built, error) {
	// A step may have replaced the folder by a link.
	if a, err := inside(b.dir("app"), in.Plan.Dir); err != nil || a != app {
		return nil, fault.New(422, "BUILD-FOLDER", "The build has removed the folder of the application.", "Check the steps of the build.").With("folder", in.Plan.Dir)
	}
	if b.root != workRoot {
		// Development builds in another place, and says what a server says.
		if err := errors.Join(relocate.Relocate(app, b.dir("app"), Prefix), relocate.Relocate(app, b.dir("rt"), path.Join(workRoot, "rt"))); err != nil {
			return nil, err
		}
	}
	from := app
	if in.Plan.Style == release.Static {
		var err error
		if from, err = pages(app, in.Plan.Output); err != nil {
			return nil, err
		}
	}
	k := &packer{root: from, runtimes: []string{b.dir("rt"), path.Join(workRoot, "rt")}, places: [][2]string{{b.dir("app"), b.dir("app")}, {Prefix, b.dir("app")}}, clean: true}
	if err := k.collect(); err != nil {
		return nil, err
	}
	if len(k.left) > 0 {
		step := pieceResult
		if l := len(in.Plan.Steps); l > 0 {
			step = in.Plan.Steps[l-1].ID
		}
		for _, x := range k.left[:min(len(k.left), 50)] {
			n.add(release.Line{Step: step, At: time.Now().UTC(), Text: "[Left out of the result: " + strings.ToValidUTF8(x, "�") + "]"})
		}
	}
	built := &release.Built{Files: k.files, Bytes: k.bytes, PeakMB: int((b.peak + 1<<20 - 1) >> 20)}
	if err := n.send(release.News{Built: built}); err != nil {
		return nil, err
	}
	if err := sendPacked(s, pieceResult, k); err != nil {
		return nil, err
	}
	if in.Plan.Store && in.KeepMB > 0 {
		k := &packer{root: b.dir("store")}
		if err := k.collect(); err != nil {
			return nil, err
		}
		k.shrink(int64(in.KeepMB)<<20, began)
		if err := sendPacked(s, pieceStore, k); err != nil {
			return nil, err
		}
	}
	return built, nil
}

func sendPacked(s *rpc.Stream, name string, k *packer) error {
	r, w := io.Pipe()
	defer r.Close() // ends the writer if the other side has gone
	go func() { w.CloseWithError(k.write(w)) }()
	return sendPiece(s, name, -1, r)
}
