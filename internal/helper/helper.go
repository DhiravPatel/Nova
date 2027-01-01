// Package helper is the Privileged Helper: the closed list of actions with
// full rights (chapter 3.5). A new action needs an examination by two people.
package helper

import (
	"github.com/nova-desktop/nova/internal/carry"
	"github.com/nova-desktop/nova/internal/helper/dbs"
	web "github.com/nova-desktop/nova/internal/helper/entrance"
	"github.com/nova-desktop/nova/internal/helper/ins"
	logs "github.com/nova-desktop/nova/internal/helper/log"
	"github.com/nova-desktop/nova/internal/helper/mon"
	"github.com/nova-desktop/nova/internal/helper/prm"
	"github.com/nova-desktop/nova/internal/helper/prv"
	"github.com/nova-desktop/nova/internal/helper/session"
	"github.com/nova-desktop/nova/internal/helper/sto"
	"github.com/nova-desktop/nova/internal/helper/svc"
	"github.com/nova-desktop/nova/internal/helper/upd"
	"github.com/nova-desktop/nova/internal/ops"
)

// Registry returns all operations.
func Registry() *ops.Registry {
	r := ops.New("helper")
	session.Register(r)
	svc.Register(r)
	sto.Register(r)
	logs.Register(r)
	prm.Register(r)
	prv.Register(r)
	mon.Register(r)
	upd.Register(r)
	ins.Register(r)
	dbs.Register(r)
	web.Register(r)
	carry.Register(r)
	return r
}
