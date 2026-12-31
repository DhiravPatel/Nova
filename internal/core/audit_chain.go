package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/nova-desktop/nova/internal/seal"
)

// OpenAudit is the audit log of a file that no kernel uses, for the console
// and for checking copies. key is the path of the master key.
func OpenAudit(s *Store, key string) *Audit { return &Audit{s: s, key: key} }

// What can be wrong with the chain.
const (
	BreakChanged = "changed" // a row does not fit its own fingerprint or the row before
	BreakMissing = "missing" // rows are gone
	BreakAnchor  = "anchor"  // the seal of the removed part does not fit
	BreakGuard   = "guard"   // the rules in the database that protect the rows are gone
)

// Break is one place at which the chain does not hold.
type Break struct {
	Kind    string `json:"kind"`
	Seq     int64  `json:"seq"`           // the first row after the damage
	At      string `json:"at,omitempty"`  // the time of that row
	After   string `json:"after"`         // the time of the last row before it
	Missing int64  `json:"missing"`       // how many rows are gone, as far as the numbers tell
	Why     string `json:"why,omitempty"` // for the anchor
}

// Chain is the result of a check.
type Chain struct {
	Checked int     `json:"checked"`
	From    string  `json:"from,omitempty"` // time of the first row
	To      string  `json:"to,omitempty"`
	First   int64   `json:"first"`
	Last    int64   `json:"last"`
	Hash    string  `json:"hash,omitempty"` // of the last row; whoever writes it down can prove the log later
	Missing int64   `json:"missing"`
	Breaks  []Break `json:"breaks"`
	// Removed counts the rows that the kept time has removed properly.
	Removed   int64  `json:"removed"`
	RemovedTo string `json:"removedTo,omitempty"`
}

const mostBreaks = 100

type anchor struct {
	Upto    int64  `json:"upto"`
	Hash    string `json:"hash"`
	Count   int64  `json:"count"`
	FirstAt string `json:"firstAt"`
	LastAt  string `json:"lastAt"`
}

func (n anchor) text() []byte { b, _ := json.Marshal(n); return b }

func (a *Audit) box() (*seal.Box, error) { return seal.Load(a.key, "audit.anchor") }

type rowQuery interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// lastAnchor returns the newest anchor, or nil. why says what is wrong with it.
func (a *Audit) lastAnchor(ctx context.Context, q rowQuery) (n *anchor, why string, err error) {
	n = &anchor{}
	var sealed []byte
	err = q.QueryRowContext(ctx, `SELECT upto,hash,count,first_at,last_at,seal FROM audit_anchor ORDER BY id DESC LIMIT 1`).
		Scan(&n.Upto, &n.Hash, &n.Count, &n.FirstAt, &n.LastAt, &sealed)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil
	}
	if err != nil {
		return nil, "", err
	}
	box, err := a.box()
	if err != nil {
		return n, "the key is not readable", nil //nolint:nilerr // told in the result of the check
	}
	if v, err := box.Open(sealed); err != nil || string(v) != string(n.text()) {
		return n, "the seal does not fit", nil //nolint:nilerr // told in the result of the check
	}
	return n, "", nil
}

// auditRules are the triggers that protect the rows.
var auditRules = []string{"audit_no_update", "audit_no_delete", "audit_chain", "audit_anchor_no_update", "audit_anchor_no_delete"}

