package safefs

import (
	"errors"

	"golang.org/x/sys/unix"
)

// ErrProtected: Linux or NOVA need this to run. It is never moved or deleted.
var ErrProtected = errors.New("protected")

type ident struct{ dev, ino uint64 }

// Guard knows the protected folders by their identity on the disk, so that
// links, bind mounts and other ways of writing a path do not help.
type Guard struct {
	single map[ident]bool // the folder itself
	trees  map[ident]bool // with everything inside
	open   map[ident]bool // exceptions inside a tree
}

var (
	protected = []Name{"/", "/etc", "/home", "/media", "/mnt", "/opt", "/root", "/run", "/srv", "/tmp", "/var",
		"/var/backups", "/var/cache", "/var/lib", "/var/lib/docker", "/var/lib/containerd", "/var/lib/postgresql", "/var/lib/mysql",
		"/var/local", "/var/log", "/var/mail", "/var/opt", "/var/run", "/var/lock", "/var/snap", "/var/spool", "/var/tmp", "/var/www",
		"/etc/passwd", "/etc/shadow", "/etc/group", "/etc/gshadow", "/etc/sudoers", "/etc/sudoers.d", "/etc/fstab", "/etc/ssh", "/etc/systemd", "/etc/pam.d",
		"/etc/hosts", "/etc/resolv.conf", "/etc/machine-id", "/etc/ld.so.cache", "/etc/apt", "/etc/netplan", "/etc/default", "/etc/security",
		"/lost+found", "/swapfile", "/swap.img", "/usr/local", "/usr/local/bin", "/usr/local/lib", "/usr/local/sbin", "/usr/local/share", "/usr/local/etc",
		"/System", "/Library", "/Applications", "/Users", "/private", "/private/var", "/private/tmp", "/private/etc"}
	protectedTrees = []Name{"/bin", "/boot", "/dev", "/lib", "/lib32", "/lib64", "/libx32", "/proc", "/sbin", "/sys", "/usr", "/snap",
		"/var/lib/apt", "/var/lib/dpkg", "/var/lib/rpm", "/var/lib/systemd", "/var/lib/nova", "/run/nova", "/etc/nova", "/run/systemd"}
	exceptions = []Name{"/usr/local", "/dev/shm", "/dev/mqueue"}
)

// NewGuard protects the folders of the system, those given, and everything
// above them.
func NewGuard(also ...Name) *Guard {
	g := &Guard{single: map[ident]bool{}, trees: map[ident]bool{}, open: map[ident]bool{}}
	for _, p := range protected {
		mark(g.single, p)
	}
	for _, p := range protectedTrees {
		mark(g.trees, p)
	}
	for _, p := range exceptions {
		mark(g.open, p)
	}
	for _, p := range also {
		for p.CheckPath() == nil {
			mark(g.single, p)
			if p == "/" {
				break
			}
			p = p.Parent()
		}
	}
	return g
}

// mark remembers the folder and, if the path is a link, also the link.
func mark(m map[ident]bool, p Name) {
	var s unix.Stat_t
	if unix.Stat(string(p), &s) == nil {
		m[ident{uint64(s.Dev), uint64(s.Ino)}] = true
	}
	if unix.Lstat(string(p), &s) == nil {
		m[ident{uint64(s.Dev), uint64(s.Ino)}] = true
	}
}

// Check refuses to move or delete the entry n of the opened folder d.
func (g *Guard) Check(d *Dir, n Name) error {
	st, err := d.Lstat(n)
	if err != nil {
		return err
	}
	if g.Is(st) {
		return ErrProtected
	}
	return g.Inside(d)
}

// Is reports whether this very object is protected.
func (g *Guard) Is(i Info) bool {
	id := ident{i.Dev, i.Ino}
	return g.single[id] || g.trees[id]
}

// Inside refuses if d lies in a protected tree.
func (g *Guard) Inside(d *Dir) error {
	return climb(d, func(i Info) (bool, error) {
		id := ident{i.Dev, i.Ino}
		if g.open[id] {
			return true, nil
		}
		if g.trees[id] {
			return true, ErrProtected
		}
		return false, nil
	})
}

// climb looks at d and all folders above it.
func climb(d *Dir, fn func(Info) (stop bool, err error)) error {
	cur, err := d.Reopen()
	if err != nil {
		return err
	}
	defer func() { cur.Close() }()
	last := Info{}
	for i := 0; i < MaxPath; i++ {
		st, err := cur.Stat()
		if err != nil {
			return err
		}
		if i > 0 && st.Same(last) {
			return nil // the root is its own parent
		}
		if stop, err := fn(st); stop || err != nil {
			return err
		}
		last = st
		up, err := cur.Up()
		if err != nil {
			return nil // above a folder that may not be entered
		}
		cur.Close()
		cur = up
	}
	return nil
}

// LiesIn reports whether d is the folder i or lies somewhere below it.
func LiesIn(d *Dir, i Info) (in bool, err error) {
	err = climb(d, func(at Info) (bool, error) { in = at.Same(i); return in, nil })
	return in, err
}
