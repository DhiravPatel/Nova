package unit

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/redact"
)

const (
	crashes     = 3
	crashWindow = time.Minute
	polite      = 8 * time.Second // between asking and killing
)

type keeper struct {
	dir  string
	spec Spec
	log  *logger
	hand Hand
	left int

	mu    sync.Mutex
	state State
}

func (k *keeper) set(fn func(*State)) {
	k.mu.Lock()
	defer k.mu.Unlock()
	fn(&k.state)
	_ = writeJSON(filepath.Join(k.dir, "state.json"), k.state)
}

// Run is the keeper. It ends when the program is over or ctx ends.
func Run(ctx context.Context, dir string) error {
	debug.SetGCPercent(50)
	runtime.GOMAXPROCS(1)
	lock, err := hold(dir)
	if err != nil {
		return fmt.Errorf("this unit runs already: %w", err)
	}
	defer lock.Close()
	k := &keeper{dir: dir}
	if err := readJSON(filepath.Join(dir, "spec.json"), &k.spec); err != nil {
		return err
	}
	var lost error
	if from := os.Getenv(handVar); k.spec.Handed && from != "" {
		k.hand, lost = take(from)
	} else if k.spec.Handed {
		lost = errors.New("nothing was handed over")
	}
	adopt()
	env := readEnv(k.spec.EnvFile)
	prints := redact.NewPrints()
	for n, v := range env {
		if len(v) >= 8 && redact.New(nil).Text(n+"="+v) != n+"="+v {
			prints.Add("variable", v)
		}
	}
	for _, v := range k.hand.Hide {
		prints.Add("secret", v)
	}
	if k.log, err = openLog(dir, redact.New(nil, *prints)); err != nil {
		return err
	}
	k.log.watch = k.spec.Watch
	k.state = State{ID: k.spec.ID, Phase: Starting, StartedAt: time.Now().UTC(), Keeper: os.Getpid(), Unit: os.Getenv("NOVA_UNIT")}
	k.set(func(*State) {})
	if lost != nil {
		// Better than a program that starts and fails an hour later.
		k.over(ByStart, -1, "The values for this program did not arrive.")
		return nil
	}
	laid, files, err := k.hand.lay(k.spec.Hidden, k.spec.ID)
	if err != nil {
		k.over(ByStart, -1, "The files for this program could not be created in memory.")
		return nil
	}
	if laid != "" {
		defer os.RemoveAll(laid)
	}

	var ends []time.Time
	for {
		k.log.add("n", "started")
		reason, code, detail := k.once(ctx, env, files)
		if k.spec.Once || reason != ByCrash && reason != ByMemory {
			k.over(reason, code, detail)
			return nil
		}
		k.log.add("n", reason+" "+strconv.Itoa(code))
		now := time.Now()
		ends = slices.DeleteFunc(append(ends, now), func(t time.Time) bool { return now.Sub(t) > crashWindow })
		if len(ends) >= crashes {
			k.over(reason, code, detail)
			return nil
		}
		k.set(func(s *State) {
			s.Phase, s.Code, s.Pid, s.Listen, s.ReadyAt = Waiting, code, 0, nil, nil
			s.Restarts++
		})
		select {
		case <-ctx.Done():
			k.over(ByStop, 0, "")
			return nil
		case <-time.After(time.Second):
		}
		k.set(func(s *State) { s.Phase, s.StartedAt = Starting, time.Now().UTC() })
		env = readEnv(k.spec.EnvFile)
	}
}

// used is what the ended programs of this keeper have needed.
func used() (cpu time.Duration, peak int64) {
	var r syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_CHILDREN, &r) != nil {
		return 0, 0
	}
	peak = int64(r.Maxrss)
	if runtime.GOOS == "linux" {
		peak <<= 10 // in kilobytes there
	}
	return time.Duration(r.Utime.Nano() + r.Stime.Nano()), peak
}

func (k *keeper) over(reason string, code int, detail string) {
	k.log.add("n", "ended "+reason+" "+strconv.Itoa(code))
	now := time.Now().UTC()
	cpu, peak := used()
	k.set(func(s *State) {
		if k.spec.Once {
			s.CPU, s.Peak = cpu, peak
		}
		s.Left, s.Seen = k.left, k.log.found()
		s.Phase, s.Reason, s.Code, s.EndedAt, s.Pid, s.Listen, s.Detail = Ended, reason, code, &now, 0, nil, detail
	})
}

