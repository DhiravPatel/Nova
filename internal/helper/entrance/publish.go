package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// A static release lies in the home of an account, which is closed to the web
// server, and NOVA does not open it: whoever could pass through a home could
// read every file in it that is open to all. So the helper keeps a copy of
// each release that is shown, in a folder of root's own. Only ordinary files
// that belong to the owner of the home get there, never a link and never a hidden
// name. So nothing in it leads elsewhere, and also a Caddy that was here before
// NOVA can show it.

const (
	showFolder = "/var/lib/nova-sites"
	mostShown  = 500_000
	deepShown  = 64
	spareDisk  = 256 << 20     // bytes that a copy leaves free
	freshShown = 2 * time.Hour // a copy that no state names yet stays this long
	halfShown  = "part-"       // the beginning of the name of an unfinished copy
	seShown    = "system_u:object_r:httpd_sys_content_t:s0"
)

// shown is where the copy of a release lies. The home is part of the name, so
// that no account can stand in for another one.
func (h *helper) shown(folder string) string {
	s := sha256.Sum256([]byte(folder))
	return filepath.Join(h.shows, path.Base(folder)+"-"+hex.EncodeToString(s[:8]))
}

func (h *helper) show(c *ops.Call, in api.FolderIn) (out api.FolderOut, err error) {
	if len(h.table) == 0 {
		return out, fault.Unsupported("The web server")
	}
	if !hides(in.Folder) {
		return out, fault.Invalid("folder", "This is not the folder of a release.")
	}
	if err := h.publish(c, in.Folder); errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return out, fault.New(404, "DOM-NO-FOLDER", "This folder does not exist.", "Choose another folder.").With("path", in.Folder)
	} else if err != nil {
		return out, err
	}
	return api.FolderOut{Readable: true, Index: exists(filepath.Join(h.shown(in.Folder), "index.html"))}, nil
}

// publish makes the copy of a release, unless it is there. A release never
// changes, so neither does its copy.
func (h *helper) publish(ctx context.Context, folderOf string) error {
	h.showing.Lock()
	defer h.showing.Unlock()
	to := h.shown(folderOf)
	if exists(to) {
		now := time.Now()
		return os.Chtimes(to, now, now) // for sweep
	}
	src, err := h.open(folderOf)
	if err != nil {
		return err
	}
	defer src.Close()
	home, _ := entrance.HomeOfRelease(folderOf)
	of, err := os.Stat(home)
	if err != nil {
		return err
	}
	st, err := src.Stat()
	if err != nil {
		return err
	}
	owner := of.Sys().(*syscall.Stat_t).Uid
	if st.UID != owner {
		return strange(folderOf)
	}
	if err := folder(h.shows, 0o711, 0); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(h.shows, halfShown)
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	k := &copying{ctx: ctx, owner: owner, left: mostShown, labels: exists(seFolder + "/enforce")}
	if err = k.folder(src, tmp, 0); err != nil {
		return k.reason(err, folderOf)
	}
	d, err := safefs.Open(safefs.Name(tmp))
	if err != nil {
		return err
	}
	// The state that names it must not outlive a power cut that the files do not.
	err = errors.Join(d.SyncDisk(), d.Close())
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, to); err != nil {
		return err
	}
	return safety.SyncDir(h.shows)
}

func strange(p string) error {
	return fault.New(422, "DOM-FOLDER", "This release has files that do not belong to its account.", "Release it again.").With("path", p)
}

type copying struct {
	ctx    context.Context
	owner  uint32
	left   int   // files and folders
	since  int64 // bytes since the disk was asked
	labels bool  // SELinux is there
}

var (
	errForeign = errors.New("a file of somebody else")
	errLarge   = errors.New("too much")
	errTight   = errors.New("the disk is nearly full")
)

func (k *copying) reason(err error, p string) error {
	switch {
	case errors.Is(err, errForeign):
		return strange(p)
	case errors.Is(err, errLarge):
		return fault.New(422, "DOM-FOLDER", "This release has too many files or folders to be shown.", "Leave out what visitors do not need.").With("path", p)
	case errors.Is(err, errTight), safefs.Full(err):
		return fault.New(507, "DISK-FULL", "There is not enough space on the disk to show this release.", "Delete what is not needed any more, and try again.")
	}
	return err
}

func (k *copying) room(at string) error {
	var s unix.Statfs_t
	if err := unix.Statfs(at, &s); err != nil {
		return err
	}
	if uint64(s.Bavail)*uint64(s.Bsize) < spareDisk { //nolint:unconvert // the types differ between systems
		return errTight
	}
	return nil
}

