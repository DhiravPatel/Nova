package iam

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// IAM keeps the grants beside the identities, because every request needs both
// in one look. What may be given, by whom and why is decided by PRM.

// Right is a grant with everything that its record holds.
type Right struct {
	core.Grant
	Person   string
	GivenBy  string // identity of the giver, "" for NOVA itself
	Remind   string // remind or offer
	Reminded string
	EndedAt  string
	EndedBy  string
	EndedWhy string // removed, replaced, expired, handover
}

func (p *person) setGrants(l []core.Grant) {
	p.Grants, p.Roles = l, nil
	now := time.Now()
	for _, r := range catalog.Roles {
		if slices.ContainsFunc(l, func(g core.Grant) bool { return g.Role == r && (g.Until.IsZero() || now.Before(g.Until)) }) {
			p.Roles = append(p.Roles, r)
		}
	}
}

var errRule = errors.New("a rule of a person cannot be read")

// readGrants is strict: a time or a scope that it does not understand is an
// error and never "no end" or "everything".
func readGrants(b []byte) ([]core.Grant, error) {
	var rows [][]json.RawMessage
	if err := json.Unmarshal(b, &rows); err != nil {
		return nil, errRule
	}
	out := make([]core.Grant, 0, len(rows))
	for _, r := range rows {
		if len(r) != 13 {
			return nil, errRule
		}
		var g core.Grant
		var since, until string
		for i, to := range []any{&g.ID, &g.Role, &g.Permission, &g.Scope.Kind, &g.Scope.ID, &g.Scope.Env, &g.Scope.Name, &g.Except, &since, &until, &g.Session, &g.By, &g.Reason} {
			if json.Unmarshal(r[i], to) != nil {
				return nil, errRule
			}
		}
		g.Since = core.ParseTime(since)
		if g.Until = core.ParseTime(until); until != "" && g.Until.IsZero() {
			return nil, errRule
		}
		out = append(out, g)
	}
	slices.SortStableFunc(out, func(a, b core.Grant) int { return a.Since.Compare(b.Since) })
	return out, nil
}

