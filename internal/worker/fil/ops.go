// Package fil holds the operations of the Session Worker for the File
// Manager. Everything here runs as the person's Linux account, so the kernel
// decides about rights. All work happens relative to opened folders, see
// package safefs.
package fil

import (
	"os"
	"os/user"
	"strconv"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type Name = safefs.Name

// Service is the state of the module in one worker. It holds nothing that
// would be missed after a restart.
type Service struct {
	home  Name
	uid   uint32
	nova  []Name
	names nameCache
	index index
}

func New() *Service {
	h, _ := os.UserHomeDir()
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		h = u.HomeDir
	}
	return NewFor(Name(h))
}

// NewFor uses another home folder, for tests.
func NewFor(home Name) *Service {
	d := paths.FromEnv()
	return &Service{home: home, uid: uint32(os.Getuid()), nova: []Name{Name(d.State), Name(d.Config), Name(d.Run), Name(d.Lib)}}
}

// guard is made new for each use, because disks come and go.
func (s *Service) guard() *safefs.Guard {
	return safefs.NewGuard(append([]Name{s.home}, s.nova...)...)
}

// Register adds the operations.
func Register(r *ops.Registry) { New().Register(r) }

func (s *Service) Register(r *ops.Registry) {
	ops.Handle(r, "fil.list", s.list)
	ops.Stream(r, "fil.folder", s.folder)
	ops.Handle(r, "fil.places", s.places)
	ops.Handle(r, "fil.stat", s.stat)
	ops.Handle(r, "fil.real", s.real)
	ops.Handle(r, "fil.measure", s.measureOp)
	ops.Handle(r, "fil.preview", s.preview)
	ops.Stream(r, "fil.follow", s.follow)
	ops.Handle(r, "fil.create", s.create)
	ops.Handle(r, "fil.rename-plan", s.renamePlan)
	ops.Handle(r, "fil.rename", s.rename)
	ops.Handle(r, "fil.transfer-plan", s.transferPlan)
	ops.Stream(r, "fil.transfer", s.transfer)
	ops.Handle(r, "fil.transfer-drop", s.transferDrop)
	ops.Handle(r, "fil.trash", s.trash)
	ops.Handle(r, "fil.trash-list", s.trashList)
	ops.Handle(r, "fil.restore", s.restore)
	ops.Handle(r, "fil.sweep", s.sweep)
	ops.Handle(r, "fil.delete-check", s.deleteCheck)
	ops.Stream(r, "fil.delete", s.delete)
	ops.Handle(r, "fil.undo", s.undo)
	ops.Handle(r, "fil.upload-check", s.uploadCheck)
	ops.Stream(r, "fil.upload-piece", s.uploadPiece)
	ops.Stream(r, "fil.upload-pack", s.uploadPack)
	ops.Handle(r, "fil.upload-state", s.uploadState)
	ops.Handle(r, "fil.upload-finish", s.uploadFinish)
	ops.Handle(r, "fil.upload-drop", s.uploadDrop)
	ops.Stream(r, "fil.download", s.download)
	ops.Stream(r, "fil.search", s.search)
	ops.Handle(r, "fil.find", s.find)
	ops.Stream(r, "fil.size", s.size)
	ops.Stream(r, "fil.checksum", s.checksum)
	ops.Handle(r, "fil.archive-look", s.archiveLook)
	ops.Stream(r, "fil.compress", s.compress)
	ops.Stream(r, "fil.extract", s.extract)
	ops.Handle(r, "fil.owners", s.owners)
	ops.Handle(r, "fil.rights-plan", s.rightsPlan)
	ops.Stream(r, "fil.rights", s.rights)
	ops.Stream(r, "fil.rights-back", s.rightsBack)
	ops.Handle(r, "fil.exist", s.exist)
}

// nameCache knows the names of accounts and groups for a minute.
type nameCache struct {
	mu   sync.Mutex
	at   time.Time
	u, g map[uint32]string
}

func (c *nameCache) of(uid, gid uint32) (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Since(c.at) > time.Minute {
		c.at, c.u, c.g = time.Now(), map[uint32]string{}, map[uint32]string{}
	}
	un, ok := c.u[uid]
	if !ok {
		un = strconv.Itoa(int(uid))
		if x, err := user.LookupId(un); err == nil {
			un = x.Username
		}
		c.u[uid] = un
	}
	gn, ok := c.g[gid]
	if !ok {
		gn = strconv.Itoa(int(gid))
		if x, err := user.LookupGroupId(gn); err == nil {
			gn = x.Name
		}
		c.g[gid] = gn
	}
	return un, gn
}
