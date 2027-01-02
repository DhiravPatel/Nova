//go:build !linux

package unit

import (
	"context"
	"errors"
	"syscall"
)

// On macOS, which is only for development, a program is ended through its
// process group; descendants that leave it are not found.

func attributes() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }

func adopt() {}

func reap(int) {}

func descendants() []int { return nil }

func listening([]int) ([]Listen, bool) { return nil, false }

func memoryKills() int { return 0 }

// Holder is a program of this account that listens.
type Holder struct {
	Port int    `json:"port"`
	Pid  int    `json:"pid"`
	Name string `json:"name"`
	Dir  string `json:"dir"`
}

func Holders() []Holder { return nil }

func CanConfine() bool { return false }

func confine(Sandbox) error { return errors.New("only on Linux") }

func linger(context.Context) error { return errors.ErrUnsupported }

func (u *Units) systemd(Spec, string, string) (string, error) { return "", errors.New("only on Linux") }

func stopUnit(string) error { return nil }

// Used is only known where a unit has a control group.
func Used(State) int64 { return 0 }
