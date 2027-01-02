package alone

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

const (
	system = "NOVA_TEST_SYSTEM"
	mark   = "/nova-test-system" // only the image below has it
	docker = "/usr/bin/docker"
)

// recipe is a small server with a systemd, a D-Bus and sign-ins of its own.
const recipe = `FROM ubuntu:24.04
RUN apt-get update && DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends systemd systemd-sysv dbus libpam-systemd openssh-server openssh-client systemd-resolved python3-minimal cron iproute2 procps && systemctl enable ssh.service systemd-networkd.service systemd-resolved.service && apt-get clean && rm -rf /var/lib/apt/lists/* && touch ` + mark + `
`

// Main is m.Run for packages whose root tests need a systemd that they may
// change. With root rights the program of the tests calls itself again in a
// container that has its own systemd, its own /etc and no network, and ends
// with the result from inside. Without root, or without a container engine, the
// tests run as always, and NeedsSystem skips those that need it.
func Main(m *testing.M) int {
	if os.Getuid() != 0 || os.Getenv(system) != "" {
		return m.Run()
	}
	if _, err := os.Stat(docker); err != nil {
		return m.Run()
	}
	code, err := contained()
	if err != nil {
		fmt.Fprintln(os.Stderr, "no container with systemd:", err)
		return 1
	}
	return code
}

// NeedsSystem begins every test that changes units.
func NeedsSystem(t *testing.T) {
	t.Helper()
	if os.Getuid() != 0 {
		t.Skip("needs root in the Linux machine")
	}
	if os.Getenv(system) == "" {
		t.Skip("needs a container engine, so that it does not change this machine")
	}
	if _, err := os.Stat(mark); err != nil {
		t.Fatal("this test would change the real machine")
	}
}

func contained() (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	run := func(in string, args ...string) (string, error) {
		c := exec.CommandContext(ctx, docker, args...)
		c.Stdin = strings.NewReader(in)
		out, err := c.CombinedOutput()
		if err != nil {
			err = fmt.Errorf("docker %s: %w\n%s", args[0], err, out)
		}
		return strings.TrimSpace(string(out)), err
	}
	sum := sha256.Sum256([]byte(recipe))
	image := "nova-test-system:" + hex.EncodeToString(sum[:6])
	if _, err := run("", "image", "inspect", image); err != nil {
		if _, err := run(recipe, "build", "-q", "-t", image, "-"); err != nil {
			return 0, err
		}
	}
	self, err := os.Executable()
	if err != nil {
		return 0, err
	}
	// Not "privileged": it sees no device of the machine, and the settings of
	// its kernel can only be read. systemd needs its own control groups.
	name := fmt.Sprintf("nova-test-%d", os.Getpid())
	defer func() { _ = exec.Command(docker, "rm", "-f", name).Run() }()
	if _, err := run("", "run", "-d", "--rm", "--name", name, "--hostname", "nova-test", "--network", "none", "--cgroupns", "private", "--memory", "512m",
		"--cap-add", "SYS_ADMIN", "--security-opt", "apparmor=unconfined", "--security-opt", "seccomp=unconfined",
		"--tmpfs", "/run", "--tmpfs", "/tmp:exec,mode=1777", "--env", "container=docker",
		image, "sh", "-c", "mount -o remount,rw /sys/fs/cgroup && exec /sbin/init"); err != nil {
		return 0, err
	}
	if _, err := run("", "cp", self, name+":/nova-test"); err != nil {
		return 0, err
	}
	for {
		// A unit that means nothing in a container may have failed.
		s, err := run("", "exec", name, "systemctl", "is-system-running")
		if s == "running" || strings.Contains(s, "degraded") {
			break
		}
		if ctx.Err() != nil {
			return 0, errors.Join(ctx.Err(), err)
		}
		time.Sleep(200 * time.Millisecond)
	}
	c := exec.CommandContext(ctx, docker, append([]string{"exec", "--env", system + "=1", "--workdir", "/tmp", name, "/nova-test"}, os.Args[1:]...)...) //nolint:gosec // the arguments of the test itself, without a shell
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	err = c.Run()
	var x *exec.ExitError
	if errors.As(err, &x) {
		return x.ExitCode(), nil
	}
	return 0, err
}
