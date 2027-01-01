package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// exchange is the mark of a change that nobody has confirmed yet. It is on the
// disk before the first file moves, and its removal is the moment from which
// the change counts. Whoever finds it takes the change back.
type exchange struct {
	From   int64    `json:"from"` // 0: there was no state
	To     int64    `json:"to"`
	Park   []string `json:"park"`
	Return []string `json:"return"`
	Before note     `json:"before"`
}

const keepVersions = 5

func number12(v int64) string { return fmt.Sprintf("%012d", v) }

// current is the version in force, or 0.
func (h *helper) current() int64 {
	s, err := os.Readlink(h.at("current"))
	if err != nil {
		return 0
	}
	v, _ := strconv.ParseInt(filepath.Base(s), 10, 64)
	return v
}

func (h *helper) point(v int64) error {
	if v == 0 {
		return link(h.at("current"), "")
	}
	return link(h.at("current"), filepath.Join("versions", number12(v)))
}

// apply is the only way to a new state (DOM-R1).
func (h *helper) apply(c *ops.Call, in api.ApplyIn, s *rpc.Stream) error {
	began := time.Now()
	free, err := h.settled(c)
	if err != nil {
		return err
	}
	defer free()
	n, srv, err := h.ready()
	if err != nil {
		return err
	}
	u, err := h.sys.Unit(c, srv.unit)
	if err != nil {
		return err
	}
	if u.Active != "active" && !n.Installed {
		return fault.New(409, "DOM-STOPPED", "The web server does not run, so NOVA changes nothing there.", "Start "+srv.unit+" first.").With("unit", srv.unit)
	}
	x := exchange{From: h.current(), To: in.State.Version, Park: in.Park, Return: in.Return, Before: n}
	if x.To <= 0 || x.To == x.From {
		return fault.New(409, "DOM-VERSION", "This version of the addresses is already in force.", "Load the page again.").With("version", x.From)
	}
	l, err := h.layoutOf(c, srv, n)
	if err != nil {
		return err
	}
	files, closed, err := h.render(c, srv, &in.State, l)
	if err != nil {
		return err
	}
	if err := h.movable(srv, n, in); err != nil {
		return err
	}
	gid, err := h.group(c, srv)
	if err != nil {
		return err
	}
	if err := h.selinuxGate(c, &n, &in.State); err != nil {
		return err
	}
	x.Before = n
	if err := h.version(x.To, files, gid); err != nil {
		return err
	}

	// From here on a caller that goes away changes nothing: the exchange is
	// finished or taken back.
	ctx := context.WithoutCancel(c)
	after, loaded, err := h.change(ctx, srv, l, n, x)
	if err == nil {
		err = c.Err()
	}
	if err != nil {
		if left := h.back(ctx, loaded); left != nil {
			return broken(err, left)
		}
		// Whose mistake was it?
		if b, bad := h.test(ctx, srv, u); bad == nil && b != nil {
			return presentError(b)
		}
		return err
	}
	if s.Send(api.Applied{Version: x.To, TookMs: time.Since(began).Milliseconds(), Closed: closed}) == nil && h.kept(s) && h.runs(ctx, srv) == nil {
		if err := h.commit(after); err != nil {
			return broken(err, h.back(ctx, true))
		}
		h.prune(x.To, x.From)
		if err := h.sweep(freshShown); err != nil {
			slog.Warn("copies of former static releases could not be deleted", "err", err)
		}
		return s.Send(api.Kept{Version: x.To})
	}
	if err := h.back(ctx, true); err != nil {
		return broken(errors.New("not confirmed"), err)
	}
	return s.Send(api.Kept{Version: x.From})
}

func broken(cause, left error) error {
	if left == nil {
		return cause
	}
	return fault.New(500, "DOM-BROKEN", "The change of the web server failed, and so did the return to the former state.", "Look at the log of the web server. NOVA tries the return again before the next change.").WithDetail(cause.Error() + "; " + left.Error())
}