// once runs the program a single time, up to the end of its last descendant.
func (k *keeper) once(ctx context.Context, file, laid map[string]string) (reason string, code int, detail string) {
	env := map[string]string{}
	for n, v := range file {
		env[n] = v
	}
	for _, m := range []map[string]string{k.hand.Env, laid} {
		for n, v := range m {
			env[n] = v
		}
	}
	for n, v := range k.spec.Env {
		env[n] = v // what NOVA decides, such as the port, comes last
	}
	list := make([]string, 0, len(env))
	for n, v := range env {
		list = append(list, n+"="+v)
	}
	slices.Sort(list)
	if len(k.spec.Command) == 0 {
		return ByStart, -1, "no command"
	}
	c := exec.Command(k.spec.Command[0], k.spec.Command[1:]...)
	c.Dir, c.Env = k.spec.Dir, list
	c.SysProcAttr = attributes()
	or, ow, err := os.Pipe()
	if err != nil {
		return ByStart, -1, err.Error()
	}
	er, ew, err := os.Pipe()
	if err != nil {
		or.Close()
		ow.Close()
		return ByStart, -1, err.Error()
	}
	c.Stdout, c.Stderr = ow, ew
	kills := memoryKills()

	// The program is started from a thread that stays: limits of the sandbox
	// belong to the thread, and the program ends when the thread does.
	started, waited, release := make(chan error, 1), make(chan error, 1), make(chan struct{})
	go func() {
		runtime.LockOSThread() // never unlocked, so the thread is not used again
		if s := k.spec.Sandbox; s != nil {
			if err := confine(*s); err != nil && s.Must {
				started <- fmt.Errorf("sandbox: %w", err)
				return
			}
		}
		if err := c.Start(); err != nil {
			started <- err
			return
		}
		started <- nil
		waited <- c.Wait()
		<-release
	}()
	defer close(release)
	err = <-started
	ow.Close()
	ew.Close()
	var out sync.WaitGroup
	out.Go(func() { k.log.read("o", or) })
	out.Go(func() { k.log.read("e", er) })
	if err != nil {
		or.Close()
		er.Close()
		out.Wait()
		k.log.add("e", err.Error())
		return ByStart, -1, err.Error()
	}
	pid := c.Process.Pid
	k.set(func(s *State) { s.Pid = pid })

	wctx, stop := context.WithCancel(ctx)
	var watching sync.WaitGroup
	watching.Go(func() { k.watch(wctx, pid) })
	var werr error
	stopped, late := false, false
	var limit <-chan time.Time
	if k.spec.Limit > 0 {
		t := time.NewTimer(k.spec.Limit)
		defer t.Stop()
		limit = t.C
	}
	select {
	case werr = <-waited:
	case <-ctx.Done():
		stopped = true
	case <-limit:
		stopped, late = true, true
	}
	stop()
	watching.Wait()
	patience := polite
	if ctx.Err() != nil {
		patience = asked(k.dir)
	}
	if !stopped {
		reap(pid)
		k.left = len(descendants())
	}
	end(pid, waited, stopped, patience)
	// What a descendant still writes is over now.
	done := make(chan struct{})
	go func() { out.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
	}
	or.Close()
	er.Close()
	<-done

	if late {
		return ByTime, -1, ""
	}
	if stopped {
		return ByStop, 0, ""
	}
	if werr == nil {
		return ByExit, 0, ""
	}
	code = -1
	var x *exec.ExitError
	if errors.As(werr, &x) {
		code = x.ExitCode()
	}
	if memoryKills() > kills {
		return ByMemory, code, ""
	}
	return ByCrash, code, ""
}

