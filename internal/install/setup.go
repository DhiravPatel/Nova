package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/setup"
)

// Files that finish or end the keeping of data after a removal.
const (
	keptTimer   = "/etc/systemd/system/nova-kept-data.timer"
	keptService = "/etc/systemd/system/nova-kept-data.service"
	keptStamp   = "/var/lib/systemd/timers/stamp-nova-kept-data.timer"
)

// FirstStart is set by nova-setup.service: the package was installed into a
// machine image, and this is the first real start of a copy.
const FirstStart = "NOVA_FIRST_START"

// Setup finishes an installation or an upgrade. It may be repeated: twice
// gives the same result as once (INS-R5). upgrade is true if the package
// manager replaced an older or equal version.
func Setup(ctx context.Context, d paths.Dirs, version string, upgrade bool, out io.Writer) error {
	if d.Dev {
		return setup.Run(d)
	}
	if os.Getuid() != 0 {
		return errors.New("this needs root rights")
	}
	m, err := LoadManifest(d)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(d.State, 0o755); err != nil {
		return err
	}
	rec, err := LoadRecord(d)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Truncate(time.Second)
	from := ""
	if rec == nil {
		rec = &Record{At: now, By: who(), Items: []Item{}, History: []Change{}}
	}
	if upgrade && rec.Has("package", m.Package) && rec.Version != version {
		from = rec.Version
	}
	rel, err := LoadRelease(d)
	if err != nil {
		return err
	}
	// The record comes before the act, so that nothing can exist unrecorded.
	rec.Removing = ""
	rec.Channel = rel.Channel
	rec.Add("package", m.Package, "")
	rec.keepFiles(m.Files)
	for _, f := range m.Folders {
		rec.Add("folder", f, "")
	}
	for _, a := range m.Accounts {
		if _, err := user.Lookup(a.Name); err != nil {
			rec.Add("account", a.Name, "")
		}
	}
	for _, u := range m.Units {
		rec.Add("unit", u, "")
	}
	for _, f := range strings.Fields(os.Getenv("NOVA_SOURCE_FILES")) {
		if filepath.IsAbs(f) {
			rec.Add("source", f, "")
		}
	}
	if v := os.Getenv("NOVA_SCRIPT_VERSION"); v != "" {
		rec.ScriptVersion, rec.ScriptSHA256 = v, os.Getenv("NOVA_SCRIPT_SHA256")
	}
	if v := os.Getenv("NOVA_PACKAGE_SHA256"); v != "" {
		rec.PackageSHA256 = v
	}
	if rec.Version != version {
		rec.History = append(rec.History, Change{Version: version, From: rec.Version, At: now, By: who()})
		rec.Version = version
	}
	if err := rec.Save(d); err != nil {
		return err
	}
	if _, err := Run(ctx, time.Minute, nil, "/usr/bin/systemd-sysusers", "/usr/lib/sysusers.d/nova.conf"); err != nil {
		return err
	}
	if _, err := Run(ctx, time.Minute, nil, "/usr/bin/systemd-tmpfiles", "--create", "/usr/lib/tmpfiles.d/nova.conf"); err != nil {
		return err
	}
	enable := append([]string{"enable"}, m.Units...)
	if _, err := os.Stat("/run/systemd/system"); err != nil || os.Getenv("NOVA_IMAGE") == "1" {
		// A machine image: no keys and no code, so that copies share none.
		if _, err := Systemctl(ctx, enable...); err != nil {
			return err
		}
		fmt.Fprintln(out, "NOVA is prepared. Keys are created at the first start of the machine; then run: sudo nova claim-code")
		return nil
	}
	if err := takeBack(ctx, d); err != nil {
		return err
	}
	if err := setup.Run(d); err != nil {
		return err
	}
	if rec.Check == nil {
		rec.Check = Check(ctx, CheckOptions{Installed: true})
		if err := rec.Save(d); err != nil {
			return err
		}
	}
	if _, err := Systemctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if _, err := Systemctl(ctx, enable...); err != nil {
		return err
	}
	if os.Getenv(FirstStart) == "1" {
		return nil // the start of the machine goes on from here
	}
	var sockets []string
	for _, u := range m.Units {
		if strings.HasSuffix(u, ".socket") {
			sockets = append(sockets, u)
		}
	}
	if os.Getenv("NOVA_UPDATER") == "1" {
		// The Updater goes on from here. It belongs to the version before and
		// does not know sockets that are new in this one. Nobody waits for
		// them: a repair at the start of the machine runs before other units.
		_, err := Systemctl(ctx, append([]string{"start", "--no-block"}, sockets...)...)
		return err
	}
	if _, err := Systemctl(ctx, append([]string{"start"}, sockets...)...); err != nil {
		return failed(ctx, out, err)
	}
	between := func() error { return nil }
	if from != "" {
		// An upgrade by the package manager has no automatic return, but a
		// copy of the records from before.
		between = func() error { return CopyRecords(d, filepath.Join(d.State, "updater", "before-"+clean(from))) }
	}
	if err := Restart(ctx, between); err != nil {
		return failed(ctx, out, err)
	}
	if err := WaitHealthy(ctx, d, version, 45*time.Second); err != nil {
		return failed(ctx, out, err)
	}
	if from != "" {
		fmt.Fprintln(out, "NOVA was updated to version "+version+". Shells and projects kept running.")
		return nil
	}
	NextStep(ctx, d, version, out)
	return nil
}