func (k *copying) folder(src *safefs.Dir, dst string, deep int) error {
	if deep > deepShown {
		return errLarge
	}
	if deep == 0 {
		if err := k.room(dst); err != nil {
			return err
		}
	}
	if err := k.label(dst); err != nil {
		return err
	}
	err := src.Each(func(e safefs.Entry) error {
		if err := k.ctx.Err(); err != nil {
			return err
		}
		if k.left--; k.left < 0 {
			return errLarge
		}
		if e.Name.Hidden() && (deep > 0 || e.Name != ".well-known") {
			return nil
		}
		to := filepath.Join(dst, string(e.Name))
		switch e.Kind {
		case safefs.Folder:
			d, err := src.Sub(e.Name, true)
			if err != nil {
				return err
			}
			defer d.Close()
			if st, err := d.Stat(); err != nil {
				return err
			} else if st.UID != k.owner {
				return errForeign
			}
			if err := os.Mkdir(to, 0o700); err != nil {
				return err
			}
			return k.folder(d, to, deep+1)
		case safefs.File:
			return k.file(src, e.Name, to)
		}
		return nil // links, pipes and the like are shown by nobody
	})
	if err != nil {
		return err
	}
	return os.Chmod(dst, 0o755) //nolint:gosec // visitors get to see all of it
}

func (k *copying) file(src *safefs.Dir, n safefs.Name, to string) error {
	in, st, err := src.OpenFile(n)
	if err != nil {
		return err
	}
	defer in.Close()
	// A second name for a file of somebody else would be such a file.
	if st.Kind != safefs.File || st.UID != k.owner {
		return errForeign
	}
	out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	for err == nil {
		var n int64
		n, err = io.CopyN(out, in, step)
		k.since += n
		if err == nil || errors.Is(err, io.EOF) {
			if bad := k.pause(to); bad != nil {
				err = bad
			}
		}
	}
	if errors.Is(err, io.EOF) {
		err = nil
	}
	// The time of the file is that of the copy: a build could give each file
	// the same one, and browsers would keep the former page of the same size.
	return errors.Join(err, k.label(to), out.Chmod(0o644), out.Close())
}

const step = 64 << 20

// pause looks at the disk and the caller now and then.
func (k *copying) pause(at string) error {
	if k.since < step {
		return nil
	}
	k.since = 0
	return errors.Join(k.ctx.Err(), k.room(filepath.Dir(at)))
}

func (k *copying) label(p string) error {
	if !k.labels {
		return nil
	}
	err := unix.Setxattr(p, "security.selinux", []byte(seShown+"\x00"), 0)
	if errors.Is(err, unix.EOPNOTSUPP) {
		return nil
	}
	return err
}

// instead puts the copies in the place of the folders of releases.
func (h *helper) instead(ctx context.Context, s *entrance.State) (entrance.State, error) {
	out := *s
	out.Sites = append([]entrance.Site(nil), s.Sites...)
	for i, x := range out.Sites {
		out.Sites[i].Routes = append([]entrance.Route(nil), x.Routes...)
		for j, r := range x.Routes {
			if r.Target.Kind != entrance.Folder || !r.Target.Release {
				continue
			}
			// A missing one shows a 404.
			if err := h.publish(ctx, r.Target.Folder); err != nil && !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
				return out, err
			}
			out.Sites[i].Routes[j].Target.Folder = h.shown(r.Target.Folder)
		}
	}
	return out, nil
}

// sweep deletes the copies that no kept state names. A new one stays for a
// while, because the state that will name it may still come.
func (h *helper) sweep(fresh time.Duration) error {
	h.showing.Lock()
	defer h.showing.Unlock()
	l, err := os.ReadDir(h.shows)
	if errors.Is(err, fs.ErrNotExist) || err == nil && len(l) == 0 {
		return nil
	}
	if err != nil {
		return err
	}
	named := map[string]bool{}
	states, err := filepath.Glob(h.at("versions", "*", stateFile))
	if err != nil {
		return err
	}
	for _, p := range states {
		b, err := small(p, entrance.MaxState*2)
		if err != nil {
			return err
		}
		var s entrance.State
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		for _, x := range s.Sites {
			for _, r := range x.Routes {
				if r.Target.Release {
					named[filepath.Base(h.shown(r.Target.Folder))] = true
				}
			}
		}
	}
	for _, e := range l {
		i, bad := e.Info()
		if bad != nil || named[e.Name()] || !strings.HasPrefix(e.Name(), halfShown) && time.Since(i.ModTime()) < fresh {
			continue
		}
		err = errors.Join(err, os.RemoveAll(filepath.Join(h.shows, e.Name())))
	}
	return err
}
