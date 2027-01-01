package iam

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// NewOwner is the result of a claim or a recovery. Everything in it was
// checked before; Commit stores it in one step.
type NewOwner struct {
	Person  string // identity that gets new methods; empty: a new one
	Name    string
	Login   string
	Handle  []byte
	Account string
	Full    []string

	Hash   string // of the password, may be empty with a passkey
	Key    *NewKey
	Secret []byte // of the authenticator app
	Step   int64  // code that was used to prove it
	Codes  *Codes

	// Grants of somebody who was invited. nil: the role Owner.
	Grants []Right
}

// TidyLogin checks a user name.
func TidyLogin(s string) (string, error) {
	s = tidyLogin(s)
	if s == "" || len(s) > 64 || strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789._-@+") != "" {
		return "", fault.Invalid("login", "Enter a user name of 1 to 64 letters, digits, dots, dashes or an email address.")
	}
	return s, nil
}

// TidyName checks the name that colleagues see.
func TidyName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if n := utf8.RuneCountInString(s); n < 1 || n > 60 || !printable(s) {
		return "", fault.Invalid("name", "Enter your name with 1 to 60 characters.")
	}
	return s, nil
}

func NewHandle() []byte { return random(32) }

func (m *Module) HashPassword(ctx context.Context, password string) (string, error) {
	return m.hash.make(ctx, password)
}

// StoreOwner writes the identity, its role and all its methods. It runs inside
// the step of the records that also closes the claim, so that there is no
// moment with two Owners or none. It refuses an Owner without a strong method.
func (m *Module) StoreOwner(tx *sql.Tx, o NewOwner) (id string, err error) {
	if o.Key == nil && (len(o.Secret) == 0 || o.Hash == "") {
		return "", fault.New(422, "INVALID", "An Owner needs a passkey, or a password with an authenticator app.", "Choose one of the two.")
	}
	return m.storeOwner(tx, o)
}

func (m *Module) storeOwner(tx *sql.Tx, o NewOwner) (id string, err error) {
	now := core.FormatTime(m.now())
	full, err := json.Marshal(append([]string{}, o.Full...))
	if err != nil {
		return "", err
	}
	if id = o.Person; id == "" {
		id = core.NewID()
		if _, err := tx.Exec(`INSERT INTO iam_identity (id,login,name,state,account,full_control,handle,created_at) VALUES (?,?,?,'active',?,?,?,?)`,
			id, o.Login, o.Name, o.Account, string(full), o.Handle, now); err != nil {
			return "", err
		}
		if o.Grants == nil {
			o.Grants = []Right{{Grant: core.Grant{Role: "Owner", Scope: core.Scope{Kind: core.ScopeEverything}, By: "claim"}}}
		}
		for _, g := range o.Grants {
			if _, err := m.Give(tx, id, g); err != nil {
				return "", err
			}
		}
	} else if _, err := tx.Exec(`UPDATE iam_identity SET login = ?, name = ?, account = ?, full_control = ? WHERE id = ?`, o.Login, o.Name, o.Account, string(full), id); err != nil {
		return "", err
	}
	if o.Key != nil {
		if err := m.storeKey(tx, id, o.Key); err != nil {
			return "", err
		}
	}
	if o.Hash != "" {
		if _, err := tx.Exec(`INSERT INTO iam_password (person,hash,changed_at) VALUES (?,?,?) ON CONFLICT DO UPDATE SET hash = excluded.hash, changed_at = excluded.changed_at, blocked = 0`, id, o.Hash, now); err != nil {
			return "", err
		}
	}
	if len(o.Secret) > 0 {
		app := core.NewID()
		if _, err := tx.Exec(`INSERT INTO iam_totp (id,person,name,secret,active,created_at) VALUES (?,?,'Authenticator',?,1,?)`, app, id, m.box.Seal(o.Secret, app, id), now); err != nil {
			return "", err
		}
		if _, err := burnStep(tx, app, o.Step); err != nil {
			return "", err
		}
	}
	if o.Codes != nil {
		if err := m.storeCodes(tx, id, o.Codes); err != nil {
			return "", err
		}
	}
	return id, nil
}

