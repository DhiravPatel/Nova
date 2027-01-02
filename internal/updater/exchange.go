package updater

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/paths"
)

// machine is everything the Updater does to the server. Tests replace it.
type machine interface {
	Format() string                                           // deb or rpm
	Free() (int64, error)                                     // bytes for packages and copies
	SaveSelf(to string) error                                 // the running program, for a way back after a power cut
	CopyLive(ctx context.Context, to string) error            // a copy of the records while Core works
	Extract(ctx context.Context, pkg, to string) error        // the program out of a package
	Trial(ctx context.Context, program, records string) error // a program reads a copy of the records
	Install(ctx context.Context, pkg string) error            // asks the package manager; older versions too
	Restart(ctx context.Context, between func() error) error  // between runs while nothing uses the records
	CopyStopped(to string) error                              // the records, while Core is stopped
	Restore(from, aside string) error                         // the opposite
	// Carry keeps in the restored records what was withdrawn since; see CarryOver.
	Carry(ctx context.Context, present string, onlyTunnel bool) error
	Healthy(ctx context.Context, version string, d time.Duration) error // waits up to d
	Answers(ctx context.Context) bool                                   // the interface answers at all
	Crashes(ctx context.Context) (int, error)                           // how often systemd had to start a part again
	Count(ctx context.Context, records string) (Counts, error)          // what a folder with records holds
}

const (
	needSpace = 200 << 20 // UPD-02: 200 MB of disk space are free
	goBackFor = 30 * 24 * time.Hour
)

type exchange struct {
	d   paths.Dirs
	own string // the running version of the Updater
	m   machine
	log *slog.Logger
	st  State

	startLimit time.Duration
	step       time.Duration // between two looks while watching
}

func (x *exchange) phase(p string) error {
	x.st.Phase = p
	x.log.Info("update", "phase", p, "from", x.st.From, "to", x.st.To, "reason", x.st.Reason)
	return x.st.save(x.d)
}

func (x *exchange) stop(code, reason string) error {
	x.st.Code, x.st.Reason = code, reason
	x.tidy()
	return errors.Join(x.phase(Failed), errors.New(reason))
}

func (x *exchange) tidy() {
	for _, n := range []string{"trial", "next"} {
		if err := os.RemoveAll(file(x.d, n)); err != nil {
			x.log.Warn("cleaning failed", "err", err)
		}
	}
}

func (x *exchange) packageFile(version string) string {
	return filepath.Join(file(x.d, "packages"), version+"."+x.m.Format())
}

// run carries out a task from the beginning to its end.
func (x *exchange) run(ctx context.Context, t Task) error {
	if old, err := LoadState(x.d); err != nil {
		return err
	} else if !old.Over() {
		// The former run was ended from outside.
		if err := x.settle(ctx, false); err != nil {
			return err
		}
	}
	if t.WatchMin < 2 || t.WatchMin > 60 {
		return fault.Invalid("watchMinutes", "Enter 2 to 60 minutes.")
	}
	x.st = State{ID: time.Now().UTC().Format("20060102T150405.000"), From: x.own, To: t.Version, Back: t.Do == "back", Started: time.Now().UTC(), WatchMin: t.WatchMin, Why: t.Why, Tunnel: t.Tunnel}
	if err := x.phase(Available); err != nil {
		return err
	}
	records, err := x.prepare(ctx)
	if err != nil {
		return x.stop("", err.Error())
	}
	if err := x.phase(Trial); err != nil {
		return err
	}
	if x.st.Back && t.Records == OfThen {
		x.log.Info("the records of that time were chosen")
	} else if err := x.m.Trial(ctx, file(x.d, "next/nova"), file(x.d, "trial")); err != nil {
		if records == "" {
			return x.stop("UPD-02-E1", err.Error())
		}
		if t.Records == Translated {
			return x.stop("UPD-07-E1", err.Error())
		}
		// Going back: the old version cannot read the present records, so it
		// gets those from before the update.
		x.log.Warn("the version before needs its own records", "err", err)
	} else {
		records = ""
	}
	if records != "" {
		if l, err := x.compare(ctx, records); err == nil {
			x.st.Lost = l
		} else {
			x.log.Warn("what gets lost could not be counted", "err", err)
		}
	}
	if ctx.Err() != nil {
		return x.stop("", "The update was stopped before anything was changed.")
	}
	if err := x.m.SaveSelf(file(x.d, "program")); err != nil {
		return x.stop("", err.Error())
	}
	if err := x.phase(Switching); err != nil {
		return err
	}
	// From here on nothing is interrupted halfway by a stop of this service.
	hard := context.WithoutCancel(ctx)
	down := x.measure(hard)
	err = x.exchange(hard, records)
	if err == nil {
		err = x.m.Healthy(hard, x.st.To, x.startLimit)
	}
	x.st.DownMs = down().Milliseconds()
	if err != nil {
		return x.goBack(hard, err.Error())
	}
	return x.watch(ctx)
}

