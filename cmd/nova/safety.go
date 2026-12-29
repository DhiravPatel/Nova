package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/nova-desktop/nova/internal/helper/safety"
	"github.com/nova-desktop/nova/internal/paths"
)

// The safety timer (chapter 3.12). safety-return is called by systemd, confirm
// by a person who has just signed in again, by SSH or at the console.
func init() {
	extra["safety-return"] = func(ctx context.Context, _ paths.Dirs, args []string) error { return safety.Run(ctx, args) }
	extra["confirm"] = func(ctx context.Context, _ paths.Dirs, args []string) error {
		if os.Getuid() != 0 {
			return errors.New("run it with sudo: sudo nova confirm")
		}
		k := safety.Here()
		l, damaged := k.List()
		for _, c := range l {
			if c.State != safety.Waiting {
				continue
			}
			if len(args) == 1 && args[0] == "--undo" {
				if _, err := k.Return(ctx, c.ID, "", "person"); err != nil {
					return err
				}
				fmt.Println("The old state is back:", c.Object)
				return nil
			}
			if _, err := k.Confirm(ctx, c.ID, "root"); err != nil {
				return err
			}
			fmt.Println("Confirmed. The change stays:", c.Object)
			return nil
		}
		if damaged != nil {
			return damaged
		}
		if len(l) > 0 && l[0].State == safety.Returned {
			fmt.Printf("Nothing waits. The last change, %s, was taken back at %s.\n", l[0].Object, l[0].Settled.Local().Format(time.TimeOnly))
			return nil
		}
		fmt.Println("Nothing waits for a confirmation.")
		return nil
	}
}