func clean(v string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune("0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ.-+~", r) {
			return r
		}
		return '_'
	}, strings.TrimLeft(v, "."))
}

func who() string {
	if u := os.Getenv("SUDO_USER"); u != "" {
		return u
	}
	return "root"
}

// failed shows the log of the part that did not start (INS-02-E3).
func failed(ctx context.Context, out io.Writer, cause error) error {
	f := fault.Spec("INS-02-E3")
	fmt.Fprintf(out, "\n%s\n  %v\n\n", f.Message, cause)
	for _, u := range append([]string{"nova-helper.service", "nova-broker.service"}, Parts...) {
		s, _ := Systemctl(ctx, "is-active", u)
		if s = strings.TrimSpace(s); s == "active" || (s == "inactive" && !strings.Contains(cause.Error(), "helper") && !strings.Contains(cause.Error(), "broker")) {
			continue
		}
		log, _ := Run(ctx, 20*time.Second, nil, "/usr/bin/journalctl", "-u", u, "-n", "15", "--no-pager", "-o", "cat")
		fmt.Fprintf(out, "Last lines of %s:\n%s\n", u, log)
	}
	fmt.Fprintln(out, "To leave the server as it was before: sudo nova remove --data delete")
	return f.WithDetail(cause.Error())
}

// takeBack gives kept data of an earlier installation back to Core.
func takeBack(ctx context.Context, d paths.Dirs) error {
	if _, err := os.Stat(keptTimer); err == nil {
		_, _ = Systemctl(ctx, "disable", "--now", filepath.Base(keptTimer))
		if err := errors.Join(remove(keptTimer), remove(keptService), remove(keptStamp)); err != nil {
			return err
		}
	}
	uid, gid, err := setup.UID(setup.CoreAccount)
	if err != nil {
		return err
	}
	for _, dir := range []string{d.Core(), filepath.Dir(d.TicketKey())} {
		if err := chownAll(dir, uid, gid); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// GiveBack makes Core the owner of its records and keys again.
func GiveBack(d paths.Dirs) error {
	uid, gid, err := setup.UID(setup.CoreAccount)
	if err != nil {
		return err
	}
	return errors.Join(chownAll(d.Core(), uid, gid), chownAll(filepath.Dir(d.TicketKey()), uid, gid))
}

func chownAll(dir string, uid, gid int) error {
	return filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return os.Lchown(p, uid, gid) //nolint:gosec // follows no link, and only NOVA writes in these folders
	})
}

func remove(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// CopyRecords copies the files of Core into a folder that only root reads.
// Nothing may use the records at that moment.
func CopyRecords(d paths.Dirs, to string) error {
	if err := os.RemoveAll(to); err != nil {
		return err
	}
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	return copyCore(d.Core(), to)
}

func copyCore(from, to string) error {
	list, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	for _, e := range list {
		if !e.Type().IsRegular() || (!strings.HasPrefix(e.Name(), "records.db") && !strings.HasPrefix(e.Name(), "events.db")) {
			continue
		}
		if err := CopyFile(filepath.Join(from, e.Name()), filepath.Join(to, e.Name()), 0o600); err != nil {
			return err
		}
	}
	return SyncDir(to)
}

// RestoreRecords puts a copy back. The present files are kept beside it, so
// that nothing is lost without a trace.
func RestoreRecords(d paths.Dirs, from, aside string) error {
	if _, err := os.Stat(filepath.Join(from, "records.db")); err != nil {
		return fmt.Errorf("the copy of the records is missing: %w", err)
	}
	uid, gid, err := setup.UID(setup.CoreAccount)
	if err != nil {
		return err
	}
	if err := errors.Join(os.RemoveAll(aside), os.MkdirAll(aside, 0o700)); err != nil {
		return err
	}
	list, err := os.ReadDir(d.Core())
	if err != nil {
		return err
	}
	for _, e := range list {
		if strings.HasPrefix(e.Name(), "records.db") || strings.HasPrefix(e.Name(), "events.db") {
			if err := os.Rename(filepath.Join(d.Core(), e.Name()), filepath.Join(aside, e.Name())); err != nil {
				return err
			}
		}
	}
	if err := copyCore(from, d.Core()); err != nil {
		return err
	}
	return chownAll(d.Core(), uid, gid)
}

func CopyFile(from, to string, mode os.FileMode) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|syscall.O_NOFOLLOW, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Chmod(mode), out.Sync(), out.Close())
}
