// Command nova-keeper holds the parts of NOVA of which many may stay in memory
// for a long time: the keeper of a shell, the keeper of a program of a
// project, and the server for static pages. The whole of NOVA in one file
// needs a multiple of that memory, because every module brings its tables.
// The Session Worker uses this program if it lies beside nova, and nova itself
// otherwise. Think twice before a package is added here.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/nova-desktop/nova/internal/worker/edt/guest/enter"
	"github.com/nova-desktop/nova/internal/worker/prj/static"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
	"github.com/nova-desktop/nova/internal/worker/trm/marks"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "nova-keeper:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	switch {
	case len(args) > 2 && args[0] == enter.Role:
		return enter.Run(args[1:])
	case len(args) == 1: // the name of the shell, for the list of processes
		return keep.Run(ctx, os.Stdin, os.Stdout)
	case len(args) == 2 && args[0] == "marks":
		return marks.Print(os.Stdout, args[1])
	case len(args) == 2 && args[0] == "part":
		return unit.Run(ctx, args[1])
	case len(args) == 2 && args[0] == "static":
		port, err := strconv.Atoi(os.Getenv("PORT"))
		if err != nil {
			return errors.New("PORT is missing")
		}
		return static.Serve(ctx, args[1], port)
	}
	return errors.New("this program is started by NOVA")
}
