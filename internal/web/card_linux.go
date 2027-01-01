package web

import (
	"errors"
	"syscall"

	"golang.org/x/sys/unix"
)

var errClosed = errors.New("this way to NOVA is closed")

// onCard ties a listener to one network card. The address alone is not enough,
// because Linux accepts packets for it on every other card, too. Since Linux
// 5.7 this needs no rights; where it is refused, nothing is opened.
func onCard(name string) func(string, string, syscall.RawConn) error {
	return func(_, _ string, c syscall.RawConn) error {
		var in error
		err := c.Control(func(fd uintptr) { in = unix.BindToDevice(int(fd), name) })
		return errors.Join(err, in)
	}
}
