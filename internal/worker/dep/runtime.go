package dep

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Runtime writes an installed version of a language as tar, with bin/ in its
// root.
func (m *Module) Runtime(ctx context.Context, in release.Runtime, w io.Writer) error {
	p, ok := m.runtimeDir(in.Lang, in.Version)
	if !ok {
		return noRuntime(safefs.Name(in.Lang).Display(), safefs.Name(in.Version).Display())
	}
	d, err := safefs.Open(safefs.Name(filepath.Clean(p)))
	if err != nil {
		return safefs.Fault(err, "")
	}
	defer d.Close()
	return pack(ctx, d, w, func(rel safefs.Name) bool { return rel == ".nova-runtime.json" })
}

// The kept store of packages is one archive. The Builder has written it and
// only the Builder opens it again: nothing of it ever becomes a file here.
const (
	storeDir  = "store"
	storeFile = "packages.tar"
)

// CacheGive writes the kept store, or nothing if there is none.
func (m *Module) CacheGive(ctx context.Context, in release.CacheIn, w io.Writer) error {
	d, err := m.app(in.App, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer d.Close()
	s, err := d.Sub(storeDir, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return safefs.Fault(err, "")
	}
	defer s.Close()
	f, _, err := s.OpenFile(storeFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return safefs.Fault(err, "")
	}
	defer f.Close()
	_, err = io.Copy(w, &reading{ctx, f})
	return err
}

var errLarge = errors.New("the store has grown too large")

// CacheTake replaces the kept store and returns its size. One that has grown
// over its limit is emptied, so that it begins anew: 0.
func (m *Module) CacheTake(ctx context.Context, in release.CacheIn, r io.Reader) (int64, error) {
	if in.MaxMB < 0 || in.MaxMB > 1<<20 {
		return 0, fault.Invalid("maxMB", "Give at most 1 TB.")
	}
	d, err := m.app(in.App, true)
	if err != nil {
		return 0, err
	}
	defer d.Close()
	defer m.lock("store " + in.App)()
	s, err := child(d, storeDir, 0o700)
	if err != nil {
		return 0, safefs.Fault(err, "")
	}
	defer s.Close()
	_ = s.Each(func(e safefs.Entry) error { // of an attempt that was interrupted
		if strings.HasPrefix(string(e.Name), safefs.TempPrefix) {
			_ = s.Unlink(e.Name)
		}
		return nil
	})
	src := &most{r: &reading{ctx, r}, left: int64(in.MaxMB) << 20}
	w, err := s.WriteFile(storeFile, src, safefs.WriteOptions{Mode: 0o600})
	switch {
	case errors.Is(err, errLarge):
		// The rest has to be read, or the caller waits for ever.
		if _, err := io.Copy(io.Discard, src.r); err != nil {
			return 0, err
		}
		return 0, m.empty(s)
	case err != nil:
		return 0, safefs.Fault(err, "")
	}
	return w.Size, nil
}

type most struct {
	r    io.Reader
	left int64
}

func (l *most) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	if l.left -= int64(n); l.left < 0 {
		return 0, errLarge
	}
	return n, err
}

func (m *Module) empty(s *safefs.Dir) error {
	if err := s.Unlink(storeFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return safefs.Fault(err, "")
	}
	return nil
}

// CacheClear removes the kept store.
func (m *Module) CacheClear(in release.CacheIn) error {
	d, err := m.app(in.App, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer d.Close()
	defer m.lock("store " + in.App)()
	s, err := d.Sub(storeDir, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return safefs.Fault(err, "")
	}
	defer s.Close()
	return m.empty(s)
}
