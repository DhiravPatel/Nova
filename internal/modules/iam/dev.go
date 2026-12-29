//go:build novadev

package iam

import (
	"database/sql"
	"os/user"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// DevBuild marks a build that lets everybody in. Never give it to anybody.
const DevBuild = true

// Dev is true only in a development folder, even in such a build.
func Dev(k *core.Kernel) bool { return k.Dirs.Dev }

// registerDev adds a sign-in without any proof and an identity check without
// any proof, so that people who build other parts can see their pages.
func registerDev(m *Module) {
	m.k.Log.Warn("DEVELOPMENT BUILD: everybody who reaches this address can sign in as the Owner")
	core.Handle(m.k, core.Action{Name: "iam.dev-sign-in", Feature: "IAM-01", Permission: core.Public, Risk: core.View, Finish: true}, func(c *core.Ctx, _ empty) (SignInOut, error) {
		if !Dev(m.k) || Public(c.Meta) {
			return SignInOut{}, fault.NotFound()
		}
		list, err := m.Owners(c)
		if err != nil {
			return SignInOut{}, err
		}
		id := ""
		if len(list) > 0 {
			id = list[0].ID
		} else {
			u, err := user.Current()
			if err != nil {
				return SignInOut{}, err
			}
			full := []string{}
			if a, _, err := accounts.Here().Usable(u.Username); err == nil && a.Name != "" {
				full = accounts.Here().FullControl(a)
			}
			err = m.k.Tx(c, func(tx *sql.Tx) error {
				if id, err = m.storeOwner(tx, NewOwner{Name: "Dev Owner", Login: "dev", Handle: NewHandle(), Account: u.Username, Full: full}); err != nil {
					return err
				}
				if claim, ok := core.Use[func(*sql.Tx) error](m.k, "ins.dev-claim"); ok {
					return claim(tx)
				}
				return nil
			})
			if err != nil {
				return SignInOut{}, err
			}
		}
		if _, err := m.SignInOwner(c, id, "development"); err != nil {
			return SignInOut{}, err
		}
		return SignInOut{Done: true}, nil
	})
	core.Handle(m.k, core.Action{Name: "iam.dev-confirm", Feature: "IAM-05", Permission: core.SignedIn, Risk: core.View}, func(c *core.Ctx, in ConfirmOptionsIn) (ConfirmOut, error) {
		if !Dev(m.k) {
			return ConfirmOut{}, fault.NotFound()
		}
		now := m.now()
		until := core.FormatTime(now.Add(5 * 60 * 1e9))
		_, err := m.k.Records.Exec(c, `UPDATE iam_session SET failed = 0, confirmed_at = ?, confirmed_until = ?, confirmed_for = ?, confirmed_by = 'development', confirmed_ip = ? WHERE id = ?`,
			core.FormatTime(now), until, in.Action, network(c.Meta.IP).String(), c.Session.ID)
		return ConfirmOut{until}, err
	})
}
