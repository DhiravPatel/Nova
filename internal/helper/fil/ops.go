// Package fil holds three actions of the closed list of the Privileged Helper
// (chapter 3.5 of the specification): "Read one protected file", "Write one
// protected file" and "Change owner and mode of chosen items".
//
// Two people have to examine every change. Nothing that Core says is believed.
// What counts is the real place of the file that was opened, which the kernel
// tells, and never the path of the request: whoever owns a folder can put a
// link into it while root works there.
package fil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/fil/protapi"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/modules/svc/units"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/fil/rights"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type Name = safefs.Name

type helper struct {
	mu  sync.Mutex // one change at a time
	dir string     // for earlier versions
	// root is empty, or a folder that stands for / in tests.
	root string
	now  func() time.Time
	// run calls a checker; over shows a new file in the place of the old one.
	run func(ctx context.Context, over map[string]string, like string, argv ...string) (string, error)
	// reload has systemd read its settings again.
	reload func(context.Context) error
}

// Register adds the operations.
func Register(r *ops.Registry) {
	(&helper{
		dir: filepath.Join(paths.FromEnv().State, "helper", "versions"), now: time.Now,
		run: func(ctx context.Context, over map[string]string, like string, argv ...string) (string, error) {
			return outside.Run(ctx, 20*time.Second, outside.As{Over: over, Like: like}, argv...)
		},
		reload: func(ctx context.Context) error {
			b, err := units.OpenRoot(ctx)
			if err != nil {
				return err
			}
			defer b.Close()
			return b.Conn().Object("org.freedesktop.systemd1", "/org/freedesktop/systemd1").CallWithContext(ctx, "org.freedesktop.systemd1.Manager.Reload", 0).Err
		},
	}).register(r)
}

func (h *helper) register(r *ops.Registry) {
	ops.Handle(r, protapi.OpRead, h.read)
	ops.Handle(r, protapi.OpWrite, h.write)
	ops.Handle(r, protapi.OpVersions, h.versions)
	ops.Handle(r, protapi.OpRestore, h.restore)
	ops.Stream(r, protapi.OpRights, h.rights)
	ops.Stream(r, protapi.OpBack, h.back)
}

func name(p string) (Name, error) {
	n := Name(p)
	if err := n.CheckPath(); err != nil || filepath.Clean(p) != p || p == "/" {
		return "", fault.Invalid("path", "This is not the full path of a file.")
	}
	return n, nil
}

// opened is a file together with the folder in which it really lies.
type opened struct {
	d    *safefs.Dir
	n    Name
	path string
	// as is the place whose rules count: path, or that of a link of the system
	// that leads here, such as /etc/ssh/sshd_config.
	as string
	f  *os.File
	st safefs.Info
}

func (o *opened) close() {
	if o.f != nil {
		o.f.Close()
	}
	o.d.Close()
}

// own tells whether only root can change what lies in the folder.
func own(d *safefs.Dir) bool {
	st, err := d.Stat()
	return err == nil && (st.UID == 0 || int(st.UID) == os.Getuid()) && st.Mode&0o022 == 0
}

// errNoFolder: a folder on the way is missing, which write may make.
var errNoFolder = errors.New("the folder does not exist")

// open opens a file. follow lets links lead to another place, which is then
// judged like any other; without it a link anywhere on the way is refused.
func (h *helper) open(p Name, follow bool) (*opened, error) {
	var d *safefs.Dir
	n := p.Base()
	var err error
	if follow {
		d, n, err = safefs.Resolve(Name(h.at(string(p))))
	} else {
		var root *safefs.Dir
		if root, err = safefs.Open(Name(h.at("/"))); err == nil {
			d, err = root.Walk(Name(strings.TrimPrefix(string(p.Parent()), "/")), nil)
			root.Close()
		}
	}
	if errors.Is(err, fs.ErrNotExist) && !follow {
		return nil, errNoFolder
	}
	if err != nil {
		return nil, safefs.Fault(err, p.Base())
	}
	o := &opened{d: d, n: n}
	if err = h.place(o); err != nil { // before it is opened
		o.close()
		return nil, err
	}
	if o.f, o.st, err = d.OpenFile(n); err != nil {
		if errors.Is(err, fs.ErrNotExist) && !follow {
			return o, nil // the caller decides about a new file
		}
		o.close()
		return nil, safefs.Fault(err, n)
	}
	if err = h.place(o); err != nil { // and again with the file itself
		o.close()
		return nil, err
	}
	// In a folder of somebody else this may be a second name of a file that is
	// refused at its own place.
	if o.st.Links > 1 && !own(d) {
		o.close()
		return nil, refusal("This file has another name somewhere else.")
	}
	if o.st.Size > protapi.Most {
		o.close()
		return nil, fault.New(413, "FIL-TOO-LARGE", "This file is larger than 5 MB.", "Change it in a terminal.")
	}
	return o, nil
}

