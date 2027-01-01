// Package modules lists the modules of Core. IAM comes first, because it
// provides the identities.
package modules

import (
	"fmt"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/aud"
	"github.com/nova-desktop/nova/internal/modules/bkp"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/modules/ctr"
	"github.com/nova-desktop/nova/internal/modules/dbs"
	"github.com/nova-desktop/nova/internal/modules/dep"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/edt"
	"github.com/nova-desktop/nova/internal/modules/fil"
	"github.com/nova-desktop/nova/internal/modules/git"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/modules/ins"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/modules/mon"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/modules/prm"
	"github.com/nova-desktop/nova/internal/modules/prv"
	"github.com/nova-desktop/nova/internal/modules/run"
	"github.com/nova-desktop/nova/internal/modules/scr"
	setmod "github.com/nova-desktop/nova/internal/modules/set"
	"github.com/nova-desktop/nova/internal/modules/sto"
	"github.com/nova-desktop/nova/internal/modules/svc"
	"github.com/nova-desktop/nova/internal/modules/trm"
	"github.com/nova-desktop/nova/internal/modules/upd"
)

var all = []struct {
	code     string
	register func(*core.Kernel) error
}{
	{"IAM", iam.Register},
	{"INS", ins.Register},
	{"PRM", prm.Register},
	{"DSK", dsk.Register},
	{"FIL", fil.Register},
	{"TRM", trm.Register},
	{"EDT", edt.Register},
	{"GIT", git.Register},
	{"SCR", scr.Register},
	{"PRJ", prj.Register},
	{"DBS", dbs.Register},
	{"RUN", run.Register},
	{"CTR", ctr.Register},
	{"PRV", prv.Register},
	{"DOM", dom.Register},
	{"DEP", dep.Register},
	{"MON", mon.Register},
	{"SVC", svc.Register},
	{"LOG", logs.Register},
	{"ALR", alr.Register},
	{"BKP", bkp.Register},
	{"BKP", plans.Register},
	{"STO", sto.Register},
	{"AUD", aud.Register},
	{"SET", setmod.Register},
	{"UPD", upd.Register},
}

// Register adds every module to Core.
func Register(k *core.Kernel) error {
	for _, m := range all {
		if err := m.register(k); err != nil {
			return fmt.Errorf("module %s: %w", m.code, err)
		}
	}
	return nil
}
