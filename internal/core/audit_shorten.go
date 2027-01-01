package core

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"net/netip"
	"time"
)

// Network addresses tell most about people and lose their value soon
// (AUD-06). Shorten takes them out of old rows and keeps the chain provable:
//
//   - The fingerprint of a row stays as it was written, so the chain of
//     fingerprints is unbroken.
//   - A changed row does not fit its own fingerprint any more. Therefore the
//     rows are checked first, and then the new form of a range of them is
//     sealed with the master key, together with their old fingerprints.
//   - The random part of the fingerprint goes away with the address. Without
//     it, a few hundred tries would find a shortened address again.
//
// Whoever changes a row of such a range without the key is noticed as before.

// What stays of a network address.
const (
	AddressFull  = 0
	AddressShort = 1 // the network: 203.0.113.0/24 or 2001:db8:7::/48
	AddressNone  = 2
)

const shortenStep = 1000

// Silent keeps network addresses out of new rows.
func (a *Audit) Silent(yes bool) { a.silent.Store(yes) }

// ShortAddress is the network of an address. What is no address goes away.
func ShortAddress(s string) string {
	if p, err := netip.ParsePrefix(s); err == nil {
		return p.String() // it is short already
	}
	ip, err := netip.ParseAddr(s)
	if err != nil {
		return ""
	}
	ip = ip.Unmap().WithZone("")
	bits := 48
	if ip.Is4() {
		bits = 24
	}
	p, _ := ip.Prefix(bits)
	return p.String()
}

// addressed tells whether a row holds the network address of a person.
func (e *AuditEntry) addressed() bool { return e.IP != "" || bytes.Contains(e.Detail, []byte(`"ip":`)) }

// lessen takes the addresses out of a row that is not written yet, or that
// Shorten has checked.
func (e *AuditEntry) lessen(level int) {
	to := func(s string) string {
		if level == AddressNone || s == "" {
			return ""
		}
		return ShortAddress(s)
	}
	e.IP, e.salt = to(e.IP), ""
	if !bytes.Contains(e.Detail, []byte(`"ip":`)) {
		return
	}
	var d map[string]json.RawMessage
	if json.Unmarshal(e.Detail, &d) != nil {
		return
	}
	var s string
	if raw, ok := d["ip"]; ok && json.Unmarshal(raw, &s) == nil {
		d["ip"], _ = json.Marshal(to(s))
		if b, err := json.Marshal(d); err == nil {
			e.Detail = b
		}
	}
}

// stretchCover is a sealed range of rows. take collects its rows, holds tells
// whether they are the sealed ones.
type stretchCover struct {
	First  int64  `json:"first"`
	Last   int64  `json:"last"`
	Level  int    `json:"level"`
	Digest string `json:"digest"`

	good      bool // the seal fits
	blind     bool // the key is not readable, so the seal says nothing
	sum       hash.Hash
	rows      int
	at, after string
	told      bool
}

func (v *stretchCover) text() []byte { b, _ := json.Marshal(v); return b }

func (v *stretchCover) take(e *AuditEntry) {
	if v.sum == nil {
		v.sum = sha256.New()
	}
	v.rows++
	_, _ = fmt.Fprintf(v.sum, "%d %s %s\n", e.Seq, e.Hash, e.digest())
}

func (v *stretchCover) result() string {
	if v.sum == nil {
		return ""
	}
	return hex.EncodeToString(v.sum.Sum(nil))
}

func (v *stretchCover) holds() bool { return (v.good || v.blind) && v.result() == v.Digest }

