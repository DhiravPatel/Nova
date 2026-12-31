package dbs

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// job is a checked wish.
type job struct {
	in       InstallIn
	sys      system
	settings string // content of the drop-in
	account  string // statements for the application
}

func newJob(in InstallIn, all map[string]system) (j job, err error) {
	sys, ok := all[in.Kind]
	if !ok {
		return j, fault.New(422, "DBS-KIND", "NOVA cannot install this kind as a service of this system.", "Choose a container.")
	}
	if err := recipe.Port(in.Port); err != nil {
		return j, err
	}
	set, err := recipe.Tune(in.Kind, in.Size, in.MemoryMB)
	if err != nil {
		return j, err
	}
	j = job{in: in, sys: sys}
	port := strconv.Itoa(in.Port)
	add := func(name, value string) { set = append(set, recipe.Setting{Name: name, Value: value}) }
	// Only this server gets in (DBS-R4). The address is no value of the wish.
	switch in.Kind {
	case recipe.Valkey, recipe.Redis:
		if in.Database != "" {
			return j, fault.Invalid("database", "This kind has no databases with names.")
		}
		who, err := recipe.Accounts(in.AdminPassword, in.User, in.Password)
		if err != nil {
			return j, err
		}
		add("bind", "127.0.0.1")
		add("protected-mode", "yes")
		add("port", port)
		add("dir", sys.data) // some packages leave it to the working folder
		add("unixsocket", "/run/"+in.Kind+"/nova.sock")
		add("unixsocketperm", "700")
		j.settings = "include " + sys.base + "\n" + recipe.File(in.Kind, set) + who
		return j, nil
	case recipe.Postgres:
		add("listen_addresses", "127.0.0.1")
	default:
		add("bind-address", "127.0.0.1")
	}
	if in.AdminPassword != "" {
		return j, fault.Invalid("adminPassword", "This kind is administered through its local entrance.")
	}
	add("port", port)
	j.settings = recipe.File(in.Kind, set)
	j.account, err = recipe.Application(in.Kind, in.Database, in.User, in.Password, "localhost", "127.0.0.1")
	return j, err
}

func (h *helper) busy() (func(), error) {
	if !h.one.TryLock() {
		return nil, fault.New(409, "BUSY", "Another database is being installed or removed right now.", "Wait until it is finished.")
	}
	return h.one.Unlock, nil
}

