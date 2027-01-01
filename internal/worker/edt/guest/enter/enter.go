// Package enter is the first step of a guest of the editor: it joins the input
// and the output of a program to the Session Worker and then becomes this
// program. It is part of nova-keeper, so it stays small.
package enter

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// Role is the name of this step among the small programs of NOVA. In and Out
// are the two pipes in the folder that it is given.
const (
	Role = "guest"
	In   = "in"
	Out  = "out"
)

// Run expects the folder with the pipes, the program and its arguments. It
// returns only if something fails. Pipes are used because programs in the
// sandbox may not open sockets.
func Run(args []string) error {
	if len(args) < 2 || !filepath.IsAbs(args[1]) {
		return errors.New("usage: guest FOLDER PROGRAM ...")
	}
	// The worker waits for the input to be opened, so the output comes first.
	out, err := unix.Open(filepath.Join(args[0], Out), unix.O_WRONLY, 0)
	if err != nil {
		return err
	}
	in, err := unix.Open(filepath.Join(args[0], In), unix.O_RDONLY, 0)
	if err != nil {
		return err
	}
	if err := errors.Join(become(in, 0), become(out, 1)); err != nil {
		return err
	}
	unix.CloseOnExec(in)
	unix.CloseOnExec(out)
	return unix.Exec(args[1], args[1:], os.Environ())
}

// become is what dup2 does; not every system has it under this name.
func become(from, to int) error {
	if err := unix.Close(to); err != nil {
		return err
	}
	n, err := unix.FcntlInt(uintptr(from), unix.F_DUPFD, to)
	if err == nil && n != to {
		err = errors.New("guest: the pipe got another number")
	}
	return err
}