// prepare fetches, checks and copies; nothing of the running system changes.
// records is the stored copy that belongs to the version before, when a
// person goes back.
func (x *exchange) prepare(ctx context.Context) (records string, err error) {
	x.tidy()
	if err := os.MkdirAll(file(x.d, "packages"), 0o700); err != nil {
		return "", err
	}
	if n, err := x.m.Free(); err != nil {
		return "", err
	} else if n < needSpace {
		return "", errors.New("200 MB of free disk space are needed; free some space and try again")
	}
	rel, err := install.LoadRelease(x.d)
	if err != nil {
		return "", err
	}
	st, err := LoadStatus(x.d)
	if err != nil {
		return "", err
	}
	x.st.NewFile, x.st.OldFile = x.packageFile(x.st.To), x.packageFile(x.st.From)
	if x.st.Back {
		p := st.Stored(time.Now(), x.st.To)
		if p == nil {
			return "", errors.New("the version before is not stored any more, so there is no way back to it")
		}
		x.st.NewFile, records = p.File, p.Records
		if err := genuine(x.d, st, x.st.To, x.m.Format(), x.st.NewFile); err != nil {
			return "", err
		}
		if err := genuine(x.d, st, x.own, x.m.Format(), x.st.OldFile); err != nil {
			return "", fmt.Errorf("a failure could not be taken back: %w", err)
		}
	} else {
		l, err := trusted(x.d, rel, st)
		if err != nil {
			return "", fmt.Errorf("the list of versions cannot be used: %w", err)
		}
		v := l.Find(x.st.To)
		if v == nil {
			return "", fmt.Errorf("version %s is not in the signed list", x.st.To)
		}
		if Compare(x.st.To, x.own) <= 0 {
			return "", fmt.Errorf("version %s is not newer than %s", x.st.To, x.own)
		}
		if v.From != "" && Compare(x.own, v.From) < 0 {
			return "", fmt.Errorf("version %s can be installed from version %s on; install that one first", x.st.To, v.From)
		}
		p, err := v.packageFor(x.m.Format())
		if err != nil {
			return "", err
		}
		if err := download(ctx, rel, x.own, p, x.st.NewFile); err != nil {
			return "", fmt.Errorf("the package of version %s: %w", x.st.To, err)
		}
		// Without the present version there would be no way back.
		own, err := x.present(ctx, rel, &l, st)
		if err != nil {
			return "", fmt.Errorf("the present version %s cannot be stored as the way back: %w", x.own, err)
		}
		if st.Sums == nil {
			st.Sums = map[string]Package{}
		}
		st.Sums[x.own], st.Sums[x.st.To] = own, p
		if err := st.save(x.d); err != nil {
			return "", err
		}
	}
	if err := x.m.CopyLive(ctx, file(x.d, "trial")); err != nil {
		return "", fmt.Errorf("copying the records: %w", err)
	}
	if err := x.phase(Prepared); err != nil {
		return "", err
	}
	return records, x.m.Extract(ctx, x.st.NewFile, file(x.d, "next/nova"))
}

// present makes sure that the package of the running version is stored.
func (x *exchange) present(ctx context.Context, rel install.Release, l *List, st Status) (Package, error) {
	if v := l.Find(x.own); v != nil {
		p, err := v.packageFor(x.m.Format())
		if err != nil {
			return p, err
		}
		return p, download(ctx, rel, x.own, p, x.st.OldFile)
	}
	// From an earlier update. The list does not name it any more.
	return st.Sums[x.own], genuine(x.d, st, x.own, x.m.Format(), x.st.OldFile)
}

