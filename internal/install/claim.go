package install

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/paths"
)

// NextStep prints the one thing that a person does next: the enrolment code
// and the command for the tunnel, from the same command that creates a new
// code later. It runs as a child, so that it finds the SSH session above.
func NextStep(ctx context.Context, d paths.Dirs, version string, out io.Writer) {
	fmt.Fprintf(out, "\nNOVA %s is running. It can be reached only through an SSH tunnel; no port was opened to the network.\n\n", version)
	b, err := exec.CommandContext(ctx, Program, "claim-code").CombinedOutput()
	var x *exec.ExitError
	switch {
	case err == nil:
		fmt.Fprintln(out, strings.TrimSpace(string(b)))
	case errors.As(err, &x) && strings.Contains(string(b), "INS-05-E3"):
		fmt.Fprintln(out, "This server already has an owner. Sign in as before: people, settings and history are still there.")
	default:
		fmt.Fprintf(out, "%s\nGet your code with: sudo nova claim-code\n", fault.From(errors.New(strings.TrimSpace(string(b)))).Detail)
	}
	fmt.Fprint(out, "\nTo remove NOVA again: sudo nova remove\n\n")
}