// covers returns the sealed ranges that touch a part of the log, in order.
// Where a range was shortened twice, the newest form counts.
func (a *Audit) covers(ctx context.Context, q rowsQuery, from, to int64) ([]*stretchCover, error) {
	if a.older(ctx, q) {
		return nil, nil
	}
	rows, err := q.QueryContext(ctx, `SELECT first,last,level,digest,seal FROM audit_shortened s WHERE last >= ? AND first <= ?
		AND NOT EXISTS (SELECT 1 FROM audit_shortened n WHERE n.last=s.last AND n.id>s.id) ORDER BY first`, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*stretchCover
	for rows.Next() {
		v, sealed := &stretchCover{}, []byte(nil)
		if err := rows.Scan(&v.First, &v.Last, &v.Level, &v.Digest, &sealed); err != nil {
			return nil, err
		}
		box, err := a.coverBox()
		if v.blind = err != nil; !v.blind {
			b, err := box.Open(sealed)
			v.good = err == nil && bytes.Equal(b, v.text())
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// stretch reads the next rows of the chain with the ranges that cover them, all
// from one moment. It never ends inside of a range.
func (a *Audit) stretch(ctx context.Context, after int64) (l []AuditEntry, covers []*stretchCover, more bool, err error) {
	tx, err := a.s.Read().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, nil, false, err
	}
	defer tx.Rollback() //nolint:errcheck // nothing was written
	if l, err = a.query(ctx, tx, `WHERE seq > ? ORDER BY seq LIMIT 2000`, after); err != nil || len(l) == 0 {
		return nil, nil, false, err
	}
	more = len(l) == 2000
	end := l[len(l)-1].Seq
	if covers, err = a.covers(ctx, tx, l[0].Seq, end); err != nil {
		return nil, nil, false, err
	}
	if n := len(covers); n > 0 && covers[n-1].Last > end {
		rest, err := a.query(ctx, tx, `WHERE seq > ? AND seq <= ? ORDER BY seq`, end, min(covers[n-1].Last, end+2*shortenStep))
		if err != nil {
			return nil, nil, false, err
		}
		l = append(l, rest...)
	}
	return l, covers, more, nil
}

// Shorten takes the network addresses out of the rows before a time. The rows
// are checked before; a chain that does not hold is left as it is, because it
// may be evidence. The result is the number of rows that were looked at.
func (a *Audit) Shorten(ctx context.Context, before string, level int) (done int64, err error) {
	if level != AddressShort && level != AddressNone {
		return 0, errors.New("no such form of an address")
	}
	box, err := a.coverBox()
	if err != nil {
		return 0, fmt.Errorf("the shortened rows cannot be sealed: %w", err)
	}
	if err := a.guard(ctx); err != nil {
		return 0, err
	}
	for {
		var n int64
		err := a.s.Tx(ctx, func(tx *sql.Tx) error {
			l, was, prev, err := a.nextRange(ctx, tx, before, level)
			if err != nil || len(l) == 0 {
				return err
			}
			at := l[0].Seq - 1
			for i := range l {
				e := &l[i]
				if e.Seq != at+1 || e.Prev != prev || was == nil && e.digest() != e.Hash {
					return ErrChain
				}
				if was != nil {
					was.take(e)
				}
				at, prev = e.Seq, e.Hash
			}
			if was != nil && (at != was.Last || !was.holds()) {
				return ErrChain
			}
			// The old bytes are overwritten and not only released.
			var wipe int
			if err := tx.QueryRowContext(ctx, `PRAGMA secure_delete=ON`).Scan(&wipe); err != nil || wipe != 1 {
				return errors.Join(errors.New("old values cannot be overwritten"), err)
			}
			defer tx.ExecContext(ctx, `PRAGMA secure_delete=OFF`) //nolint:errcheck // only slower if it stays on
			v := &stretchCover{First: l[0].Seq, Last: at, Level: level}
			changed := make([]*AuditEntry, 0, len(l))
			for i := range l {
				if e := &l[i]; e.addressed() || e.salt != "" {
					e.lessen(level)
					changed = append(changed, e)
				}
				v.take(&l[i])
			}
			v.Digest = v.result()
			var rule string
			if err := tx.QueryRowContext(ctx, `SELECT sql FROM sqlite_master WHERE type='trigger' AND name='audit_no_update'`).Scan(&rule); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO audit_shortened (at,first,last,level,digest,seal) VALUES (?,?,?,?,?,?)`,
				Now(), v.First, v.Last, v.Level, v.Digest, box.Seal(v.text())); err != nil {
				return err
			}
			// As in Remove: nobody else ever sees the table without its rule.
			if _, err := tx.ExecContext(ctx, `DROP TRIGGER audit_no_update`); err != nil {
				return err
			}
			for _, e := range changed {
				if _, err := tx.ExecContext(ctx, `UPDATE audit SET ip=?, detail=?, salt='' WHERE seq=?`, e.IP, string(e.Detail), e.Seq); err != nil {
					return err
				}
			}
			n = int64(len(l))
			_, err = tx.ExecContext(ctx, rule)
			return err
		})
		if err != nil || n == 0 {
			return done, err
		}
		done += n
		select { // others want to write as well
		case <-ctx.Done():
			return done, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// nextRange finds the rows that are shortened next, and the fingerprint before
// them. was is set for a range that is shortened further.
func (a *Audit) nextRange(ctx context.Context, tx *sql.Tx, before string, level int) (l []AuditEntry, was *stretchCover, prev string, err error) {
	n, why, err := a.lastAnchor(ctx, tx)
	if err != nil {
		return nil, nil, "", err
	}
	if why != "" {
		return nil, nil, "", ErrChain
	}
	var upto int64
	if n != nil {
		upto, prev = n.Upto, n.Hash
	}
	var first, last int64
	err = tx.QueryRowContext(ctx, `SELECT first,last FROM audit_shortened s WHERE first > ? AND level < ?
		AND NOT EXISTS (SELECT 1 FROM audit_shortened n WHERE n.last=s.last AND n.id>s.id) ORDER BY first LIMIT 1`, upto, level).Scan(&first, &last)
	switch {
	case err == nil:
		c, err := a.covers(ctx, tx, first, last)
		if err != nil {
			return nil, nil, "", err
		}
		if len(c) != 1 {
			return nil, nil, "", ErrChain
		}
		was = c[0]
		if l, err = a.query(ctx, tx, `WHERE seq >= ? AND seq <= ? ORDER BY seq`, first, last); err != nil {
			return nil, nil, "", err
		}
		if len(l) == 0 {
			return nil, nil, "", ErrChain
		}
	case errors.Is(err, sql.ErrNoRows):
		var end int64
		if err := tx.QueryRowContext(ctx, `SELECT coalesce(max(last),0) FROM audit_shortened`).Scan(&end); err != nil {
			return nil, nil, "", err
		}
		if l, err = a.query(ctx, tx, `WHERE seq > ? ORDER BY seq LIMIT ?`, max(end, upto), shortenStep); err != nil {
			return nil, nil, "", err
		}
		// A range never spans two days, so the kept time stays exact to a day.
		for i := range l {
			if l[i].At >= before || l[i].At[:min(10, len(l[i].At))] != l[0].At[:min(10, len(l[0].At))] {
				l = l[:i]
				break
			}
		}
	default:
		return nil, nil, "", err
	}
	if len(l) > 0 && l[0].Seq > upto+1 {
		if err := tx.QueryRowContext(ctx, `SELECT hash FROM audit WHERE seq=?`, l[0].Seq-1).Scan(&prev); errors.Is(err, sql.ErrNoRows) {
			return nil, nil, "", ErrChain
		} else if err != nil {
			return nil, nil, "", err
		}
	}
	return l, was, prev, nil
}

// RemovedTo is the time of the last row that the kept time has removed, or "".
func (a *Audit) RemovedTo(ctx context.Context) (string, error) {
	n, _, err := a.lastAnchor(ctx, a.s.Read())
	if n == nil {
		return "", err
	}
	return n.LastAt, err
}
