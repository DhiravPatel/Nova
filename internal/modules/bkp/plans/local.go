package plans

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/nova-desktop/nova/internal/carry"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/bkp/copies"
	"github.com/nova-desktop/nova/internal/vault"
)

// localID is a place in Core's own folder for copies that no target took. They
// are sent on as soon as one answers (BKP-05).
const localID = "local"

func (m *Module) localDir() string { return filepath.Join(m.k.Dirs.Core(), "copies-waiting") }

func (m *Module) localTarget() *Target {
	return &Target{ID: localID, Name: "This server", Place: carry.Place{Kind: localID, Folder: m.localDir()}, Look: &carry.Look{Deletes: true, SameDisk: true}, Rating: Rating{"no", "no", "no", "no", ""}}
}

// anyTarget also knows the local place.
func (m *Module) anyTarget(ctx context.Context, id string) (*Target, error) {
	if id == localID {
		return m.localTarget(), nil
	}
	return m.target(ctx, id)
}

func (m *Module) local(ctx context.Context, k *vault.Keys, l []source) (*Target, *vault.Target, error) {
	if err := os.MkdirAll(m.localDir(), 0o700); err != nil {
		return nil, nil, err
	}
	free, err := copies.Space(m.localDir())
	if err != nil {
		return nil, nil, err
	}
	need := int64(0)
	for _, s := range l {
		if s.kind == kindDatabase {
			need += max(s.bytes, 0)
		} else if s.kind != kindRecords {
			o, err := m.scan(m.k.System(ctx, "backups.run", "BKP-05"), s.folder)
			if err != nil {
				return nil, nil, err
			}
			need += o.Bytes
		}
	}
	// The disk of the system must not be filled by a help.
	if free < 2*need+1<<30 {
		return nil, nil, fault.New(502, "BKP-NO-TARGET", "No target can be reached, and there is not enough space to keep a copy here.", "Look at the targets, then try again.").With("need", need).With("free", free)
	}
	t := m.localTarget()
	v, err := m.vaultOf(ctx, t, k.ID(), 0)
	return t, v, err
}

// forward sends waiting copies to their targets.
func (m *Module) forward(ctx context.Context) error {
	l, err := m.copies(ctx, `JOIN bkp_held h ON h.copy=c.id WHERE h.target=? AND h.state='there' ORDER BY c.at`, localID)
	if err != nil || len(l) == 0 {
		return err
	}
	for _, c := range l {
		k, _, err := m.open(ctx, c.key)
		if err != nil {
			return err
		}
		here := disk(m.localDir())
		x, err := m.learned(ctx, m.localTarget(), c.key, here)
		if err != nil {
			return err
		}
		for i := range c.Held {
			h := &c.Held[i]
			if h.Target == localID || h.State != "absent" {
				continue
			}
			t, err := m.target(ctx, h.Target)
			if err != nil {
				continue
			}
			v, err := m.vaultOf(ctx, t, c.key, 0)
			if err == nil {
				err = m.placeKeys(ctx, t)
			}
			if err == nil {
				err = k.Forward(ctx, vault.Source{Store: here, Index: x}, v, c.ID)
			}
			if err != nil {
				m.failedAt(ctx, t, err)
				continue
			}
			t.Error, t.ErrorAt = nil, ""
			h.State, h.Error = "there", ""
			if err := errors.Join(m.saveTarget(ctx, t), m.saveCopy(ctx, c)); err != nil {
				return err
			}
			// One target is enough to give the space here back.
			if err := here.Delete(ctx, "copies/"+c.ID); err != nil {
				return err
			}
			c.at(localID).State = "gone"
			if err := m.saveCopy(ctx, c); err != nil {
				return err
			}
			break
		}
	}
	var left int
	if err := m.k.DB().QueryRowContext(ctx, `SELECT count(*) FROM bkp_held WHERE target=? AND state='there'`, localID).Scan(&left); err != nil || left > 0 {
		return err
	}
	keys, err := m.keys(ctx)
	for _, k := range keys {
		err = errors.Join(err, m.index(m.localTarget(), k.ID).drop(ctx))
	}
	return errors.Join(err, os.RemoveAll(m.localDir()))
}

// disk is a Store in a folder of Core.
type disk string

func (d disk) path(name string) (string, error) {
	p := filepath.FromSlash(name)
	if !filepath.IsLocal(p) {
		return "", vault.ErrAbsent
	}
	return filepath.Join(string(d), p), nil
}

func (d disk) Put(_ context.Context, name string, data []byte) error {
	p, err := d.path(name)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(p), ".new-")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err = errors.Join(err, f.Sync(), f.Close()); err == nil {
		err = os.Rename(f.Name(), p)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

func (d disk) Get(_ context.Context, name string, off, n int64) ([]byte, error) {
	p, err := d.path(name)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p) //nolint:gosec // a local name below our own folder
	if errors.Is(err, fs.ErrNotExist) {
		return nil, vault.ErrAbsent
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if n < 0 {
		n = vault.ObjectMax
	}
	return io.ReadAll(io.NewSectionReader(f, off, n))
}

func (d disk) List(_ context.Context, prefix string, each func(vault.Object) error) error {
	err := filepath.WalkDir(string(d), func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		rel, err := filepath.Rel(string(d), p)
		if err != nil {
			return err
		}
		if rel = filepath.ToSlash(rel); !strings.HasPrefix(rel, prefix) || strings.HasPrefix(e.Name(), ".new-") {
			return nil
		}
		i, err := e.Info()
		if err != nil {
			return err
		}
		return each(vault.Object{Name: rel, Size: i.Size(), At: i.ModTime()})
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (d disk) Delete(_ context.Context, name string) error {
	p, err := d.path(name)
	if err != nil {
		return err
	}
	if err := os.Remove(p); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return vault.ErrAbsent
}

// reachPlace opens a place, for tests and for the local one, too.
func (m *Module) reachPlace(p carry.Place) vault.Store {
	if p.Kind == localID {
		return disk(p.Folder)
	}
	return carry.New(m.way(p.Kind), p)
}
