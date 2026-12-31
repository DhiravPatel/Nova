package lite

import (
	"context"
	"errors"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	sqlite3 "modernc.org/sqlite/lib"

	"github.com/nova-desktop/nova/internal/db"
)

const (
	hintWriting = "The application is writing right now."
	hintLog     = "An interrupted change lies beside the file. Start the application once, or open the file for writing, so that it is settled."
	hintBeside  = "The files beside this one that hold its latest changes cannot be opened by this account."
)

func fail(class, message string) *db.Failure { return &db.Failure{Class: class, Message: message} }

// failed turns every error into a failure. sql is the statement of the
// person, or empty.
func failed(ctx context.Context, err error, sql string) error {
	if err == nil {
		return nil
	}
	if f := db.Failed(err); f != nil {
		return f
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded), ctx.Err() == context.DeadlineExceeded:
		return fail(db.FailTimeout, "time limit")
	case errors.Is(err, context.Canceled), ctx.Err() != nil:
		return fail(db.FailStopped, "stopped")
	case errors.Is(err, fs.ErrNotExist):
		return fail(db.FailDatabase, "this file does not exist")
	case errors.Is(err, fs.ErrPermission):
		return fail(db.FailDenied, "this account may not open the file")
	}
	var s *failure
	if !errors.As(err, &s) {
		return fail(db.FailOther, err.Error())
	}
	if strings.HasPrefix(s.message, "not authorized") { // functions have the code of a wrong statement
		s.code = sqlite3.SQLITE_AUTH
	}
	f := &db.Failure{Class: class(s), Code: strconv.Itoa(int(s.code)), Message: short(s.message)}
	if s.at >= 0 && s.at <= len(sql) && sql != "" {
		f.Position = utf8.RuneCountInString(sql[:s.at]) + 1
	}
	switch s.code & 0xff {
	case sqlite3.SQLITE_CONSTRAINT:
		place(f)
	case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED:
		f.Hint = hintWriting
	case sqlite3.SQLITE_AUTH:
		f.Message = "NOVA does not run this statement in a file, because it could reach other files or damage this one"
		if f.Class == db.FailReadOnly {
			f.Message = "this statement is not possible where only reading is allowed"
		}
	case sqlite3.SQLITE_READONLY:
		if s.code == sqlite3.SQLITE_READONLY_ROLLBACK || s.code == sqlite3.SQLITE_READONLY_RECOVERY {
			f.Hint = hintLog
		}
	case sqlite3.SQLITE_CANTOPEN:
		f.Hint = hintBeside
	}
	return f
}

func class(f *failure) string {
	switch f.code {
	case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY, sqlite3.SQLITE_CONSTRAINT_ROWID:
		return db.FailUnique
	case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
		return db.FailReference
	case sqlite3.SQLITE_CONSTRAINT_NOTNULL:
		return db.FailEmpty
	case sqlite3.SQLITE_CONSTRAINT_CHECK:
		return db.FailCheck
	case sqlite3.SQLITE_CONSTRAINT_DATATYPE:
		return db.FailValue
	case sqlite3.SQLITE_IOERR_SHORT_READ, sqlite3.SQLITE_IOERR_CORRUPTFS:
		return db.FailDamaged
	case sqlite3.SQLITE_READONLY_DBMOVED:
		return db.FailConnection
	}
	switch f.code & 0xff {
	case sqlite3.SQLITE_CORRUPT, sqlite3.SQLITE_NOTADB:
		return db.FailDamaged
	case sqlite3.SQLITE_BUSY, sqlite3.SQLITE_LOCKED:
		return db.FailLock
	case sqlite3.SQLITE_READONLY:
		return db.FailReadOnly
	case sqlite3.SQLITE_FULL:
		return db.FailSpace
	case sqlite3.SQLITE_INTERRUPT:
		return db.FailStopped
	case sqlite3.SQLITE_MISMATCH, sqlite3.SQLITE_RANGE, sqlite3.SQLITE_TOOBIG:
		return db.FailValue
	case sqlite3.SQLITE_PERM, sqlite3.SQLITE_CANTOPEN:
		return db.FailDenied
	case sqlite3.SQLITE_AUTH:
		if f.refused != "" {
			return f.refused
		}
		return db.FailDenied
	case sqlite3.SQLITE_ERROR:
		m := f.message
		switch {
		case strings.HasPrefix(m, "no such table"), strings.HasPrefix(m, "no such view"):
			return db.FailTable
		case strings.HasPrefix(m, "no such column"), strings.Contains(m, "has no column named"):
			return db.FailColumn
		case strings.HasSuffix(m, "syntax error"), strings.HasPrefix(m, "unrecognized token"), m == "incomplete input":
			return db.FailSyntax
		}
	}
	return db.FailOther
}

var constraint = regexp.MustCompile(`^(UNIQUE|NOT NULL|CHECK) constraint failed: (.+)$`)

// place reads out of the message which columns or which rule are meant.
func place(f *db.Failure) {
	x := constraint.FindStringSubmatch(f.Message)
	switch {
	case x == nil:
	case x[1] == "CHECK":
		f.Constraint = x[2]
	case strings.HasPrefix(x[2], "index '"):
		f.Constraint = strings.TrimSuffix(strings.TrimPrefix(x[2], "index '"), "'")
	default:
		// "t.a, t.b"; several columns are named in the message only
		t, c, ok := strings.Cut(x[2], ".")
		if ok {
			f.Table = t
			if !strings.Contains(c, ", ") {
				f.Column = c
			}
		}
	}
}

func short(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "?"))
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "…"
	}
	return s
}