func (h *helper) install(c *ops.Call, in InstallIn, s *rpc.Stream) (err error) {
	j, err := newJob(in, here())
	if err != nil {
		return err
	}
	free, err := h.busy()
	if err != nil {
		return err
	}
	defer free()
	notes, err := h.notes()
	if err != nil {
		return err
	}
	old := notes[in.Kind]
	if err := h.vacant(c, in.Kind, j.sys, old); err != nil {
		return err
	}
	l, err := ports.Table()
	if err != nil {
		return err
	}
	if slices.ContainsFunc(l, func(x ports.Listener) bool { return x.Port == in.Port }) {
		return fault.Spec("DBS-03-E2").With("port", in.Port)
	}
	now := entry{State: begun, Unit: j.sys.unit, Packages: old.Packages, Data: true}
	if err := h.set(in.Kind, &now); err != nil {
		return err
	}
	var broken []string
	defer func() {
		if err == nil {
			return
		}
		// The data can go: vacant has shown that there were none before.
		left := h.takeBack(context.WithoutCancel(c), j.sys, now, true)
		// Packages that are half done would stand in the way of all others.
		if left == nil && len(broken) > 0 {
			if left = dismiss(context.WithoutCancel(c), broken); left == nil {
				now.Packages = old.Packages
			}
		}
		if left == nil {
			left = h.set(in.Kind, now.rest())
		}
		if left != nil {
			c.Log.Warn("a failed installation was not taken back completely", "kind", in.Kind, "err", left)
		}
	}()
	step := func(n string) error { return errors.Join(c.Err(), s.Send(Step{Step: n})) }

	if err := step("packages"); err != nil {
		return err
	}
	came, err := fetch(c, j.sys.packages)
	if err != nil {
		broken = came
	}
	for _, n := range came {
		if !slices.Contains(now.Packages, n) {
			now.Packages = append(now.Packages, n)
		}
	}
	if err = errors.Join(err, h.set(in.Kind, &now)); err != nil {
		return fault.From(err)
	}
	if err := step("settings"); err != nil {
		return err
	}
	if j.sys, err = settle(c, j); err != nil {
		return told(err, "DBS-SETUP", "The database could not be set up.")
	}
	now.Unit = j.sys.unit
	if err := h.set(in.Kind, &now); err != nil {
		return err
	}
	if err := step("start"); err != nil {
		return err
	}
	if err := service(c, "RestartUnit", now.Unit, true); err != nil {
		return err
	}
	if err := listens(c, now.Unit, in.Port); err != nil {
		return err
	}
	now.State = ready // so that the local entrance finds it
	if err := h.set(in.Kind, &now); err != nil {
		return err
	}
	e, err := h.enter(c, Which{in.Kind, in.Port})
	if err != nil {
		return err
	}
	if j.account != "" {
		if err := step("account"); err != nil {
			return err
		}
		if _, err := e.script(c, j.account); err != nil {
			return told(err, "DBS-ACCOUNT", "The database runs, but the account could not be created. It was taken back.", in.Password)
		}
	}
	return s.Send(Step{Step: "done", Installed: &e.Found})
}

// vacant makes sure that nothing of somebody else is taken over, and that no
// data are there. Everything that a failed installation deletes depends on it.
func (h *helper) vacant(ctx context.Context, kind string, sys system, old entry) error {
	l, err := h.find(ctx)
	if err != nil {
		return err
	}
	taken := slices.ContainsFunc(l, func(f Found) bool { return f.Kind == kind && (f.Running || f.Cluster != "") })
	already := fault.New(409, "DBS-PRESENT", "This database is already installed on this server.", "Use the one that is there, or choose a container.")
	switch {
	case old.State == ready:
		return already
	case old.Data && (old.State == bare || present(kind)):
		// Also after a crash in the middle of an installation: whether somebody
		// uses it since then is not known here.
		return fault.New(409, "DBS-DATA-LEFT", "The data of an earlier database are still on this server.", "Remove the old data first, or choose a container.")
	case taken, old.State == "" && present(kind):
		return already
	}
	folders := []string{sys.data}
	if sys.data == "" { // the package would take over an old cluster
		folders, _ = filepath.Glob("/var/lib/postgresql/*/*")
	}
	for _, d := range folders {
		if !empty(d) {
			return fault.New(409, "DBS-DATA-LEFT", "There are data of an earlier database in "+d+".", "Move them away, or choose a container.").With("path", d)
		}
	}
	return nil
}

// settle sets up the folder of data if nothing did it before, and writes
// NOVA's own file of settings.
func settle(ctx context.Context, j job) (system, error) {
	sys := j.sys
	if j.in.Kind == recipe.Postgres && sys.unit == "" { // the clusters of Debian
		var err error
		if sys, err = debianCluster(ctx); err != nil {
			return sys, err
		}
	}
	if len(sys.setup) > 0 && empty(sys.data) {
		if _, err := apart(ctx, 2*time.Minute, sys.setup...); err != nil {
			return sys, err
		}
	}
	if j.in.Kind == recipe.Postgres && sys.data == filepath.Dir(sys.drop) {
		// Red Hat reads no folder of additions and lets nobody in with a
		// password. The cluster was made a moment ago and is NOVA's own.
		if err := place(sys.data+"/pg_hba.conf", "# Written by NOVA.\nlocal all all peer\nhost all all 127.0.0.1/32 scram-sha-256\nhost all all ::1/128 scram-sha-256\n", sys.account, 0o600); err != nil {
			return sys, err
		}
		if err := place(sys.data+"/postgresql.conf", "# Written by NOVA. The settings are in nova.conf; everything else has its default.\ninclude 'nova.conf'\n", sys.account, 0o600); err != nil {
			return sys, err
		}
	}
	// The file of Valkey and Redis holds fingerprints of passwords.
	if err := place(sys.drop, j.settings, sys.account, 0o640); err != nil {
		return sys, err
	}
	if sys.base == "" {
		return sys, nil
	}
	server := "/usr/bin/" + j.in.Kind + "-server"
	return sys, override(sys.unit, "# Written by NOVA. It is removed together with the database.\n[Service]\nExecStart=\nExecStart="+server+" "+sys.drop+" --supervised systemd --daemonize no\n")
}

