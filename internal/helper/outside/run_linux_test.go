package outside

import (
	"errors"
	"os"
	"testing"
	"time"
)

// A program that fails at once is an answer, one that cannot begin is not.
// systemd sometimes reports such a start as failed.
func TestRunTellsFailuresApart(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	var x *ExitError
	for range 30 {
		if _, err := Run(t.Context(), 5*time.Second, As{}, "/usr/bin/false"); !errors.As(err, &x) {
			t.Fatalf("false: %v", err)
		}
		if out, err := Run(t.Context(), 5*time.Second, As{}, "/usr/bin/echo", "a b"); err != nil || out != "a b" {
			t.Fatalf("echo: %q %v", out, err)
		}
	}
	if _, err := Run(t.Context(), 5*time.Second, As{}, "/usr/bin/there-is-no-such-program"); err == nil || errors.As(err, &x) {
		t.Errorf("a missing program: %v", err)
	}
	if _, err := Run(t.Context(), 5*time.Second, As{Over: map[string]string{"/etc/hostname": "/no/such/file"}}, "/usr/bin/true"); err == nil || errors.As(err, &x) {
		t.Errorf("surroundings that cannot be made: %v", err)
	}
}
