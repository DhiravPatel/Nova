package web

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	units90 = "/etc/systemd/system"
	// adminSocket is Caddy's door for new settings. By default it is a port that
	// every account of the server may use, and whoever uses it can replace all
	// settings. Only Caddy's own account and root enter this folder.
	adminSocket = "/run/caddy/admin.sock"
	caddyUnit   = "# Written by NOVA: only Caddy itself and root reach its door for new settings.\n[Service]\nRuntimeDirectory=caddy\nRuntimeDirectoryMode=0700\n# No copy of all settings at a known place, where a link in a site could reach it.\nEnvironment=XDG_CONFIG_HOME=/dev/null\n"
	// waitUnit keeps the package from starting the web server with its welcome
	// page, before NOVA's settings are there.
	waitUnit = "# Written by NOVA while it installs this web server.\n[Unit]\nConditionPathExists=/run/nova/web-server-may-start\n"
)

// nginxConf replaces the one of Red Hat, which holds the welcome page itself.
const nginxConf = `# Written by NOVA. The file of the package comes back if NOVA gives this web
# server away.
user nginx;
worker_processes auto;
error_log /var/log/nginx/error.log notice;
pid /run/nginx.pid;
include /usr/share/nginx/modules/*.conf;
events {
    worker_connections 1024;
}
http {
    include /etc/nginx/mime.types;
    default_type application/octet-stream;
    sendfile on;
    tcp_nopush on;
    keepalive_timeout 65;
    access_log /var/log/nginx/access.log;
    include /etc/nginx/conf.d/*.conf;
}
`

func dropIn(srv server) string { return filepath.Join(units90, srv.unit+".d", "90-nova.conf") }

func (h *helper) install(c *ops.Call, in api.InstallIn, s *rpc.Stream) (err error) {
	free, err := h.settled(c)
	if err != nil {
		return err
	}
	defer free()
	n, err := h.note()
	if err != nil {
		return err
	}
	if err := h.vacate(c, n); err != nil {
		return err
	}
	l, err := h.look(c, struct{}{})
	if err != nil {
		return err
	}
	if len(l.Holders) > 0 {
		return fault.New(409, "DOM-PORTS", "Port "+fmt.Sprint(l.Holders[0].Port)+" is already used by "+l.Holders[0].Program+".", "Stop this program, or let NOVA add its addresses to it.").With("holders", l.Holders)
	}
	if !slices.Contains(l.Offers, in.Kind) {
		return fault.New(409, "DOM-NOT-OFFERED", "This web server cannot be installed on this server now.", "Look for web servers again.")
	}
	srv := h.table[in.Kind]
	// Everything that a failure deletes must have come with this installation.
	if fresh, err := os.ReadDir(srv.tree); err == nil && len(fresh) > 0 {
		return fault.New(409, "DOM-LEFT", "Settings of an earlier web server are still in "+srv.tree+".", "Move them away and try again.").With("path", srv.tree)
	}
	n = note{Kind: in.Kind, Role: api.Replace, Installed: true, Certificates: map[string]string{}}
	if err := h.write(noteFile, n); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = broken(err, h.uninstall(context.WithoutCancel(c), srv, n, true))
		}
	}()
	step := func(name string) error { return errors.Join(c.Err(), s.Send(api.Step{Step: name})) }

	if err := step("packages"); err != nil {
		return err
	}
	if err := h.dropIn(c, srv, waitUnit); err != nil {
		return err
	}
	came, err := outside.Fetch(c, srv.packages)
	n.Packages = came
	if err = errors.Join(err, h.write(noteFile, n)); err != nil {
		return told(err, "DOM-PACKAGES", "The packages of the web server could not be installed.")
	}

	if err := step("settings"); err != nil {
		return err
	}
	if err := h.welcome(c, srv, &n); err != nil {
		return err
	}
	if err := h.selinux(c, &n); err != nil {
		return err
	}
	gid, err := h.group(c, srv)
	if err != nil {
		return err
	}
	if err := h.regroup(gid); err != nil {
		return err
	}
	u, err := h.sys.Unit(c, srv.unit)
	if err != nil {
		return err
	}
	if b, err := h.test(c, srv, u); err != nil {
		return err
	} else if b != nil {
		return unhealthy(b.Text).With("file", b.File).With("line", b.Line)
	}

	if err := step("start"); err != nil {
		return err
	}
	// It may be a service that the system started with the package.
	if err := errors.Join(h.sys.Enable(c, srv.unit, true), h.sys.Act(c, "RestartUnit", srv.unit)); err != nil {
		return unhealthy(err.Error())
	}
	if err := errors.Join(h.runs(c, srv), h.quiet(srv)); err != nil {
		return err
	}
	if err := c.Err(); err != nil {
		return err
	}
	if n.Certificates, err = h.inForce(); err != nil {
		return err
	}
	n.Ready = true
	if err := h.write(noteFile, n); err != nil {
		n.Ready = false
		return err
	}
	return s.Send(api.Step{Step: "done", Done: true})
}

