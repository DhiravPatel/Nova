package keep

import (
	"os"

	"golang.org/x/sys/unix"
)

// foreground is the process group that receives what is typed.
func foreground(tty *os.File) (int, error) {
	raw, err := tty.SyscallConn()
	if err != nil {
		return 0, err
	}
	var g int
	var gerr error
	err = raw.Control(func(fd uintptr) { g, gerr = unix.IoctlGetInt(int(fd), unix.TIOCGPGRP) })
	if err == nil {
		err = gerr
	}
	return g, err
}

func setSize(tty *os.File, s Size) error {
	raw, err := tty.SyscallConn()
	if err != nil {
		return err
	}
	var serr error
	err = raw.Control(func(fd uintptr) {
		serr = unix.IoctlSetWinsize(int(fd), unix.TIOCSWINSZ, &unix.Winsize{Col: uint16(s.Cols), Row: uint16(s.Rows)})
	})
	if err == nil {
		err = serr
	}
	return err
}
