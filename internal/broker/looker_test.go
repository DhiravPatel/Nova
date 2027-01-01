package broker

import (
	"context"
	"os"

	"github.com/nova-desktop/nova/internal/broker/looker"
)

// The broker mounts its own program into the container that looks into volumes.
// In a real test that is the test itself.
func init() {
	if len(os.Args) == 3 && os.Args[1] == looker.Role {
		if looker.Run(context.Background(), os.Args[2], os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
}
