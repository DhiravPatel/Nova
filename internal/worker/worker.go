// Package worker is the Session Worker: it acts as one Linux account.
package worker

import (
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/app"
	"github.com/nova-desktop/nova/internal/worker/aut"
	"github.com/nova-desktop/nova/internal/worker/bkp"
	"github.com/nova-desktop/nova/internal/worker/dbs"
	"github.com/nova-desktop/nova/internal/worker/dep"
	"github.com/nova-desktop/nova/internal/worker/edt"
	"github.com/nova-desktop/nova/internal/worker/edt/helpers"
	"github.com/nova-desktop/nova/internal/worker/edt/tasks"
	"github.com/nova-desktop/nova/internal/worker/edt/tools"
	"github.com/nova-desktop/nova/internal/worker/fil"
	"github.com/nova-desktop/nova/internal/worker/git"
	"github.com/nova-desktop/nova/internal/worker/ins"
	logs "github.com/nova-desktop/nova/internal/worker/log"
	"github.com/nova-desktop/nova/internal/worker/mon"
	nets "github.com/nova-desktop/nova/internal/worker/net"
	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/prv"
	"github.com/nova-desktop/nova/internal/worker/rbk"
	"github.com/nova-desktop/nova/internal/worker/run"
	"github.com/nova-desktop/nova/internal/worker/scr"
	"github.com/nova-desktop/nova/internal/worker/sec"
	"github.com/nova-desktop/nova/internal/worker/sto"
	"github.com/nova-desktop/nova/internal/worker/svc"
	"github.com/nova-desktop/nova/internal/worker/trm"
)

// Registry returns all operations.
func Registry() *ops.Registry {
	r := ops.New("worker")
	fil.Register(r)
	trm.Register(r)
	edt.Register(r)
	helpers.Register(r)
	tasks.Register(r)
	tools.Register(r)
	git.Register(r)
	prj.Register(r)
	run.Register(r)
	mon.Register(r)
	logs.Register(r)
	sto.Register(r)
	svc.Register(r)
	prv.Register(r)
	scr.Register(r)
	bkp.Register(r)
	dbs.Register(r)
	dep.Register(r)
	aut.Register(r)
	nets.Register(r)
	sec.Register(r)
	rbk.Register(r)
	ins.Register(r)
	app.Register(r)
	return r
}
