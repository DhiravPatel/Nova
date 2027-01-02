// Package modules lists the modules of Core. IAM comes first, because it
// provides the identities.
package modules

import (
	"fmt"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/api"
	"github.com/nova-desktop/nova/internal/modules/app"
	"github.com/nova-desktop/nova/internal/modules/aud"
	"github.com/nova-desktop/nova/internal/modules/aut"
	"github.com/nova-desktop/nova/internal/modules/bkp"
	"github.com/nova-desktop/nova/internal/modules/bkp/plans"
	"github.com/nova-desktop/nova/internal/modules/cld"
	"github.com/nova-desktop/nova/internal/modules/col"
	"github.com/nova-desktop/nova/internal/modules/ctr"
	"github.com/nova-desktop/nova/internal/modules/dbs"
	"github.com/nova-desktop/nova/internal/modules/dep"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/edt"
	"github.com/nova-desktop/nova/internal/modules/fil"
	"github.com/nova-desktop/nova/internal/modules/git"
	"github.com/nova-desktop/nova/internal/modules/hlp"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/modules/ins"
	logs "github.com/nova-desktop/nova/internal/modules/log"
	"github.com/nova-desktop/nova/internal/modules/mon"
	nets "github.com/nova-desktop/nova/internal/modules/net"
	"github.com/nova-desktop/nova/internal/modules/pkg"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/modules/prm"
	"github.com/nova-desktop/nova/internal/modules/prv"
	"github.com/nova-desktop/nova/internal/modules/rbk"
	"github.com/nova-desktop/nova/internal/modules/run"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/modules/sec"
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
	{"SEC", sec.Register},
	{"PKG", pkg.Register},
	{"NET", nets.Register},
	{"AUT", aut.Register},
	{"RBK", rbk.Register},
	{"APP", app.Register},
	{"COL", col.Register},
	{"CLD", cld.Register},
	{"API", api.Register},
	{"HLP", hlp.Register},
}

// Register adds every module to Core.
func Register(k *core.Kernel) error {
	for _, m := range all {
		if err := k.Part(m.code, m.register); err != nil {
			return fmt.Errorf("module %s: %w", m.code, err)
		}
	}
	return nil
}
