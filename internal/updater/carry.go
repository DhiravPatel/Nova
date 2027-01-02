package updater

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"
)

// Records of an earlier time know nothing of what was withdrawn since: people
// who left, tokens that were revoked after a leak, passwords that were
// changed, addresses that were closed. Going back must not give any of this
// back to anybody (UPD-07, IAM-R5). So before the earlier version starts, the
// records of that time learn from the present ones who may still come in.
//
// Nothing here adds a power that nobody has now. The only thing that is added
// at all are present Owners, so that the server never has none.

// CarryOver writes into the records at path. present are the records from
// before the way back, or "" if they are the ones that stay. onlyTunnel also
// closes every address except the SSH tunnel.
func CarryOver(ctx context.Context, path, present string, onlyTunnel bool) (err error) {
	for _, p := range []string{path, present} {
		if _, err := os.Stat(p); p != "" && err != nil {
			return err // opening would make an empty file
		}
	}
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Opaque: (&url.URL{Path: path}).EscapedPath(), RawQuery: "_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)&_pragma=foreign_keys(ON)&_pragma=trusted_schema(OFF)&_txlock=immediate"}).String())
	if err != nil {
		return err
	}
	db.SetMaxOpenConns(1)
	defer func() { err = errors.Join(err, db.Close()) }()
	if present != "" {
		if _, err := db.ExecContext(ctx, `ATTACH DATABASE ? AS now`, present); err != nil {
			return fmt.Errorf("the present records: %w", err)
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // after a commit there is nothing to take back
	c := &carry{ctx: ctx, tx: tx, at: time.Now().UTC().Format("2006-01-02T15:04:05.000Z")}
	if present != "" {
		c.people()
		c.credentials()
		c.sessions()
		c.tokens()
		c.links()
	}
	c.addresses(present != "", onlyTunnel)
	if c.err != nil {
		return c.err
	}
	return tx.Commit()
}

type carry struct {
	ctx context.Context
	tx  *sql.Tx
	at  string
	err error
}

func (c *carry) do(what, query string, args ...any) {
	if c.err != nil {
		return
	}
	if _, err := c.tx.ExecContext(c.ctx, query, args...); err != nil {
		c.err = fmt.Errorf("%s: %w", what, err)
	}
}

// cols are the columns of a table, or none if it does not exist.
func (c *carry) cols(db, table string) (out []string) {
	if c.err != nil {
		return nil
	}
	rows, err := c.tx.QueryContext(c.ctx, `SELECT name FROM pragma_table_info(?, ?)`, table, db)
	if err != nil {
		c.err = err
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if c.err = rows.Scan(&n); c.err != nil {
			return nil
		}
		out = append(out, n)
	}
	c.err = rows.Err()
	return out
}

// both are the columns that a table has in both records. The names come from
// the records of NOVA itself and are quoted all the same.
func (c *carry) both(table string, without ...string) string {
	now := c.cols("now", table)
	out := []string{}
	for _, n := range c.cols("main", table) {
		if slices.Contains(now, n) && !slices.Contains(without, n) {
			out = append(out, `"`+strings.ReplaceAll(n, `"`, `""`)+`"`)
		}
	}
	return strings.Join(out, ", ")
}

func (c *carry) people() {
	all := c.both("iam_identity", "account")
	if all == "" {
		return
	}
	// The present Owners first: the database never lets the last one go.
	c.do("owners", `INSERT INTO main.iam_identity (`+all+`) SELECT `+all+` FROM now.iam_identity WHERE id IN (SELECT id FROM now.iam_owner) AND id NOT IN (SELECT id FROM main.iam_identity)`)
	c.do("people", `UPDATE main.iam_identity SET state = 'active' WHERE state <> 'active' AND id IN (SELECT id FROM now.iam_identity WHERE state = 'active')`)
	if r := c.both("iam_right"); r != "" {
		c.do("owners", `INSERT INTO main.iam_right (`+r+`) SELECT `+r+` FROM now.iam_right WHERE role = 'Owner' AND ended_at = '' AND person IN (SELECT id FROM now.iam_owner)
		  AND person NOT IN (SELECT person FROM main.iam_right WHERE role = 'Owner' AND ended_at = '') AND id NOT IN (SELECT id FROM main.iam_right)`)
		// Rights that ended since, and those that became narrower or shorter.
		c.do("rights", `UPDATE main.iam_right SET ended_at = ?, ended_why = 'removed' WHERE ended_at = '' AND id NOT IN (SELECT id FROM now.iam_right WHERE ended_at = '')`, c.at)
		c.do("rights", `UPDATE main.iam_right SET (scope, target, env, label, except_for, until) = (SELECT n.scope, n.target, n.env, n.label, n.except_for, n.until FROM now.iam_right n WHERE n.id = iam_right.id)
		  WHERE ended_at = '' AND (scope, target, env, except_for, until) <> (SELECT n.scope, n.target, n.env, n.except_for, n.until FROM now.iam_right n WHERE n.id = iam_right.id)`)
	}
	gone := `id IN (SELECT id FROM now.iam_identity WHERE state = 'removed')`
	c.do("people", `UPDATE main.iam_identity SET state = 'suspended' WHERE state = 'active' AND id IN (SELECT id FROM now.iam_identity WHERE state IN ('suspended','removed'))`)
	c.do("people", `UPDATE main.iam_identity SET state = 'removed' WHERE state IN ('invited','suspended') AND `+gone)
	// Accounts of the server last, because one may have changed its person.
	c.do("accounts", `UPDATE main.iam_identity SET account = '' WHERE account <> '' AND account <> (SELECT n.account FROM now.iam_identity n WHERE n.id = iam_identity.id)`)
	c.do("accounts", `UPDATE main.iam_identity SET account = (SELECT n.account FROM now.iam_identity n WHERE n.id = iam_identity.id) WHERE account = '' AND state <> 'removed'
	  AND EXISTS (SELECT 1 FROM now.iam_identity n WHERE n.id = iam_identity.id AND n.account <> '' AND n.account NOT IN (SELECT account FROM main.iam_identity WHERE state <> 'removed'))`)
}

// credentials: whoever has changed a password, lost a passkey or used a
// recovery code signs in with what counts now.
func (c *carry) credentials() {
	for _, t := range []struct{ table, people, where string }{
		{"iam_password", "person", ""},
		{"iam_passkey", "person", ""},
		{"iam_totp", "person", ""},
		{"iam_totp_used", "factor IN (SELECT id FROM main.iam_totp)", ""},
		{"iam_recovery_set", "person", ""},
		{"iam_recovery", "set_id IN (SELECT id FROM main.iam_recovery_set)", ""},
		{"iam_device", "person", ""},
	} {
		if len(c.cols("main", t.table)) == 0 {
			continue
		}
		// Without a counterpart nobody can say whether it still counts.
		c.do(t.table, `DELETE FROM main.`+t.table)
		all := c.both(t.table)
		if all == "" {
			continue
		}
		where := t.people
		if where == "person" {
			where = `person IN (SELECT id FROM main.iam_identity)`
		}
		// The earlier version may not know that something is blocked.
		if slices.Contains(c.cols("now", t.table), "blocked") && !slices.Contains(c.cols("main", t.table), "blocked") {
			where += ` AND blocked = 0`
		}
		c.do(t.table, `INSERT INTO main.`+t.table+` (`+all+`) SELECT `+all+` FROM now.`+t.table+` WHERE `+where)
	}
}

// sessions: only one that is open in the same way now stays open. Nobody keeps
// a proof of their identity.
func (c *carry) sessions() {
	old := c.cols("main", "iam_session")
	if len(old) == 0 {
		return
	}
	same := `id, token, state`
	now := c.cols("now", "iam_session")
	if slices.Contains(old, "display") && slices.Contains(now, "display") {
		same += `, display`
	}
	where := ``
	if len(now) > 0 {
		where = ` AND (` + same + `) NOT IN (SELECT ` + same + ` FROM now.iam_session WHERE state <> 'ended' AND must = '')`
	}
	c.do("sessions", `UPDATE main.iam_session SET state = 'ended', token = NULL, confirmed_until = '', ended_at = ?, reason = 'person' WHERE state <> 'ended'`+where, c.at)
	c.do("sessions", `UPDATE main.iam_session SET confirmed_until = '' WHERE confirmed_until <> ''`)
}

func (c *carry) tokens() {
	if len(c.cols("main", "iam_token")) > 0 {
		still := `SELECT id FROM now.iam_token WHERE state <> 'ended'`
		if len(c.cols("now", "iam_token")) == 0 {
			still = `SELECT ''`
		}
		c.do("tokens", `UPDATE main.iam_token SET state = 'ended', hash = '', paused_why = '', ended_at = ?, ended_why = 'revoked' WHERE state <> 'ended' AND id NOT IN (`+still+`)`, c.at)
		if still != `SELECT ''` {
			c.do("tokens", `UPDATE main.iam_token SET state = 'paused', paused_at = ?, paused_why = (SELECT n.paused_why FROM now.iam_token n WHERE n.id = iam_token.id) WHERE state = 'active' AND id IN (SELECT id FROM now.iam_token WHERE state = 'paused')`, c.at)
		}
	}
	if len(c.cols("main", "dom_token")) > 0 && len(c.cols("now", "dom_token")) > 0 {
		c.do("access to addresses", `DELETE FROM main.dom_token WHERE digest NOT IN (SELECT digest FROM now.dom_token)`)
	}
}

// links that were used or withdrawn stay so.
func (c *carry) links() {
	for _, t := range []struct{ table, over, more string }{
		{"prm_invitation", "withdrawn", ", token = NULL, ended_at = '" + c.at + "'"},
		{"prm_offer", "withdrawn", ", ended_at = '" + c.at + "'"},
		{"iam_move_link", "replaced", ""},
		{"iam_move", "stopped", ", ended_at = '" + c.at + "'"},
	} {
		if len(c.cols("main", t.table)) == 0 {
			continue
		}
		where := ""
		if len(c.cols("now", t.table)) > 0 {
			where = ` AND id NOT IN (SELECT id FROM now.` + t.table + ` WHERE state = 'open')`
		}
		c.do(t.table, `UPDATE main.`+t.table+` SET state = '`+t.over+`'`+t.more+` WHERE state = 'open'`+where)
	}
}

// addresses: one that was closed stays closed. The tunnel is always open, so
// that nobody is locked out by this.
func (c *carry) addresses(compare, onlyTunnel bool) {
	if len(c.cols("main", "ins_profile")) == 0 {
		return
	}
	live := `state NOT IN ('closed','failed')`
	q := `UPDATE main.ins_profile SET state = 'closed', ended_at = ? WHERE ` + live
	if !onlyTunnel {
		if !compare {
			return
		}
		if len(c.cols("now", "ins_profile")) > 0 {
			q += ` AND id NOT IN (SELECT id FROM now.ins_profile WHERE ` + live + `)`
		}
	}
	c.do("addresses", q, c.at)
}

// RunCarry is the command behind it. It runs as the account of Core: root
// never opens a database that Core could have written.
func RunCarry(ctx context.Context, args []string) error {
	if os.Getuid() == 0 {
		return errors.New("this needs an account without rights")
	}
	if len(args) != 3 || args[2] != "all" && args[2] != "tunnel" {
		return errors.New("name the records, the present ones or -, and all or tunnel")
	}
	present := args[1]
	if present == "-" {
		present = ""
	}
	err := CarryOver(ctx, args[0], present, args[2] == "tunnel")
	if errors.Is(err, fs.ErrNotExist) {
		return errors.New("the records are missing")
	}
	return err
}