// quiet proves that a fresh web server opened no door: no site is there yet,
// and settings come through the socket alone.
func (h *helper) quiet(srv server) error {
	l, err := h.sys.Ports()
	if err != nil {
		return err
	}
	for _, e := range l {
		if e.Unit.Kind == "service" && e.Unit.Name == srv.unit {
			return fault.New(502, "DOM-OPEN", "The new web server opened a port that NOVA did not ask for, so it was taken back.", "Look at its settings.").With("port", e.Port)
		}
	}
	return nil
}

// dropIn adds to the unit of the package; "" takes it out again.
func (h *helper) dropIn(ctx context.Context, srv server, text string) error {
	p := dropIn(srv)
	if text == "" {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		_ = os.Remove(filepath.Dir(p)) // only if nobody else put something there
	} else {
		if err := folder(filepath.Dir(p), 0o755, 0); err != nil {
			return err
		}
		if err := safety.Place(p, []byte(text), 0o644, -1, -1); err != nil {
			return err
		}
	}
	return h.sys.Enable(ctx, srv.unit, false)
}

// welcome puts NOVA's settings in the place of the welcome page, whose file is
// kept, and lets the web server start.
func (h *helper) welcome(ctx context.Context, srv server, n *note) error {
	if err := folder(h.at("parked"), 0o700, 0); err != nil {
		return err
	}
	l, err := h.layoutOf(ctx, srv, *n)
	if err != nil {
		return err
	}
	if srv.kind == entrance.Caddy {
		if err := h.storage(ctx, srv); err != nil {
			return err
		}
	}
	n.Start = srv.start
	unit := ""
	if srv.kind != entrance.Caddy {
		if n.Added, err = drop(srv); err != nil {
			return err
		}
	}
	if err := h.write(noteFile, n); err != nil {
		return err
	}
	if err := os.Rename(srv.start, h.parked(srv.start)); err != nil {
		return err
	}
	include := h.lang.include(srv.kind, l)
	if srv.kind == entrance.Caddy {
		unit = caddyUnit
		err = safety.Place(srv.first, include, 0o644, -1, -1)
	} else {
		if srv.start == srv.first {
			err = safety.Place(srv.first, []byte(nginxConf), 0o644, -1, -1)
		}
		err = errors.Join(err, safety.Place(n.Added, include, 0o644, -1, -1))
	}
	return errors.Join(err, h.dropIn(ctx, srv, unit))
}

// storage gives Caddy a place for its own keys that nobody can guess, for the
// day when it gets certificates by itself. The Caddyfile can be read through a
// link in a site, so it only names the folder with this file.
func (h *helper) storage(ctx context.Context, srv server) error {
	gid, err := h.group(ctx, srv)
	if err != nil {
		return err
	}
	if err := folder(h.at("global"), mode(gid, 0o750, 0o700), gid); err != nil {
		return err
	}
	text := "# Written by NOVA. This name is secret: whoever knows it and may write in the\n# folder of a site can read the keys there through a link.\nstorage file_system /var/lib/caddy/nova-" + secret() + "\n"
	return errors.Join(put(h.at("global", "storage-"+secret()+".caddy"), []byte(text), mode(gid, 0o640, 0o600), gid), safety.SyncDir(h.at("global")))
}