// render checks the wish with the helper's own rules and writes it down.
func (h *helper) render(ctx context.Context, srv server, s *entrance.State, l entrance.Layout) (files map[string][]byte, closed []api.Closed, err error) {
	own, err := h.ownPorts(srv.kind)
	if err != nil {
		return nil, nil, err
	}
	have, err := h.certificates()
	if err != nil {
		return nil, nil, err
	}
	if err := h.lang.check(s, entrance.Rules{OwnPorts: own, Folders: h.roots(), Homes: h.homes(), Certificates: have}); err != nil {
		return nil, nil, err
	}
	for _, x := range s.Sites {
		for _, r := range x.Routes {
			if r.Target.Kind == entrance.Folder {
				if d, err := h.open(r.Target.Folder); err == nil {
					d.Close()
				} else if !errors.Is(err, fs.ErrNotExist) { // a missing one shows a 404
					return nil, nil, err
				}
			}
		}
	}
	shown := *s
	closed = []api.Closed{}
	if srv.kind == entrance.Caddy && l.AdminSocket == "" { // it was here before
		if shown, closed, err = h.close(s); err != nil {
			return nil, nil, err
		}
	}
	if shown, err = h.instead(ctx, &shown); err != nil {
		return nil, nil, err
	}
	if files, err = h.lang.render(srv.kind, &shown, l); err != nil {
		return nil, nil, err
	}
	// The state itself is kept beside, for the day when NOVA is removed.
	if files[stateFile], err = json.Marshal(s); err != nil {
		return nil, nil, err
	}
	return files, closed, nil
}

const stateFile = "state.json"