// SignInOwner opens the first session after a claim or a recovery.
func (m *Module) SignInOwner(c *core.Ctx, id, method string) (*core.Person, error) {
	p, err := m.person(c, m.k.DB(), "i.id = ?", id)
	if err != nil {
		return nil, err
	}
	_, err = m.open(c, &p.Person, opening{method: method})
	return &p.Person, err
}

// Identity is what the console and the claim page need to know of a person.
type Identity struct {
	ID, Name, Login, Account string
	Handle                   []byte
}

// Owners lists the active Owners, the oldest first.
func (m *Module) Owners(ctx context.Context) ([]Identity, error) {
	return m.owners(ctx, m.k.DB())
}

func (m *Module) owners(ctx context.Context, q query) ([]Identity, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, name, login, account, handle FROM iam_identity WHERE id IN (SELECT id FROM iam_owner) ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Identity
	for rows.Next() {
		var i Identity
		if err := rows.Scan(&i.ID, &i.Name, &i.Login, &i.Account, &i.Handle); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// AccountUser returns the name of the person who already uses an account.
func (m *Module) AccountUser(ctx context.Context, q query, account, except string) (string, error) {
	var name string
	err := q.QueryRowContext(ctx, `SELECT name FROM iam_identity WHERE account = ? AND id <> ? AND state <> 'removed'`, account, except).Scan(&name)
	if errNoRows(err) {
		return "", nil
	}
	return name, err
}

// PersonInfo is a line of the list of people.
type PersonInfo struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Login       string   `json:"login"`
	State       string   `json:"state"`
	Account     string   `json:"account"`
	Roles       []string `json:"roles"`
	FullControl []string `json:"fullControl"`
	Strong      bool     `json:"strong"` // has a passkey or an app
	SeenAt      string   `json:"seenAt"`
}

// People lists everybody, for the PRM module.
func (m *Module) People(ctx context.Context) ([]PersonInfo, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT `+personColumns+`,
	  EXISTS(SELECT 1 FROM iam_passkey WHERE person = i.id AND blocked = 0) OR EXISTS(SELECT 1 FROM iam_totp WHERE person = i.id AND active = 1),
	  coalesce((SELECT max(seen_at) FROM iam_session WHERE person = i.id), '') FROM iam_identity i WHERE i.state <> 'removed' ORDER BY i.name, i.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PersonInfo{}
	for rows.Next() {
		var strong bool
		var seen string
		p, err := scanPerson(rows, &strong, &seen)
		if err != nil {
			return nil, err
		}
		out = append(out, PersonInfo{p.ID, p.Name, p.login, p.State, p.Account, append([]string{}, p.Roles...), append([]string{}, p.why...), strong, seen})
	}
	return out, rows.Err()
}

// LinkAccount changes the Linux account of a person. ok is checked inside the
// same step, so that two links at once cannot give one account to two people.
func (m *Module) LinkAccount(ctx context.Context, person, account string, full []string) (old string, err error) {
	b, err := json.Marshal(append([]string{}, full...))
	if err != nil {
		return "", err
	}
	err = m.k.Tx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRow(`SELECT account FROM iam_identity WHERE id = ? AND state <> 'removed'`, person).Scan(&old); err != nil {
			if errNoRows(err) {
				return fault.NotFound()
			}
			return err
		}
		user, err := m.AccountUser(ctx, tx, account, person)
		if err != nil {
			return err
		}
		if user != "" {
			return AccountTaken(user)
		}
		_, err = tx.Exec(`UPDATE iam_identity SET account = ?, full_control = ? WHERE id = ?`, account, string(b), person)
		return err
	})
	return old, err
}

// SetFullControl stores what a newer look at the account has shown.
func (m *Module) SetFullControl(ctx context.Context, person, account string, full []string) error {
	b, err := json.Marshal(append([]string{}, full...))
	if err != nil {
		return err
	}
	_, err = m.k.Records.Exec(ctx, `UPDATE iam_identity SET full_control = ? WHERE id = ? AND account = ? AND full_control <> ?`, string(b), person, account, string(b))
	return err
}

// AccountTaken is PRM-02-E3 with the real name.
func AccountTaken(name string) *fault.Fault {
	f := fault.Spec("PRM-02-E3").With("person", name)
	f.Message = strings.Replace(f.Message, "Dana", name, 1)
	return f
}
