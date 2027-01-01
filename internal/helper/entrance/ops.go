// Package web holds the actions on the web server of the closed list of the
// Privileged Helper (chapter 3.5 of the specification): look at it, install
// it, add NOVA's file to a present one, exchange the state, keep certificates.
//
// To read it in one go: ops.go (what is asked, the note, the lock), servers.go
// (the table of web servers, what is found), apply.go (the exchange and its way
// back), install.go and join.go (how NOVA gets in and out), keys.go
// (certificates), folder.go (what sites may show),
// publish.go (copies of static releases), leave.go (when NOVA is
// removed). What a state may contain and how it is written down for a web
// server is in internal/entrance.
//
// Everything lies in /etc/nova-entrance:
//
//	entrance.json          what NOVA did to the web server (note)
//	open.json              only while an exchange is not finished (exchange)
//	versions/<number>/     states; current is a link to the one in force
//	certificates-<x>/<id>/ request/, one folder for each certificate, current
//	parked/                files of the web server that were taken over
//	global/                for a Caddy that NOVA installed: where it keeps its own keys
//
// Only the copies of static releases are elsewhere, in /var/lib/nova-sites.
//
// Caddy reads keys and shows files with the same account, and it follows links
// in the folders of sites. So whoever may write there can have it serve its
// own files, if they know their paths. Two locks are on this door:
//
// A Caddy that NOVA installed has no key at a path that can be guessed. This
// folder cannot be listed; the certificates' folder, the files with the sites
// and Caddy's own storage have names with a secret part, and nothing that a
// link reaches tells them.
//
// A Caddy that was here before keeps a copy of all settings and its own keys
// at known places, and NOVA does not change that. There, a site only shows
// folders into which nobody but root can put a link (sealed_linux.go).
//
// nginx and Apache read keys as root, show files with another account, and
// need none of this.
package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/ops"
)

type helper struct {
	layout   entrance.Layout // Version, Modules and AdminSocket are filled for each use
	table    map[string]server
	sys      system
	lang     language
	roots    func() []string // folders below which sites may lie
	shows    string          // folder of the copies of static releases
	sealed   func(string) (where, why string, err error)
	patience time.Duration

	mu      sync.Mutex
	showing sync.Mutex // the folder shows
	tests   map[string]tested
	builds  map[string]build
	exposed exposed
}

// language is package entrance; tests replace it to see broken settings.
type language struct {
	check   func(*entrance.State, entrance.Rules) error
	render  func(kind string, s *entrance.State, l entrance.Layout) (map[string][]byte, error)
	include func(kind string, l entrance.Layout) []byte
	read    func(kind, first string, f fs.FS) ([]entrance.FoundSite, error)
}

var spoken = language{entrance.Check, entrance.Render, entrance.Include, entrance.Read}

func here() *helper {
	return &helper{layout: entrance.System(""), table: table(), sys: linux{}, lang: spoken, roots: roots, shows: showFolder, sealed: sealed, patience: api.Patience}
}

// Register adds the operations, after an exchange that was cut off has been
// taken back.
func Register(r *ops.Registry) {
	h := here()
	if len(h.table) > 0 {
		if err := h.recover(context.Background(), true); err != nil {
			slog.Error("an unfinished exchange of the web server could not be taken back", "err", err)
		}
	}
	h.register(r)
}

func (h *helper) register(r *ops.Registry) {
	ops.Handle(r, api.OpLook, h.look)
	ops.Stream(r, api.OpInstall, h.install)
	ops.Handle(r, api.OpJoin, h.join)
	ops.Handle(r, api.OpPart, h.part)
	ops.Stream(r, api.OpApply, h.apply)
	ops.Handle(r, api.OpKey, h.key)
	ops.Handle(r, api.OpStore, h.store)
	ops.Handle(r, api.OpTake, h.take)
	ops.Handle(r, api.OpForget, h.forget)
	ops.Handle(r, api.OpProbe, h.probe)
	ops.Handle(r, api.OpShow, h.show)
}