var fileName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,200}$`)

// version writes a complete folder onto the disk. One with the same number is
// a leftover: the version in force was excluded before.
func (h *helper) version(v int64, files map[string][]byte, gid int) error {
	if err := folder(h.at("versions"), mode(gid, 0o750, 0o700), gid); err != nil {
		return err
	}
	dir := h.at("versions", number12(v))
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := folder(dir, mode(gid, 0o750, 0o700), gid); err != nil {
		return err
	}
	for name, b := range files {
		if !fileName.MatchString(name) {
			return fmt.Errorf("the name %q is not one for a file", name)
		}
		m, g := mode(gid, 0o640, 0o600), gid
		if name == stateFile {
			m, g = 0o600, 0
		}
		if stem, ok := strings.CutSuffix(name, ".caddy"); ok {
			name = stem + "-" + secret() + ".caddy" // see ops.go
		}
		if err := put(filepath.Join(dir, name), b, m, g); err != nil {
			return err
		}
	}
	return errors.Join(safety.SyncDir(dir), safety.SyncDir(h.at("versions")))
}

// mode is the first one if a group may read, otherwise the second.
func mode(gid int, group, root fs.FileMode) fs.FileMode {
	if gid != 0 {
		return group
	}
	return root
}

// put writes a new file into a folder that nobody uses yet.
func put(p string, b []byte, m fs.FileMode, gid int) error {
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if gid != 0 {
		err = errors.Join(err, f.Chown(0, gid))
	}
	return errors.Join(err, f.Chmod(m), f.Sync(), f.Close())
}

// change carries the exchange out up to the reload. The caller takes it back
// after an error; loaded tells whether the web server may have read it already.
func (h *helper) change(ctx context.Context, srv server, l entrance.Layout, n note, x exchange) (after note, loaded bool, err error) {
	n.Parked = slices.Clone(n.Parked)
	if err := h.write(openFile, x); err != nil {
		return n, false, err
	}
	for _, p := range x.Return {
		if err := os.Rename(h.parked(p), p); err != nil {
			return n, false, err
		}
		n.Parked = slices.DeleteFunc(n.Parked, func(o string) bool { return o == p })
		if p == srv.first {
			n.Role = api.Add
		}
	}
	if len(x.Park) > 0 {
		if err := folder(h.at("parked"), 0o700, 0); err != nil {
			return n, false, err
		}
	}
	for _, p := range x.Park {
		if err := os.Rename(p, h.parked(p)); err != nil {
			return n, false, err
		}
		n.Parked = append(n.Parked, p)
		if p == srv.first { // Caddy has only this one, so NOVA's takes its place
			if err := safety.Place(p, h.lang.include(srv.kind, l), 0o644, -1, -1); err != nil {
				return n, false, err
			}
			n.Role = api.Replace
		}
	}
	for _, p := range slices.Concat(x.Return, x.Park) {
		if err := safety.SyncDir(filepath.Dir(p)); err != nil {
			return n, false, err
		}
	}
	if err := h.point(x.To); err != nil {
		return n, false, err
	}
	if n.Certificates, err = h.inForce(); err != nil {
		return n, false, err
	}
	u, err := h.sys.Unit(ctx, srv.unit)
	if err != nil {
		return n, false, err
	}
	b, err := h.test(ctx, srv, u)
	if err != nil {
		return n, false, err
	}
	if b != nil {
		return n, false, unhealthy(b.Text).With("file", b.File).With("line", b.Line)
	}
	return n, true, h.reload(ctx, srv)
}

func unhealthy(said string) *fault.Fault {
	return fault.New(409, "DOM-UNHEALTHY", "The web server did not accept the new settings, so the former state is in force.", "Read the web server's own words in the details.").WithDetail(said)
}

// reload has the web server read its settings without ending connections, or
// starts it if it does not run.
func (h *helper) reload(ctx context.Context, srv server) error {
	u, err := h.sys.Unit(ctx, srv.unit)
	if err != nil {
		return err
	}
	method := "ReloadUnit"
	if u.Active != "active" {
		method = "StartUnit"
	}
	if err := h.sys.Act(ctx, method, srv.unit); err != nil {
		return unhealthy(err.Error())
	}
	if srv.kind == entrance.Apache {
		time.Sleep(200 * time.Millisecond) // it ends a moment later if a port is taken
	}
	return h.runs(ctx, srv)
}

func (h *helper) runs(ctx context.Context, srv server) error {
	u, err := h.sys.Unit(ctx, srv.unit)
	if err != nil {
		return err
	}
	if u.Active != "active" {
		return unhealthy(srv.unit + " is " + u.Active)
	}
	return nil
}

// kept waits for Core's yes. Everything else is a no: silence, a refusal, and
// the end of the connection.
func (h *helper) kept(s *rpc.Stream) bool {
	yes := make(chan bool, 1)
	go func() { // ends with the call at the latest
		f, err := s.Recv()
		var k api.Keep
		yes <- err == nil && f.Message != nil && ops.Decode(f.Message, &k) == nil && k.Keep
	}()
	select {
	case ok := <-yes:
		return ok
	case <-time.After(h.patience):
		return false
	}
}

func (h *helper) commit(n note) error {
	if err := h.write(noteFile, n); err != nil {
		return err
	}
	if err := os.Remove(h.at(openFile)); err != nil {
		return err
	}
	return safety.SyncDir(h.layout.Root)
}

// back takes an open exchange back, if there is one. Every step can be
// repeated, so it does not matter where the first attempt ended. reload is
// false while the machine starts and the web server does not run yet.
func (h *helper) back(ctx context.Context, reload bool) error {
	var x exchange
	open, err := h.read(openFile, &x)
	if err != nil || !open {
		return err
	}
	srv, ok := h.table[x.Before.Kind]
	if !ok {
		return errNone
	}
	for _, p := range x.Park {
		if exists(h.parked(p)) {
			err = errors.Join(err, os.Rename(h.parked(p), p), safety.SyncDir(filepath.Dir(p)))
		}
	}
	for _, p := range x.Return {
		if exists(p) && !exists(h.parked(p)) {
			err = errors.Join(err, os.Rename(p, h.parked(p)))
		}
		if p == srv.first && exists(h.parked(p)) {
			l, bad := h.layoutOf(ctx, srv, x.Before)
			err = errors.Join(err, bad, safety.Place(p, h.lang.include(srv.kind, l), 0o644, -1, -1))
		}
	}
	err = errors.Join(err, h.point(x.From), h.write(noteFile, x.Before))
	for id, dir := range x.Before.Certificates {
		if exists(h.at(h.vault(), id, dir)) {
			err = errors.Join(err, link(h.at(h.vault(), id, "current"), dir))
		}
	}
	if err != nil {
		return err // the mark stays for another attempt
	}
	if reload {
		if err := h.reload(ctx, srv); err != nil {
			// It may have ended because of the change.
			if err := h.sys.Act(ctx, "RestartUnit", srv.unit); err != nil {
				return err
			}
		}
	}
	if x.To != x.From {
		_ = os.RemoveAll(h.at("versions", number12(x.To)))
	}
	if err := os.Remove(h.at(openFile)); err != nil {
		return err
	}
	return safety.SyncDir(h.layout.Root)
}

// prune keeps the last versions; the present and the former one in any case.
func (h *helper) prune(keep ...int64) {
	l, _ := os.ReadDir(h.at("versions"))
	type old struct {
		name string
		at   time.Time
	}
	var o []old
	for _, e := range l {
		v, err := strconv.ParseInt(e.Name(), 10, 64)
		if i, bad := e.Info(); err == nil && bad == nil && !slices.Contains(keep, v) {
			o = append(o, old{e.Name(), i.ModTime()})
		}
	}
	slices.SortFunc(o, func(a, b old) int { return b.at.Compare(a.at) })
	for i, e := range o {
		if i >= keepVersions-len(keep) {
			_ = os.RemoveAll(h.at("versions", e.name))
		}
	}
}

// ---- Files that are taken over -----------------------------------------------

// parked is where a file of the web server lies while NOVA answers for it.
func (h *helper) parked(p string) string {
	s := sha256.Sum256([]byte(p))
	return h.at("parked", hex.EncodeToString(s[:12]))
}

// movable allows only files of the web server's own folder that NOVA has
// understood completely, and the return of what was parked.
func (h *helper) movable(srv server, n note, in api.ApplyIn) error {
	bad := func(p, why string) error {
		return fault.New(409, "DOM-ADOPT", "The file "+p+" cannot be taken over or given back: "+why+".", "Look for present addresses again.").With("path", p)
	}
	all := slices.Concat(in.Park, in.Return)
	for i, p := range all {
		if slices.Contains(all[:i], p) {
			return bad(p, "it was named twice")
		}
	}
	var found []entrance.FoundSite
	if len(in.Park) > 0 {
		var err error
		if found, err = h.lang.read(srv.kind, srv.first, calm{os.DirFS("/")}); err != nil {
			return err
		}
	}
	for _, p := range in.Park {
		st, err := os.Lstat(p)
		if err != nil || !filepath.IsAbs(p) || filepath.Clean(p) != p {
			return bad(p, "it does not exist")
		}
		dir, err := filepath.EvalSymlinks(filepath.Dir(p))
		switch {
		case err != nil || dir != filepath.Dir(p) || !strings.HasPrefix(p, srv.tree+"/"):
			return bad(p, "it does not belong to the web server")
		case !st.Mode().IsRegular() && st.Mode()&fs.ModeSymlink == 0:
			return bad(p, "it is not a file")
		case p == srv.first && srv.kind != entrance.Caddy, p == n.Added, slices.Contains(n.Parked, p):
			return bad(p, "the web server needs it")
		}
		sites := 0
		for _, f := range found {
			if f.File != p {
				continue
			}
			if sites++; f.As == nil {
				return fault.Spec("DOM-10-E1").With("file", p).With("line", f.Line)
			}
		}
		if sites == 0 {
			return bad(p, "it holds no address")
		}
	}
	for _, p := range in.Return {
		if !slices.Contains(n.Parked, p) || !exists(h.parked(p)) {
			return bad(p, "NOVA does not keep it")
		}
		if exists(p) && p != srv.first {
			return bad(p, "another file has its name now")
		}
	}
	return nil
}
