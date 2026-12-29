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