// debianCluster finds the cluster that the package made, or makes one if the
// package was here already and its cluster was removed.
func debianCluster(ctx context.Context) (system, error) {
	v := onlyVersion()
	if v == "" {
		return system{}, fault.New(409, "DBS-SETUP", "The installed version of PostgreSQL was not recognised.", "Choose a container.")
	}
	if !exists("/etc/postgresql/" + v + "/main/postgresql.conf") {
		if _, err := apart(ctx, 2*time.Minute, "/usr/bin/pg_createcluster", v, "main"); err != nil {
			return system{}, err
		}
	}
	return clusterOf(v), nil
}

// onlyVersion is the main version of PostgreSQL, if there is exactly one.
func onlyVersion() string {
	l, _ := filepath.Glob("/usr/lib/postgresql/*/bin/postgres")
	if len(l) != 1 {
		return ""
	}
	if v := strings.Split(l[0], "/")[4]; numeral(v) {
		return v
	}
	return ""
}

func clusterOf(v string) system {
	return system{account: "postgres", unit: "postgresql@" + v + "-main.service", drop: "/etc/postgresql/" + v + "/main/conf.d/90-nova.conf"}
}

// service starts or stops a unit of the table and sets whether it starts with
// the machine.
func service(ctx context.Context, method, unit string, on bool) error {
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
	if gone(err) && !on {
		return nil
	}
	if err == nil && res != "done" {
		err = fault.New(502, "DBS-SERVICE", "The service of the database did not start or stop properly.", "Look at the log of "+unit+".").With("unit", unit).With("result", res)
	}
	// Clusters of Debian are switched by a file of their own, see takeBack.
	if err != nil || strings.HasPrefix(unit, "postgresql@") {
		return err
	}
	if on {
		return call("EnableUnitFiles", []string{unit}, false, false)
	}
	// Its file is missing if the packages went first.
	if err := call("DisableUnitFiles", []string{unit}, false); !gone(err) {
		return err
	}
	return nil
}

func gone(err error) bool {
	var e dbus.Error
	return units.Missing(err) || errors.As(err, &e) && (e.Name == "org.freedesktop.systemd1.NoSuchUnitFile" || e.Name == "org.freedesktop.DBus.Error.FileNotFound" || e.Name == "System.Error.ENOENT")
}

func overrides(unit string) string { return "/etc/systemd/system/" + unit + ".d" }

