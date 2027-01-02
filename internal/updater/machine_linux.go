package updater

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/setup"
)

type server struct {
	d       paths.Dirs
	manager string // dpkg or rpm
}

func newMachine(ctx context.Context, d paths.Dirs) (machine, error) {
	m, err := install.LoadManifest(d)
	if err != nil {
		return nil, err
	}
	s := &server{d, install.PackageManager(ctx, m.Package)}
	if s.manager == "" {
		return nil, errors.New("NOVA was not installed by the system's package manager")
	}
	return s, nil
}

func (s *server) Format() string {
	if s.manager == "rpm" {
		return "rpm"
	}
	return "deb"
}

func (s *server) Free() (int64, error) {
	var least int64 = -1
	for _, p := range []string{Dir(s.d), "/usr/bin"} {
		var f syscall.Statfs_t
		if err := syscall.Statfs(p, &f); err != nil {
			return 0, err
		}
		if n := int64(f.Bavail) * f.Bsize; least < 0 || n < least {
			least = n
		}
	}
	return least, nil
}

func (s *server) SaveSelf(to string) error {
	if err := install.CopyFile("/proc/self/exe", to+".part", 0o755); err != nil {
		return err
	}
	return errors.Join(os.Rename(to+".part", to), install.SyncDir(filepath.Dir(to)))
}

// asCore runs a program with the rights of Core and without any network.
func asCore(ctx context.Context, program string, args ...string) error {
	_, err := answerAsCore(ctx, program, args...)
	return err
}

func answerAsCore(ctx context.Context, program string, args ...string) ([]byte, error) {
	cred, err := install.Credential(setup.CoreAccount)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, program, args...)
	c.Env, c.Dir = []string{"NOVA_TRIAL=1"}, "/"
	c.SysProcAttr = &syscall.SysProcAttr{Credential: cred, Cloneflags: syscall.CLONE_NEWNET, Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = 2 * time.Second
	var out, bad bytes.Buffer
	c.Stdout, c.Stderr = &out, &bad
	if err := c.Run(); err != nil {
		t := strings.TrimSpace(out.String() + "\n" + bad.String())
		if i := strings.LastIndexByte(t, '\n'); i >= 0 {
			t = t[i+1:]
		}
		return nil, fmt.Errorf("%w: %.500s", err, t)
	}
	return out.Bytes(), nil
}

// lend copies stored records for Core's account, because only root reads the
// stored ones and root itself never opens a database of Core.
func (s *server) lend(records string) (dir string, err error) {
	uid, gid, err := setup.UID(setup.CoreAccount)
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(Dir(s.d), "count-")
	if err != nil {
		return "", err
	}
	l, _ := filepath.Glob(filepath.Join(records, "records.db*"))
	for _, f := range l {
		to := filepath.Join(tmp, filepath.Base(f))
		if err := errors.Join(install.CopyFile(f, to, 0o600), os.Chown(to, uid, gid)); err != nil {
			return "", errors.Join(err, os.RemoveAll(tmp))
		}
	}
	if err := os.Chown(tmp, uid, gid); err != nil {
		return "", errors.Join(err, os.RemoveAll(tmp))
	}
	return tmp, nil
}

// Carry runs while Core is stopped.
func (s *server) Carry(ctx context.Context, present string, onlyTunnel bool) error {
	now, what := "-", "all"
	if onlyTunnel {
		what = "tunnel"
	}
	if present != "" {
		tmp, err := s.lend(present)
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		now = filepath.Join(tmp, "records.db")
	}
	return asCore(ctx, "/proc/self/exe", "carry-records", filepath.Join(s.d.Core(), "records.db"), now, what)
}

func (s *server) Count(ctx context.Context, records string) (n Counts, err error) {
	tmp, err := s.lend(records)
	if err != nil {
		return n, err
	}
	defer os.RemoveAll(tmp)
	b, err := answerAsCore(ctx, "/proc/self/exe", "count-records", filepath.Join(tmp, "records.db"))
	if err != nil {
		return n, err
	}
	return n, json.Unmarshal(b, &n)
}

func (s *server) CopyLive(ctx context.Context, to string) error {
	uid, gid, err := setup.UID(setup.CoreAccount)
	if err != nil {
		return err
	}
	core := filepath.Join(to, "core")
	if err := os.MkdirAll(core, 0o700); err != nil {
		return err
	}
	if err := errors.Join(os.Chown(to, uid, gid), os.Chown(core, uid, gid)); err != nil {
		return err
	}
	// The new version has to read stored secrets as well. It gets no copy of
	// the key, only the way to it; its account may read it anyway.
	if err := os.Symlink(filepath.Dir(s.d.MasterKey()), filepath.Join(to, "keys")); err != nil {
		return err
	}
	return asCore(ctx, "/proc/self/exe", "copy-records", filepath.Join(core, "records.db"))
}

