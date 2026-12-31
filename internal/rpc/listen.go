package rpc

import (
	"errors"
	"net"
	"os"
	"strconv"
	"syscall"
)

// Listen returns the socket that systemd opened for this process, or opens
// path itself (development and parts that own their folder).
func Listen(path string, mode os.FileMode) (net.Listener, error) {
	if l, err := Inherited(); l != nil || err != nil {
		return l, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	// The mask closes the moment between creating the socket and its mode. It
	// counts for the whole process, so folders made meanwhile must stay usable.
	old := syscall.Umask(0o077)
	l, err := net.Listen("unix", path)
	syscall.Umask(old)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, mode); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// Inherited returns the first socket passed by systemd, or nil.
func Inherited() (net.Listener, error) {
	if pid, _ := strconv.Atoi(os.Getenv("LISTEN_PID")); pid != os.Getpid() {
		return nil, nil
	}
	if n, _ := strconv.Atoi(os.Getenv("LISTEN_FDS")); n < 1 {
		return nil, nil
	}
	os.Unsetenv("LISTEN_PID")
	os.Unsetenv("LISTEN_FDS")
	syscall.CloseOnExec(3)
	f := os.NewFile(3, "listen")
	defer f.Close()
	l, err := net.FileListener(f)
	if u, ok := l.(*net.UnixListener); ok {
		u.SetUnlinkOnClose(false)
	}
	return l, err
}
