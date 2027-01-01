// Package rights changes owner, group and mode of files and folders (FIL-11).
// The Session Worker uses it for what belongs to the person, the Privileged
// Helper for the action "Change owner and mode of chosen items". Every change
// is made on the object that was looked at, never on a path, and no link is
// followed: an attacker who owns a folder can exchange its entries at any
// moment while root works in it.
package rights

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/user"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
)

type Name = safefs.Name

const (
	maxPaths = 10_000
	maxItems = 1_000_000
	maxLeft  = 200
	batch    = 500
)

// ErrKey: the mode would make a key unusable.
var ErrKey = fault.New(422, "FIL-KEY", "With these rights, SSH and other programs would refuse this key, because others could read or change it.", "Keys stay readable for their owner alone.")

var errStop = errors.New("enough")

// Change is a checked wish.
type Change struct {
	paths              []Name
	inside             bool
	uid, gid           int // -1: as it is
	file, fmask        uint32
	folder, dmask      uint32
	hasFile, hasFolder bool
}

// Check turns a wish into a change. Owner and group have to exist.
func Check(in filapi.RightsIn) (*Change, error) {
	c := &Change{paths: in.Paths, inside: in.Inside, uid: -1, gid: -1, hasFile: in.File != nil, hasFolder: in.Folder != nil}
	if len(in.Paths) == 0 || len(in.Paths) > maxPaths {
		return nil, fault.Invalid("paths", "Choose 1 to 10,000 items.")
	}
	for _, p := range in.Paths {
		if err := p.CheckPath(); err != nil {
			return nil, err
		}
		if p == "/" {
			return nil, safefs.Fault(safefs.ErrProtected, "/")
		}
	}
	var err error
	if c.file, c.fmask, err = in.File.Parse(false); err != nil {
		return nil, err
	}
	if c.folder, c.dmask, err = in.Folder.Parse(true); err != nil {
		return nil, err
	}
	number := func(s string) (int, error) {
		n, err := strconv.ParseUint(s, 10, 32)
		if err != nil || n == 0xffffffff {
			return -1, errors.New("no number")
		}
		return int(n), nil
	}
	if in.Owner != "" {
		u, err := user.Lookup(in.Owner)
		if err == nil {
			c.uid, err = number(u.Uid)
		}
		if err != nil {
			return nil, fault.Invalid("owner", "There is no account with this name on this server.")
		}
	}
	if in.Group != "" {
		g, err := user.LookupGroup(in.Group)
		if err == nil {
			c.gid, err = number(g.Gid)
		}
		if err != nil {
			return nil, fault.Invalid("group", "There is no group with this name on this server.")
		}
	}
	if c.uid < 0 && c.gid < 0 && c.fmask == 0 && c.dmask == 0 {
		return nil, fault.Invalid("mode", "Choose what to change.")
	}
	if !in.Everybody && c.Everybody() {
		return nil, fault.Spec("FIL-11-E1").WithStatus(409)
	}
	return c, nil
}

// Everybody tells whether every account could change the items afterwards.
func (c *Change) Everybody() bool { return (c.file|c.folder)&0o002 != 0 }

// Owner tells whether the change gives the items to somebody.
func (c *Change) Owner() bool { return c.uid >= 0 }

func (c *Change) want(st safefs.Info) (uid, gid int, mode uint32) {
	uid, gid, mode = int(st.UID), int(st.GID), st.Mode
	if c.uid >= 0 {
		uid = c.uid
	}
	if c.gid >= 0 {
		gid = c.gid
	}
	if st.Kind == safefs.Folder {
		return uid, gid, mode&^c.dmask | c.folder
	}
	mode = mode&^c.fmask | c.file
	if uid != int(st.UID) || gid != int(st.GID) {
		mode &^= 0o6000 // the right to act as the owner was given by the old one
	}
	return uid, gid, mode
}

