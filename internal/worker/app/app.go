// Package app is the part of the App store in the Session Worker: it loads the
// list, because Core has no network of its own.
package app

import (
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/updater"
)

// In tells which NOVA asks, as with the other lists.
type In struct {
	Version string `json:"version"`
}

// Fetched is a signed list as it came. Core checks the signature.
type Fetched struct {
	List []byte `json:"list"`
}

// Register adds the operation.
func Register(r *ops.Registry) {
	ops.Handle(r, "store.list", func(c *ops.Call, in In) (Fetched, error) {
		if !updater.ValidVersion(in.Version) {
			in.Version = "0.0.0"
		}
		b, err := updater.FetchStore(c, paths.FromEnv(), in.Version)
		if err != nil {
			return Fetched{}, fault.New(502, "APP-LIST-FETCH", "The list of applications could not be loaded.", "The present list stays. Look at the connection of the server, or bring the list in from a file.").WithDetail(err.Error())
		}
		return Fetched{b}, nil
	})
}
