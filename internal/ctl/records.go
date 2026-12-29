package ctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/modules/bkp/copies"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/setup"
	"github.com/nova-desktop/nova/internal/updater"
)

// The copies of NOVA's own records on the console (BKP-14). Everything except
// `copy` also works while Core cannot start.
func init() {
	add("records", Command{Help: "list, copy, check or restore NOVA's own records", Run: runRecords})
}

const recordsUse = `Use one of these:

  nova records list              show the copies
  nova records copy              make a copy now
  nova records check [NAME]      open a copy, or the newest one, and read it completely
  nova records restore           put the newest sound copy in place of the records
      --copy NAME                this one, from the list
      --file PATH                a file from another place
      --yes                      do not ask
`

func runRecords(e *Env, args []string) error {
	if len(args) == 0 {
		fmt.Fprint(e.ErrOut, recordsUse)
		return errUsage
	}
	do := map[string]func(*Env, []string) error{"list": listRecords, "copy": copyRecords, "check": checkRecords, "restore": restoreRecords}[args[0]]
	switch {
	case args[0] == "-h" || args[0] == "--help" || args[0] == "help":
		fmt.Fprint(e.Out, recordsUse)
		return flag.ErrHelp
	case do == nil:
		fmt.Fprintf(e.ErrOut, "%q is not known here.\n\n%s", args[0], recordsUse)
		return errUsage
	}
	if err := e.needRoot(); err != nil {
		return err
	}
	return do(e, args[1:])
}

// recordsWork runs one step as Core's account. Root itself never opens these
// files: the folder belongs to Core, and a link in it must not lead root
// anywhere. Tests put the same steps in its place.
var recordsWork = func(e *Env, in io.Reader, args ...string) ([]byte, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(e, 10*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, exe, append([]string{"records-work"}, args...)...)
	c.Dir, c.Env, c.Stdin = "/", []string{}, in
	if e.Dirs.Dev {
		c.Env = []string{"NOVA_DEV_ROOT=" + filepath.Dir(e.Dirs.State)}
	} else {
		cred, err := install.Credential(setup.CoreAccount)
		if err != nil {
			return nil, err
		}
		c.SysProcAttr = &syscall.SysProcAttr{Credential: cred}
	}
	var out, bad bytes.Buffer
	c.Stdout, c.Stderr = &out, &bad
	if err := c.Run(); err != nil {
		t := strings.TrimSpace(bad.String())
		if i := strings.LastIndexByte(t, '\n'); i >= 0 {
			t = t[i+1:]
		}
		// The log line of the inner process: only its reason is of interest.
		if _, why, ok := strings.Cut(t, " err="); ok {
			t = strings.Trim(why, `"`)
		}
		if t == "" {
			t = err.Error()
		}
		return nil, errors.New(t)
	}
	return out.Bytes(), nil
}

func work[T any](e *Env, in io.Reader, args ...string) (v T, err error) {
	b, err := recordsWork(e, in, args...)
	if err == nil {
		err = json.Unmarshal(b, &v)
	}
	return v, err
}

var whys = map[string]string{
	copies.Nightly: "every night", copies.ByHand: "by hand", copies.Before: "before an update", copies.Aside: "set aside by a restore",
}