// Work applies a change or takes one back.
type Work struct {
	Ctx context.Context
	// Root: the work is done with full rights, so more is refused.
	Root bool
	// Allow decides about an item, or nil.
	Allow func(d *safefs.Dir, n Name, st safefs.Info, owner bool) error
	// Old gets the former values in groups, before the next group is changed.
	Old  func([]filapi.OldRights) error
	Told func(at Name, done int64)

	Out   filapi.RightsOut
	homes map[string]bool
	old   []filapi.OldRights
	done  int64
}

func (w *Work) left(p Name, err error) {
	var f *fault.Fault
	if errors.As(err, &f) && f.Code == ErrKey.Code {
		if len(w.Out.Keys) < maxLeft {
			w.Out.Keys = append(w.Out.Keys, p)
		}
	}
	if w.Out.LeftCount++; len(w.Out.Left) < maxLeft {
		f := fault.From(safefs.Fault(err, p.Base()))
		msg := f.Message
		if f.Next != "" {
			msg += " " + f.Next
		}
		w.Out.Left = append(w.Out.Left, filapi.Left{Path: p, Code: f.Code, Reason: msg})
	}
}

func (w *Work) flush() error {
	if len(w.old) == 0 {
		return nil
	}
	l := w.old
	w.old = nil
	if w.Old == nil {
		return nil
	}
	return w.Old(l)
}

func (w *Work) begin() {
	w.Out = filapi.RightsOut{Left: []filapi.Left{}, Keys: []Name{}}
	w.homes = homes()
}

// Do changes everything that was chosen. An error ends the work; what stayed
// as it was is in Out.
func (w *Work) Do(c *Change) error {
	w.begin()
	for _, p := range c.paths {
		d, n, err := safefs.Locate(p)
		if err != nil {
			if len(c.paths) == 1 {
				return safefs.Fault(err, p.Base())
			}
			w.left(p, err)
			continue
		}
		if err := Stored(d); err != nil {
			d.Close()
			return err
		}
		err = w.item(d, n, p, c, 0)
		d.Close()
		if err != nil && !errors.Is(err, errStop) {
			if w.Ctx.Err() != nil {
				w.Out.Stopped = true
				return errors.Join(w.flush())
			}
			_ = w.flush()
			return err
		}
	}
	if err := w.flush(); err != nil {
		return err
	}
	if w.Out.Changed == 0 && w.Out.Same == 0 && w.Out.LeftCount > 0 && len(c.paths) == 1 && !c.inside {
		l := w.Out.Left[0]
		return fault.New(403, l.Code, l.Reason, "").With("path", l.Path.Wire())
	}
	return nil
}

func (w *Work) item(d *safefs.Dir, n, at Name, c *Change, depth int) error {
	if err := w.Ctx.Err(); err != nil {
		return err
	}
	if depth > 1500 || w.done >= maxItems {
		return errStop
	}
	h, err := hold(d, n)
	if err != nil {
		w.left(at, err)
		return nil
	}
	st := h.st
	if st.Kind == safefs.Link {
		h.close()
		if depth == 0 {
			w.left(at, fault.New(422, "FIL-LINK", "“"+n.Display()+"” is a link. Links have no rights of their own.", "Choose the item to which it leads."))
		}
		return nil
	}
	w.done++
	if w.Told != nil {
		w.Told(at, w.done)
	}
	// The change may take away the right to enter, or give it.
	var sub *safefs.Dir
	if st.Kind == safefs.Folder && c.inside {
		sub, _ = d.Sub(n, true)
	}
	defer func() { sub.Close() }()
	uid, gid, mode := c.want(st)
	owner := uid != int(st.UID) || gid != int(st.GID)
	switch {
	case !owner && mode == st.Mode:
		w.Out.Same++
	default:
		err := w.change(d, n, h, uid, gid, mode, owner)
		if err == nil {
			w.Out.Changed++
			if w.Out.Before == "" {
				w.Out.Before, w.Out.After = say(st.UID, st.GID, st.Mode), say(uint32(uid), uint32(gid), mode) //nolint:gosec // checked numbers
			}
			w.old = append(w.old, filapi.OldRights{Path: at, Ident: st.Ident(), UID: st.UID, GID: st.GID, Mode: st.Mode})
			if len(w.old) >= batch {
				if err := w.flush(); err != nil {
					h.close()
					return err
				}
			}
		} else {
			w.left(at, err)
		}
	}
	h.close()
	if st.Kind != safefs.Folder || !c.inside {
		return nil
	}
	if sub == nil {
		if sub, err = d.Sub(n, true); err != nil {
			w.left(at, err)
			return nil
		}
	}
	// The folder that is entered must be the one that was examined.
	if now, err := sub.Stat(); err != nil || !now.Same(st) {
		w.left(at, safefs.ErrChanged)
		return nil
	}
	err = sub.Each(func(e safefs.Entry) error { return w.item(sub, e.Name, at.Join(e.Name), c, depth+1) })
	if err != nil && w.Ctx.Err() == nil && !errors.Is(err, errStop) {
		var f *fault.Fault
		if errors.As(err, &f) { // the values could not be kept
			return err
		}
		w.left(at, err)
		return nil
	}
	return err
}

