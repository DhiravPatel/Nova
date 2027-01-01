package iam

import (
	"context"
	"database/sql"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// Reset is what root asks for on the console (IAM-10).
type Reset struct {
	Person    string // user name of one Owner; empty if there is only one
	Ownership bool   // the others lose their role
	SignOut   bool   // everyone, not only the affected
}

func (m *Module) registerRecover() {}

// PickOwner finds the Owner that is meant.
func (m *Module) PickOwner(ctx context.Context, login string) (Identity, error) {
	list, err := m.Owners(ctx)
	if err != nil {
		return Identity{}, err
	}
	login = tidyLogin(login)
	for _, o := range list {
		if o.Login == login || login == "" && len(list) == 1 {
			return o, nil
		}
	}
	names := []string{}
	for _, o := range list {
		names = append(names, o.Login)
	}
	return Identity{}, fault.New(422, "IAM-WHICH-OWNER", "Name one Owner of this server.", "Use --person with one of the listed user names.").With("owners", names)
}

// ResetOwner removes all sign-in methods of an Owner. step runs inside the
// same change of the records, so that a new code exists if and only if the old
// methods are gone. It returns the names of all people affected.
func (m *Module) ResetOwner(ctx context.Context, who Identity, r Reset, step func(*sql.Tx) error) (names []string, err error) {
	affected := map[string]string{who.ID: who.Name}
	err = m.k.Tx(ctx, func(tx *sql.Tx) error {
		if r.Ownership {
			others, err := m.owners(ctx, tx)
			if err != nil {
				return err
			}
			for _, o := range others {
				if o.ID == who.ID {
					continue
				}
				affected[o.ID] = o.Name
				if _, err := tx.Exec(`UPDATE iam_right SET ended_at = ?, ended_by = 'root on the server', ended_why = 'removed' WHERE person = ? AND role = 'Owner' AND ended_at = ''`, core.FormatTime(m.now()), o.ID); err != nil {
					return err
				}
				if _, err := tx.Exec(`UPDATE iam_identity SET state = 'suspended' WHERE id = ?`, o.ID); err != nil {
					return err
				}
			}
		}
		for _, q := range []string{`DELETE FROM iam_passkey WHERE person = ?`, `DELETE FROM iam_password WHERE person = ?`, `DELETE FROM iam_totp WHERE person = ?`,
			`DELETE FROM iam_recovery_set WHERE person = ?`, `DELETE FROM iam_device WHERE person = ?`} {
			if _, err := tx.Exec(q, who.ID); err != nil {
				return err
			}
		}
		return step(tx)
	})
	if err != nil {
		return nil, err
	}
	for id, name := range affected {
		names = append(names, name)
		// The database has ended the sessions of suspended people already;
		// their channels are closed here.
		m.closeChannels(ctx, id)
		if _, err := m.end(ctx, ending{person: id, reason: "reset", byName: "root on the server"}); err != nil {
			return names, err
		}
	}
	if r.SignOut {
		if _, err := m.end(ctx, ending{reason: "reset", byName: "root on the server"}); err != nil {
			return names, err
		}
	}
	return names, nil
}

func (m *Module) closeChannels(ctx context.Context, person string) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id FROM iam_session WHERE person = ? AND state = 'ended' AND reason = 'person'`, person)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			m.k.EndSession(id)
		}
	}
}

// Announce tells everybody who manages people that a reset has happened.
func (m *Module) Announce(names []string, reason, by string) {
	m.k.Emit("identity.reset", core.Object{Kind: "server"}, core.Data{"people": names, "reason": reason, "origin": "console", "by": by})
}