func (s *server) Trial(ctx context.Context, program, records string) error {
	return asCore(ctx, program, "trial", records)
}

func (s *server) Extract(ctx context.Context, pkg, to string) (err error) {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(to, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	return openPackage(ctx, s.Format(), pkg, func(r io.Reader) error {
		if s.manager == "rpm" {
			return fromCpio(r, install.Program, f)
		}
		return fromTar(r, install.Program, f)
	})
}

// openPackage has the system's own tool unpack a package and reads its files.
func openPackage(ctx context.Context, format, pkg string, read func(io.Reader) error) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	c := exec.CommandContext(ctx, "/usr/bin/dpkg-deb", "--fsys-tarfile", pkg)
	if format == "rpm" {
		c = exec.CommandContext(ctx, "/usr/bin/rpm2cpio", pkg)
	}
	c.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	r, err := c.StdoutPipe()
	if err != nil {
		return err
	}
	if err := c.Start(); err != nil {
		return err
	}
	err = read(r)
	_, _ = io.Copy(io.Discard, r)
	return errors.Join(err, c.Wait())
}

// Unpack puts the wanted files of a package into an empty folder, each under
// a number, and returns where. Files that the package does not have are left
// out. Nothing in the package decides about a path.
func Unpack(ctx context.Context, pkg string, want []string, dir string) (map[string]string, error) {
	out, open := map[string]string{}, []*os.File{}
	var bad error
	pick := func(name string) io.Writer {
		if !slices.Contains(want, name) || out[name] != "" {
			return nil
		}
		f, err := os.OpenFile(filepath.Join(dir, strconv.Itoa(len(open))), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			bad = errors.Join(bad, err)
			return nil
		}
		open = append(open, f)
		out[name] = f.Name()
		return f
	}
	format, each := "deb", eachTar
	if strings.HasSuffix(pkg, ".rpm") {
		format, each = "rpm", eachCpio
	}
	err := openPackage(ctx, format, pkg, func(r io.Reader) error { return each(r, pick) })
	for _, f := range open {
		err = errors.Join(err, f.Close())
	}
	return out, errors.Join(err, bad)
}

// sweep removes half-written files such as "/usr/bin/nova;6b30d5b3" that an
// rpm leaves behind if it is killed. Nobody else ever would.
func (s *server) sweep() {
	m, err := install.LoadManifest(s.d)
	if err != nil {
		return
	}
	for _, f := range m.Files {
		l, _ := filepath.Glob(f.Path + ";[0-9a-f]*")
		for _, p := range l {
			_ = os.Remove(p)
		}
	}
}

func (s *server) Install(ctx context.Context, pkg string) error {
	env := []string{"NOVA_UPDATER=1"}
	if s.manager == "rpm" {
		s.sweep()
		_, err := install.Run(ctx, 5*time.Minute, env, "/usr/bin/rpm", "-U", "--oldpackage", "--replacepkgs", "--nosignature", pkg)
		return err
	}
	if err := install.LockDpkg(ctx, os.Stderr); err != nil {
		return err
	}
	_, err := install.Run(ctx, 5*time.Minute, append(env, "DPKG_FRONTEND_LOCKED=1"), "/usr/bin/dpkg",
		"--force-downgrade", "--force-confdef", "--force-confold", "--install", pkg)
	return err
}

func (s *server) Restart(ctx context.Context, between func() error) error {
	return install.Restart(ctx, between)
}
func (s *server) CopyStopped(to string) error { return install.CopyRecords(s.d, to) }
func (s *server) Restore(from, aside string) error {
	return install.RestoreRecords(s.d, from, aside)
}

func (s *server) Healthy(ctx context.Context, version string, d time.Duration) error {
	return install.WaitHealthy(ctx, s.d, version, d)
}

// Crashes adds up how often systemd started the parts again by itself.
func (s *server) Crashes(ctx context.Context) (int, error) {
	out, err := install.Systemctl(ctx, append([]string{"show", "--property=NRestarts", "--value"}, install.Parts...)...)
	if err != nil {
		return 0, err
	}
	sum := 0
	for _, f := range strings.Fields(out) {
		n, err := strconv.Atoi(f)
		if err != nil {
			return 0, err
		}
		sum += n
	}
	return sum, nil
}
func (s *server) Answers(ctx context.Context) bool { return install.Hello(ctx, s.d, "") == nil }
