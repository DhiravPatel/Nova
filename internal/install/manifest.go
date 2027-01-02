// Package install checks a server before the installation, finishes the
// installation, keeps the install record and removes NOVA again
// (INS-01, INS-02, INS-03, INS-16).
package install

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/nova-desktop/nova/internal/paths"
)

// Manifest names everything that an installation adds. The packages, the plan
// of the one-line script and the install record are made from the same file,
// so that what is announced and what is removed cannot differ.
type Manifest struct {
	Package   string    `json:"package"`
	Accounts  []Account `json:"accounts"`
	Units     []string  `json:"units"`  // switched on, in this order
	Chosen    []string  `json:"chosen"` // switched on only by a choice of a person, never by the installation
	Folders   []string  `json:"folders"`
	Ports     []Port    `json:"ports"`
	Untouched string    `json:"untouched"`
	Remove    string    `json:"remove"`
	Files     []File    `json:"files,omitempty"` // added by the build
}

type Account struct {
	Name    string `json:"name"`
	Purpose string `json:"purpose"`
}

type Port struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
	Purpose string `json:"purpose"`
}

type File struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Release tells an installed version where new ones come from. The build
// writes it; Repository can be replaced in /etc/nova/update.json (a mirror).
type Release struct {
	Repository  string    `json:"repository"`
	Channel     string    `json:"channel"`
	Built       time.Time `json:"built"`       // a list of versions from before this is refused
	VersionsKey string    `json:"versionsKey"` // Ed25519, base64; empty in builds without updates
	NoticesKey  string    `json:"noticesKey"`
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func LoadManifest(d paths.Dirs) (m Manifest, err error) {
	return m, readJSON(filepath.Join(d.Lib, "manifest.json"), &m)
}

func LoadRelease(d paths.Dirs) (r Release, err error) {
	if err = readJSON(filepath.Join(d.Lib, "release.json"), &r); err != nil {
		return r, err
	}
	var own struct {
		Repository string `json:"repository"`
	}
	if err := readJSON(filepath.Join(d.Config, "update.json"), &own); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return r, err
	}
	if own.Repository != "" {
		r.Repository = own.Repository
	}
	return r, nil
}

// WriteFile replaces a file completely or not at all, and has it on the disk
// before it returns, so that a power cut leaves the old or the new content.
func WriteFile(path string, b []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err = errors.Join(err, f.Chmod(mode), f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	return SyncDir(filepath.Dir(path))
}

func SyncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

func WriteJSON(path string, v any, mode os.FileMode) error {
	b, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	return WriteFile(path, append(b, '\n'), mode)
}
