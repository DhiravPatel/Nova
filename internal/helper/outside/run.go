package outside

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/nova-desktop/nova/internal/modules/svc/units"
)

type property struct {
	Name  string
	Value dbus.Variant
}
type start struct {
	Path   string
	Args   []string
	Ignore bool
}

var fixed = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C.UTF-8", "DEBIAN_FRONTEND=noninteractive", "NEEDRESTART_SUSPEND=1"}

const mostSaid = 256 << 10

// As says with which rights and surroundings Run calls a program.
type As struct {
	Account string // "" is root
	// Like is a service whose environment the program gets, so that a web
	// server tests its settings with the values that it runs with.
	Like string
	// Over shows a file in the place of another one, only to this program, so
	// that new settings can be tested at their own place before they are saved.
	// The key is the place, the value the new file.
	Over map[string]string
	// In is what the program reads from its input.
	In string
}

// bound is a place of systemd's setting BindReadOnlyPaths.
type bound struct {
	From, To string
	Maybe    bool
	Flags    uint64
}

// Run calls a program with fixed words as a short service of systemd. The helper has no network and few rights over the
// kernel, which is right, and package managers and web servers need both. It
// is not cut off when the caller goes away: a package manager that is killed
// leaves a system behind that needs repair. said is all that the program wrote.
func Run(ctx context.Context, limit time.Duration, as As, argv ...string) (said string, err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit+30*time.Second)
	defer cancel()
	b, err := units.OpenRoot(ctx)
	if err != nil {
		return "", err
	}
	defer b.Close()
	dir, err := os.MkdirTemp("/run", "nova-run-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "out") // systemd opens it as root
	if err := os.WriteFile(out, nil, 0o600); err != nil {
		return "", err
	}
	v := func(x any) dbus.Variant { return dbus.MakeVariant(x) }
	name := filepath.Base(dir) + ".service"
	all := func() string {
		s, _ := os.ReadFile(out)
		if len(s) > mostSaid {
			s = s[len(s)-mostSaid:]
		}
		return strings.ToValidUTF8(strings.TrimSpace(string(s)), "")
	}
	props := []property{
		{"Description", v("NOVA: " + filepath.Base(argv[0]))}, {"Type", v("exec")}, {"RemainAfterExit", v(true)},
		{"ExecStart", v([]start{{argv[0], argv, false}})}, {"RuntimeMaxUSec", v(uint64(limit.Microseconds()))},
		{"StandardInput", v("null")}, {"StandardOutputFile", v(out)}, {"StandardErrorFileToAppend", v(out)},
	}
	env := fixed
	if as.Account == "" || as.Account == "root" {
		env = append([]string{"HOME=/root"}, fixed...)
	} else { // systemd sets HOME
		props = append(props, property{"User", v(as.Account)}, property{"NoNewPrivileges", v(true)})
	}
	if as.In != "" {
		props[slices.IndexFunc(props, func(p property) bool { return p.Name == "StandardInput" })].Value = v("data")
		props = append(props, property{"StandardInputData", v([]byte(as.In))})
	}
	if len(as.Over) > 0 {
		l := []bound{}
		for to, from := range as.Over {
			l = append(l, bound{From: from, To: to})
		}
		props = append(props, property{"BindReadOnlyPaths", v(l)})
	}
	if as.Like != "" {
		more, files := surroundings(ctx, b, as.Like)
		env = append(slices.Clone(env), more...)
		if files.Value() != nil {
			props = append(props, property{"EnvironmentFiles", files})
		}
	}
	props = append(props, property{"Environment", v(env)})
	err = b.Transient(ctx, name, props, []struct {
		Name  string
		Props []property
	}{})
	// A program that ends with an error at once can do so before systemd has
	// reported its start. That is the answer of the program and no failure to
	// call it.
	var job *units.JobError
	if errors.As(err, &job) {
		if u, err2 := b.Get(ctx, name, false); err2 == nil && u.Result == "exit-code" && !uncalled(u) {
			err = nil // the loop below reads the result
		}
	}
	defer func() {
		_, _ = b.Act(ctx, "StopUnit", name)
		_ = b.ResetFailed(ctx, name)
	}()
	for wait := 10 * time.Millisecond; err == nil; wait = min(2*wait, 300*time.Millisecond) {
		var u *units.Unit
		if u, err = b.Get(ctx, name, false); err != nil {
			break
		}
		switch {
		case u.Active == "active" && u.Sub == "exited":
			return all(), nil
		case uncalled(u):
			return all(), errors.New(filepath.Base(argv[0]) + " could not be called: " + strconv.Itoa(u.ExitCode))
		case u.Active == "failed" || u.Active == "inactive":
			s := all()
			return s, &ExitError{errors.New(filepath.Base(argv[0]) + " " + u.Result), s[max(0, len(s)-1000):]}
		}
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			err = ctx.Err()
		}
	}
	return all(), err
}

// uncalled: systemd itself gave up before the program began. It has the
// numbers from 200 for this; programs use 255 at most beside the small ones.
func uncalled(u *units.Unit) bool {
	return u.Result == "exit-code" && u.ExitCode >= 200 && u.ExitCode < 250
}

// surroundings are the environment of a service and the files with more of it.
func surroundings(ctx context.Context, b *units.Bus, unit string) (env []string, files dbus.Variant) {
	const systemd = "org.freedesktop.systemd1"
	var p dbus.ObjectPath
	if b.Conn().Object(systemd, "/org/freedesktop/systemd1").CallWithContext(ctx, systemd+".Manager.LoadUnit", 0, unit).Store(&p) != nil {
		return nil, files
	}
	get := func(name string) (x dbus.Variant) {
		_ = b.Conn().Object(systemd, p).CallWithContext(ctx, "org.freedesktop.DBus.Properties.Get", 0, systemd+".Service", name).Store(&x)
		return x
	}
	env, _ = get("Environment").Value().([]string)
	return env, get("EnvironmentFiles")
}
