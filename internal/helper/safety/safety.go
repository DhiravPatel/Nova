// Package safety is the safety timer of chapter 3.12: a change that could lock
// people out takes itself back unless somebody proves, through a new
// connection, that they can still get in.
//
// # For later modules
//
// It runs inside the Privileged Helper (or as root) and is used in this order:
//
//	k := safety.Here()
//	keep, err := k.Keep("/etc/ssh/sshd_config")          // 1. the present state
//	c, err := k.Begin(safety.Change{What: "ssh.settings", Object: "ssh.service", Person: id,
//	        After: 2 * time.Minute, Steps: []safety.Step{keep, safety.Again("ssh.service")}})
//	//                                                      2. the timer runs from here
//	err = ...                                             // 3. make the change
//	if err != nil { k.Return(c.ID, "the change failed"); return err }
//	k.Took(c.ID)                                          // only connections after this moment prove anything
//	...
//	k.Confirm(c.ID, person)                               // 4. or nothing, then 5. happens by itself
//
// Rules:
//   - Begin before the change, never after it. If Begin fails, do not change
//     anything.
//   - Steps are a closed list: put a file back, or have a unit run (again).
//     There is no step that names a command.
//   - One change waits at a time. A second one is refused, because the state
//     "before" would be unclear.
//   - Removing the last way to full rights or the last key must be refused by
//     the caller. No timer can repair that.
//
// The record lies on disk before the change begins. The clock is a timer of
// systemd that lives outside of NOVA's processes, so it works when the helper,
// Core and the web part are all gone. A second unit, which exists only while a
// change waits, puts the state back during the start of the machine, before
// the network and SSH begin. Both call `nova safety-return`.
package safety

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/paths"
)

// Limits of the waiting time.
const (
	Shortest = time.Minute
	Longest  = 10 * time.Minute
	keepFor  = 30 * 24 * time.Hour // records of changes that are over
	maxFile  = 1 << 20
)

// States of a change.
const (
	Waiting   = "waiting"
	Confirmed = "confirmed"
	Returned  = "returned"
	Broken    = "broken" // a step of the return failed; Outcome says which
)

// Step puts one thing back.
type Step struct {
	Kind string `json:"kind"` // file or unit
	Name string `json:"name"` // path or unit

	// of a file
	Exists  bool        `json:"exists,omitempty"`
	Content []byte      `json:"content,omitempty"`
	Mode    fs.FileMode `json:"mode,omitempty"`
	UID     int         `json:"uid,omitempty"`
	GID     int         `json:"gid,omitempty"`

	// of a unit: Restart also if it runs, because its settings were put back.
	Restart bool `json:"restart,omitempty"`
}

// Runs has a unit running after the return.
func Runs(unit string) Step { return Step{Kind: "unit", Name: unit} }

// Again has a unit start again, with the files of the steps before it.
func Again(unit string) Step { return Step{Kind: "unit", Name: unit, Restart: true} }

type Change struct {
	ID     string        `json:"id"`
	What   string        `json:"what"`   // for example service.restart
	Object string        `json:"object"` // for example ssh.service
	Person string        `json:"person"`
	After  time.Duration `json:"after"`
	Began  time.Time     `json:"began"`
	Took   time.Time     `json:"took"` // the change is in effect since
	Until  time.Time     `json:"until"`
	Steps  []Step        `json:"steps,omitempty"`

	State   string    `json:"state"`
	Settled time.Time `json:"settled"`
	By      string    `json:"by,omitempty"`     // who confirmed or took it back; empty: the timer
	Reason  string    `json:"reason,omitempty"` // timer, start, person, failed
	Proof   string    `json:"proof,omitempty"`  // the connection that proved it
	Outcome []string  `json:"outcome,omitempty"`
}

// Public is the change without the contents of files.
func (c Change) Public() Change {
	s := make([]Step, len(c.Steps))
	for i, x := range c.Steps {
		x.Content = nil
		s[i] = x
	}
	c.Steps = s
	return c
}

