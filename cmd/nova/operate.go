package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"syscall"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/modules"
	"github.com/nova-desktop/nova/internal/paths"
)

// Inner roles, called by the units, the packages and the Updater.
func init() {
	extra["probe"] = func(ctx context.Context, d paths.Dirs, _ []string) error { return install.Probe(ctx, d) }
	extra["trial"] = runTrial
	extra["copy-records"] = runCopyRecords
	extra["engine-access"] = func(ctx context.Context, d paths.Dirs, _ []string) error { return install.EngineAccess(ctx, d) }
}

// runTrial lets this version read a copy of the records and answer some
// questions, before it replaces the running one (UPD-02).
func runTrial(ctx context.Context, _ paths.Dirs, args []string) error {
	if len(args) != 1 || os.Getuid() == 0 {
		return errors.New("the trial needs a folder and an account without rights")
	}
	d := paths.System()
	d.State = args[0]
	key := make([]byte, 64)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	k, err := core.New(ctx, core.Options{Dirs: d, Log: log, Version: version, Key: key, Dials: core.Dials{}})
	if err != nil {
		return err
	}
	defer k.Close()
	if err := modules.Register(k); err != nil {
		return err
	}
	if err := k.Records.Check(ctx); err != nil {
		return err
	}
	if k.IDs == nil || len(k.Actions()) == 0 {
		return errors.New("the new version knows no actions")
	}
	if _, _, err := k.Audit.Verify(ctx); err != nil {
		return err
	}
	fmt.Println("version", version, "reads the records")
	return nil
}

// runCopyRecords copies the records while Core works.
func runCopyRecords(ctx context.Context, d paths.Dirs, args []string) error {
	if len(args) != 1 {
		return errors.New("name the new file")
	}
	syscall.Umask(0o077)
	s, err := core.OpenStore(d.Records())
	if err != nil {
		return err
	}
	return errors.Join(s.Copy(ctx, args[0]), s.Close())
}