func override(unit, content string) error {
	if err := os.Mkdir(overrides(unit), 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	if err := os.Chmod(overrides(unit), 0o755); err != nil { // the helper's own mask is narrower
		return err
	}
	return place(overrides(unit)+"/90-nova.conf", content, "root", 0o644)
}

// listens waits until the port is open and proves that it is open for this
// server alone.
func listens(ctx context.Context, unit string, port int) error {
	for range 120 {
		l, err := ports.Scan()
		if err != nil {
			return err
		}
		there := false
		for _, e := range l {
			if e.Unit.Kind != "service" || e.Unit.Name != unit {
				continue
			}
			there = there || e.Port == port
			for _, a := range e.Addresses {
				if x, err := netip.ParseAddr(a); err != nil || !x.Unmap().IsLoopback() {
					return fault.New(502, "DBS-OPEN", "The database listened on more than this server, so it was stopped at once.", "Choose a container.").WithDetail(fmt.Sprintf("%s:%d", a, e.Port))
				}
			}
		}
		if there {
			return nil
		}
		select {
		case <-time.After(500 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return fault.New(502, "DBS-NOT-READY", "The database did not start properly. It was taken back.", "Look at the log of "+unit+".").With("unit", unit)
}

// ---- Removing --------------------------------------------------------------

var clusterUnit = regexp.MustCompile(`^postgresql@([0-9]{1,3})-main\.service$`)

// takeBack stops the service that NOVA installed and removes NOVA's files. The
// data go only if they are named.
func (h *helper) takeBack(ctx context.Context, sys system, e entry, data bool) error {
	if v := onlyVersion(); e.Unit == "" && sys.unit == "" && exists("/etc/postgresql/"+v+"/main/postgresql.conf") {
		e.Unit = clusterOf(v).unit // the package made it, and then something failed
	}
	if m := clusterUnit.FindStringSubmatch(e.Unit); m != nil {
		sys = clusterOf(m[1])
		if err := service(ctx, "StopUnit", sys.unit, false); err != nil {
			return err
		}
		if data && !exists("/usr/bin/pg_dropcluster") { // the packages went first
			return errors.Join(clear("/var/lib/postgresql/"+m[1]+"/main"), clear("/etc/postgresql/"+m[1]+"/main"))
		}
		if data {
			_, err := apart(ctx, 2*time.Minute, "/usr/bin/pg_dropcluster", "--stop", m[1], "main")
			return err
		}
		if err := unplace(sys.drop); err != nil {
			return err
		}
		return place("/etc/postgresql/"+m[1]+"/main/start.conf", "# Written by NOVA when the database was removed.\ndisabled\n", sys.account, 0o644)
	}
	if sys.unit == "" {
		return nil // the packages never arrived
	}
	if err := service(ctx, "StopUnit", sys.unit, false); err != nil {
		return err
	}
	if sys.base != "" {
		if err := unplace(overrides(sys.unit) + "/90-nova.conf"); err != nil {
			return err
		}
		_ = os.Remove(overrides(sys.unit)) // only if nobody else put something there
	}
	if err := unplace(sys.drop); err != nil || !data {
		return err
	}
	return clear(sys.data)
}

func (h *helper) remove(c *ops.Call, in RemoveIn) (out RemoveOut, err error) {
	sys, ok := here()[in.Kind]
	if !ok {
		return out, badKind()
	}
	free, err := h.busy()
	if err != nil {
		return out, err
	}
	defer free()
	notes, err := h.notes()
	if err != nil {
		return out, err
	}
	e, ok := notes[in.Kind]
	if !ok {
		return out, fault.New(403, "DBS-NOT-OURS", "NOVA did not install this database, so it does not remove it.", "Remove it with the package manager of the system.")
	}
	ctx := context.WithoutCancel(c) // what has begun is finished
	in.Data = in.Data && e.Data
	if e.State != bare || in.Data {
		if err := h.takeBack(ctx, sys, e, in.Data); err != nil {
			return out, told(err, "DBS-REMOVE", "The database could not be removed.")
		}
	}
	e.State, e.Data, out.Data = bare, e.Data && !in.Data, in.Data
	if err := h.set(in.Kind, e.rest()); err != nil {
		return out, err
	}
	if in.Packages {
		if err := dismiss(ctx, e.Packages); err != nil {
			out.PackagesWhy = fault.From(told(err, "DBS-PACKAGES", "")).Detail
		} else {
			e.Packages, out.Packages = nil, true
		}
	}
	return out, h.set(in.Kind, e.rest())
}
