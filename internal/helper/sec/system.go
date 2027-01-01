package sec

import (
	"context"
	"io/fs"
	"net/netip"
	"os"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/helper/sec/fw"
	"github.com/nova-desktop/nova/internal/modules/prv/ports"
)

// system is what this package needs from the server. Tests replace parts.
type system struct {
	root string // "/" on a server; tests use a folder
	sys  accounts.Reader

	// run calls a program with the helper's own, narrow rights.
	run func(ctx context.Context, stdin string, argv ...string) (string, error)
	// big calls one through systemd, because it needs more than the helper has.
	big func(ctx context.Context, argv ...string) (string, error)
	// again has a unit start again and waits for the result. load has a unit
	// running without touching one that runs.
	again  func(ctx context.Context, unit string) error
	load   func(ctx context.Context, unit string) error
	reload func(ctx context.Context, unit string) error
	// active are the units of a list that run.
	active    func(ctx context.Context, units ...string) ([]string, error)
	links     func() ([]fw.Link, error)
	listeners func() ([]ports.Entry, error)
	// peers are the other ends of open connections to some ports.
	peers func(ports []int) ([]netip.Addr, error)
	// signedIn are the origins of people who are signed in by SSH now.
	signedIn func() ([]netip.Addr, error)
	full     func(context.Context) (map[string][]string, error)
	now      func() time.Time
}

const mostOutput = 24 << 20

// child runs a program of the system: by its full path, with separate words,
// without a shell, with a fixed environment and a time limit.
func child(ctx context.Context, stdin string, argv ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out := &capped{}
	err := outside.Child(ctx, nil, outside.Command{Path: argv[0], Args: argv[1:], Env: []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "TZ=UTC"}, Stdin: stdin}, nil, out)
	if err == nil && out.over {
		err = fault.New(500, "SEC-TOO-LONG", "The answer of a program of the system was too long.", "Look at the details.").WithDetail(argv[0])
	}
	return out.b.String(), err
}

type capped struct {
	b    strings.Builder
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if c.b.Len()+len(p) > mostOutput {
		c.over = true
		return len(p), nil
	}
	return c.b.Write(p)
}

func (s *system) path(p string) string {
	if s.root == "" || s.root == "/" {
		return p
	}
	return s.root + p
}

func (s *system) read(p string) ([]byte, error) { return os.ReadFile(s.path(p)) }

// program returns the first of several fixed places that exists.
func (s *system) program(places ...string) string {
	for _, p := range places {
		if st, err := os.Stat(s.path(p)); err == nil && st.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

func (s *system) nft() string { return s.program("/usr/sbin/nft", "/sbin/nft", "/usr/bin/nft") }

// said is the output of a program that failed, for the details of an error.
func said(out string, err error) string {
	t := strings.TrimSpace(out)
	if x, ok := err.(*outside.ExitError); ok && x.Said != "" { //nolint:errorlint // Child and Run return it bare
		t = strings.TrimSpace(x.Said)
	}
	if t == "" && err != nil {
		t = err.Error()
	}
	if len(t) > 1000 {
		t = strings.ToValidUTF8(t[:1000], "") + "…"
	}
	return t
}

// place writes a file of NOVA's own folder completely or not at all.
func place(p string, b []byte, mode fs.FileMode) error {
	f, err := os.CreateTemp(dirOf(p), ".nova-sec-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if e := f.Chmod(mode); err == nil {
		err = e
	}
	if e := f.Sync(); err == nil {
		err = e
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), p)
}

func dirOf(p string) string { return p[:strings.LastIndexByte(p, '/')] }
