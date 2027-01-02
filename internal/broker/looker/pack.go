package looker

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"
)

// pack writes everything in a volume as a tar archive, after the first line.
// An archive that breaks off has no end, so a reader never takes it for whole.
// Pipes, sockets and devices are left out: programs make them anew.
func pack(ctx context.Context, root string, out io.Writer) error {
	say := json.NewEncoder(out)
	r, err := os.OpenRoot(root)
	if err != nil {
		return say.Encode(codeOf(err))
	}
	defer r.Close()
	if err := say.Encode(Out{}); err != nil {
		return err
	}
	w := tar.NewWriter(out)
	if err := fs.WalkDir(r.FS(), ".", func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == Bin {
			return fs.SkipDir
		}
		st, err := r.Lstat(p)
		if err != nil {
			return err
		}
		s := st.Sys().(*syscall.Stat_t)
		h := &tar.Header{Name: p, Mode: int64(unixMode(st.Mode())), Uid: int(s.Uid), Gid: int(s.Gid), ModTime: st.ModTime(), Format: tar.FormatPAX}
		switch m := st.Mode(); {
		case m.IsDir():
			h.Typeflag, h.Name = tar.TypeDir, p+"/"
			return w.WriteHeader(h)
		case m&fs.ModeSymlink != 0:
			h.Typeflag = tar.TypeSymlink
			if h.Linkname, err = r.Readlink(p); err != nil {
				return err
			}
			return w.WriteHeader(h)
		case !m.IsRegular():
			return nil
		}
		f, err := r.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		h.Typeflag, h.Size = tar.TypeReg, st.Size()
		if err := w.WriteHeader(h); err != nil {
			return err
		}
		_, err = io.CopyN(w, f, h.Size) // one that shrinks meanwhile ends everything
		return err
	}); err != nil {
		return err
	}
	return w.Close()
}

// unpack fills an empty volume. Every path is opened below the root, so an
// archive of somebody else cannot write anywhere else.
func unpack(ctx context.Context, root string, in io.Reader) (out Out, err error) {
	b, err := os.OpenRoot(root)
	if err != nil {
		return out, err
	}
	defer b.Close()
	d, err := b.Open(".")
	if err != nil {
		return out, err
	}
	names, _ := d.Readdirnames(1)
	d.Close()
	if len(names) > 0 {
		return out, &failure{code: "exists"}
	}
	type folder struct {
		path string
		h    *tar.Header
	}
	var folders []folder
	r := tar.NewReader(in)
	for {
		if err := ctx.Err(); err != nil {
			return Out{}, err
		}
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return Out{}, err
		}
		p := path.Clean(h.Name)
		if path.IsAbs(h.Name) || p == ".." || strings.HasPrefix(p, "../") || h.Mode&^0o7777 != 0 || h.Uid < 0 || h.Gid < 0 {
			return Out{}, &failure{code: "path", detail: h.Name}
		}
		if sparse(h) {
			return Out{}, &failure{code: "path", detail: h.Name}
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if p != "." {
				if err := b.Mkdir(p, 0o700); err != nil {
					return Out{}, err
				}
			}
			folders = append(folders, folder{p, h})
			continue
		case tar.TypeSymlink:
			if err := errors.Join(b.Symlink(h.Linkname, p), b.Lchown(p, h.Uid, h.Gid)); err != nil {
				return Out{}, err
			}
			continue
		case tar.TypeReg:
		default:
			return Out{}, &failure{code: "path", detail: h.Name}
		}
		f, err := b.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return Out{}, err
		}
		n, err := io.Copy(f, r) //nolint:gosec // neither compressed nor with holes (sparse): never more than what arrives
		// The owner first: changing it takes special bits away.
		if err := errors.Join(err, f.Close(), b.Lchown(p, h.Uid, h.Gid), b.Chmod(p, fileMode(h.Mode)), b.Chtimes(p, time.Time{}, h.ModTime)); err != nil {
			return Out{}, err
		}
		out.Files, out.Bytes = out.Files+1, out.Bytes+n
	}
	for _, f := range slices.Backward(folders) {
		if err := errors.Join(b.Lchown(f.path, f.h.Uid, f.h.Gid), b.Chmod(f.path, fileMode(f.h.Mode)), b.Chtimes(f.path, time.Time{}, f.h.ModTime)); err != nil {
			return Out{}, err
		}
	}
	return out, nil
}

// sparse tells whether a file has holes. A few bytes can describe one that
// fills every disk; pack never writes such a file.
func sparse(h *tar.Header) bool {
	for k := range h.PAXRecords {
		if strings.HasPrefix(k, "GNU.sparse.") {
			return true
		}
	}
	return h.Typeflag == tar.TypeGNUSparse
}

func fileMode(v int64) fs.FileMode {
	m := fs.FileMode(v & 0o777)
	for bit, x := range map[int64]fs.FileMode{0o4000: fs.ModeSetuid, 0o2000: fs.ModeSetgid, 0o1000: fs.ModeSticky} {
		if v&bit != 0 {
			m |= x
		}
	}
	return m
}
