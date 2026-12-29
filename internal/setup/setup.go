// Package setup creates the folders and keys that NOVA needs. It runs with
// root rights during the installation, may be repeated, and never replaces a
// key that exists.
package setup

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"

	"github.com/nova-desktop/nova/internal/paths"
)

// Accounts of the parts without rights.
const (
	WebAccount    = "nova-web"
	CoreAccount   = "nova-core"
	EngineAccount = "nova-engine"
)

func UID(name string) (int, int, error) {
	u, err := user.Lookup(name)
	if err != nil {
		return 0, 0, err
	}
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	return uid, gid, errors.Join(err1, err2)
}

// Run creates everything that is missing.
func Run(d paths.Dirs) error {
	uid, gid := os.Getuid(), os.Getgid()
	if !d.Dev {
		var err error
		if uid, gid, err = UID(CoreAccount); err != nil {
			return fmt.Errorf("the account %s does not exist: %w", CoreAccount, err)
		}
	}
	for _, f := range []struct {
		path     string
		mode     os.FileMode
		uid, gid int
	}{
		{d.Config, 0o755, os.Getuid(), os.Getgid()},
		{d.State, 0o755, os.Getuid(), os.Getgid()},
		{d.Core(), 0o700, uid, gid},
		{filepath.Dir(d.TicketKey()), 0o700, uid, gid},
	} {
		if err := os.MkdirAll(f.path, f.mode); err != nil {
			return err
		}
		if err := errors.Join(os.Chmod(f.path, f.mode), os.Chown(f.path, f.uid, f.gid)); err != nil {
			return err
		}
	}
	if err := secret(d.TicketKey(), ed25519.SeedSize, uid, gid); err != nil {
		return err
	}
	if err := secret(d.MasterKey(), 32, uid, gid); err != nil {
		return err
	}
	seed, err := os.ReadFile(d.TicketKey())
	if err != nil {
		return err
	}
	if len(seed) != ed25519.SeedSize {
		return errors.New("the signing key is damaged")
	}
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	return writeFile(d.TicketPublic(), pub, 0o644, os.Getuid(), os.Getgid())
}

func secret(path string, size, uid, gid int) error {
	if st, err := os.Lstat(path); err == nil {
		if !st.Mode().IsRegular() || st.Size() != int64(size) {
			return fmt.Errorf("%s exists but is damaged; it is not replaced, because data could become unreadable", path)
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	b := make([]byte, size)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	return writeFile(path, b, 0o600, uid, gid)
}

// writeFile replaces a file completely or not at all.
func writeFile(path string, b []byte, mode os.FileMode, uid, gid int) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err = errors.Join(err, f.Chmod(mode), f.Chown(uid, gid), f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
