package web

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

const mostSealed = 100_000 // files and folders of one site

// disks are the kinds of file systems on which the rights that are seen here
// are all that count. With the others, somebody elsewhere may write.
var disks = map[int64]bool{0xEF53: true, 0x58465342: true, 0x9123683E: true, 0x2FC12FC1: true, 0x01021994: true, 0x794c7630: true, 0xF2F52010: true}

// sealed finds out whether only root can put a link into a folder: every
// folder on the way there, along links too, and every one below belongs to
// root and nobody else may write in it. Links that are in it already must end
// in it. The answer is where this is not so, and why; "" means it is.
//
// Each step is safe from exchange, because the folder in which it looks was
// found to be root's own before. Ordinary files need no such rights: whoever
// writes in one cannot turn it into a link.
func sealed(p string) (where, why string, err error) {
	at := "/"
	if why, err = others(at); why != "" || err != nil {
		return at, why, err
	}
	hops := 0
	for todo := strings.Split(p, "/"); len(todo) > 0; {
		part := todo[0]
		todo = todo[1:]
		switch part {
		case "", ".":
			continue
		case "..":
			at = filepath.Dir(at)
			continue
		}
		next := filepath.Join(at, part)
		st, err := os.Lstat(next)
		if err != nil {
			return next, "", err
		}
		if st.Mode()&fs.ModeSymlink != 0 {
			to, err := os.Readlink(next)
			if hops++; err != nil || hops > 40 {
				return next, "link", err
			}
			if filepath.IsAbs(to) {
				at = "/"
			}
			todo = append(strings.Split(to, "/"), todo...)
			continue
		}
		at = next
		if why, err = others(at); why != "" || err != nil {
			return at, why, err
		}
	}

	top, err := unix.Open(at, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return at, "", err
	}
	defer unix.Close(top)
	left := mostSealed
	err = filepath.WalkDir(at, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		where = p
		switch left--; {
		case left < 0:
			where, why = at, "large"
		case e.IsDir():
			why, err = others(p)
		case e.Type()&fs.ModeSymlink != 0:
			why, err = leaves(top, strings.TrimPrefix(p, at+"/"))
		}
		if why != "" {
			return fs.SkipAll
		}
		return err
	})
	if why == "" && err == nil {
		where = ""
	}
	return where, why, err
}

// others tells why others than root can put something into a folder. The bits of
// the group also cover lists of access, whose mask they are; a list for what
// will be made in the folder later is not covered.
func others(p string) (why string, err error) {
	var st unix.Stat_t
	if err := unix.Lstat(p, &st); err != nil {
		return "", err
	}
	if st.Uid != 0 || st.Mode&0o022 != 0 {
		return "writable", nil
	}
	switch _, err := unix.Lgetxattr(p, "system.posix_acl_default", nil); {
	case err == nil:
		return "writable", nil
	case !errors.Is(err, unix.ENODATA) && !errors.Is(err, unix.EOPNOTSUPP):
		return "", err
	}
	var d unix.Statfs_t
	if err := unix.Statfs(p, &d); err != nil {
		return "", err
	}
	if !disks[int64(d.Type)] {
		return "disk", nil
	}
	return "", nil
}

// leaves has the kernel follow a link and refuse every step out of the folder.
func leaves(top int, name string) (why string, err error) {
	how := unix.OpenHow{Flags: unix.O_PATH | unix.O_CLOEXEC, Resolve: unix.RESOLVE_BENEATH | unix.RESOLVE_NO_MAGICLINKS}
	fd, err := unix.Openat2(top, name, &how)
	if err == nil {
		return "", unix.Close(fd)
	}
	if errors.Is(err, unix.ENOENT) { // it leads nowhere, inside
		return "", nil
	}
	return "link", nil // out of the folder, in a circle, or an old kernel that cannot tell
}
