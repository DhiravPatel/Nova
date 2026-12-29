package diag

import (
	"context"
	"syscall"
	"testing"
)

// Core has no network. This test runs only in the same condition, on a machine
// with an SSH server:
//
//	systemd-run --pipe -p User=nobody -p RestrictAddressFamilies=AF_UNIX diag.test
func TestINS12_WithoutNetwork(t *testing.T) {
	if fd, err := syscall.Socket(syscall.AF_INET, syscall.SOCK_STREAM, 0); err == nil {
		syscall.Close(fd)
		t.Skip("this process has a network")
	}
	if l := sshDoor(context.Background(), 22); l.State != OK {
		t.Error(l)
	}
	if l := frontDoor(context.Background(), 22); l.State != OK {
		t.Error(l)
	}
	if l := frontDoor(context.Background(), 1); l.State != Broken || l.Finding != "refused" {
		t.Error(l)
	}
}
