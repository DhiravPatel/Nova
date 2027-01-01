package pkg

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/outside"
	"github.com/nova-desktop/nova/internal/helper/pkg/pkgapi"
	"github.com/nova-desktop/nova/internal/paths"
)

// RunRole is the inner program that changes packages. It is a service of
// systemd by itself, so it goes on when the browser, Core or the helper end,
// which an update may cause. It reads what to do from the record that the
// helper has written, and nothing from its start line but the number of it.
const RunRole = "packages-run"

const runUnit = "nova-packages.service"

// server is what a run sees and does besides the package manager.
type server interface {
	// running are the services and containers that run now.
	running(ctx context.Context) ([]string, error)
	// broken are those of them that should run and do not.
	broken(ctx context.Context, before []string) ([]string, error)
	// known are all services that are defined.
	known(ctx context.Context) ([]string, error)
	runs(ctx context.Context, unit string) bool
	stop(ctx context.Context, unit string) error
	ports() ([]int, error)
	// ssh tries a new connection: ok, failed, or "" if there is no SSH.
	ssh(ctx context.Context) string
	// call runs a program with full rights; line gets what it says, status
	// what it reports for programs.
	call(ctx context.Context, argv []string, line, status func(string)) error
	busy() string
}

type runner struct {
	d     paths.Dirs
	f     family
	on    server
	r     *pkgapi.Run
	root  at
	pause time.Duration // between two looks at a lock

	mu    sync.Mutex
	saved time.Time
}

// RunMain is the inner program.
func RunMain(ctx context.Context, d paths.Dirs, args []string) error {
	if len(args) != 1 || os.Getuid() != 0 {
		return errors.New("this is started by NOVA itself")
	}
	r, err := pkgapi.Load(d)
	if err != nil {
		return err
	}
	if r == nil || r.ID != args[0] || r.Result != "" {
		return errors.New("there is nothing to do")
	}
	// Package scripts expect the usual rights of new files.
	syscall.Umask(0o022)
	f, err := detect(direct{})
	if err != nil {
		return err
	}
	lock, err := claim(d)
	if err != nil {
		return err
	}
	defer lock.Close()
	x := &runner{d: d, f: f, on: machine{}, r: r, pause: 2 * time.Second}
	// It is never cut off halfway (PKG-R4): a stop of the server waits.
	return x.run(context.WithoutCancel(ctx))
}

// claim takes the lock that says that a run is alive.
func claim(d paths.Dirs) (*os.File, error) {
	f, err := os.OpenFile(pkgapi.LockFile(d), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(f.Chmod(0o644), syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)); err != nil { //nolint:gosec // a file number fits
		f.Close()
		return nil, fmt.Errorf("another change of packages is running: %w", err)
	}
	return f, nil
}

// direct calls programs as children: a run is a service of its own already.
type direct struct{}

func (direct) ask(ctx context.Context, argv ...string) (string, error) { return outside.Ask(ctx, argv) }
func (direct) run(ctx context.Context, limit time.Duration, account string, argv ...string) (string, error) {
	if account != "" {
		return outside.Ask(ctx, argv)
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	out := &outside.Tail{Most: 4 << 20}
	err := outside.Child(ctx, &syscall.Credential{}, outside.Command{Path: argv[0], Args: argv[1:], Env: programEnv, Both: true}, nil, out)
	return string(out.B), err
}

var programEnv = []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "HOME=/root", "LC_ALL=C.UTF-8", "DEBIAN_FRONTEND=noninteractive", "DEBIAN_PRIORITY=critical", "APT_LISTCHANGES_FRONTEND=none", "NEEDRESTART_SUSPEND=1", "UCF_FORCE_CONFFOLD=1", "COLUMNS=200", "TERM=dumb"}