func (o *opened) content() ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(o.f, protapi.Most+1))
	if err != nil {
		return nil, safefs.Fault(err, o.n)
	}
	return b, text(b)
}

func text(b []byte) error {
	switch {
	case len(b) > protapi.Most:
		return fault.New(413, "FIL-TOO-LARGE", "This file is larger than 5 MB.", "Change it in a terminal.")
	case bytes.IndexByte(b, 0) >= 0:
		return fault.New(422, "FIL-NO-TEXT", "This is not a text file.", "Only settings that are text can be changed here.")
	case bytes.Contains(b, []byte("PRIVATE KEY-----")):
		return refusal("It contains a secret key.")
	}
	return nil
}

func (h *helper) read(c *ops.Call, in protapi.ReadIn) (*protapi.File, error) {
	p, err := name(in.Path)
	if err != nil {
		return nil, err
	}
	o, err := h.open(p, true)
	if err != nil {
		return nil, err
	}
	defer o.close()
	b, err := o.content()
	if err != nil {
		return nil, err
	}
	c.Log.Info("protected file read", "path", o.path, "person", c.Claims.Person)
	return &protapi.File{Path: o.path, Content: b, Version: o.st.Version(), Size: o.st.Size, Modified: o.st.Modified.UTC(),
		Mode: fmt.Sprintf("%04o", o.st.Mode), Owner: rights.AccountOf(o.st.UID), Group: rights.GroupOf(o.st.GID), About: h.aboutOpened(o)}, nil
}

func plain(s string, most int) bool {
	return len(s) <= most && !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f })
}

func (h *helper) write(c *ops.Call, in protapi.WriteIn) (*protapi.Written, error) {
	p, err := name(in.Path)
	if err != nil {
		return nil, err
	}
	if !plain(in.Reason, 2000) || !plain(in.By, 500) {
		return nil, fault.Invalid("reason", "Write the reason as one line of text.")
	}
	if in.Keep < 5 || in.Keep > 100 {
		return nil, fault.Invalid("keep", "Keep 5 to 100 versions.")
	}
	if err := text(in.Content); err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	made := false
	o, err := h.open(p, false)
	if err == nil && o.f == nil || errors.Is(err, errNoFolder) {
		if o != nil {
			o.close()
		}
		if in.Version != "" {
			return nil, changed(nil)
		}
		if o, err = h.begin(p); err == nil {
			made, in.Version = true, o.st.Version()
		}
	} else if err == nil && in.Version == "" {
		o.close()
		return nil, safefs.Fault(fs.ErrExist, p.Base())
	}
	if err != nil {
		return nil, err
	}
	defer o.close()
	done := false
	defer func() {
		if made && !done {
			_ = o.d.Unlink(o.n)
		}
	}()
	if o.st.Version() != in.Version {
		return nil, changed(&o.st)
	}
	if o.st.Links > 1 {
		return nil, refusal("This file has another name somewhere else, which would change as well.")
	}
	old, err := o.content()
	if err != nil {
		return nil, err
	}
	out := &protapi.Written{Path: o.path, Version: o.st.Version(), Size: o.st.Size, About: h.aboutOpened(o)}
	if bytes.Equal(old, in.Content) && !made {
		out.Same = true
		return out, nil
	}
	if out.Checked, err = h.check(c, o, old, in); err != nil {
		return nil, err
	}
	if !made {
		if out.Kept, err = h.keep(o, old, in); err != nil {
			return nil, err // without a way back nothing is changed
		}
	}
	// The test took a while, and the owner of the folder may have moved it.
	was := *o
	if err := h.place(o); err != nil {
		return nil, err
	} else if o.path != was.path || o.as != was.as {
		return nil, refusal("Its folder was moved in the meantime.")
	}
	w, err := o.d.WriteFile(o.n, bytes.NewReader(in.Content), safefs.WriteOptions{IfVersion: in.Version})
	if err != nil {
		if errors.Is(err, safefs.ErrChanged) {
			now, _ := o.d.Lstat(o.n)
			return nil, changed(&now)
		}
		return nil, safefs.Fault(err, o.n)
	}
	done = true
	if within(o.path, "/etc/systemd/system") || o.as == "/etc/fstab" {
		if err := h.reload(context.WithoutCancel(c)); err != nil {
			c.Log.Warn("systemd did not read its settings again", "err", err)
		}
	}
	out.Version, out.Size = w.Version(), w.Size
	out.Diff = difference(o.path, old, in.Content)
	c.Log.Info("protected file written", "path", o.path, "person", c.Claims.Person, "checked", out.Checked)
	return out, nil
}