// note is what NOVA did to the web server and has to undo.
type note struct {
	Kind string `json:"kind"`
	Role string `json:"role"`
	// Ready is false while installing or adding is not finished.
	Ready     bool     `json:"ready"`
	Installed bool     `json:"installed"`
	Packages  []string `json:"packages"` // that came with it
	// Added is the text at the end of the Caddyfile, or the path of the file
	// that NOVA added to the others.
	Added   string   `json:"added"`
	Modules []string `json:"modules"` // of Apache, switched on by NOVA
	SELinux []string `json:"selinux"` // switches that NOVA turned on
	// Start is the file of the package with its welcome page, which is parked.
	Start  string   `json:"start,omitempty"`
	Parked []string `json:"parked"` // files that were taken over
	// Certificates in force: the folder for each id.
	Certificates map[string]string `json:"certificates"`
}

const (
	noteFile = "entrance.json"
	openFile = "open.json"
	lockFile = "lock"
)

func (h *helper) at(l ...string) string {
	return filepath.Join(append([]string{h.layout.Root}, l...)...)
}

var vaultName = regexp.MustCompile(`^certificates-[0-9a-f]{32}$`)

// vault is the folder of the certificates. Its name is made once.
func (h *helper) vault() string {
	l, _ := os.ReadDir(h.layout.Root)
	for _, e := range l {
		if e.IsDir() && vaultName.MatchString(e.Name()) {
			return e.Name()
		}
	}
	return "certificates-" + secret()
}

var secretPart = regexp.MustCompile(`-[0-9a-f]{32}`)

func secret() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b) // never fails
	return hex.EncodeToString(b)
}

func (h *helper) read(name string, v any) (there bool, err error) {
	b, err := os.ReadFile(h.at(name))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, v)
}

func (h *helper) write(name string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return safety.Place(h.at(name), b, 0o600, -1, -1)
}

func (h *helper) note() (n note, err error) {
	_, err = h.read(noteFile, &n)
	return n, err
}

var errNone = fault.New(409, "DOM-NO-ENTRANCE", "Nothing on this server receives visitors for NOVA yet.", "Install a web server, or let NOVA add its addresses to the present one.")

// ready is the note of a web server that NOVA may use, and its line in the table.
func (h *helper) ready() (note, server, error) {
	n, err := h.note()
	if err != nil {
		return n, server{}, err
	}
	srv, ok := h.table[n.Kind]
	if !n.Ready || !ok {
		return n, srv, errNone
	}
	return n, srv, nil
}

// lock keeps everybody else out who changes something, also another process:
// one exchange at a time. It gives up after wait.
func (h *helper) lock(ctx context.Context, wait time.Duration) (func(), error) {
	if err := folder(h.layout.Root, 0o711, 0); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(h.at(lockFile), os.O_CREATE|os.O_RDWR|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	for end := time.Now().Add(wait); ; {
		if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			return func() { f.Close() }, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) || time.Now().After(end) || ctx.Err() != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	f.Close()
	if errors.Is(err, syscall.EWOULDBLOCK) {
		err = fault.New(409, "BUSY", "The web server is being changed right now.", "Wait a moment and try again.")
	}
	return nil, err
}

// settled is lock for actions that begin only when no exchange is open.
func (h *helper) settled(ctx context.Context) (func(), error) {
	if len(h.table) == 0 {
		return nil, fault.Unsupported("The web server")
	}
	free, err := h.lock(ctx, h.patience+5*time.Second)
	if err != nil {
		return nil, err
	}
	// Left by a process that was killed, if the start of this one did not see it.
	if err := h.back(ctx, true); err != nil {
		free()
		return nil, err
	}
	return free, nil
}

// folder makes a folder of NOVA with exactly these rights. The helper's own
// mask is narrower.
func folder(p string, mode fs.FileMode, gid int) error {
	if err := os.Mkdir(p, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	st, err := os.Lstat(p)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fault.New(409, "DOM-FOLDER", p+" is not a folder.", "Move it away and try again.").With("path", p)
	}
	if os.Getuid() == 0 { // tests run without rights
		err = os.Lchown(p, 0, gid)
	}
	return errors.Join(err, os.Chmod(p, mode))
}

// link moves a link to another target in one step.
func link(p, target string) error {
	tmp := p + ".new"
	if err := os.Remove(tmp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if target == "" {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return safety.SyncDir(filepath.Dir(p))
	}
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, p); err != nil {
		return err
	}
	return safety.SyncDir(filepath.Dir(p))
}

// small reads an ordinary file up to a limit and never waits for a pipe.
func small(p string, most int64) ([]byte, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > most {
		return nil, fault.New(409, "DOM-FILE", p+" is not an ordinary file of a usual size.", "Look at this file.").With("path", p)
	}
	return io.ReadAll(io.LimitReader(f, most))
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }
