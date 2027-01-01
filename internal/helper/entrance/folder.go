package web

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Sites may show folders in /srv and /var/www, which exist for this, and below
// the homes of people, where projects lie. Hidden parts are never shown, except
// the folder of one release (entrance.HomeOfRelease). Settings, logs,
// databases and NOVA's own records are elsewhere, so no state can lead there.
// The web server reads with its own account, so a file that this account may
// not read is not shown; NOVA never changes the rights of a file for a site.
func roots() []string {
	l := []string{"/srv", "/var/www"}
	b, _ := small("/etc/passwd", 4<<20)
	for s := range strings.Lines(string(b)) {
		f := strings.Split(strings.TrimSpace(s), ":")
		if len(f) != 7 {
			continue
		}
		uid, err := strconv.Atoi(f[2])
		home := filepath.Clean(f[5])
		// People, not services; and never a home such as / or /var.
		if err == nil && uid >= 1000 && uid < 60000 && strings.HasPrefix(home, "/") && strings.Count(home, "/") >= 2 && !ofSystem(home) && !slices.Contains(l, home) {
			l = append(l, home)
		}
	}
	return l
}

// ofSystem are folders of the system that no home makes readable for sites.
func ofSystem(p string) bool {
	return slices.ContainsFunc([]string{"/etc", "/usr", "/var", "/run", "/proc", "/sys", "/dev", "/boot", "/root", "/lib"}, func(d string) bool {
		return p == d || strings.HasPrefix(p, d+"/")
	})
}

// open opens a folder of a site. Links on the way are followed, and where they
// really end must be permitted too. The answer is about the opened folder, so
// it does not help to exchange a link meanwhile.
func (h *helper) open(p string) (*safefs.Dir, error) {
	refused := fault.New(422, "DOM-FOLDER", "A site cannot show this folder.", "Choose a folder in /srv, in /var/www or below the home of a person, without hidden parts.").With("path", p)
	if !filepath.IsAbs(p) || filepath.Clean(p) != p || !h.permitted(p) {
		return nil, refused
	}
	d, err := safefs.Open(safefs.Name(p))
	if err != nil {
		return nil, err
	}
	real, err := d.Path()
	if err != nil || !h.permitted(string(real)) || hides(p) && !hides(string(real)) {
		d.Close()
		return nil, refused
	}
	return d, nil
}

func (h *helper) permitted(p string) bool {
	for _, r := range h.roots() {
		for _, r := range []string{r, resolved(r)} {
			if rest, ok := strings.CutPrefix(p, r+"/"); ok && !strings.HasPrefix(rest, ".") && !strings.Contains(rest, "/.") {
				return true
			}
		}
	}
	home, ok := entrance.HomeOfRelease(p)
	return ok && slices.ContainsFunc(h.homes(), func(r string) bool { return home == r || home == resolved(r) })
	// It is false also for a root itself, as in entrance.Check.
}

// homes are the roots below which releases may lie: those of people.
func (h *helper) homes() []string {
	return slices.DeleteFunc(slices.Clone(h.roots()), func(r string) bool { return r == "/srv" || r == "/var/www" })
}

// hides tells whether a folder is that of a static release, the only one in a
// hidden place that a site may show.
func hides(p string) bool { _, ok := entrance.HomeOfRelease(p); return ok }