// exchange lets the package manager place the new version while the old one
// goes on working, and then restarts the parts.
func (x *exchange) exchange(ctx context.Context, records string) error {
	if err := x.m.Install(ctx, x.st.NewFile); err != nil {
		return err
	}
	return x.m.Restart(ctx, func() error {
		to := file(x.d, "records-"+x.st.ID)
		if err := x.m.CopyStopped(to); err != nil {
			return err
		}
		x.st.Records = to
		if err := x.st.save(x.d); err != nil {
			return err
		}
		now := ""
		if records != "" {
			x.st.Replaced = true
			if err := x.st.save(x.d); err != nil {
				return err
			}
			if err := x.m.Restore(records, file(x.d, "replaced")); err != nil {
				return err
			}
			now = to
		} else if !x.st.Tunnel {
			return nil
		}
		err := x.m.Carry(ctx, now, x.st.Tunnel)
		if err == nil {
			return nil
		}
		// The parts start again in any case after this. So the present
		// version comes back first: the earlier one must not run with rights
		// that were withdrawn, or open to the internet with a known hole.
		err = errors.Join(fmt.Errorf("what was withdrawn since could not be kept in the records of that time: %w", err), x.m.Install(ctx, x.st.OldFile))
		if now != "" {
			err = errors.Join(err, x.m.Restore(to, file(x.d, "replaced")))
		}
		return err
	})
}

// measure tells for how long the interface did not answer.
func (x *exchange) measure(ctx context.Context) (stop func() time.Duration) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan time.Duration, 1)
	go func() {
		var sum time.Duration
		last := time.Now()
		for ctx.Err() == nil {
			ok := x.m.Answers(ctx)
			now := time.Now()
			if !ok && ctx.Err() == nil {
				sum += now.Sub(last)
			}
			last = now
			time.Sleep(20 * time.Millisecond)
		}
		done <- sum
	}()
	return func() time.Duration { cancel(); return <-done }
}