func (machine) call(ctx context.Context, argv []string, line, status func(string)) error {
	r, w, err := os.Pipe()
	if err != nil {
		return err
	}
	defer r.Close()
	x := exec.CommandContext(ctx, argv[0], argv[1:]...) //nolint:gosec // fixed programs, and values that were checked
	x.Env, x.Dir = programEnv, "/"
	x.ExtraFiles = []*os.File{w} // number 3
	x.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	// Services that a package starts may keep the output open.
	x.WaitDelay = 5 * time.Second
	sayR, sayW := io.Pipe()
	x.Stdout, x.Stderr = sayW, sayW
	if err := x.Start(); err != nil {
		w.Close()
		return err
	}
	w.Close()
	var wg sync.WaitGroup
	read := func(from io.Reader, to func(string)) {
		b := bufio.NewReaderSize(from, 16<<10)
		for {
			s, err := b.ReadString('\n')
			if s = strings.TrimRight(s, "\r\n "); s != "" {
				to(s)
			}
			if err != nil {
				_, _ = io.Copy(io.Discard, from)
				return
			}
		}
	}
	wg.Go(func() { read(sayR, line) })
	go read(r, status) // may stay open in what a package has started
	err = x.Wait()
	sayW.Close()
	wg.Wait()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil
	}
	return err
}

func (x *runner) save() {
	x.r.Changed = time.Now().UTC()
	x.saved = time.Now()
	if err := pkgapi.Save(x.d, x.r); err != nil {
		fmt.Fprintln(os.Stderr, "the record of the run was not written:", err)
	}
}

func (x *runner) step(phase, now string, percent int) {
	x.mu.Lock()
	defer x.mu.Unlock()
	fresh := phase != x.r.Phase
	if fresh {
		x.r.Percent = 0
	}
	x.r.Phase, x.r.Now, x.r.Percent = phase, now, max(percent, x.r.Percent)
	if fresh || time.Since(x.saved) > 500*time.Millisecond {
		x.save()
	}
}

const mostLog = 300

func (x *runner) line(s string) {
	fmt.Println(s) // into the log of the system, complete
	x.mu.Lock()
	defer x.mu.Unlock()
	x.r.Log = append(x.r.Log, clip(s, 500))
	if n := len(x.r.Log) - mostLog; n > 0 {
		x.r.Log = x.r.Log[n:]
	}
	if m := dnfStep.FindStringSubmatch(s); m != nil {
		i, _ := strconv.Atoi(m[2])
		n, _ := strconv.Atoi(m[3])
		if n > 0 && x.r.Phase == pkgapi.Changing {
			x.r.Now, x.r.Percent = m[1], max(x.r.Percent, 100*i/n/2)
			if strings.HasPrefix(strings.TrimSpace(s), "Verifying") {
				x.r.Percent = max(x.r.Percent, 50+50*i/n)
			}
		}
	}
	if time.Since(x.saved) > 500*time.Millisecond {
		x.save()
	}
}

var dnfStep = regexp.MustCompile(`^\s+[A-Z][a-z]+(?: [a-z]+)*\s*: (\S+)\s+(\d+)/(\d+)\s*$`)

// status reads the lines that apt writes for programs.
func (x *runner) status(s string) {
	w := strings.SplitN(s, ":", 4)
	if len(w) < 4 {
		return
	}
	p, _ := strconv.ParseFloat(w[2], 64)
	switch w[0] {
	case "dlstatus":
		x.step(pkgapi.Fetching, "", int(p))
	case "pmstatus":
		if w[1] == "dpkg-exec" {
			w[1] = ""
		}
		x.step(pkgapi.Changing, w[1], int(p))
	case "pmerror":
		x.line("error: " + w[1] + ": " + w[3])
	}
}

