package main

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"os"

	"github.com/nova-desktop/nova/internal/carry"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
	"github.com/nova-desktop/nova/internal/modules/cld/cloud"
	"github.com/nova-desktop/nova/internal/modules/mon/ask"
	"github.com/nova-desktop/nova/internal/modules/sec/weak"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/setup"
)

// The sender carries messages of alerts and encrypted copies to foreign
// servers, because Core has no contact with the network
// (docs/decisions/sender.md).
func init() {
	extra["sender"] = func(ctx context.Context, d paths.Dirs, _ []string) error {
		if os.Getuid() == 0 {
			return errors.New("the sender never runs as root")
		}
		core, err := uidOf(d, setup.CoreAccount)
		if err != nil {
			return err
		}
		l, err := rpc.Listen(sender.Socket(d), 0o600)
		if err != nil {
			return err
		}
		s := sender.New()
		s.More = carry.ForSender()
		maps.Copy(s.More, ask.Handlers())
		maps.Copy(s.More, cloud.Handlers())
		maps.Copy(s.More, weak.Handlers())
		notifyReady()
		return sender.Serve(ctx, l, s, core, slog.Default(), d.Dev)
	}
}
