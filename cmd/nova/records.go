package main

import (
	"context"
	"os"
	"syscall"

	"github.com/nova-desktop/nova/internal/modules/bkp/copies"
	"github.com/nova-desktop/nova/internal/paths"
)

// One step of `nova records` with the rights of Core (BKP-14).
func init() {
	extra["records-work"] = func(ctx context.Context, d paths.Dirs, args []string) error {
		syscall.Umask(0o077)
		return copies.Work(ctx, d, args, os.Stdin, os.Stdout, func(ctx context.Context, state string) error {
			out := os.Stdout
			os.Stdout = os.Stderr // the answer of this step is the only thing on it
			defer func() { os.Stdout = out }()
			return runTrial(ctx, d, []string{state})
		})
	}
}