func (a *Audit) guard(ctx context.Context) error {
	want := strings.Join(auditSteps, "\n")
	for _, n := range auditRules {
		var text string
		err := a.s.Read().QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type='trigger' AND name=?`, n).Scan(&text)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if err != nil || !strings.Contains(want, text) {
			return errGuard
		}
	}
	return nil
}

var errGuard = errors.New("a rule that protects the audit log is missing or changed")

// Examine walks through the whole chain in small steps, so that it can run
// beside the daily work. step may be nil.
func (a *Audit) Examine(ctx context.Context, step func(done int)) (Chain, error) {
	r := Chain{Breaks: []Break{}}
	add := func(b Break) {
		r.Missing += b.Missing
		if len(r.Breaks) < mostBreaks {
			r.Breaks = append(r.Breaks, b)
		}
	}
	// The number is read before the rows, because more arrive meanwhile.
	var given sql.NullInt64
	if err := a.s.Read().QueryRowContext(ctx, `SELECT seq FROM sqlite_sequence WHERE name='audit'`).Scan(&given); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return r, err
	}
	n, why, err := a.lastAnchor(ctx, a.s.Read())
	if err != nil {
		return r, err
	}
	var last int64
	prev, at := "", ""
	if n != nil {
		last, prev, at, r.Removed, r.RemovedTo = n.Upto, n.Hash, n.LastAt, n.Count, n.LastAt
		if why != "" {
			add(Break{Kind: BreakAnchor, Seq: n.Upto + 1, After: n.LastAt, Why: why})
		}
	}
	for {
		l, err := a.Query(ctx, `WHERE seq > ? ORDER BY seq LIMIT 2000`, last)
		if err != nil {
			return r, err
		}
		for i := range l {
			e := &l[i]
			switch {
			case e.Seq != last+1:
				add(Break{Kind: BreakMissing, Seq: e.Seq, At: e.At, After: at, Missing: e.Seq - last - 1})
			case e.Prev != prev || e.digest() != e.Hash:
				add(Break{Kind: BreakChanged, Seq: e.Seq, At: e.At, After: at})
			}
			if r.First == 0 {
				r.First, r.From = e.Seq, e.At
			}
			// The next row is judged by what this one claims, so that one
			// changed row is reported once.
			last, prev, at = e.Seq, e.Hash, e.At
			r.Checked++
		}
		r.Last, r.To, r.Hash = last, at, prev
		if step != nil {
			step(r.Checked)
		}
		if len(l) < 2000 {
			break
		}
	}
	if last < given.Int64 {
		// The database counts numbers separately, so a cut end is noticed.
		add(Break{Kind: BreakMissing, Seq: last + 1, After: at, Missing: given.Int64 - last})
	}
	if err := a.guard(ctx); errors.Is(err, errGuard) {
		add(Break{Kind: BreakGuard, Seq: last, After: at})
	} else if err != nil {
		return r, err
	}
	return r, nil
}

// Removal is what Remove did.
type Removal struct {
	Count int64  `json:"count"`
	To    string `json:"to"` // time of the last removed row
}

// ErrChain says that nothing is removed from a chain that does not hold,
// because it may be evidence.
var ErrChain = errors.New("the chain of the audit log is broken, so nothing is removed from it")

const removeStep = 20_000

// Remove takes away the oldest entries that are older than a time and leaves
// an anchor: the number and fingerprint of the last removed row, sealed with
// the master key. The remaining chain goes on from there, so a check still
// proves that nothing else is missing.
//
// The rule in the database that forbids deleting is replaced inside of one
// transaction. Nobody else ever sees the table without it, and if anything
// fails, the rule was never gone.
func (a *Audit) Remove(ctx context.Context, before string) (out Removal, err error) {
	box, err := a.box()
	if err != nil {
		return out, fmt.Errorf("the anchor cannot be sealed: %w", err)
	}
	if err := a.guard(ctx); err != nil {
		return out, err
	}
	for {
		var n int64
		err := a.s.Tx(ctx, func(tx *sql.Tx) error {
			// In the order of the numbers, whatever the clock did meanwhile. The
			// last row always stays.
			var first, last, end sql.NullInt64
			if err := tx.QueryRowContext(ctx, `SELECT min(seq), max(seq) FROM audit`).Scan(&first, &last); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `SELECT min(seq) FROM audit WHERE at >= ?`, before).Scan(&end); err != nil {
				return err
			}
			upto := last.Int64 - 1
			if end.Valid {
				upto = min(upto, end.Int64-1)
			}
			upto = min(upto, first.Int64+removeStep-1)
			if !first.Valid || upto < first.Int64 {
				return nil
			}
			old, why, err := a.lastAnchor(ctx, tx)
			if err != nil {
				return err
			}
			if why != "" {
				return ErrChain
			}
			at, prev, x := int64(0), "", anchor{}
			if old != nil {
				at, prev, x.Count, x.FirstAt = old.Upto, old.Hash, old.Count, old.FirstAt
			}
			rows, err := tx.QueryContext(ctx, `SELECT `+auditColumns+` FROM audit WHERE seq <= ? ORDER BY seq`, upto+1)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				e, err := scanAudit(rows)
				if err != nil {
					return err
				}
				if e.Seq != at+1 || e.Prev != prev || e.digest() != e.Hash {
					return ErrChain
				}
				at, prev = e.Seq, e.Hash
				if e.Seq <= upto {
					n++
					x.Upto, x.Hash, x.LastAt = e.Seq, e.Hash, e.At
					if x.FirstAt == "" {
						x.FirstAt = e.At
					}
				}
			}
			if err := joinErr(rows.Err(), rows.Close()); err != nil {
				return err
			}
			x.Count += n
			var rule string
			if err := tx.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type='trigger' AND name='audit_no_delete'`).Scan(&rule); err != nil {
				return err
			}
			for _, q := range []struct {
				text string
				args []any
			}{
				{`INSERT INTO audit_anchor (at,upto,hash,count,first_at,last_at,seal) VALUES (?,?,?,?,?,?,?)`, []any{Now(), x.Upto, x.Hash, x.Count, x.FirstAt, x.LastAt, box.Seal(x.text())}},
				{`DROP TRIGGER audit_no_delete`, nil},
				{`DELETE FROM audit WHERE seq <= ?`, []any{x.Upto}},
				{rule, nil},
			} {
				if _, err := tx.ExecContext(ctx, q.text, q.args...); err != nil {
					return err
				}
			}
			out.To = x.LastAt
			return nil
		})
		if err != nil {
			return out, err
		}
		out.Count += n
		if n < removeStep {
			return out, nil
		}
	}
}