// end asks the program and all its descendants to finish and kills what is
// left after a while.
func end(pid int, waited <-chan error, wait bool, patience time.Duration) {
	ask := func(s syscall.Signal) (left bool) {
		if wait {
			_ = syscall.Kill(-pid, s)
		}
		for _, p := range descendants() {
			left = true
			// Nobody is asked twice: for many servers a second request means
			// to drop everything at once.
			if g, err := syscall.Getpgid(p); err == nil && g == pid && wait {
				continue
			}
			_ = syscall.Kill(p, s)
		}
		reap(pid)
		return left
	}
	left := ask(syscall.SIGTERM)
	limit := time.After(patience)
	for hard := false; left || wait; {
		select {
		case <-waited: //nolint:errcheck // how it ended does not matter here
			wait = false
		case <-limit:
			hard = true
		case <-time.After(50 * time.Millisecond):
		}
		if hard {
			left = ask(syscall.SIGKILL)
		} else {
			reap(pid)
			left = len(descendants()) > 0
		}
	}
	// The group may still have members where descendants are not known.
	_ = syscall.Kill(-pid, syscall.SIGKILL)
}

// watch looks at the ports and asks for health until ctx ends.
func (k *keeper) watch(ctx context.Context, pid int) {
	if k.spec.Once {
		return
	}
	began := time.Now()
	wait := 250 * time.Millisecond
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		l, known := listening(append(descendants(), pid))
		port := 0
		switch {
		case !known && k.spec.Port > 0 && connects(k.spec.Port):
			port, l = k.spec.Port, []Listen{{Port: k.spec.Port}}
		case slices.ContainsFunc(l, func(x Listen) bool { return x.Port == k.spec.Port }):
			port = k.spec.Port
		case len(l) > 0 && k.spec.Port > 0 && time.Since(began) > 4*time.Second:
			port = l[0].Port // the program chose for itself
		}
		ready := k.spec.Port == 0 && time.Since(began) > time.Second || port > 0 && answers(ctx, port, k.spec.Health)
		k.mu.Lock()
		same := k.state.Port == port && slices.Equal(k.state.Listen, l) && (k.state.Phase == Ready) == ready
		k.mu.Unlock()
		if !same {
			k.set(func(s *State) {
				s.Port, s.Listen = port, l
				if ready && s.Phase != Ready {
					now := time.Now().UTC()
					s.Phase, s.ReadyAt = Ready, &now
				} else if !ready && s.Phase == Ready {
					s.Phase = Starting
				}
			})
		}
		if ready {
			wait = 3 * time.Second
		} else if time.Since(began) > 30*time.Second {
			wait = time.Second
		} else {
			wait = 250 * time.Millisecond
		}
	}
}

func connects(port int) bool {
	for _, h := range []string{"127.0.0.1", "::1"} {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(h, strconv.Itoa(port)), time.Second)
		if err == nil {
			c.Close()
			return true
		}
	}
	return false
}

// answers asks for a page. Every answer but an error of the server counts;
// without a path an open port is enough.
func answers(ctx context.Context, port int, path string) bool {
	if path == "" {
		return connects(port)
	}
	// By hand, because the client of net/http would be half of the memory of
	// this small process. Only the first line of the answer matters.
	if strings.ContainsFunc(path, func(r rune) bool { return r <= ' ' || r == 0x7f }) || path[0] != '/' {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for _, h := range []string{"127.0.0.1", "::1"} {
		if code := ask(ctx, net.JoinHostPort(h, strconv.Itoa(port)), "localhost:"+strconv.Itoa(port), path); code > 0 {
			return code < 500
		}
	}
	return false
}

func ask(ctx context.Context, at, host, path string) int {
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", at)
	if err != nil {
		return 0
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { c.Close() })()
	if _, err := io.WriteString(c, "GET "+path+" HTTP/1.1\r\nHost: "+host+"\r\nUser-Agent: NOVA\r\nAccept: */*\r\nConnection: close\r\n\r\n"); err != nil {
		return 0
	}
	r := bufio.NewReaderSize(io.LimitReader(c, 64<<10), 512)
	for {
		l, err := r.ReadString('\n')
		f := strings.Fields(l)
		if err != nil || len(f) < 2 || !strings.HasPrefix(f[0], "HTTP/1.") {
			return 0
		}
		code, err := strconv.Atoi(f[1])
		if err != nil {
			return 0
		}
		if code >= 200 || code == 101 {
			return code
		}
		for l != "\r\n" && l != "\n" { // the end of an interim answer such as 103
			if l, err = r.ReadString('\n'); err != nil {
				return 0
			}
		}
	}
}
