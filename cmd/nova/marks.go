package main

import (
	"context"
	"errors"
	"os"

	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/worker/trm/marks"
)

// The same as nova-keeper marks, where that program is missing.
func init() {
	extra["marks"] = func(_ context.Context, _ paths.Dirs, args []string) error {
		if len(args) != 1 {
			return errors.New("the word is missing")
		}
		return marks.Print(os.Stdout, args[0])
	}
}
