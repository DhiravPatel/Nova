package plans

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/vault"
)

// cached keeps the packs with lists of files on this server, closed as they
// are. Browsing through old copies then needs no data from the target.
type cached struct {
	vault.Store
	dir string
}

const cacheMax = 512 << 20

func (c cached) path(name string) (string, bool) {
	if !strings.HasPrefix(name, vault.Lists+"/") {
		return "", false
	}
	return filepath.Join(c.dir, filepath.Base(name)), true
}

func (c cached) keep(p string, data []byte) {
	// Only a help: whatever fails here, the target has it.
	if os.MkdirAll(c.dir, 0o700) != nil {
		return
	}
	t := p + ".new"
	if os.WriteFile(t, data, 0o600) != nil || os.Rename(t, p) != nil {
		_ = os.Remove(t)
	}
}

func (c cached) Put(ctx context.Context, name string, data []byte) error {
	err := c.Store.Put(ctx, name, data)
	if p, ok := c.path(name); ok && err == nil {
		c.keep(p, data)
	}
	return err
}

func (c cached) Get(ctx context.Context, name string, off, n int64) ([]byte, error) {
	p, ok := c.path(name)
	if !ok {
		return c.Store.Get(ctx, name, off, n)
	}
	b, err := os.ReadFile(p) //nolint:gosec // the name is a base name below our own folder
	if err == nil {
		now := time.Now()
		_ = os.Chtimes(p, now, now)
	} else {
		if b, err = c.Store.Get(ctx, name, 0, -1); err != nil {
			return nil, err
		}
		c.keep(p, b)
	}
	if n < 0 {
		n = int64(len(b)) - off
	}
	if off < 0 || n < 0 || off+n > int64(len(b)) {
		return nil, vault.ErrDamaged
	}
	return b[off : off+n], nil
}

func (c cached) Delete(ctx context.Context, name string) error {
	if p, ok := c.path(name); ok {
		_ = os.Remove(p)
	}
	return c.Store.Delete(ctx, name)
}

// tidyCache removes what was not used for longest.
func tidyCache(root string) error {
	type file struct {
		path string
		size int64
		at   time.Time
	}
	var l []file
	sum := int64(0)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		i, err := d.Info()
		if err != nil {
			return err
		}
		l, sum = append(l, file{p, i.Size(), i.ModTime()}), sum+i.Size()
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	slices.SortFunc(l, func(a, b file) int { return a.at.Compare(b.at) })
	for _, f := range l {
		if sum <= cacheMax {
			break
		}
		if e := os.Remove(f.path); e == nil {
			sum -= f.size
		}
	}
	return err
}
