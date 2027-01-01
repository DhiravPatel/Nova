// Package updater fetches, checks and exchanges versions of NOVA (UPD-01,
// UPD-02, UPD-04). It asks the system's package manager for the exchange, so
// that there is only one truth about what is installed, and it does not
// depend on the parts it replaces.
package updater

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/paths"
)

// Run carries out one task of the Updater and ends.
//
//	check versions|notices   fetch a signed list
//	run                      the task in task.json
//	settle                   at the start of the machine, before the other parts
//	resume                   at the start of the machine, after them
func Run(ctx context.Context, d paths.Dirs, version string, args []string, log *slog.Logger) error {
	if len(args) == 0 {
		return errors.New("no task given")
	}
	if args[0] == "check" {
		what := []string{Versions, NoticesAsked}
		if len(args) > 1 && args[1] != "all" {
			what = args[1:]
		}
		var errs []error
		for _, w := range what {
			if w == OwnPackage {
				errs = append(errs, FetchOwn(ctx, d, version))
				continue
			}
			errs = append(errs, Fetch(ctx, d, version, w))
		}
		return errors.Join(errs...)
	}
	m, err := newMachine(ctx, d)
	if err != nil {
		return err
	}
	x := &exchange{d: d, own: version, m: m, log: log, startLimit: 40 * time.Second, step: 5 * time.Second}
	switch args[0] {
	case "run":
		t, err := load[Task](file(d, "task.json"))
		if err != nil {
			return err
		}
		if err := t.Check(); err != nil {
			return err
		}
		if t.Do == DoLook {
			return x.look(ctx, t.Version)
		}
		return x.run(ctx, t)
	case "settle":
		return x.settle(ctx, true)
	case "resume":
		return x.resume(ctx)
	}
	return fmt.Errorf("unknown task %q", args[0])
}

// Start has systemd run the Updater. It returns at once.
func Start(ctx context.Context, d paths.Dirs, t Task) error {
	// A look that is still running would swallow the next task.
	for end := time.Now().Add(20 * time.Second); ; {
		s, err := install.Systemctl(ctx, "show", "--property=ActiveState", "--value", "nova-updater.service")
		if err != nil {
			return err
		}
		if s = strings.TrimSpace(s); s != "active" && s != "activating" && s != "deactivating" {
			break
		}
		if time.Now().After(end) {
			return fault.New(409, "BUSY", "The Updater is still at work.", "Wait a moment and try again.")
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	if err := SaveTask(d, t); err != nil {
		return err
	}
	_, err := install.Systemctl(ctx, "start", "--no-block", "nova-updater.service")
	return err
}

// StartCheck fetches the lists in their own small unit and waits for it.
func StartCheck(ctx context.Context, what string) error {
	unit := "nova-updater-check@" + what + ".service"
	_, err := install.Systemctl(ctx, "start", unit)
	if err != nil {
		// Why is in the status and in the journal. A server without a way out
		// must not count as one with a failed service because of it.
		_, _ = install.Systemctl(ctx, "reset-failed", unit)
	}
	return err
}