func (x *exchange) watch(ctx context.Context) error {
	x.st.WatchEnds = time.Now().UTC().Add(time.Duration(x.st.WatchMin) * time.Minute)
	if err := x.phase(Watched); err != nil {
		return err
	}
	// Three misses in a row, or six in the whole time, are unhealthy. So is a
	// part that ended three times: it may look well at every single look.
	row, all := 0, 0
	before, err := x.m.Crashes(ctx)
	if err != nil {
		return x.goBack(context.WithoutCancel(ctx), err.Error())
	}
	for time.Now().Before(x.st.WatchEnds) {
		select {
		case <-ctx.Done():
			return ctx.Err() // the server restarts; watching goes on afterwards
		case <-time.After(x.step):
		}
		err := x.m.Healthy(ctx, x.st.To, 0)
		n, cerr := x.m.Crashes(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		before = min(before, n) // a start by hand begins to count anew
		if cerr == nil && n-before >= 3 {
			return x.goBack(context.WithoutCancel(ctx), fmt.Sprintf("Parts of version %s ended by themselves %d times.", x.st.To, n-before))
		}
		if err == nil {
			row = 0
			continue
		}
		row, all = row+1, all+1
		x.log.Warn("unhealthy after the update", "err", err, "inRow", row, "all", all)
		if row == 3 || all == 6 {
			return x.goBack(context.WithoutCancel(ctx), err.Error())
		}
	}
	return x.keep()
}

// keep stores the old version and forgets older ones.
func (x *exchange) keep() error {
	st, err := LoadStatus(x.d)
	if err != nil {
		return err
	}
	st.remember(Previous{Version: x.st.From, File: x.st.OldFile, Records: x.st.Records, At: x.st.Started, Until: time.Now().UTC().Add(goBackFor)}, x.st.To, time.Now())
	if err := st.save(x.d); err != nil {
		return err
	}
	if err := x.phase(Kept); err != nil {
		return err
	}
	x.over()
	return nil
}

// over removes what no way back needs any more.
func (x *exchange) over() {
	x.tidy()
	st, _ := LoadStatus(x.d)
	need := []string{x.packageFile(x.st.From), x.packageFile(x.st.To)}
	for _, p := range st.All() {
		need = append(need, p.File, p.Records)
	}
	if x.st.Phase == Returned {
		need = append(need, x.st.OldFile)
	}
	kept := len(st.Sums)
	for v := range st.Sums {
		if !slices.Contains(need, x.packageFile(v)) {
			delete(st.Sums, v)
		}
	}
	if len(st.Sums) != kept {
		if err := st.save(x.d); err != nil {
			x.log.Warn("cleaning failed", "err", err)
		}
	}
	files, _ := filepath.Glob(file(x.d, "packages/*"))
	copies, _ := filepath.Glob(file(x.d, "records-*"))
	for _, f := range append(files, copies...) {
		if !slices.Contains(need, f) {
			if err := os.RemoveAll(f); err != nil {
				x.log.Warn("cleaning failed", "err", err)
			}
		}
	}
	// Last, because this file tells the start of the machine that something
	// is unfinished.
	if err := os.Remove(file(x.d, "program")); err != nil {
		x.log.Warn("cleaning failed", "err", err)
	}
}

// place brings back the old program and the old records. It may be repeated
// after a power cut at any point.
func (x *exchange) place(ctx context.Context, start bool) error {
	if err := x.m.Install(ctx, x.st.OldFile); err != nil {
		return err
	}
	restore := func() error {
		if x.st.Records == "" {
			return nil // the new version was never started
		}
		if x.st.After == "" && !x.st.Replaced {
			// A second try must not take the restored records for the last ones.
			to := file(x.d, "records-"+x.st.ID+"-after")
			if err := x.m.CopyStopped(to); err != nil {
				x.log.Warn("the last records could not be copied", "err", err)
			} else {
				x.st.After = to
				if err := x.st.save(x.d); err != nil {
					x.log.Error("the state cannot be written", "err", err)
				}
			}
		}
		if err := x.m.Restore(x.st.Records, file(x.d, "unhealthy")); err != nil {
			return err
		}
		if x.st.After != "" {
			// Returning is more important than this, and the records are at
			// most one hour old.
			if err := x.m.Carry(ctx, x.st.After, false); err != nil {
				x.log.Error("what was withdrawn since the update counts again", "err", err)
			}
		}
		return nil
	}
	if !start {
		return restore()
	}
	return x.m.Restart(ctx, restore)
}

// goBack returns to the former version by itself (UPD-R2).
func (x *exchange) goBack(ctx context.Context, reason string) error {
	x.st.Code, x.st.Reason = "UPD-02-E2", strings.TrimSpace(reason)
	if err := x.phase(Returning); err != nil {
		x.log.Error("the state cannot be written", "err", err) // returning is more important
	}
	var err error
	for try := range 3 {
		if err = x.place(ctx, true); err == nil {
			err = x.m.Healthy(ctx, x.st.From, x.startLimit)
		}
		if err == nil {
			break
		}
		x.log.Error("returning failed", "try", try+1, "err", err)
	}
	if err != nil {
		return fmt.Errorf("NOVA could not return to version %s: %w", x.st.From, err)
	}
	return x.returned()
}

func (x *exchange) returned() error {
	if err := x.phase(Returned); err != nil {
		return err
	}
	x.over()
	return errors.New(fault.Spec("UPD-02-E2").Message + " " + x.st.Reason)
}

// settle goes on after an interruption. At the start of the machine (boot) it
// runs before the parts of NOVA and starts nothing; after that comes resume.
func (x *exchange) settle(ctx context.Context, boot bool) error {
	st, err := LoadState(x.d)
	if err != nil {
		return err
	}
	x.st = st
	switch st.Phase {
	case Available, Prepared, Trial:
		x.st.Reason = "The update was interrupted before anything was changed."
		err := x.phase(Failed)
		x.over()
		return err
	case Switching, Returning:
		if st.Phase == Switching {
			x.st.Reason = "The server was interrupted in the middle of the exchange."
		}
		if !boot {
			err := x.goBack(ctx, x.st.Reason)
			if now, e := LoadState(x.d); e == nil && now.Phase == Returned {
				return nil
			}
			return err
		}
		x.st.Code = "UPD-02-E2"
		if err := x.phase(Returning); err != nil {
			return err
		}
		err := x.place(ctx, false)
		if err != nil {
			// The parts that a killed package manager left behind can stand in
			// the way of one that begins in the same second.
			x.log.Warn("the repair is tried once more", "err", err)
			time.Sleep(x.step)
			err = x.place(ctx, false)
		}
		return err
	}
	if st.Over() {
		x.over()
	}
	return nil
}

// resume runs after the parts have started, if the machine was restarted
// during an update.
func (x *exchange) resume(ctx context.Context) error {
	st, err := LoadState(x.d)
	if err != nil {
		return err
	}
	x.st = st
	switch st.Phase {
	case Watched:
		if err := x.m.Healthy(ctx, x.st.To, x.startLimit); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return x.goBack(context.WithoutCancel(ctx), err.Error())
		}
		return x.watch(ctx)
	case Returning:
		if err := x.m.Healthy(ctx, x.st.From, x.startLimit); err != nil {
			return x.goBack(context.WithoutCancel(ctx), x.st.Reason)
		}
		return x.returned()
	}
	return nil
}
