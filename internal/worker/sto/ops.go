// Package sto holds the operations of the Session Worker for disks: counting
// what takes the space, and freeing some of it. Both run as the person's
// account and stay on one disk.
package sto

import (
	"os"
	"os/user"

	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

type Name = safefs.Name

type Service struct {
	home Name
	uid  uint32
	logs []Name // where logs are searched, besides the home folder
	// stores of packages that are shown
	stores []Name
}

func New() *Service {
	h, _ := os.UserHomeDir()
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		h = u.HomeDir
	}
	s := NewFor(Name(h), "/var/log", "/var/www", "/srv", "/opt")
	s.stores = packageStores
	return s
}

// NewFor uses other folders, for tests.
func NewFor(home Name, logs ...Name) *Service {
	return &Service{home: home, uid: uint32(os.Getuid()), logs: logs}
}

// Register adds the operations.
func Register(r *ops.Registry) { New().Register(r) }

func (s *Service) Register(r *ops.Registry) {
	ops.Stream(r, "sto.map", s.count)
	ops.Handle(r, "sto.gains", s.gains)
	ops.Handle(r, "sto.clean", s.clean)
	ops.Handle(r, stoapi.OpTidy, s.tidy)
	ops.Handle(r, stoapi.OpTidyRun, s.tidyRun)
	ops.Handle(r, "sto.writers", func(c *ops.Call, _ struct{}) ([]stoapi.Writer, error) { return writers(c) })
	ops.Handle(r, "sto.hold", func(_ *ops.Call, in stoapi.HoldIn) (struct{}, error) { return struct{}{}, hold(in) })
}
