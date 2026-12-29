package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/setup"
)

// EngineAccess lets the Engine Broker's account use the container engine: it
// joins the group that owns the engine's socket. It runs with root rights
// immediately before each start of the broker, because the engine may be
// installed later than NOVA.
func EngineAccess(ctx context.Context, d paths.Dirs) error {
	st, err := os.Stat("/run/docker.sock")
	if err != nil {
		return nil //nolint:nilerr // no engine: the broker says so itself
	}
	s, ok := st.Sys().(*syscall.Stat_t)
	if !ok || s.Gid == 0 {
		return errors.New("the engine's socket belongs to the group root, which no part of NOVA may join")
	}
	g, err := user.LookupGroupId(strconv.FormatUint(uint64(s.Gid), 10))
	if err != nil {
		return err
	}
	if g.Name != "docker" {
		return fmt.Errorf("the engine's socket belongs to the group %s and not to docker", g.Name)
	}
	u, err := user.Lookup(setup.EngineAccount)
	if err != nil {
		return err
	}
	if have, err := u.GroupIds(); err == nil && slices.Contains(have, g.Gid) {
		return nil
	}
	if rec, err := LoadRecord(d); err == nil && rec != nil {
		rec.Add("membership", setup.EngineAccount+":"+g.Name, "")
		if err := rec.Save(d); err != nil {
			return err
		}
	}
	_, err = Run(ctx, 30*time.Second, nil, filepath.Join("/usr/sbin", "usermod"), "-a", "-G", g.Name, setup.EngineAccount)
	return err
}