// begin makes an empty file at a place that the program itself offers for
// additions. An empty one is harmless everywhere, and the test needs a file at
// this place.
func (h *helper) begin(p Name) (*opened, error) {
	if !h.offered(string(p)) {
		return nil, safefs.Fault(fs.ErrNotExist, p.Base())
	}
	if why := refused(string(p)); why != "" { // before a folder is made for it
		return nil, refusal(why)
	}
	root, err := safefs.Open(Name(h.at("/")))
	if err != nil {
		return nil, err
	}
	defer root.Close()
	d, err := root.Walk(Name(strings.TrimPrefix(string(p.Parent()), "/")), func(up *safefs.Dir, n Name) error {
		if err := up.Mkdir(n, 0o755); err != nil {
			return err
		}
		sub, err := up.Sub(n, true)
		if err != nil {
			return err
		}
		defer sub.Close()
		return unix.Fchmod(sub.FD(), 0o755) // whatever the mask of this process is
	})
	if err != nil {
		return nil, safefs.Fault(err, p.Base())
	}
	o := &opened{d: d, n: p.Base()}
	if err := h.place(o); err != nil {
		o.close()
		return nil, err
	}
	f, err := d.Create(o.n, 0o600)
	if err == nil {
		mode := uint32(0o644)
		if within(o.path, "/etc/sudoers.d") {
			mode = 0o440
		}
		err = unix.Fchmod(int(f.Fd()), mode)
		f.Close()
	}
	if err == nil {
		o.f, o.st, err = d.OpenFile(o.n)
	}
	if err != nil {
		_ = d.Unlink(o.n)
		o.close()
		return nil, safefs.Fault(err, p.Base())
	}
	return o, nil
}

func (h *helper) offered(p string) bool {
	for _, b := range beside {
		if b.folder != "" && b.folder+"/"+b.name == p {
			return h.exists(b.file)
		}
	}
	u, ok := strings.CutPrefix(p, "/etc/systemd/system/")
	if u, ok2 := strings.CutSuffix(u, ".d/override.conf"); ok && ok2 {
		return !strings.ContainsAny(u, "/\\") && h.unitThere(u)
	}
	return false
}

func changed(now *safefs.Info) error {
	f := fault.Spec("FIL-13-E2").WithStatus(409)
	if now != nil && !now.Modified.IsZero() {
		f.Message = "Somebody else changed this file " + ago(time.Since(now.Modified)) + "."
		f = f.With("modifiedAt", now.Modified.UTC()).With("version", now.Version())
	} else {
		f.Message = "Somebody else removed this file."
		f = f.With("gone", true)
	}
	return f
}

func ago(d time.Duration) string {
	n, unit := int(d.Minutes()), "minute"
	switch {
	case d < 90*time.Second:
		return "a moment ago"
	case d >= 48*time.Hour:
		n, unit = int(d.Hours()/24), "day"
	case d >= 2*time.Hour:
		n, unit = int(d.Hours()), "hour"
	}
	if n == 1 {
		return "one " + unit + " ago"
	}
	return fmt.Sprintf("%d %ss ago", n, unit)
}

// rights changes owner and mode of chosen items.
func (h *helper) rights(c *ops.Call, in filapi.RightsIn, st *rpc.Stream) error {
	ch, err := rights.Check(in)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(c)
	defer cancel()
	go func() {
		if _, err := st.Recv(); err == nil {
			cancel()
		}
	}()
	c.Log.Info("rights changed", "items", len(in.Paths), "first", in.Paths[0].Display(), "person", c.Claims.Person)
	return rights.Serve(ctx, st, mayChange, true, func(w *rights.Work) error { return w.Do(ch) })
}

func (h *helper) back(c *ops.Call, _ struct{}, st *rpc.Stream) error {
	return rights.ServeBack(c, st, mayChange, true)
}
