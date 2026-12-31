package outside

import (
	"context"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// Apt tells whether this system uses apt (or dnf).
func Apt() bool { return exists("/usr/bin/apt-get") }

var packageName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+._-]{0,100}$`)

// Packages lists all that are on this system, with the mark of the transaction
// that brought them; only rpm has one.
func Packages(ctx context.Context) (map[string]string, error) {
	argv := []string{"/usr/bin/dpkg-query", "--show", "--showformat=${db:Status-Status} ${Package}\\n"}
	if !Apt() {
		argv = []string{"/usr/bin/rpm", "--query", "--all", "--queryformat", "installed %{NAME} %{INSTALLTID}\\n"}
	}
	out, err := Ask(ctx, argv)
	if err != nil {
		return nil, err
	}
	l := map[string]string{}
	for s := range strings.Lines(out) {
		// Also those that an error left half done.
		if w := strings.Fields(s); len(w) >= 2 && w[0] != "not-installed" && w[0] != "config-files" && packageName.MatchString(w[1]) {
			l[w[1]] = strings.Join(w[2:], "")
		}
	}
	return l, nil
}

// Ask runs a program that only looks, without any rights.
func Ask(ctx context.Context, argv []string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cred, err := Credential("nobody")
	if err != nil {
		return "", err
	}
	out := &Tail{Most: 4 << 20}
	err = Child(ctx, cred, Command{Path: argv[0], Args: argv[1:]}, nil, out)
	return string(out.B), err
}

// Planned reads what apt says it would install.
func Planned(said string) map[string]bool {
	l := map[string]bool{}
	for s := range strings.Lines(said) {
		if w := strings.Fields(s); len(w) >= 2 && w[0] == "Inst" {
			n, _, _ := strings.Cut(w[1], ":") // the architecture
			l[n] = true
		}
	}
	return l
}

// Ours are the new packages that this installation brought. Somebody else may
// have installed something at the same time, for example while apt waited for
// its turn, and that must never be removed again. In doubt a
// package stays. plan is nil where the transaction tells it.
func Ours(before, after map[string]string, plan map[string]bool, names []string) []string {
	var l []string
	for n, tid := range after {
		if _, old := before[n]; old {
			continue
		}
		mine := plan[n]
		if plan == nil {
			mine = tid != "" && slices.ContainsFunc(names, func(m string) bool {
				_, old := before[m]
				return !old && after[m] == tid
			})
		}
		if mine {
			l = append(l, n)
		}
	}
	slices.Sort(l)
	return l
}

// Fetch installs packages and tells which ones came, also if
// it failed.
func Fetch(ctx context.Context, names []string) ([]string, error) {
	before, err := Packages(ctx)
	if err != nil {
		return nil, err
	}
	var plan map[string]bool
	argv := []string{"/usr/bin/dnf", "--assumeyes", "--quiet", "--setopt=install_weak_deps=False", "install"}
	if Apt() {
		wait := []string{"/usr/bin/apt-get", "--quiet", "--yes", "-o", "DPkg::Lock::Timeout=120"}
		// A source of somebody else that does not answer is no reason to stop.
		_, _ = Run(ctx, 5*time.Minute, As{}, append(slices.Clone(wait), "update")...)
		// Nothing is ever removed to make room.
		what := append([]string{"--no-install-recommends", "--no-remove", "-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold", "install"}, names...)
		said, err := Ask(ctx, append([]string{"/usr/bin/apt-get", "--simulate"}, what...))
		if err != nil {
			return nil, err
		}
		plan, argv = Planned(said), append(wait, what...)
	} else {
		argv = append(argv, names...)
	}
	_, failed := Run(ctx, 15*time.Minute, As{}, argv...)
	after, err := Packages(context.WithoutCancel(ctx)) // what came is always written down
	came := Ours(before, after, plan, names)
	if failed != nil {
		return came, failed
	}
	return came, err
}

// Dismiss removes packages that Fetch brought, on Debian also their settings
// if purge is set. dpkg and rpm refuse if something else needs them by now; apt
// and dnf would remove that as well.
func Dismiss(ctx context.Context, names []string, purge bool) error {
	if len(names) == 0 {
		return nil
	}
	for _, n := range names {
		if !packageName.MatchString(n) {
			return fault.Invalid("packages", "The note about the packages is damaged.")
		}
	}
	argv := []string{"/usr/bin/rpm", "--erase"}
	if Apt() {
		argv = []string{"/usr/bin/dpkg", "--remove"}
		if purge {
			argv[1] = "--purge"
		}
	}
	_, err := Run(ctx, 5*time.Minute, As{}, append(argv, names...)...)
	return err
}