// resolved is where a root really is: an administrator may have moved it.
func resolved(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func (h *helper) probe(c *ops.Call, in api.FolderIn) (out api.FolderOut, err error) {
	if len(h.table) == 0 {
		return out, fault.Unsupported("The web server")
	}
	d, err := h.open(in.Folder)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return out, fault.New(404, "DOM-NO-FOLDER", "This folder does not exist.", "Choose another folder.").With("path", in.Folder)
	}
	if err != nil {
		return out, err
	}
	defer d.Close()
	left := 100_000
	errEnough := errors.New("enough")
	err = d.Each(func(e safefs.Entry) error {
		if left--; left < 0 {
			return errEnough
		}
		if e.Name.Hidden() && e.Name != ".well-known" {
			out.Hidden++
		}
		out.Index = out.Index || e.Name == "index.html"
		return c.Err()
	})
	if err != nil && !errors.Is(err, errEnough) {
		return out, err
	}
	real, err := d.Path()
	if err != nil {
		return out, err
	}
	cred, err := h.reader(c)
	if err != nil {
		return out, err
	}
	out.Blocked, err = blocked(c, cred, string(real))
	if err != nil {
		return out, err
	}
	if out.By = "rights"; out.Blocked == "" {
		if out.Blocked, err = h.confined(c, string(real)); err != nil {
			return out, err
		}
		out.By = "selinux"
	}
	if out.Readable = out.Blocked == ""; out.Readable {
		out.By = ""
	}
	if n, err := h.note(); err != nil {
		return out, err
	} else if n.Ready && n.Kind == entrance.Caddy && !n.Installed {
		out.OpenAt, out.Open, err = h.sealed(in.Folder)
		return out, err
	}
	return out, nil
}

// close takes the folders out of a state that a present Caddy must not show (see
// ops.go). A new one is refused. One that was in the state in force, and into
// which somebody else can write by now, shows nothing any more; it does not
// keep the others from being changed.
func (h *helper) close(s *entrance.State) (entrance.State, []api.Closed, error) {
	out, closed := *s, []api.Closed{}
	was, err := h.state()
	if err != nil {
		return out, nil, err
	}
	had := map[string]bool{}
	for _, x := range was.Sites {
		for _, r := range x.Routes {
			had[x.ID+"/"+r.Target.Folder] = r.Target.Kind == entrance.Folder
		}
	}
	type answer struct{ where, why string }
	asked := map[string]answer{}
	out.Sites = slices.Clone(s.Sites)
	for i, x := range out.Sites {
		out.Sites[i].Routes = slices.Clone(x.Routes)
		for j, r := range x.Routes {
			p := r.Target.Folder
			if r.Target.Kind != entrance.Folder || r.Target.Release { // a copy of root's own
				continue
			}
			a, ok := asked[p]
			if !ok {
				if a.where, a.why, err = h.sealed(p); err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
					return out, nil, err
				} else if err != nil {
					a.why = "missing" // somebody could make it
				}
				asked[p] = a
			}
			if a.why == "" {
				continue
			}
			if !had[x.ID+"/"+p] {
				return out, nil, refusal(p, a.where, a.why)
			}
			out.Sites[i].Routes[j].Target.Folder = h.at("closed") // does not exist
			closed = append(closed, api.Closed{Site: x.ID, Route: r.ID, Folder: p, Where: a.where, Why: a.why})
		}
	}
	return out, closed, nil
}

func refusal(p, where, why string) error {
	if why == "missing" {
		return fault.New(404, "DOM-NO-FOLDER", "This folder does not exist.", "Choose another folder.").With("path", p)
	}
	what := map[string]string{
		"writable": "Others than root can change “" + where + "”. The Caddy of this server follows links, so they could make it publish its private keys.",
		"link":     "The link “" + where + "” leads out of the folder. The Caddy of this server would publish what is there.",
		"large":    "The folder has too many files to make sure that no link in it leads to the private keys of this server's Caddy.",
		"disk":     "“" + where + "” is on a disk where NOVA cannot see who may write. The Caddy of this server follows links, so somebody could make it publish its private keys.",
	}[why]
	return fault.New(409, "DOM-FOLDER-OPEN", what, "Choose a folder that only root can change, or an application or a port instead. With nginx, or with a Caddy that NOVA installed, this folder can be shown.").With("path", p).With("where", where).With("why", why)
}

// parts are the folders on the way to p, and p itself.
func parts(p string) (l []string) {
	for i := 1; i <= len(p); i++ {
		if i == len(p) || p[i] == '/' {
			l = append(l, p[:i])
		}
	}
	return l
}