func local(at string) string {
	t := core.ParseTime(at)
	if t.IsZero() {
		return "unknown time"
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

func size(n int64) string {
	if n < 1<<20 {
		return fmt.Sprintf("%d KB", (n+1023)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
}

// updates are the copies that the Updater has made. Only root reads them.
func updates(e *Env) (out []copies.Copy) {
	l, _ := filepath.Glob(filepath.Join(updater.Dir(e.Dirs), "records-*", "records.db"))
	for _, p := range l {
		if i, err := os.Lstat(p); err == nil && i.Mode().IsRegular() {
			if w, err := os.Stat(p + "-wal"); err == nil && w.Size() > 0 {
				continue
			}
			out = append(out, copies.Copy{Name: p, At: core.FormatTime(i.ModTime()), Why: copies.Before, Size: i.Size()})
		}
	}
	return out
}

func listRecords(e *Env, args []string) error {
	if err := parse(e.flags("records list"), args); err != nil {
		return err
	}
	l, err := work[[]copies.Copy](e, nil, "list")
	if err != nil {
		return err
	}
	up := updates(e)
	if len(l)+len(up) == 0 {
		fmt.Fprintln(e.Out, "There are no copies yet. NOVA makes one every night at 2:00.")
		return nil
	}
	for _, c := range l {
		fmt.Fprintf(e.Out, "%s  %8s  %-22s  --copy %s\n", local(c.At), size(c.Size), whys[c.Why], c.Name)
	}
	for _, c := range up {
		fmt.Fprintf(e.Out, "%s  %8s  %-22s  --file %s\n", local(c.At), size(c.Size), whys[c.Why], c.Name)
	}
	fmt.Fprintln(e.Out, "\nThe master key is not in any of them. Without "+e.Dirs.MasterKey()+", stored secrets in a copy cannot be read.")
	return nil
}

func copyRecords(e *Env, args []string) error {
	if err := parse(e.flags("records copy"), args); err != nil {
		return err
	}
	var c copies.Copy
	if err := e.Local("records.console-copy", struct{}{}, &c); err != nil {
		return err
	}
	fmt.Fprintf(e.Out, "Copied and checked: %s (%s)\n", filepath.Join(copies.Dir(e.Dirs), c.Name), size(c.Size))
	return nil
}

func describe(e *Env, r copies.Report) {
	if r.People > 0 {
		fmt.Fprintf(e.Out, "  People in it: %d\n", r.People)
	}
	fmt.Fprintf(e.Out, "  Audit log: %d entries, the newest from %s\n", r.Entries, local(r.LastAt))
	if !r.ChainOK {
		fmt.Fprintln(e.Out, "  Its audit log had been changed from outside of NOVA before the copy was made.")
	}
	if r.KeyKnown && !r.KeyFits {
		fmt.Fprintln(e.Out, "  It belongs to a different master key. Stored secrets in it, such as codes of authenticator apps, cannot be read here.")
	}
}

func checkRecords(e *Env, args []string) error {
	name := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		name, args = args[0], args[1:]
	}
	if err := parse(e.flags("records check"), args); err != nil {
		return err
	}
	if name == "" {
		l, err := work[[]copies.Copy](e, nil, "list")
		if err != nil {
			return err
		}
		for _, c := range l {
			if c.Why != copies.Aside {
				name = c.Name
				break
			}
		}
		if name == "" {
			return errors.New("there are no copies yet")
		}
	}
	r, err := work[copies.Report](e, nil, "check", name)
	if err != nil {
		return err
	}
	if !r.Sound {
		return fmt.Errorf("%s is damaged: %s", name, r.Problem)
	}
	fmt.Fprintln(e.Out, name+" is sound.")
	describe(e, r)
	return nil
}

// choice is the copy that will be restored.
type choice struct {
	note copies.Restored
	file string
	r    copies.Report
	at   string
}

func choose(e *Env, name string) (*choice, error) {
	l, err := work[[]copies.Copy](e, nil, "list")
	if err != nil {
		return nil, err
	}
	for _, c := range l {
		if name != "" && c.Name != name || name == "" && c.Why == copies.Aside {
			continue
		}
		x := &choice{note: copies.Restored{Copy: c.Name, CopyAt: c.At}, at: c.At}
		if c.Why == copies.Aside {
			return x, nil // checked while it is prepared, together with its journal
		}
		if x.r, err = work[copies.Report](e, nil, "check", c.Name); err != nil {
			return nil, err
		}
		if x.r.Sound {
			return x, nil
		}
		fmt.Fprintf(e.ErrOut, "%s is damaged and left out: %s\n", c.Name, x.r.Problem)
		if name != "" {
			break
		}
	}
	if name != "" {
		return nil, fmt.Errorf("%s cannot be restored. Look at the others with: sudo nova records list", name)
	}
	if up := updates(e); len(up) > 0 {
		return nil, fmt.Errorf("there is no sound nightly copy, but there is one from before an update: sudo nova records restore --file %s", up[0].Name)
	}
	return nil, errors.New("there is no sound copy of the records on this server")
}

func restoreRecords(e *Env, args []string) error {
	var name, file string
	var yes bool
	f := e.flags("records restore")
	f.StringVar(&name, "copy", "", "name of a copy from the list")
	f.StringVar(&file, "file", "", "a copy from another place")
	f.BoolVar(&yes, "yes", false, "do not ask")
	if err := parse(f, args); err != nil {
		return err
	}
	if name != "" && file != "" {
		fmt.Fprintln(e.ErrOut, "Name a copy or a file, not both.")
		return errUsage
	}
	unlock, err := lockState(e)
	if err != nil {
		return err
	}
	defer unlock()
	if s, err := updater.LoadState(e.Dirs); err == nil && s.ID != "" && !s.Over() {
		return errors.New("NOVA is being updated right now. Look at it with: nova update --status")
	}
	if e.Dirs.Dev && coreAnswers(e) {
		return errors.New("stop `nova dev` first: in development nobody else stops the parts")
	}
	x := &choice{note: copies.Restored{Copy: copies.FromFile}, file: file}
	if file == "" {
		if x, err = choose(e, name); err != nil {
			return err
		}
	}
	x.note.At, x.note.By = core.Now(), "root"
	if u := os.Getenv("SUDO_USER"); u != "" {
		x.note.By = u
	}

	// Everything that can fail happens now, while the parts still work.
	var in io.Reader
	if file != "" {
		h, err := os.Open(file)
		if err != nil {
			return err
		}
		defer h.Close()
		if i, err := h.Stat(); err != nil || !i.Mode().IsRegular() {
			return errors.Join(err, errors.New(file+" is not a file"))
		} else if w, err := os.Stat(file + "-wal"); err == nil && w.Size() > 0 {
			return errors.New(file + " has an unfinished journal beside it and is not complete by itself")
		}
		in = h
	}
	n, err := json.Marshal(x.note)
	if err != nil {
		return err
	}
	if x.r, err = work[copies.Report](e, in, "prepare", string(n)); err != nil {
		return fmt.Errorf("this copy cannot be used, and nothing was changed: %w", err)
	}
	if x.at == "" {
		x.at = x.r.LastAt
	}
	fmt.Fprintf(e.Out, "The copy from %s is sound, and this version of NOVA can read it.\n", local(x.at))
	describe(e, x.r)
	p, err := work[copies.Present](e, nil, "look", x.r.LastAt)
	if err != nil {
		return err
	}
	if p.Problem != "" {
		fmt.Fprintln(e.Out, "\nThe present records are damaged or missing: "+p.Problem)
	} else {
		fmt.Fprintf(e.Out, "\nThe present records can be read. They reach to %s. Audit entries that the copy does not have: %d.\n", local(p.LastAt), p.Later)
	}
	fmt.Fprint(e.Out, `
People, roles, settings and the audit log return to the state of the copy: whoever was removed since then is back, and later changes are gone.
Everybody has to sign in again. Files, projects, containers and open shells are not touched.
The present records are kept beside the copies.
`)
	if !yes {
		fmt.Fprint(e.Out, "\nType restore to go on: ")
		var s string
		_, _ = fmt.Fscanln(e.In, &s)
		if s != "restore" {
			fmt.Fprintln(e.Out, "Nothing was changed.")
			return nil
		}
	}
	// From here on it is finished, also if the SSH session closes.
	inner := *e
	inner.Context = context.WithoutCancel(e.Context)
	aside := ""
	place := func() (err error) {
		aside, err = work[string](&inner, nil, "place")
		return err
	}
	if e.Dirs.Dev {
		err = place()
	} else {
		fmt.Fprintln(e.Out, "Stopping the parts of NOVA …")
		if err = install.Restart(&inner, place); err == nil {
			err = install.WaitHealthy(&inner, e.Dirs, e.Version, time.Minute)
		}
	}
	back := ""
	if aside != "" {
		if back = "\nThe former records are kept. To return to them: sudo nova records restore --copy " + aside; p.Problem != "" {
			back = "\nThe damaged file is kept in " + filepath.Join(copies.Dir(e.Dirs), aside)
		}
	}
	if err != nil {
		return fmt.Errorf("the restoring did not finish: %w%s", err, back)
	}
	fmt.Fprintln(e.Out, "NOVA's records are back in the state of "+local(x.at)+"."+back)
	return nil
}

func coreAnswers(e *Env) bool {
	c, err := rpc.Unix(e.Dirs.CoreSocket())(e)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// lockState keeps a second restoring away.
func lockState(e *Env) (func(), error) {
	f, err := os.Open(e.Dirs.State)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("NOVA is not set up on this server")
	}
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("somebody else is restoring the records right now")
	}
	return func() { f.Close() }, nil
}
