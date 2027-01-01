// Package worker is the Session Worker: it acts as one Linux account.
package worker

import (
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/bkp"
	"github.com/nova-desktop/nova/internal/worker/dbs"
	"github.com/nova-desktop/nova/internal/worker/dep"
	"github.com/nova-desktop/nova/internal/worker/edt"
	"github.com/nova-desktop/nova/internal/worker/fil"
	"github.com/nova-desktop/nova/internal/worker/git"
	logs "github.com/nova-desktop/nova/internal/worker/log"
	"github.com/nova-desktop/nova/internal/worker/mon"
	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/prv"
	"github.com/nova-desktop/nova/internal/worker/run"
	"github.com/nova-desktop/nova/internal/worker/scr"
	"github.com/nova-desktop/nova/internal/worker/sto"
	"github.com/nova-desktop/nova/internal/worker/trm"
)

// Registry returns all operations.
func Registry() *ops.Registry {
	r := ops.New("worker")
	fil.Register(r)
	trm.Register(r)
	edt.Register(r)
	git.Register(r)
	prj.Register(r)
	run.Register(r)
	mon.Register(r)
	logs.Register(r)
	sto.Register(r)
	prv.Register(r)
	scr.Register(r)
	bkp.Register(r)
	dbs.Register(r)
	dep.Register(r)
	return r
}
