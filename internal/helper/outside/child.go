// Package outside is how the Privileged Helper calls programs of the system:
// always by absolute path, with separate words and a fixed environment, never
// through a shell. Child runs one directly with the rights of an account; Run
// hands one to systemd, because it needs more than the helper itself has (the
// network, or rights over the kernel). Fetch and Dismiss install and remove
// packages from the sources of the system.
package outside

import (
	"context"
	"errors"
	"io"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Credential is the account alone, without its further groups.
func Credential(account string) (*syscall.Credential, error) {
	u, err := user.Lookup(account)
	if err != nil {
		return nil, err
	}
	uid, err1 := strconv.ParseUint(u.Uid, 10, 32)
	gid, err2 := strconv.ParseUint(u.Gid, 10, 32)
	return &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}, errors.Join(err1, err2)
}

// ExitError is a program that ended with an error.
type ExitError struct {
	Err  error
	Said string
}

func (x *ExitError) Error() string { return x.Err.Error() + ": " + x.Said }

// Command is a program with its words. Env is added to the fixed one.
type Command struct {
	Path  string
	Args  []string
	Env   []string
	Stdin string
	// Both: what the program says about errors goes to out as well.
	Both bool
}

// Child runs a program with the given rights, in a group of its own that ends
// with ctx. in follows after c.Stdin. If in breaks off, the program is ended
// before it could take this for the end of the input.
func Child(ctx context.Context, cred *syscall.Credential, c Command, in io.Reader, out io.Writer) error {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	x := exec.CommandContext(ctx, c.Path, c.Args...)
	x.Env = append([]string{"PATH=/usr/bin:/bin", "LC_ALL=C", "HOME=/nonexistent"}, c.Env...)
	x.Dir = "/"
	// If the helper is ended, systemd ends the whole group of the service.
	x.SysProcAttr = &syscall.SysProcAttr{Credential: cred, Setpgid: true}
	x.Cancel = func() error { return syscall.Kill(-x.Process.Pid, syscall.SIGKILL) }
	x.WaitDelay = 2 * time.Second
	x.Stdout = out
	said := &Tail{Most: 4 << 10}
	if x.Stderr = said; c.Both {
		x.Stderr = out
	}
	to, err := x.StdinPipe()
	if err != nil {
		return err
	}
	if err := x.Start(); err != nil {
		return err
	}
	go func() {
		from := io.Reader(strings.NewReader(c.Stdin))
		if in != nil {
			from = io.MultiReader(from, in)
		}
		src := &source{r: from}
		_, _ = io.Copy(to, src)
		if src.err != nil {
			stop(src.err)
			return // Wait closes the pipe when the program has ended
		}
		_ = to.Close()
	}()
	err = x.Wait()
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if err != nil {
		return &ExitError{err, strings.ToValidUTF8(strings.TrimSpace(string(said.B)), "")}
	}
	return nil
}

// source remembers whether reading failed, which io.Copy mixes with writing.
type source struct {
	r   io.Reader
	err error
}

func (s *source) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		s.err = err
	}
	return n, err
}

// Tail keeps the end of what is written.
type Tail struct {
	B    []byte
	Most int
}

func (t *Tail) Write(p []byte) (int, error) {
	t.B = append(t.B, p...)
	if n := len(t.B) - t.Most; n > 0 {
		t.B = append(t.B[:0], t.B[n:]...)
	}
	return len(p), nil
}
