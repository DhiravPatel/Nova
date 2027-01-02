package app

import (
	"context"
	"os"
	"testing"

	"github.com/nova-desktop/nova/internal/broker/looker"
	"github.com/nova-desktop/nova/internal/modules/prj/prjtest"
)

// The test program is also the tool that the broker puts into volumes.
func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == looker.Role {
		if looker.Run(context.Background(), os.Args[2], os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	prjtest.Main(m)
}
