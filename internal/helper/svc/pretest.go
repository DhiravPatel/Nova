package svc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

// test is a fixed command by which a program checks its own settings. Nothing
// in it comes from a request.
type test struct {
	name     string   // for people
	programs []string // of the service
	paths    []string // the first that exists is called
	args     []string
	config   string // the settings that are checked
}

var tests = []test{
	{"nginx", []string{"nginx"}, []string{"/usr/sbin/nginx", "/usr/bin/nginx"}, []string{"-t", "-q"}, "/etc/nginx/nginx.conf"},
	{"Apache", []string{"apache2", "apachectl"}, []string{"/usr/sbin/apache2ctl"}, []string{"configtest"}, "/etc/apache2/apache2.conf"},
	{"Apache", []string{"httpd"}, []string{"/usr/sbin/httpd"}, []string{"-t"}, "/etc/httpd/conf/httpd.conf"},
	{"SSH", []string{"sshd"}, []string{"/usr/sbin/sshd"}, []string{"-t"}, "/etc/ssh/sshd_config"},
	{"HAProxy", []string{"haproxy"}, []string{"/usr/sbin/haproxy"}, []string{"-c", "-q", "-f", "/etc/haproxy/haproxy.cfg"}, "/etc/haproxy/haproxy.cfg"},
	{"The name server", []string{"named"}, []string{"/usr/bin/named-checkconf", "/usr/sbin/named-checkconf"}, nil, "/etc/bind/named.conf"},
	{"Caddy", []string{"caddy"}, []string{"/usr/bin/caddy"}, []string{"validate", "--config", "/etc/caddy/Caddyfile"}, "/etc/caddy/Caddyfile"},
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// testOf finds the check for a service, or nil if none fits. A service that
// uses other settings than the usual ones is not tested: the answer would be
// about the wrong file.
func testOf(u *units.Unit, argv []string) (*test, string) {
	for i := range tests {
		t := &tests[i]
		if !slices.ContainsFunc(u.Programs, func(p string) bool { return slices.Contains(t.programs, path.Base(p)) }) || !exists(t.config) {
			continue
		}
		for _, a := range argv[min(1, len(argv)):] {
			if i := strings.IndexByte(a, '='); i >= 0 {
				a = a[i+1:]
			}
			if strings.HasPrefix(a, "/") && a != t.config && !strings.HasSuffix(a, ".pid") && !strings.HasPrefix(a, "/run/") {
				return nil, ""
			}
		}
		for _, p := range t.paths {
			if exists(p) {
				return t, p
			}
		}
	}
	return nil, ""
}

var lineForms = []*regexp.Regexp{
	regexp.MustCompile(`(/[^\s:\]\[]+)[:\s]+line (\d+)`), // sshd
	regexp.MustCompile(`line (\d+) of (/[^\s:]+)`),       // Apache
	regexp.MustCompile(`(/[^\s:\]\[]+):(\d+)`),           // nginx, HAProxy, Caddy, named
}

// Where looks for the first complaint about a file in what a program said, and
// for its place. No such program offers the line in another form.
func Where(out string) (file, line, text string) {
	for l := range strings.Lines(out) {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		if text == "" {
			text = l
		} else if line != "" && strings.HasSuffix(text, ":") { // Apache gives the reason on the next line
			text += " " + l
		}
		for i, r := range lineForms {
			if m := r.FindStringSubmatch(l); m != nil && line == "" {
				file, line = m[1], m[2]
				if i == 1 {
					file, line = m[2], m[1]
				}
				text = l
			}
		}
	}
	if len(text) > 300 {
		text = strings.ToValidUTF8(text[:300], "") + "…"
	}
	return file, line, text
}

// mistake tells people about the first complaint.
func mistake(name, out string) *fault.Fault {
	f := fault.Spec("SVC-02-E1")
	file, line, first := Where(out)
	f.Message = name + " would not start again: its settings contain an error."
	if line != "" {
		f.Message = fmt.Sprintf("%s would not start again: line %s contains an error.", name, line)
		f = f.With("file", file).With("line", line)
	}
	return f.WithDetail(first)
}

type property struct {
	Name  string
	Value dbus.Variant
}
type start struct {
	Path   string
	Args   []string
	Ignore bool
}

// check runs the test as a short unit of systemd, not as a child of the
// helper: these programs open sockets to look at their addresses, and the
// helper has no network. tested is false if no test exists or could run.
func check(ctx context.Context, b *units.Bus, u *units.Unit) (tested bool, err error) {
	argv, _ := b.Args(ctx, u.Name)
	t, program := testOf(u, argv)
	if t == nil {
		return false, nil
	}
	dir, err := os.MkdirTemp("/run", "nova-check-")
	if err != nil {
		return false, nil
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "out")
	if err := os.WriteFile(out, nil, 0o600); err != nil {
		return false, nil
	}
	v := func(x any) dbus.Variant { return dbus.MakeVariant(x) }
	name := filepath.Base(dir) + ".service"
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	err = b.Transient(ctx, name, []property{
		{"Description", v("NOVA: test of the settings of " + u.Name)}, {"Type", v("oneshot")}, {"CollectMode", v("inactive-or-failed")},
		{"ExecStart", v([]start{{program, append([]string{program}, t.args...), false}})},
		{"Environment", v([]string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"})},
		{"TimeoutStartUSec", v(uint64(15_000_000))}, {"NoNewPrivileges", v(true)}, {"ProtectSystem", v("full")},
		{"StandardInput", v("null")}, {"StandardOutputFile", v(out)}, {"StandardErrorFile", v(out)},
	}, []struct {
		Name  string
		Props []property
	}{})
	var bad *units.JobError
	if err == nil {
		return true, nil
	}
	if !errors.As(err, &bad) || bad.Result != "failed" {
		return false, nil
	}
	f, err := os.ReadFile(out)
	if err != nil || len(f) == 0 {
		return false, nil // it could not even begin; that says nothing about the settings
	}
	if len(f) > 64<<10 {
		f = f[:64<<10]
	}
	return true, mistake(t.name, string(f))
}