// blocked asks the kernel, through a program with the rights of the web
// server, which folder on the way is the first that it may not enter. Rights,
// groups and lists of access are all part of the answer.
func blocked(ctx context.Context, cred *syscall.Credential, p string) (string, error) {
	for _, part := range parts(p) {
		args := []string{"-x", part}
		if part == p {
			args = []string{"-r", part, "-a", "-x", part}
		}
		err := outside.Child(ctx, cred, outside.Command{Path: "/usr/bin/test", Args: args}, nil, nil)
		if x := new(outside.ExitError); errors.As(err, &x) {
			return part, nil
		}
		if err != nil {
			return "", err
		}
	}
	return "", nil
}

// reader is the account with its groups that reads files for visitors. A
// running web server is asked, because its settings can name another one.
func (h *helper) reader(ctx context.Context) (*syscall.Credential, error) {
	n, err := h.note()
	if err != nil {
		return nil, err
	}
	kinds := kinds[:3]
	if n.Ready {
		kinds = []string{n.Kind}
	}
	for _, k := range kinds {
		srv := h.table[k]
		u, err := h.sys.Unit(ctx, srv.unit)
		if units.Missing(err) || err == nil && u.Load != "loaded" {
			continue
		}
		if err != nil {
			return nil, err
		}
		if c := working(u.Group); c != nil {
			return c, nil
		}
		a := srv.account
		if u.Account != "" {
			a = u.Account
		}
		return withGroups(a)
	}
	return nil, errNone
}

// working reads the rights of the first process of a service that is not root.
func working(group string) *syscall.Credential {
	b, _ := os.ReadFile("/sys/fs/cgroup" + group + "/cgroup.procs")
	for _, pid := range strings.Fields(string(b)) {
		s, err := os.ReadFile("/proc/" + pid + "/status")
		if err != nil {
			continue
		}
		c := &syscall.Credential{}
		for l := range strings.Lines(string(s)) {
			w := strings.Fields(l)
			if len(w) < 2 {
				continue
			}
			switch w[0] {
			case "Uid:":
				c.Uid = id(w[2:])
			case "Gid:":
				c.Gid = id(w[2:])
			case "Groups:":
				for _, g := range w[1:] {
					c.Groups = append(c.Groups, id([]string{g}))
				}
			}
		}
		if c.Uid != 0 && c.Gid != 0 {
			return c
		}
	}
	return nil
}

func id(w []string) uint32 {
	if len(w) == 0 {
		return 0
	}
	n, _ := strconv.ParseUint(w[0], 10, 32)
	return uint32(n)
}

func withGroups(account string) (*syscall.Credential, error) {
	c, err := outside.Credential(account)
	if err != nil {
		return nil, err
	}
	u, err := user.Lookup(account)
	if err != nil {
		return nil, err
	}
	l, err := u.GroupIds()
	for _, g := range l {
		c.Groups = append(c.Groups, id([]string{g}))
	}
	return c, err
}

func homeOf(account string) string {
	if u, err := user.Lookup(account); err == nil {
		return u.HomeDir
	}
	return "/root"
}

type exposed struct {
	of  string
	at  time.Time
	out []api.Closed
}

// exposes finds the folders that a present Caddy shows on its own sites
// although others than root can put links into them. That is so without NOVA,
// too, but people should know it before NOVA's keys lie there as well. It is
// looked up again when the folders change, or after ten minutes.
func (h *helper) exposes(sites []entrance.FoundSite) []api.Closed {
	var l []string
	for _, x := range sites {
		for _, t := range x.Targets {
			if filepath.IsAbs(t) && !slices.Contains(l, t) && len(l) < 20 {
				l = append(l, t)
			}
		}
	}
	of := strings.Join(l, "\x00")
	h.mu.Lock()
	had := h.exposed
	h.mu.Unlock()
	if had.of == of && time.Since(had.at) < 10*time.Minute && had.out != nil {
		return had.out
	}
	out := []api.Closed{}
	for _, p := range l {
		if where, why, err := h.sealed(p); err == nil && why != "" {
			out = append(out, api.Closed{Folder: p, Where: where, Why: why})
		}
	}
	h.mu.Lock()
	h.exposed = exposed{of, time.Now(), out}
	h.mu.Unlock()
	return out
}
