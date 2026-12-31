package main

import (
	"context"
	"errors"
	"os"
	"strconv"

	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/worker/git"
	"github.com/nova-desktop/nova/internal/worker/prj/static"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// Small helpers that the Session Worker starts: the keeper of one program of a
// project, the server for static pages, and the answer to questions of git.
func init() {
	extra["static"] = func(ctx context.Context, _ paths.Dirs, args []string) error {
		port, err := strconv.Atoi(os.Getenv("PORT"))
		if err != nil || len(args) != 1 {
			return errors.New("usage: PORT=n nova static FOLDER")
		}
		return static.Serve(ctx, args[0], port)
	}
	// The answer to a question of git or ssh, asked by the worker's own git.
	extra["git-askpass"] = func(_ context.Context, _ paths.Dirs, args []string) error {
		if len(args) != 1 {
			return errors.New("usage: nova git-askpass QUESTION")
		}
		return git.Askpass(args[0], os.Stdout)
	}
	extra["part"] = func(ctx context.Context, _ paths.Dirs, args []string) error {
		if len(args) != 1 {
			return errors.New("the folder of the unit is missing")
		}
		return unit.Run(ctx, args[0])
	}
}
