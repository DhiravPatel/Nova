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

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Sites may show folders in /srv and /var/www, which exist for this, and below
// the homes of people, where projects and their releases lie. Settings, logs,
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
	if err != nil || !h.permitted(string(real)) {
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
	return false // also for a root itself, as in entrance.Check
}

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
	out.Readable = err == nil && out.Blocked == ""
	return out, err
}

// blocked asks the kernel, through a program with the rights of the web
// server, which folder on the way is the first that it may not enter. Rights,
// groups and lists of access are all part of the answer.
func blocked(ctx context.Context, cred *syscall.Credential, p string) (string, error) {
	for i := 1; i <= len(p); i++ {
		if i < len(p) && p[i] != '/' {
			continue
		}
		part, args := p[:i], []string{"-x", p[:i]}
		if i == len(p) {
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