func say(uid, gid, mode uint32) string {
	return fmt.Sprintf("%s:%s %04o", AccountOf(uid), GroupOf(gid), mode)
}

// AccountOf and GroupOf give names, or the number where there is none.
func AccountOf(uid uint32) string {
	s := strconv.FormatUint(uint64(uid), 10)
	if u, err := user.LookupId(s); err == nil {
		return u.Username
	}
	return s
}

func GroupOf(gid uint32) string {
	s := strconv.FormatUint(uint64(gid), 10)
	if g, err := user.LookupGroupId(s); err == nil {
		return g.Name
	}
	return s
}

func (w *Work) change(d *safefs.Dir, n Name, h *handle, uid, gid int, mode uint32, owner bool) error {
	if w.Allow != nil {
		if err := w.Allow(d, n, h.st, owner); err != nil {
			return err
		}
	}
	if w.Root && h.st.Kind == safefs.File {
		// Somebody may have given a foreign file a second name here.
		if h.st.Links > 1 {
			return fault.New(409, "FIL-SECOND-NAME", "This file has another name somewhere else, which would change as well.", "Change it in a terminal if that is wanted.")
		}
		if h.st.Mode&0o6000 != 0 {
			return fault.New(409, "FIL-SPECIAL-RIGHTS", "This program runs with the rights of its owner.", "It stays as it is.")
		}
	}
	if err := w.key(d, n, h, mode); err != nil {
		return err
	}
	if owner {
		if err := h.own(uid, gid); err != nil {
			return err
		}
	}
	if owner || mode != h.st.Mode {
		if err := h.chmod(mode); err != nil {
			if owner {
				_ = h.own(int(h.st.UID), int(h.st.GID))
			}
			return err
		}
	}
	// Some disks say yes and change nothing.
	if now, err := h.stat(); err == nil && (now.Mode != mode || int(now.UID) != uid || int(now.GID) != gid) {
		if now.Mode == h.st.Mode && now.UID == h.st.UID && now.GID == h.st.GID {
			return notStored("")
		}
	}
	return nil
}

// Keys are refused when others could read or change them afterwards: SSH does
// not accept such a key, and then nobody can sign in with it.
func (w *Work) key(d *safefs.Dir, n Name, h *handle, mode uint32) error {
	st := h.st
	if st.Kind == safefs.Folder {
		if mode&0o022 != 0 && (n == ".ssh" || w.homes[st.Ident()]) {
			return ErrKey
		}
		return nil
	}
	if st.Kind != safefs.File {
		return nil
	}
	in, _ := d.Path()
	ssh := in.Base() == ".ssh"
	s := string(n)
	switch {
	case ssh && (s == "authorized_keys" || s == "authorized_keys2" || s == "config"):
		if mode&0o022 != 0 {
			return ErrKey
		}
		return nil
	case strings.HasSuffix(s, ".pub"), ssh && strings.HasPrefix(s, "known_hosts"):
		return nil
	case ssh, strings.HasPrefix(s, "id_"):
		if mode&0o077 != 0 && (ssh || private(h)) {
			return ErrKey
		}
	case strings.HasSuffix(s, ".pem"), strings.HasSuffix(s, ".key"):
		// A group may hold the key of a web server; everybody may not.
		if mode&0o007 != 0 && st.Mode&0o007 == 0 && private(h) {
			return ErrKey
		}
	}
	return nil
}