// Give stores a grant inside a step of the records.
func (m *Module) Give(tx *sql.Tx, person string, g Right) (id string, err error) {
	if g.ID == "" {
		g.ID = core.NewID()
	}
	except := "[]"
	if len(g.Except) > 0 {
		b, err := json.Marshal(g.Except)
		if err != nil {
			return "", err
		}
		except = string(b)
	}
	until := ""
	if !g.Until.IsZero() {
		until = core.FormatTime(g.Until)
	}
	if g.Remind == "" {
		g.Remind = "offer"
	}
	since := g.Since
	if since.IsZero() {
		since = m.now()
	}
	_, err = tx.Exec(`INSERT INTO iam_right (id,person,role,permission,scope,target,env,label,except_for,since,until,remind,session,given_by,giver,reason) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		g.ID, person, g.Role, g.Permission, g.Scope.Kind, g.Scope.ID, g.Scope.Env, g.Scope.Name, except, core.FormatTime(since), until, g.Remind, g.Session, g.GivenBy, g.By, g.Reason)
	return g.ID, err
}

// EndRight ends a grant inside a step of the records. false means that it had
// already ended.
func (m *Module) EndRight(tx *sql.Tx, id, by, why string) (bool, error) {
	r, err := tx.Exec(`UPDATE iam_right SET ended_at = ?, ended_by = ?, ended_why = ? WHERE id = ? AND ended_at = ''`, core.FormatTime(m.now()), by, why, id)
	if err != nil {
		return false, LastOwner(err)
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

// ChangeRight gives a grant another scope or end.
func (m *Module) ChangeRight(tx *sql.Tx, g Right) error {
	except, until := "[]", ""
	if len(g.Except) > 0 {
		b, err := json.Marshal(g.Except)
		if err != nil {
			return err
		}
		except = string(b)
	}
	if !g.Until.IsZero() {
		until = core.FormatTime(g.Until)
	}
	r, err := tx.Exec(`UPDATE iam_right SET scope = ?, target = ?, env = ?, label = ?, except_for = ?, reminded = CASE WHEN until = ? THEN reminded ELSE '' END, until = ?, remind = ? WHERE id = ? AND ended_at = ''`,
		g.Scope.Kind, g.Scope.ID, g.Scope.Env, g.Scope.Name, except, until, until, g.Remind, g.ID)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, fault.NotFound())
	}
	return nil
}

// Reminded notes that the end of a grant was announced.
func (m *Module) Reminded(ctx context.Context, id string) error {
	_, err := m.k.Records.Exec(ctx, `UPDATE iam_right SET reminded = ? WHERE id = ? AND ended_at = ''`, core.FormatTime(m.now()), id)
	return err
}

// LastOwner turns the refusal of the database into the words of PRM-03-E1.
func LastOwner(err error) error {
	if err != nil && strings.Contains(err.Error(), "the last Owner stays") {
		return fault.Spec("PRM-03-E1")
	}
	return err
}

const rightColumns = `id, person, role, permission, scope, target, env, label, except_for, since, until, session, giver, reason, given_by, remind, reminded, ended_at, ended_by, ended_why`

// Rights reads grants from the records; where begins with WHERE.
func (m *Module) Rights(ctx context.Context, q query, where string, args ...any) ([]Right, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+rightColumns+` FROM iam_right `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Right{}
	for rows.Next() {
		var g Right
		var except, since, until string
		if err := rows.Scan(&g.ID, &g.Person, &g.Role, &g.Permission, &g.Scope.Kind, &g.Scope.ID, &g.Scope.Env, &g.Scope.Name, &except, &since, &until, &g.Session, &g.By, &g.Reason,
			&g.GivenBy, &g.Remind, &g.Reminded, &g.EndedAt, &g.EndedBy, &g.EndedWhy); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(except), &g.Except) != nil {
			return nil, errRule
		}
		if g.Since, g.Until = core.ParseTime(since), core.ParseTime(until); until != "" && g.Until.IsZero() {
			return nil, errRule
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// Suspend closes the door for a person. The database ends the sessions in the
// same step; their channels and all other streams end here.
func (m *Module) Suspend(ctx context.Context, person string) (ended int, err error) {
	return m.leave(ctx, person, "suspended", nil)
}

// Remove deletes everything with which the person could sign in. The name
// stays for the audit log. step runs in the same change of the records.
func (m *Module) Remove(ctx context.Context, person string, step func(*sql.Tx) error) (ended int, err error) {
	return m.leave(ctx, person, "removed", step)
}

func (m *Module) leave(ctx context.Context, person, state string, step func(*sql.Tx) error) (ended int, err error) {
	ctx = context.WithoutCancel(ctx)
	var open []string
	err = m.k.Tx(ctx, func(tx *sql.Tx) error {
		open = nil
		rows, err := tx.Query(`SELECT id FROM iam_session WHERE person = ? AND state <> 'ended'`, person)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return err
			}
			open = append(open, id)
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE iam_identity SET state = 'suspended' WHERE id = ? AND state = 'active'`, person); err != nil {
			return LastOwner(err)
		}
		if state == "removed" {
			for _, t := range []string{"iam_passkey", "iam_password", "iam_totp", "iam_recovery_set"} {
				if _, err := tx.Exec(`DELETE FROM `+t+` WHERE person = ?`, person); err != nil { //nolint:gosec // a table of the line above
					return err
				}
			}
			if _, err := tx.Exec(`UPDATE iam_right SET ended_at = ?, ended_why = 'removed' WHERE person = ? AND ended_at = ''`, core.FormatTime(m.now()), person); err != nil {
				return LastOwner(err)
			}
			// The user name becomes free again.
			if _, err := tx.Exec(`UPDATE iam_identity SET state = 'removed', login = 'removed-' || id WHERE id = ?`, person); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`DELETE FROM iam_device WHERE person = ?`, person); err != nil {
			return err
		}
		if step != nil {
			return step(tx)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	p, _ := m.Person(ctx, person)
	m.tokensGone(ctx, p, person, state)
	for _, id := range open {
		m.k.EndSession(id)
		m.tell(p, "session.ended", core.Object{Kind: "session", ID: id}, core.Data{"person": person, "reason": state})
	}
	m.k.Recheck(ctx, person)
	return len(open), nil
}

// Reactivate lets a suspended person sign in again.
func (m *Module) Reactivate(ctx context.Context, person string) error {
	r, err := m.k.Records.Exec(ctx, `UPDATE iam_identity SET state = 'active' WHERE id = ? AND state = 'suspended'`, person)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return fault.New(409, "PRM-NOT-SUSPENDED", "This person is not suspended.", "Look at the list of people again.")
	}
	return nil
}

// Strong tells whether a person has a passkey, or an app with a password.
func (m *Module) Strong(ctx context.Context, q query, person string) (ok bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM iam_passkey WHERE person = ?1 AND blocked = 0) OR
	  EXISTS(SELECT 1 FROM iam_totp WHERE person = ?1 AND active = 1) AND EXISTS(SELECT 1 FROM iam_password WHERE person = ?1 AND blocked = 0)`, person).Scan(&ok)
	return ok, err
}

// LoginTaken tells whether somebody has this user name.
func (m *Module) LoginTaken(ctx context.Context, q query, login string) (taken bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM iam_identity WHERE login = ?)`, login).Scan(&taken)
	return taken, err
}

// Sessions counts the open sessions of a person.
func (m *Module) Sessions(ctx context.Context, person string) (n int, err error) {
	err = m.k.DB().QueryRowContext(ctx, `SELECT count(*) FROM iam_session WHERE person = ? AND state <> 'ended'`, person).Scan(&n)
	return n, err
}
