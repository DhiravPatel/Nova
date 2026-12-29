// Command nova-keeper is `nova keeper` as a program of its own. Every shell
// has a keeper that stays in memory as long as the shell, and the whole of
// NOVA in one file needs almost twice as much memory for that. The Session
// Worker uses this program if it lies beside nova, and nova itself otherwise.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/nova-desktop/nova/internal/worker/trm/keep"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := keep.Run(ctx, os.Stdin, os.Stdout); err != nil {
		os.Exit(1)
	}
}
