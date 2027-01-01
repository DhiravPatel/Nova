// Package ctl is the command line for the server console: `nova <command>`.
package ctl

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"

	"github.com/nova-desktop/nova/internal/companion"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/paths"
)

// Run carries out a command and returns the exit code: 0 done, 1 failed,
// 2 used in a wrong way.
func Run(ctx context.Context, d paths.Dirs, version string, args []string, out, errOut io.Writer) int {
	return run(&Env{Context: ctx, Dirs: d, Version: version, In: os.Stdin, Out: out, ErrOut: errOut}, args)
}

var errUsage = errors.New("wrong use")

func run(e *Env, args []string) int {
	if code, mine := e.companion(args); mine {
		return code
	}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		usage(e.Out)
		return 0
	}
	c, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(e.ErrOut, "nova: %q is not a command.\n\n", args[0])
		usage(e.ErrOut)
		return 2
	}
	err := c.Run(e, args[1:])
	var f *fault.Fault
	switch {
	case err == nil:
		return 0
	case errors.Is(err, flag.ErrHelp):
		return 0
	case errors.Is(err, errUsage):
		return 2
	case errors.As(err, &f):
		fmt.Fprintln(e.ErrOut, f.Message)
		if f.Next != "" {
			fmt.Fprintln(e.ErrOut, f.Next)
		}
		fmt.Fprintln(e.ErrOut, "("+f.Code+")")
	case errors.Is(err, errAway):
		fmt.Fprintln(e.ErrOut, "NOVA's core does not answer, so nothing was changed.")
		fmt.Fprintln(e.ErrOut, "Run `sudo nova doctor` to see what is wrong, or start it with `sudo systemctl start nova-core`.")
	default:
		fmt.Fprintln(e.ErrOut, "nova:", err)
	}
	return 1
}

func usage(w io.Writer) {
	fmt.Fprintln(w, "Commands for the console of this server:")
	fmt.Fprintln(w)
	for _, n := range slices.Sorted(maps.Keys(commands)) {
		fmt.Fprintf(w, "  nova %-14s %s\n", n, commands[n].Help)
	}
	fmt.Fprintln(w)
	companion.Usage(w)
}

// flags prepares the options of a command.
func (e *Env) flags(name string) *flag.FlagSet {
	f := flag.NewFlagSet("nova "+name, flag.ContinueOnError)
	f.SetOutput(e.ErrOut)
	return f
}

func parse(f *flag.FlagSet, args []string) error {
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return err
		}
		return errUsage
	}
	if f.NArg() > 0 {
		fmt.Fprintf(f.Output(), "%s takes no further words, only options.\n", f.Name())
		return errUsage
	}
	return nil
}