func private(h *handle) bool { return bytes.Contains(h.head(), []byte("PRIVATE KEY-----")) }

func homes() map[string]bool {
	out := map[string]bool{}
	for _, a := range Accounts() {
		if a.Home == "" || a.Home == "/" || (a.UID < 1000 && a.UID != 0 && a.UID != 501) {
			continue
		}
		var s unix.Stat_t
		if unix.Stat(a.Home, &s) == nil {
			out[fmt.Sprintf("%d:%d", uint64(s.Dev), s.Ino)] = true //nolint:unconvert // differs between systems
		}
	}
	return out
}

// Back gives items their former values if they are still the same objects.
func (w *Work) Back(list []filapi.OldRights) error {
	if w.homes == nil {
		w.begin()
	}
	for _, o := range list {
		if err := w.Ctx.Err(); err != nil {
			return err
		}
		if err := w.back(o); err != nil {
			w.left(o.Path, err)
		}
	}
	return nil
}

func (w *Work) back(o filapi.OldRights) error {
	if err := o.Path.CheckPath(); err != nil {
		return err
	}
	if o.Path == "/" || o.UID == 0xffffffff || o.GID == 0xffffffff || o.Mode&^0o7777 != 0 {
		return safefs.ErrProtected
	}
	d, n, err := safefs.Locate(o.Path)
	if err != nil {
		return err
	}
	defer d.Close()
	h, err := hold(d, n)
	if err != nil {
		return err
	}
	defer h.close()
	if h.st.Ident() != o.Ident || h.st.Kind == safefs.Link {
		return safefs.ErrChanged
	}
	mode := o.Mode
	if h.st.Kind != safefs.Folder {
		mode &= 0o777 // nothing here ever took more than that away
		if h.st.Mode&0o6000 != 0 && h.st.UID == o.UID && h.st.GID == o.GID {
			mode |= h.st.Mode & 0o6000
		}
	}
	w.done++
	if w.Told != nil {
		w.Told(o.Path, w.done)
	}
	owner := h.st.UID != o.UID || h.st.GID != o.GID
	if !owner && h.st.Mode == mode {
		w.Out.Same++
		return nil
	}
	if err := w.change(d, n, h, int(o.UID), int(o.GID), mode, owner); err != nil {
		return err
	}
	w.Out.Changed++
	return nil
}

// without rights of their own are file systems of other systems.
var without = map[string]string{
	"vfat": "uid=, gid=, fmask= and dmask=", "msdos": "uid=, gid=, fmask= and dmask=", "exfat": "uid=, gid=, fmask= and dmask=", "ntfs": "uid=, gid=, fmask= and dmask=",
	"ntfs3": "uid=, gid=, fmask= and dmask=", "fuseblk": "uid=, gid=, fmask= and dmask=", "cifs": "uid=, gid=, file_mode= and dir_mode=", "smb3": "uid=, gid=, file_mode= and dir_mode=",
}

func notStored(options string) *fault.Fault {
	f := fault.Spec("FIL-11-E2").WithStatus(409)
	if options == "" {
		options = "uid=, gid= and umask="
	}
	f.Next = "The options " + options + " of its mount decide who may use the files. They stand in /etc/fstab."
	return f.With("options", options)
}

// Stored refuses disks that do not keep Linux permissions, with the setting
// that decides there.
func Stored(d *safefs.Dir) error {
	sp, err := disks.Of(d.FD())
	if err != nil {
		return nil //nolint:nilerr // the change itself will tell
	}
	if o, ok := without[sp.Type]; ok {
		return notStored(o)
	}
	return nil
}
