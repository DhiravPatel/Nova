package core

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

// A program that got no answer asks again with the same mark and receives the
// first answer (API-05). The marks are on the disk, so that this also holds
// after a restart. Before the work begins, the mark is there without an answer:
// if NOVA ends in the middle, nobody knows the result, and the second request
// is told so instead of doing the work twice (API-R2).
var markSteps = []string{`
CREATE TABLE marks (
  owner TEXT NOT NULL, mark BLOB NOT NULL, action TEXT NOT NULL, input BLOB NOT NULL, at TEXT NOT NULL,
  done INTEGER NOT NULL DEFAULT 0 CHECK (done IN (0,1)), answer TEXT NOT NULL DEFAULT '', fault TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (owner, mark)
) STRICT, WITHOUT ROWID;
CREATE INDEX marks_at ON marks(at);
`}

const (
	markLife      = 24 * time.Hour
	longestMark   = 200
	longestAnswer = 256 << 10 // a larger one is not kept, only the fact
)

var (
	errMark    = fault.Spec("API-05-E2").WithStatus(422)
	errMarkOut = fault.New(409, "MARK-UNKNOWN", "This mark was used before, and its answer is not kept.", "Look at the present state. Use a new mark if it has to be done again.")
)

func (k *Kernel) kept(ctx context.Context, owner string, e *entry, w *Wish, run func() (any, error)) (any, error) {
	mark, input := sha256.Sum256([]byte(w.Idem)), sha256.Sum256(append([]byte(w.Action+"\x00"+w.Confirm.Object+"\x00"), w.Input...))
	// Two that arrive together: the second waits for the first.
	unlock := k.single.lock(owner + "\x00" + w.Idem)
	defer unlock()
	// What has begun is also noted if the program hangs up.
	bctx := context.WithoutCancel(ctx)
	var action, answer, failed, at string
	var was []byte
	var done bool
	err := k.Volatile.Read().QueryRowContext(ctx, `SELECT action, input, done, answer, fault, at FROM marks WHERE owner = ? AND mark = ?`, owner, mark[:]).Scan(&action, &was, &done, &answer, &failed, &at)
	switch {
	case err == nil && time.Since(ParseTime(at)) < markLife:
		switch {
		case [32]byte(was) != input:
			return nil, errMark
		case failed != "":
			f := new(fault.Fault)
			if err := json.Unmarshal([]byte(failed), f); err != nil {
				return nil, err
			}
			return nil, f
		case !done || answer == "":
			return nil, errMarkOut
		}
		return json.RawMessage(answer), nil
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		return nil, err
	}
	if _, err := k.Volatile.Exec(bctx, `INSERT OR REPLACE INTO marks (owner,mark,action,input,at) VALUES (?,?,?,?,?)`, owner, mark[:], e.Name, input[:], Now()); err != nil {
		return nil, err
	}
	res, err := run()
	if err != nil {
		f := fault.From(err)
		b, _ := json.Marshal(f)
		_, serr := k.Volatile.Exec(bctx, `UPDATE marks SET done = 1, fault = ? WHERE owner = ? AND mark = ?`, string(b), owner, mark[:])
		return nil, errors.Join(err, serr)
	}
	// An answer with a secret is not written down.
	if !e.Secret {
		if b, merr := json.Marshal(res); merr == nil && len(b) <= longestAnswer {
			answer = string(b)
		}
	}
	if _, serr := k.Volatile.Exec(bctx, `UPDATE marks SET done = 1, answer = ? WHERE owner = ? AND mark = ?`, answer, owner, mark[:]); serr != nil {
		k.Log.Warn("the answer to a mark could not be kept", "action", e.Name, "err", serr)
	}
	return res, nil
}

func (k *Kernel) cleanMarks(ctx context.Context) error {
	_, err := k.Volatile.Exec(ctx, `DELETE FROM marks WHERE at < ?`, FormatTime(time.Now().Add(-markLife)))
	return err
}