// uninstall takes an installation back that did not become ready. The
// packages go only in the run that brought them: later they may belong to
// somebody else.
func (h *helper) uninstall(ctx context.Context, srv server, n note, packages bool) error {
	if u, err := h.sys.Unit(ctx, srv.unit); err == nil && u.Active != "inactive" && packages {
		if err := h.sys.Act(ctx, "StopUnit", srv.unit); err != nil {
			return err
		}
	}
	if n.Start != "" && exists(h.parked(n.Start)) {
		if err := os.Rename(h.parked(n.Start), n.Start); err != nil {
			return err
		}
	}
	if slices.Contains(srv.drops, n.Added) {
		if err := os.Remove(n.Added); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := h.selinuxBack(ctx, n); err != nil {
		return err
	}
	if packages {
		if err := outside.Dismiss(ctx, n.Packages, true); err != nil {
			return err
		}
	}
	if err := h.dropIn(ctx, srv, ""); err != nil {
		return err
	}
	_ = os.Remove(h.at("parked")) // empty now
	return errors.Join(os.RemoveAll(h.at("global")), os.Remove(h.at(noteFile)))
}

// told turns the failure of a program into a fault with its last words.
func told(err error, code, message string) error {
	var x *outside.ExitError
	if !errors.As(err, &x) {
		return err
	}
	return fault.New(502, code, message, "Read the words of the system in the details.").WithDetail(x.Said)
}

// ---- SELinux -----------------------------------------------------------------

// On Red Hat, the web server may by default neither open connections to
// applications nor speak with NOVA's gate. The first has a switch of the
// system. The second needs a module of rules, which is installed with the first
// state that has a gate.
//
// The module gives the gate's folder a type of its own, so that the web server
// may write to this socket and to no other one in /run. The other half cannot
// be so narrow: the gate has no domain of its own, but runs like every program
// without rules (unconfined_service_t), so connecting to those is allowed too.
// It counts only together with the right to write to the socket's file; what
// remains are abstract sockets of such services, which have no file.
const (
	seSwitch = "httpd_can_network_connect"
	seModule = "nova-entrance"
	seRule   = `(type nova_gate_run_t)
(roletype object_r nova_gate_run_t)
(typeattributeset file_type (nova_gate_run_t))
(filecon "/run/nova-gate(/.*)?" any (system_u object_r nova_gate_run_t ((s0) (s0))))
(filecon "/var/run/nova-gate(/.*)?" any (system_u object_r nova_gate_run_t ((s0) (s0))))
(allow httpd_t nova_gate_run_t (dir (getattr search)))
(allow httpd_t nova_gate_run_t (sock_file (getattr write)))
(allow httpd_t unconfined_service_t (unix_stream_socket (connectto)))
`
)

// selinux lets the web server reach applications.
func (h *helper) selinux(ctx context.Context, n *note) error {
	b, err := os.ReadFile(seFolder + "/booleans/" + seSwitch)
	if errors.Is(err, fs.ErrNotExist) || strings.HasPrefix(string(b), "1") {
		return nil
	}
	if err != nil {
		return err
	}
	n.SELinux = append(n.SELinux, seSwitch)
	if err := h.write(noteFile, n); err != nil {
		return err
	}
	_, err = h.sys.Run(ctx, 2*time.Minute, outside.As{}, "/usr/sbin/setsebool", "-P", seSwitch, "on")
	return err
}

// selinuxGate installs the module, once, if a site needs the gate.
func (h *helper) selinuxGate(ctx context.Context, n *note, s *entrance.State) error {
	gate := slices.ContainsFunc(s.Sites, func(x entrance.Site) bool { return x.NeedsGate() })
	if !gate || slices.Contains(n.SELinux, seModule) || !exists(seFolder+"/enforce") {
		return nil
	}
	n.SELinux = append(n.SELinux, seModule)
	if err := h.write(noteFile, n); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("/run", "nova-se-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, seModule+".cil") // the name of the file is that of the module
	if err := os.WriteFile(p, []byte(seRule), 0o600); err != nil {
		return err
	}
	if _, err := h.sys.Run(ctx, 2*time.Minute, outside.As{}, "/usr/sbin/semodule", "-i", p); err != nil {
		return err
	}
	_, err = h.sys.Run(ctx, time.Minute, outside.As{}, "/usr/sbin/restorecon", "-R", filepath.Dir(h.layout.GateSocket))
	return err
}

func (h *helper) selinuxBack(ctx context.Context, n note) (err error) {
	for _, s := range n.SELinux {
		switch s {
		case seSwitch:
			_, err = h.sys.Run(ctx, 2*time.Minute, outside.As{}, "/usr/sbin/setsebool", "-P", seSwitch, "off")
		case seModule:
			_, err = h.sys.Run(ctx, 2*time.Minute, outside.As{}, "/usr/sbin/semodule", "-r", seModule)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