func (x *runner) run(ctx context.Context) error {
	r := x.r
	err := x.work(ctx)
	r.Ended = time.Now().UTC()
	if err != nil {
		f := fault.From(err)
		r.Code, r.Detail = f.Code, clip(f.Message+" "+f.Detail, 1800)
	}
	switch {
	case err != nil && len(r.Parts) == 0 && r.Code != "PKG-04-E2":
		r.Result = pkgapi.Nothing
	case err != nil:
		r.Result = pkgapi.Failed
	case len(r.Broken) > 0 || len(r.Quiet) > 0 || r.SSH == "failed":
		r.Result = pkgapi.Partly
	default:
		r.Result = pkgapi.Worked
	}
	r.Phase, r.Now, r.Percent = pkgapi.Over, "", 100
	x.save()
	return nil // the record tells how it went; the service itself worked
}

func (x *runner) work(ctx context.Context) error {
	r := x.r
	if err := x.wait(ctx); err != nil {
		return err
	}
	st, err := x.f.state(ctx)
	if err != nil {
		return err
	}
	if len(st.Half) > 0 && r.Do != pkgapi.Finish {
		return fault.Spec("PKG-04-E2")
	}
	// What was shown may have changed since; then nothing is done.
	if r.Do != pkgapi.Finish {
		if err := x.same(ctx); err != nil {
			return err
		}
	}
	before, err := x.f.present(ctx)
	if err != nil {
		return err
	}
	if r.Before.Services, err = x.on.running(ctx); err != nil {
		return err
	}
	if r.Before.Ports, err = x.on.ports(); err != nil {
		return err
	}
	known, err := x.on.known(ctx)
	if err != nil {
		return err
	}
	beside := x.beside()
	var auto map[string]bool
	if a, ok := x.f.(*apt); ok {
		if auto, err = a.auto(ctx); err != nil {
			return err
		}
	}
	if err := x.fetch(ctx); err != nil {
		return err
	}
	held, err := x.hold(known)
	if err != nil {
		return err
	}
	if err := x.prepare(ctx); err != nil {
		x.release()
		return err
	}
	x.step(pkgapi.Changing, "", 0)
	failed := x.change(ctx)
	x.release()
	x.step(pkgapi.Checking, "", 0)
	after, err := x.f.present(ctx)
	if err != nil {
		return errors.Join(failed, err)
	}
	r.Parts = changed(before, after, r.Plan)
	x.marks(ctx, auto, before, after)
	x.compare(ctx, known, held)
	x.settings(ctx, beside)
	return failed
}

// wait lets another package manager finish, for example the automatic updates.
func (x *runner) wait(ctx context.Context) error {
	for end := time.Now().Add(15 * time.Minute); ; {
		who := x.on.busy()
		if who == "" {
			return nil
		}
		if time.Now().After(end) {
			return fault.New(409, "PKG-BUSY", "Another program has been changing packages for 15 minutes: "+who+".", "Wait until it is finished, then try again. Nothing was changed.")
		}
		x.step(pkgapi.Waiting, who, 0)
		x.mu.Lock()
		x.save() // a sign of life
		x.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(x.pause):
		}
	}
}

func moved() error {
	return fault.New(409, "PKG-CHANGED", "The packages have changed since the preview, so nothing was done.", "Look at the new preview and confirm it again.")
}

