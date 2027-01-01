package pkg

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	"github.com/nova-desktop/nova/internal/paths"
)

// Settings that are removed with their package are kept for 30 days, readable
// only for root, because they may contain passwords.

const keepFor = 30 * 24 * time.Hour

func keptDir(d paths.Dirs) string { return filepath.Join(pkgapi.Dir(d), "kept") }
func keptFile(d paths.Dirs, name string) string {
	return filepath.Join(keptDir(d), strings.ReplaceAll(name, ":", "_")+".tar.gz")
}

// keptAt tells when the settings of a package were kept.
func keptAt(d paths.Dirs, name string) string {
	st, err := os.Stat(keptFile(d, name))
	if err != nil || time.Since(st.ModTime()) > keepFor {
		return ""
	}
	return st.ModTime().UTC().Format(time.RFC3339)
}

// conffiles are the settings files of a package, as dpkg knows them.
func (a *apt) conffiles(ctx context.Context, name string) ([]string, error) {
	s, err := a.s.ask(ctx, dpkgQuery, "--show", "--showformat=${Conffiles}\\n", "--", name)
	if err != nil {
		return nil, err
	}
	l := []string{}
	for x := range strings.Lines(s) {
		if w := strings.Fields(x); len(w) >= 2 && strings.HasPrefix(w[0], "/") {
			l = append(l, w[0])
		}
	}
	return l, nil
}

func keepSettings(ctx context.Context, a *apt, d paths.Dirs, names []string) error {
	if err := os.MkdirAll(keptDir(d), 0o700); err != nil {
		return err
	}
	old, _ := filepath.Glob(filepath.Join(keptDir(d), "*.tar.gz"))
	for _, p := range old {
		if st, err := os.Stat(p); err == nil && time.Since(st.ModTime()) > keepFor {
			_ = os.Remove(p)
		}
	}
	for _, n := range names {
		l, err := a.conffiles(ctx, n)
		if err != nil {
			return err
		}
		if len(l) == 0 {
			continue
		}
		if err := pack(a.at, keptFile(d, n), l); err != nil {
			return err
		}
	}
	return nil
}

func pack(root at, to string, files []string) (err error) {
	f, err := os.CreateTemp(filepath.Dir(to), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	z := gzip.NewWriter(f)
	t := tar.NewWriter(z)
	for _, p := range files {
		st, err := os.Lstat(root.path(p))
		if err != nil || !st.Mode().IsRegular() || st.Size() > 16<<20 {
			continue
		}
		h, err := tar.FileInfoHeader(st, "")
		if err != nil {
			return err
		}
		h.Name = p
		b, err := os.ReadFile(root.path(p))
		if err != nil {
			return err
		}
		h.Size = int64(len(b))
		if err := t.WriteHeader(h); err != nil {
			return err
		}
		if _, err := t.Write(b); err != nil {
			return err
		}
	}
	if err := errors.Join(t.Close(), z.Close(), f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), to)
}

// returnSettings puts kept settings back before the package is installed, which
// then treats them as the person's own. What exists is left alone.
func returnSettings(d paths.Dirs, root at, name string) error {
	if keptAt(d, name) == "" {
		return nil
	}
	f, err := os.Open(keptFile(d, name))
	if err != nil {
		return err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	for t := tar.NewReader(z); ; {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			return os.Remove(f.Name())
		}
		if err != nil {
			return err
		}
		if h.Name != filepath.Clean(h.Name) || !strings.HasPrefix(h.Name, "/etc/") || h.Typeflag != tar.TypeReg {
			continue
		}
		p := root.path(h.Name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		o, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		_, err = io.Copy(o, io.LimitReader(t, 16<<20))
		if os.Getuid() == 0 {
			err = errors.Join(err, o.Chown(h.Uid, h.Gid))
		}
		if err := errors.Join(err, o.Chmod(h.FileInfo().Mode().Perm()), o.Close()); err != nil {
			return err
		}
	}
}
