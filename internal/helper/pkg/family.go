package pkg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
)

// system calls programs. Tests answer with recordings.
type system interface {
	// ask runs a program that only looks, without any rights.
	ask(ctx context.Context, argv ...string) (string, error)
	// run calls a program with full rights and the network, as a short service
	// of systemd. account "" is root.
	run(ctx context.Context, limit time.Duration, account string, argv ...string) (string, error)
}

type real struct{}

func (real) ask(ctx context.Context, argv ...string) (string, error) { return outside.Ask(ctx, argv) }
func (real) run(ctx context.Context, limit time.Duration, account string, argv ...string) (string, error) {
	return outside.Run(ctx, limit, outside.As{Account: account}, argv...)
}

// family is a kind of package manager.
type family interface {
	name() string
	state(ctx context.Context) (*pkgapi.State, error)
	installed(ctx context.Context) ([]pkgapi.Installed, error)
	// present is every package on this server with its version.
	present(ctx context.Context) (map[string]string, error)
	updates(ctx context.Context) ([]pkgapi.Update, error)
	search(ctx context.Context, words, names []string) ([]pkgapi.Found, error)
	changes(ctx context.Context, name string) ([]pkgapi.Change, error)
	refresh(ctx context.Context) (pkgapi.Refreshed, error)
	// plan asks the package manager what it would do.
	plan(ctx context.Context, in pkgapi.PreviewIn) (*pkgapi.Plan, error)
	// words are the arguments that carry out exactly this plan; only tells
	// whether to only fetch, or to only simulate.
	words(p *pkgapi.Plan, w pkgapi.ApplyIn, how string) []string
	// sim runs a simulation; "no" to its question is no error.
	sim(ctx context.Context, argv []string) (string, error)
	// parents are the installed packages that need one.
	parents(ctx context.Context, name string) []string
	// read takes the plan out of what a simulation said.
	read(said string) (install, update, remove []pkgapi.Part)
	// files lists what packages have on the disk.
	files(ctx context.Context, names []string) (map[string][]string, error)
	sources(ctx context.Context) ([]pkgapi.Source, error)
	sources0() ([]place, error)
	sourceFiles() sourceFiles
}

// How a plan is carried out.
const (
	simulate = "simulate"
	fetch    = "fetch"
	carry    = "carry"
)

// at is a path of the system, below another folder in tests.
type at string

func (r at) path(p string) string { return filepath.Join(string(r)+"/", p) }
func (r at) exists(p string) bool { _, err := os.Stat(r.path(p)); return err == nil }
func (r at) read(p string) string { b, _ := os.ReadFile(r.path(p)); return string(b) }
func (r at) time(p string) time.Time {
	st, err := os.Stat(r.path(p))
	if err != nil {
		return time.Time{}
	}
	return st.ModTime()
}

func detect(s system) (family, error) {
	switch {
	case exists("/usr/bin/apt-get"):
		return &apt{s: s}, nil
	case exists("/usr/bin/dnf"):
		return &dnf{s: s}, nil
	}
	return nil, fault.Unsupported("A package manager that NOVA knows (apt or dnf)")
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// osName is the system for people, and its code name and number.
func (r at) osName() (pretty, code, number, id string) {
	for l := range strings.Lines(r.read("/etc/os-release")) {
		k, v, _ := strings.Cut(strings.TrimSpace(l), "=")
		v = strings.Trim(v, `"'`)
		switch k {
		case "PRETTY_NAME":
			pretty = v
		case "VERSION_CODENAME":
			code = v
		case "VERSION_ID":
			number = v
		case "ID":
			id = v
		}
	}
	return pretty, code, number, id
}

func latest(l ...time.Time) time.Time {
	return slices.MaxFunc(l, func(a, b time.Time) int { return a.Compare(b) })
}

// said is the text of a program that ended with an error.
func said(out string, err error) string {
	var x *outside.ExitError
	if errors.As(err, &x) && x.Said != "" && !strings.Contains(out, x.Said) {
		out += "\n" + x.Said
	}
	return out
}

// complaint is the part of a package manager's answer that names the reason.
func complaint(out string) string {
	var l []string
	for s := range strings.Lines(out) {
		s = strings.TrimSpace(s)
		if strings.HasPrefix(s, "E: ") || strings.HasPrefix(s, "Error") || strings.HasPrefix(s, "- ") || strings.HasPrefix(s, "Problem") || strings.Contains(s, "Depends:") || strings.Contains(s, "No match for") || strings.Contains(s, "No package") {
			l = append(l, s)
		}
	}
	if len(l) == 0 {
		l = []string{strings.TrimSpace(out)}
	}
	s := strings.Join(l, "\n")
	if len(s) > 1500 {
		s = strings.ToValidUTF8(s[len(s)-1500:], "")
	}
	return s
}

// tooSlow: a program that was ended because of its time said nothing about the
// packages, so this must not look like an answer.
func tooSlow(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return fault.New(504, "PKG-SLOW", "The package manager did not answer in time.", "The server may be very busy. Try again in a moment. Nothing was changed.")
	}
	return nil
}

func cannot(out string) error {
	if strings.Contains(out, "Unable to locate package") || strings.Contains(out, "was not found") || strings.Contains(out, "No match for argument") || strings.Contains(out, "has no installation candidate") || strings.Contains(out, "Unable to find a match") {
		return fault.New(404, "PKG-UNKNOWN", "The package sources do not offer this package or this version any more.", "Check for updates, then look again.").WithDetail(complaint(out))
	}
	if strings.Contains(out, "protected packages") {
		return fault.Spec("PKG-02-E2").WithDetail(complaint(out))
	}
	return fault.New(409, "PKG-CANNOT", "The package manager finds no way to do this.", "The details name the packages that do not fit together.").WithDetail(complaint(out))
}
