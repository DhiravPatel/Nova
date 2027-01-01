package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/setup"
)

// runDev starts every role as the present user below one folder:
// `nova dev [folder]`. It is for development and refuses to run as root.
func runDev(ctx context.Context, args []string) error {
	if os.Getuid() == 0 {
		return errors.New("development mode does not run as root")
	}
	root := ".dev"
	if len(args) > 0 {
		root = args[0]
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	d := paths.Dev(root)
	if len(d.WorkerSocket("a-long-account-name")) > 100 {
		return fmt.Errorf("the path %s is too long for sockets, name a shorter folder", root)
	}
	if err := os.MkdirAll(d.Run, 0o700); err != nil {
		return err
	}
	if err := setup.Run(d); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	for _, role := range []string{"helper", "broker", "worker", "core", "web", "preview", "sender", "data", "names", "builder"} {
		wg.Go(func() {
			for ctx.Err() == nil {
				c := exec.CommandContext(ctx, exe, role)
				c.Env = append(os.Environ(), "NOVA_DEV_ROOT="+root)
				c.Stdout, c.Stderr = os.Stdout, os.Stderr
				c.Cancel = func() error { return c.Process.Signal(syscall.SIGTERM) }
				c.WaitDelay = 5 * time.Second
				err := c.Run()
				if ctx.Err() == nil {
					fmt.Fprintln(os.Stderr, "part", role, "ended, starting it again:", err)
					time.Sleep(time.Second)
				}
			}
		})
	}
	fmt.Fprintf(os.Stderr, "\nNOVA (development) on http://localhost:%s\n\n", envOr("NOVA_PORT", "8443"))
	wg.Wait()
	return nil
}