// Machine is what the keeper needs from the system. Here() has the real one.
type Machine interface {
	// Arm has `nova safety-return` called after d and at the next start of
	// the machine. Disarm takes both back.
	Arm(ctx context.Context, d time.Duration) error
	Disarm(ctx context.Context) error
	// Unit has a unit running, or start again.
	Unit(ctx context.Context, name string, again bool) error
	// Proof names a connection that was made after a moment, or "".
	Proof(ctx context.Context, after time.Time) (string, error)
}

type Keeper struct {
	Dir string // only for root
	M   Machine
	Now func() time.Time
}

// Here is the keeper of this server.
func Here() *Keeper {
	d := paths.FromEnv()
	return &Keeper{Dir: filepath.Join(d.State, "helper", "safety"), M: machine(), Now: time.Now}
}

var errOther = fault.New(409, "SAFETY-BUSY", "Another change is still waiting for its confirmation.", "Confirm it or take it back first.")

func (k *Keeper) lock() (func(), error) {
	if err := os.MkdirAll(k.Dir, 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(k.Dir, "lock"), os.O_CREATE|os.O_RDWR|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// SyncDir brings the names in a folder onto the disk.
func SyncDir(p string) error {
	d, err := os.Open(p)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Place writes a file completely or not at all, and onto the disk.
func Place(p string, b []byte, mode fs.FileMode, uid, gid int) error {
	f, err := os.CreateTemp(filepath.Dir(p), ".nova-safety-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if uid >= 0 {
		err = errors.Join(err, f.Chown(uid, gid))
	}
	if err = errors.Join(err, f.Chmod(mode), f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), p); err != nil {
		return err
	}
	return SyncDir(filepath.Dir(p))
}

var idForm = regexp.MustCompile(`^[0-9a-f]{24}$`)

func (k *Keeper) file(id string) string { return filepath.Join(k.Dir, id+".json") }

func (k *Keeper) store(c *Change) error {
	b, err := json.Marshal(c)
	if err != nil {
		return err
	}
	return Place(k.file(c.ID), b, 0o600, -1, -1)
}

func (k *Keeper) read(id string) (*Change, error) {
	if !idForm.MatchString(id) {
		return nil, fault.NotFound()
	}
	b, err := os.ReadFile(k.file(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fault.NotFound()
	}
	if err != nil {
		return nil, err
	}
	c := new(Change)
	return c, json.Unmarshal(b, c)
}

// List returns all known changes, the latest first. With an error it still has
// every change that could be read: a damaged record must not hide one that
// waits.
func (k *Keeper) List() ([]Change, error) {
	l, err := os.ReadDir(k.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Change
	var bad error
	for _, e := range l {
		id, ok := strings.CutSuffix(e.Name(), ".json")
		if !ok || !idForm.MatchString(id) {
			continue
		}
		c, err := k.read(id)
		if err != nil {
			bad = errors.Join(bad, fmt.Errorf("record %s: %w", id, err))
			continue
		}
		out = append(out, *c)
	}
	slices.SortFunc(out, func(a, b Change) int { return b.Began.Compare(a.Began) })
	return out, bad
}

// Keep copies a file as it is now. A file that does not exist is removed by
// the return. Links are refused: it would be unclear what to put back.
func (k *Keeper) Keep(p string) (Step, error) {
	s := Step{Kind: "file", Name: p}
	if !filepath.IsAbs(p) || filepath.Clean(p) != p {
		return s, errors.New("safety: the path is not absolute")
	}
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return s, err
	}
	if !st.Mode().IsRegular() || st.Size() > maxFile {
		return s, fmt.Errorf("safety: %s is not an ordinary file of at most 1 MB", p)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return s, err
	}
	s.Exists, s.Content, s.Mode = true, b, st.Mode().Perm()
	if x, ok := st.Sys().(*syscall.Stat_t); ok {
		s.UID, s.GID = int(x.Uid), int(x.Gid)
	}
	return s, nil
}

// Begin stores the change and starts the clock. Only then may the caller act.
func (k *Keeper) Begin(ctx context.Context, c Change) (Change, error) {
	if c.After < Shortest || c.After > Longest {
		return c, fault.Invalid("minutes", "Choose a time from 1 to 10 minutes.")
	}
	if len(c.Steps) == 0 || c.What == "" {
		return c, errors.New("safety: a change without a way back")
	}
	for _, s := range c.Steps {
		if s.Kind != "file" && s.Kind != "unit" || s.Name == "" {
			return c, errors.New("safety: unknown step " + s.Kind)
		}
	}
	unlock, err := k.lock()
	if err != nil {
		return c, err
	}
	defer unlock()
	l, err := k.List()
	if err != nil {
		return c, err
	}
	for _, o := range l {
		if o.State == Waiting {
			return c, errOther.With("id", o.ID).With("object", o.Object)
		}
		if k.Now().Sub(o.Settled) > keepFor {
			_ = os.Remove(k.file(o.ID))
		}
	}
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return c, err
	}
	c.ID, c.State, c.Began = hex.EncodeToString(b), Waiting, k.Now().UTC()
	c.Until, c.Took, c.Settled = c.Began.Add(c.After), time.Time{}, time.Time{}
	if err := k.store(&c); err != nil {
		return c, err
	}
	if err := k.M.Arm(ctx, c.After); err != nil {
		_ = os.Remove(k.file(c.ID))
		return c, errors.Join(fmt.Errorf("safety: the timer did not start: %w", err), k.M.Disarm(ctx))
	}
	return c, nil
}

// Took notes that the change is in effect. Connections from before it prove
// nothing.
func (k *Keeper) Took(id string) (Change, error) {
	unlock, err := k.lock()
	if err != nil {
		return Change{}, err
	}
	defer unlock()
	c, err := k.waiting(id)
	if err != nil {
		return Change{}, err
	}
	c.Took = k.Now().UTC()
	return *c, k.store(c)
}

func (k *Keeper) waiting(id string) (*Change, error) {
	c, err := k.read(id)
	if err != nil {
		return nil, err
	}
	if c.State != Waiting {
		f := fault.New(409, "SAFETY-OVER", "This change does not wait any more.", "Look at its result.")
		if c.State == Returned && c.By == "" {
			f = fault.Spec("SVC-11-E1")
		}
		return nil, f.With("state", c.State)
	}
	return c, nil
}

// Confirm keeps the change, if a connection made after it proves that people
// can still get in.
func (k *Keeper) Confirm(ctx context.Context, id, by string) (Change, error) {
	unlock, err := k.lock()
	if err != nil {
		return Change{}, err
	}
	defer unlock()
	c, err := k.waiting(id)
	if err != nil {
		return Change{}, err
	}
	if c.Took.IsZero() {
		return *c, fault.New(409, "SAFETY-NOT-YET", "The change is still being carried out.", "Try again in a moment.")
	}
	if !k.Now().Before(c.Until) {
		return *c, fault.Spec("SVC-11-E1")
	}
	proof, err := k.M.Proof(ctx, c.Took)
	if err != nil {
		return *c, fault.New(503, "SAFETY-NO-WITNESS", "NOVA cannot see who has signed in to this server.", "The old state returns by itself. Nothing else is needed.").WithDetail(err.Error())
	}
	if proof == "" {
		return *c, fault.New(409, "SAFETY-NO-PROOF", "No new connection has arrived since the change.", "Open a second SSH connection, or sign in at the provider's console, and confirm again. A connection from before proves nothing.")
	}
	c.State, c.By, c.Proof, c.Settled = Confirmed, by, proof, k.Now().UTC()
	c.wipe()
	if err := k.store(c); err != nil {
		return *c, err
	}
	return *c, k.M.Disarm(ctx)
}

// wipe removes stored contents that nobody needs any more.
func (c *Change) wipe() {
	for i := range c.Steps {
		c.Steps[i].Content = nil
	}
}

// Return puts the old state back at once. reason is person or failed.
func (k *Keeper) Return(ctx context.Context, id, by, reason string) (Change, error) {
	unlock, err := k.lock()
	if err != nil {
		return Change{}, err
	}
	defer unlock()
	c, err := k.waiting(id)
	if err != nil {
		return Change{}, err
	}
	return *c, errors.Join(k.back(ctx, c, by, reason), k.M.Disarm(ctx))
}

// ReturnAll takes every waiting change back, before NOVA is removed: nobody
// could confirm it afterwards, and no program would be there to take it back.
// It names what it took back.
func (k *Keeper) ReturnAll(ctx context.Context, by string) ([]string, error) {
	if _, err := os.Stat(k.Dir); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	l, err := k.List() // a damaged record does not keep the others
	var out []string
	for _, c := range l {
		if c.State != Waiting {
			continue
		}
		_, e := k.Return(ctx, c.ID, by, "person")
		if code := fault.From(e); e != nil && code.Code == "SAFETY-OVER" {
			continue // the timer was faster
		}
		if err = errors.Join(err, e); e == nil {
			out = append(out, c.Object)
		}
	}
	return out, err
}

// Settle is what the timer and the start of the machine call. early: the
// machine is starting, so every waiting change is taken back whatever its
// time.
func (k *Keeper) Settle(ctx context.Context, early bool) error {
	unlock, err := k.lock()
	if err != nil {
		return err
	}
	defer unlock()
	l, listErr := k.List() // a damaged record does not keep the others
	left := false
	for i := range l {
		c := &l[i]
		if c.State != Waiting {
			continue
		}
		reason := "timer"
		if early {
			reason = "start"
		} else if k.Now().Before(c.Until.Add(-5 * time.Second)) {
			// The clock of the server was set, or the timer is of another
			// change. When in doubt it counts what the timer measured, so
			// this is only said, not used to wait longer.
			c.Outcome = append(c.Outcome, "the clock of the server differs from the timer")
		}
		if err := k.back(ctx, c, "", reason); err != nil {
			listErr = errors.Join(listErr, err)
			left = left || c.State == Waiting
		}
	}
	if left {
		return listErr
	}
	return errors.Join(listErr, k.M.Disarm(ctx))
}

// loader is a Machine that can have systemd read its definitions again, which
// it does not do by itself after a file was put back.
type loader interface {
	Load(ctx context.Context) error
}

// back carries out the steps. One that fails does not stop the others.
func (k *Keeper) back(ctx context.Context, c *Change, by, reason string) error {
	var failed error
	stale := false // files of systemd were put back and not read yet
	for _, s := range c.Steps {
		var err error
		if l, ok := k.M.(loader); ok && stale && s.Kind == "unit" {
			stale = false
			if err := l.Load(ctx); err != nil {
				failed = errors.Join(failed, fmt.Errorf("reading the definitions: %w", err))
				c.Outcome = append(c.Outcome, "reading the definitions: "+err.Error())
			}
		}
		switch s.Kind {
		case "file":
			stale = stale || strings.HasPrefix(s.Name, "/etc/systemd/")
			if s.Exists {
				err = Place(s.Name, s.Content, s.Mode, s.UID, s.GID)
			} else if err = os.Remove(s.Name); errors.Is(err, fs.ErrNotExist) {
				err = nil
			}
		case "unit":
			err = k.M.Unit(ctx, s.Name, s.Restart)
		default:
			err = errors.New("unknown step")
		}
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("%s %s: %w", s.Kind, s.Name, err))
			c.Outcome = append(c.Outcome, s.Kind+" "+s.Name+": "+err.Error())
		}
	}
	c.State, c.By, c.Reason, c.Settled = Returned, by, reason, k.Now().UTC()
	if failed != nil {
		c.State = Broken // the stored contents stay for a repair by hand
	} else {
		c.wipe()
	}
	return errors.Join(failed, k.store(c))
}