// same asks once more, and compares every name and version with the plan.
func (x *runner) same(ctx context.Context) error {
	p := &x.r.Plan
	argv := x.f.words(p, x.r.Wish, simulate)
	s, err := x.f.sim(ctx, argv)
	if err != nil {
		if fault.From(err).Code == "PKG-UNKNOWN" {
			return moved()
		}
		return err
	}
	i, u, d := x.f.read(s)
	key := func(l []pkgapi.Part, v func(pkgapi.Part) string) []string {
		out := []string{}
		for _, y := range l {
			out = append(out, y.Name+" "+v(y))
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	to := func(y pkgapi.Part) string { return y.To }
	none := func(pkgapi.Part) string { return "" }
	if !slices.Equal(key(slices.Concat(i, u), to), key(slices.Concat(p.Install, p.Update), to)) || !slices.Equal(key(d, none), key(p.Remove, none)) {
		return moved()
	}
	return nil
}

func (x *runner) fetch(ctx context.Context) error {
	p := x.r.Plan
	if x.r.Do == pkgapi.Finish || len(p.Install)+len(p.Update) == 0 {
		return nil
	}
	x.step(pkgapi.Fetching, "", 0)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Hour)
	defer cancel()
	if err := x.on.call(ctx, x.f.words(&p, x.r.Wish, fetch), x.line, x.status); err != nil {
		if ctx.Err() != nil {
			return fault.New(504, "PKG-NO-ANSWER", "The packages could not be fetched in two hours.", "Check the connection of the server, then try again. Nothing was changed.")
		}
		return trouble(x.tail())
	}
	return nil
}

func (x *runner) tail() string {
	x.mu.Lock()
	defer x.mu.Unlock()
	return strings.Join(x.r.Log, "\n")
}

// prepare stops the services of what goes, and keeps their settings.
func (x *runner) prepare(ctx context.Context) error {
	p := x.r.Plan
	names := []string{}
	for _, y := range p.Remove {
		names = append(names, y.Name)
	}
	if len(names) > 0 {
		files, err := x.f.files(ctx, names)
		if err != nil {
			return err
		}
		for _, l := range files {
			for _, f := range l {
				if n := filepath.Base(f); strings.HasSuffix(n, ".service") && strings.Contains(f, "/systemd/system/") && x.on.runs(ctx, n) {
					x.step(pkgapi.Changing, strings.TrimSuffix(n, ".service"), 0)
					if err := x.on.stop(ctx, n); err != nil {
						return fault.New(409, "PKG-NOT-STOPPED", "The service "+strings.TrimSuffix(n, ".service")+" did not stop, so nothing was removed.", "Look at its log.").WithDetail(err.Error())
					}
				}
			}
		}
	}
	a, ok := x.f.(*apt)
	if !ok {
		return nil
	}
	if p.Purge {
		return keepSettings(ctx, a, x.d, names)
	}
	for _, y := range p.Install {
		if err := returnSettings(x.d, x.root, y.Name); err != nil {
			x.line("The kept settings of " + y.Name + " were not put back: " + err.Error())
		}
	}
	return nil
}

func (x *runner) change(ctx context.Context) error {
	p := x.r.Plan
	call := func(argv []string) error { return x.on.call(ctx, argv, x.line, x.status) }
	if x.r.Do != pkgapi.Finish {
		if err := call(x.f.words(&p, x.r.Wish, carry)); err != nil {
			return trouble(x.tail())
		}
		return nil
	}
	if _, ok := x.f.(*apt); !ok {
		// dnf has no command for this: what was planned is done again, and
		// dnf leaves out what is there already.
		if len(p.Install)+len(p.Update)+len(p.Remove) == 0 {
			return nil
		}
		if err := call(x.f.words(&p, x.r.Wish, carry)); err != nil {
			return trouble(x.tail())
		}
		return nil
	}
	if err := call([]string{"/usr/bin/dpkg", "--force-confdef", "--force-confold", "--configure", "-a"}); err != nil {
		x.line("Some packages are not ready yet; what they need is fetched.")
	}
	if err := call([]string{aptGet, "--quiet", "--yes", "--no-remove", "-o", "DPkg::Lock::Timeout=600", "-o", "APT::Status-Fd=3", "-o", "APT::Install-Recommends=false", "-o", "Dpkg::Options::=--force-confdef", "-o", "Dpkg::Options::=--force-confold", "--fix-broken", "install"}); err != nil {
		return trouble(x.tail())
	}
	st, err := x.f.state(ctx)
	if err != nil {
		return err
	}
	if len(st.Half) > 0 {
		return fault.Spec("PKG-04-E2").WithDetail("Not finished: " + strings.Join(st.Half, ", "))
	}
	return nil
}

// changed compares the lists from before and after. What somebody else may
// have changed at the same time is part of it: it did change.
func changed(before, after map[string]string, p pkgapi.Plan) []pkgapi.Part {
	facts := map[string]pkgapi.Part{}
	for _, l := range [][]pkgapi.Part{p.Install, p.Update, p.Remove} {
		for _, x := range l {
			facts[x.Name] = x
		}
	}
	out := []pkgapi.Part{}
	for _, n := range slices.Sorted(maps.Keys(merge(before, after))) {
		if before[n] == after[n] {
			continue
		}
		x := facts[n]
		x.Name, x.From, x.To = n, before[n], after[n]
		out = append(out, x)
	}
	return out
}

func merge(a, b map[string]string) map[string]string {
	m := maps.Clone(a)
	maps.Copy(m, b)
	return m
}

// marks tells the package manager which packages only came along, so that they
// can go when nothing needs them. Naming every package had made them all
// look wanted.
func (x *runner) marks(ctx context.Context, auto map[string]bool, before, after map[string]string) {
	l := []string{}
	for n := range after {
		_, old := before[n]
		asked := slices.ContainsFunc(x.r.Plan.Install, func(p pkgapi.Part) bool { return p.Name == n && p.Asked })
		mine := slices.ContainsFunc(x.r.Plan.Install, func(p pkgapi.Part) bool { return p.Name == n })
		again := old && auto[n] && slices.ContainsFunc(x.r.Plan.Update, func(p pkgapi.Part) bool { return p.Name == n })
		if again || mine && !asked {
			l = append(l, n)
		}
	}
	if len(l) == 0 {
		return
	}
	slices.Sort(l)
	argv := append([]string{aptMark, "auto"}, l...)
	if _, ok := x.f.(*apt); !ok {
		argv = append([]string{dnfProgram, "--quiet", "mark", "remove"}, l...)
	}
	if err := x.on.call(ctx, argv, func(string) {}, func(string) {}); err != nil {
		x.line("The mark of packages that only came along was not written.")
	}
}

const (
	policyFile = "/usr/sbin/policy-rc.d"
	knownFile  = "/run/nova-packages/known"
	policyMark = "# Written by NOVA for the time of one installation."
)

// hold keeps new services from starting. Debian asks this file before the
// scripts of a package start anything; services that were there already are
// let through. On the other family new services never start by themselves.
func (x *runner) hold(known []string) (bool, error) {
	x.release() // of a run that was cut off
	if _, ok := x.f.(*apt); !ok {
		return true, nil
	}
	if !x.r.Wish.Hold || len(x.r.Plan.Install) == 0 {
		return false, nil
	}
	if _, err := os.Lstat(x.root.path(policyFile)); err == nil {
		x.line("This server has its own rule for starting services (" + policyFile + "), which stays.")
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(x.root.path(knownFile)), 0o755); err != nil {
		return false, err
	}
	if err := pkgapi.Write(x.root.path(knownFile), []byte(strings.Join(known, "\n")+"\n"), 0o644); err != nil {
		return false, err
	}
	return true, pkgapi.Write(x.root.path(policyFile), []byte(`#!/bin/sh
`+policyMark+` New services wait
# until somebody has looked at them. Without the list below it allows everything.
[ -e `+knownFile+` ] || exit 0
case "$2" in *start*) ;; *) exit 0 ;; esac
while read -r u; do
  if [ "$u" = "$1" ] || [ "$u" = "$1.service" ]; then exit 0; fi
done < `+knownFile+`
exit 101
`), 0o755)
}

func (x *runner) release() {
	if strings.Contains(x.root.read(policyFile), policyMark) {
		_ = os.Remove(x.root.path(policyFile))
	}
	_ = os.RemoveAll(filepath.Dir(x.root.path(knownFile)))
}

// compare looks at services and ports again (PKG-04, step 5).
func (x *runner) compare(ctx context.Context, known []string, held bool) {
	r := x.r
	look := r.Before.Services
	// Containers do not use the packages of the server. Only their engine can
	// take them along; otherwise somebody else has stopped them.
	if !slices.ContainsFunc(r.Parts, func(p pkgapi.Part) bool { return engineParts.MatchString(p.Name) }) {
		look = slices.DeleteFunc(slices.Clone(look), func(n string) bool { return strings.HasSuffix(n, ".scope") })
	}
	all, err := x.on.known(ctx)
	if err != nil {
		x.line("The new services are not known: " + err.Error())
		all = known
	}
	// A service that went with its package does not run, as it was wished.
	look = slices.DeleteFunc(slices.Clone(look), func(n string) bool { return slices.Contains(known, n) && !slices.Contains(all, n) })
	if r.Broken, err = x.on.broken(ctx, look); err != nil {
		x.line("The services could not be compared: " + err.Error())
	}
	now, err := x.on.ports()
	if err != nil {
		x.line("The ports could not be compared: " + err.Error())
		now = r.Before.Ports
	}
	// A service may need a moment until it listens again.
	for range 10 {
		if !slices.ContainsFunc(r.Before.Ports, func(p int) bool { return !slices.Contains(now, p) }) {
			break
		}
		time.Sleep(x.pause / 2)
		if l, err := x.on.ports(); err == nil {
			now = l
		}
	}
	for _, p := range r.Before.Ports {
		if !slices.Contains(now, p) && r.Do != pkgapi.Remove {
			r.Quiet = append(r.Quiet, p)
		}
	}
	for _, p := range now {
		if !slices.Contains(r.Before.Ports, p) {
			r.Opened = append(r.Opened, p)
		}
	}
	for _, u := range all {
		if !slices.Contains(known, u) && !strings.Contains(u, "@.") {
			runs := x.on.runs(ctx, u)
			r.Brought = append(r.Brought, pkgapi.NewService{Name: u, Runs: runs, Held: held && !runs})
		}
	}
	if slices.ContainsFunc(r.Parts, func(p pkgapi.Part) bool { return sshParts.MatchString(p.Name) }) {
		r.SSH = x.on.ssh(ctx)
	}
}

var engineParts = regexp.MustCompile(`^(docker|containerd|moby|podman|conmon|runc|crun|cri-o|systemd$)`)

var sshParts = regexp.MustCompile(`^(openssh|libssl|openssl|libpam|pam|libc6|glibc|libcrypt|crypto-policies|systemd|libsystemd)`)

var besideRule = regexp.MustCompile(`\.(dpkg-dist|dpkg-new|dpkg-old|ucf-dist|ucf-old|rpmnew|rpmsave)$`)

// beside finds second versions of settings files.
func (x *runner) beside() map[string]fs.FileInfo {
	out := map[string]fs.FileInfo{}
	_ = filepath.WalkDir(x.root.path("/etc"), func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && besideRule.MatchString(p) {
			if i, err := d.Info(); err == nil {
				out[strings.TrimPrefix(p, strings.TrimSuffix(x.root.path("/"), "/"))] = i
			}
		}
		return nil
	})
	return out
}

func (x *runner) settings(ctx context.Context, before map[string]fs.FileInfo) {
	owner := map[string]string{}
	names := []string{}
	for _, p := range x.r.Parts {
		if p.To != "" {
			names = append(names, p.Name)
		}
	}
	if files, err := x.f.files(ctx, names); err == nil {
		for n, l := range files {
			for _, f := range l {
				owner[f] = n
			}
		}
	}
	after := x.beside()
	for _, p := range slices.Sorted(maps.Keys(after)) {
		if old := before[p]; old != nil && os.SameFile(old, after[p]) {
			continue
		}
		end := filepath.Ext(p)
		file := strings.TrimSuffix(p, end)
		x.r.Settings = append(x.r.Settings, pkgapi.Setting{Package: owner[file], File: file, Other: p, Kept: end == ".dpkg-dist" || end == ".dpkg-new" || end == ".ucf-dist" || end == ".rpmnew"})
	}
}
