package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/setup"
)

// Program is where the packages put the one program file.
const Program = "/usr/bin/nova"

// Run calls a program of the system by its absolute path, with a fixed
// environment and a time limit, and returns its output.
func Run(ctx context.Context, limit time.Duration, env []string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	c := exec.CommandContext(ctx, name, args...)
	c.Env = append([]string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C", "HOME=/root", "DEBIAN_FRONTEND=noninteractive"}, env...)
	var out, bad bytes.Buffer
	c.Stdout, c.Stderr = &out, &bad
	c.WaitDelay = 2 * time.Second
	if err := c.Run(); err != nil {
		text := strings.TrimSpace(bad.String())
		if text == "" {
			text = strings.TrimSpace(out.String())
		}
		if len(text) > 4000 {
			text = text[len(text)-4000:]
		}
		return out.String(), fmt.Errorf("%s: %w: %s", filepath.Base(name), err, text)
	}
	return out.String(), nil
}

func Systemctl(ctx context.Context, args ...string) (string, error) {
	return Run(ctx, 90*time.Second, nil, "/usr/bin/systemctl", args...)
}

func managerVersion(ctx context.Context) (string, error) {
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return "", err
	}
	return Systemctl(ctx, "show", "--property=Version", "--value")
}

// Env reads a value of /etc/nova/environment, which the units use as well.
func Env(d paths.Dirs, key, start string) string {
	b, _ := os.ReadFile(filepath.Join(d.Config, "environment"))
	for l := range strings.Lines(string(b)) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(l), key+"="); ok && v != "" {
			return strings.Trim(v, `"'`)
		}
	}
	return start
}

// Parts in the order in which they are started.
var Parts = []string{"nova-core.service", "nova-web.service", "nova-preview.service"}

// Restart puts the present program into use. The sockets stay open, so wishes
// wait instead of failing, and shells live on in their keepers. between runs
// while no part uses the records.
func Restart(ctx context.Context, between func() error) error {
	stop := append([]string{"stop", "nova-helper.service", "nova-broker.service", "nova-sender.service", "nova-data.service", "nova-names.service"}, Parts...)
	if _, err := Systemctl(ctx, stop...); err != nil {
		return err
	}
	var berr error
	if between != nil {
		berr = between()
	}
	_, err := Systemctl(ctx, append([]string{"start"}, Parts...)...)
	// The part for a private network only runs if that way is chosen. With a
	// pattern an earlier version without this unit is no error.
	_, werr := Systemctl(ctx, "try-restart", "nova-worker@*.service", "nova-private*.service")
	return errors.Join(berr, err, werr)
}

// Health asks every part a question: the interface answers with the expected
// version, a real wish passes from Core to the helper, and a forged one is
// refused.
func Health(ctx context.Context, d paths.Dirs, version string) error {
	units := append([]string{"nova-core.socket", "nova-helper.socket", "nova-broker.socket"}, Parts...)
	for _, u := range units {
		if s, _ := Systemctl(ctx, "is-active", u); strings.TrimSpace(s) != "active" {
			return fmt.Errorf("%s is %s", u, strings.TrimSpace(s))
		}
	}
	if err := Hello(ctx, d, version); err != nil {
		return err
	}
	type wish struct {
		Action string `json:"action"`
	}
	p, _ := json.Marshal(wish{"upd.health"})
	c, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if _, err := rpc.Do(c, rpc.Unix(d.CoreSocket()), rpc.Request{Op: "local", Params: p}); err != nil {
		return fmt.Errorf("a wish did not pass through all parts: %w", err)
	}
	cred, err := Credential(setup.CoreAccount)
	if err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	x := exec.CommandContext(c, exe, "probe")
	x.Env = []string{}
	x.SysProcAttr = &syscall.SysProcAttr{Credential: cred}
	if out, err := x.CombinedOutput(); err != nil {
		return fmt.Errorf("a forged wish was not refused: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// WaitHealthy repeats Health until it succeeds or the time is over.
func WaitHealthy(ctx context.Context, d paths.Dirs, version string, limit time.Duration) error {
	end := time.Now().Add(limit)
	for {
		err := Health(ctx, d, version)
		if err == nil || time.Now().After(end) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// Credential returns the rights of an account for a process of its own.
func Credential(account string) (*syscall.Credential, error) {
	u, err := user.Lookup(account)
	if err != nil {
		return nil, err
	}
	uid, err1 := strconv.ParseUint(u.Uid, 10, 32)
	gid, err2 := strconv.ParseUint(u.Gid, 10, 32)
	return &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}, errors.Join(err1, err2)
}

// Probe sends a request with a forged ticket to the parts with rights. It
// runs as Core's account, because they do not even listen to others.
func Probe(ctx context.Context, d paths.Dirs) error {
	for _, s := range []string{d.HelperSocket(), d.BrokerSocket()} {
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		_, err := rpc.Do(c, rpc.Unix(s), rpc.Request{Op: "session.start", Ticket: "forged.ticket", Params: []byte(`{"account":"root"}`)})
		cancel()
		if err == nil {
			return fmt.Errorf("%s accepted it", filepath.Base(s))
		}
		if f := fault.From(err); f.Code != "TICKET" {
			return fmt.Errorf("%s: %w", filepath.Base(s), err)
		}
	}
	return nil
}

// PackageManager tells which one keeps NOVA's files: dpkg, rpm or none.
func PackageManager(ctx context.Context, pkg string) string {
	if s, err := Run(ctx, 30*time.Second, nil, "/usr/bin/dpkg-query", "-W", "-f", "${db:Status-Status}", pkg); err == nil && s != "not-installed" {
		return "dpkg"
	}
	if _, err := Run(ctx, 30*time.Second, nil, "/usr/bin/rpm", "-q", pkg); err == nil {
		return "rpm"
	}
	return ""
}
