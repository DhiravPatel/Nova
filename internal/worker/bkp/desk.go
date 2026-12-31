package bkp

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// desk is a private folder for the time of one operation. While its lock is
// held nobody sweeps it away; after a crash the lock is free.
type desk struct {
	dir  string
	lock *os.File
}

func desks() string { return filepath.Join(filepath.Dir(unit.Root()), "bkp") }

func newDesk() (k *desk, err error) {
	if err := os.MkdirAll(desks(), 0o700); err != nil {
		return nil, err
	}
	for range 3 { // sweep may have taken the lock in the moment before
		if k, err = tryDesk(); err == nil {
			break
		}
	}
	return k, err
}

func tryDesk() (*desk, error) {
	dir, err := os.MkdirTemp(desks(), "work-")
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err == nil {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	}
	if err != nil {
		f.Close()
		return nil, errors.Join(err, os.RemoveAll(dir))
	}
	return &desk{dir, f}, nil
}

func (k *desk) Close() { _ = os.RemoveAll(k.dir); k.lock.Close() }

// room is the free space for copies of databases.
func (k *desk) room() int64 { return free(int(k.lock.Fd())) }

func (k *desk) path(n string) string { return filepath.Join(k.dir, n) }

// remember notes a hidden folder elsewhere that has to go with this one.
func (k *desk) remember(stage Name) error {
	return os.WriteFile(k.path("stage"), []byte(stage), 0o600)
}

// sweep removes the folders of operations that did not end by themselves.
func sweep() {
	l, _ := filepath.Glob(filepath.Join(desks(), "work-*"))
	for _, dir := range l {
		f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDWR, 0)
		if err != nil {
			// Without a lock it may have been made just now.
			if i, err := os.Lstat(dir); err == nil && time.Since(i.ModTime()) > time.Hour {
				_ = os.RemoveAll(dir)
			}
			continue
		}
		if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil {
			dropStage(filepath.Join(dir, "stage"))
			_ = os.RemoveAll(dir)
		}
		f.Close()
	}
}

func dropStage(note string) {
	f, err := os.Open(note)
	if err != nil {
		return
	}
	b, _ := io.ReadAll(io.LimitReader(f, safefs.MaxPath))
	f.Close()
	d, n, err := safefs.Locate(Name(b))
	if err != nil {
		return
	}
	defer d.Close()
	if i, err := d.Lstat(n); err == nil && unfinished(n) && i.Kind == safefs.Folder && int(i.UID) == os.Getuid() {
		remove(d, n)
	}
}
