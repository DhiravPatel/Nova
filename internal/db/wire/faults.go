package wire

import (
	"context"
	"crypto/tls"
	"database/sql/driver"
	"errors"
	"io"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"unicode/utf8"

	my "github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/ssh"

	"github.com/nova-desktop/nova/internal/db"
)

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

func isTimeout(err error) bool {
	var n net.Error
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) || errors.As(err, &n) && n.Timeout()
}

// reach explains why a server could not be reached, or returns nil.
func reach(err error) *db.Failure {
	var dns *net.DNSError
	var ch *ssh.OpenChannelError
	switch {
	case errors.Is(err, errForbidden):
		return &db.Failure{Class: db.FailForbidden, Message: errForbidden.Error()}
	case errors.As(err, &dns):
		m := "this name is not known"
		if !dns.IsNotFound {
			m = "the name could not be looked up"
		}
		return &db.Failure{Class: db.FailName, Message: m}
	case errors.As(err, &ch):
		m := strings.ToLower(ch.Message)
		switch {
		case ch.Reason == ssh.Prohibited:
			return &db.Failure{Class: db.FailVia, Message: "the machine in between does not pass connections on", Detail: short(ch.Message)}
		case strings.Contains(m, "name") || strings.Contains(m, "resol") || strings.Contains(m, "no such host"):
			return &db.Failure{Class: db.FailName, Message: "the machine in between does not know this name", Detail: short(ch.Message)}
		}
		return &db.Failure{Class: db.FailPort, Message: "the machine in between does not reach this port", Detail: short(ch.Message)}
	case errors.Is(err, syscall.ECONNREFUSED):
		return &db.Failure{Class: db.FailPort, Message: "nothing answers at this port"}
	case errors.Is(err, syscall.EHOSTUNREACH), errors.Is(err, syscall.ENETUNREACH):
		return &db.Failure{Class: db.FailPort, Message: "there is no way to this address"}
	}
	if op := new(net.OpError); errors.As(err, &op) && op.Op == "dial" {
		if isTimeout(err) {
			return &db.Failure{Class: db.FailPort, Message: "the port does not answer"}
		}
		return &db.Failure{Class: db.FailPort, Message: "the port cannot be reached: " + short(op.Err.Error())}
	}
	return nil
}

// connecting explains an error while a session is opened. The libraries put
// addresses and names of accounts into their errors, so only the innermost
// words are handed on.
func (w *way) connecting(ctx context.Context, err error) error {
	if f := db.Failed(err); f != nil {
		return f
	}
	if _, _, bad := w.cert.state(); bad != nil {
		return &db.Failure{Class: db.FailTLS, Message: short(bad.Error())}
	}
	if f := server(err, ""); f != nil {
		return f
	}
	if f := reach(err); f != nil {
		return f
	}
	var alert tls.AlertError
	var record tls.RecordHeaderError
	switch {
	case errors.Is(err, my.ErrNoTLS), strings.Contains(err.Error(), "server refused TLS connection"):
		return &db.Failure{Class: db.FailNoTLS, Message: "the database offers no encryption"}
	case errors.As(err, &alert), errors.As(err, &record), strings.Contains(err.Error(), "tls: "):
		return &db.Failure{Class: db.FailTLS, Message: "no common way of encryption was found"}
	case errors.Is(err, my.ErrOldPassword), errors.Is(err, my.ErrNativePassword), errors.Is(err, my.ErrCleartextPassword), errors.Is(err, my.ErrUnknownPlugin):
		return &db.Failure{Class: db.FailPassword, Message: "the database wants a kind of sign-in that NOVA does not use"}
	case strings.Contains(err.Error(), "SASL") || strings.Contains(err.Error(), "SCRAM"):
		return &db.Failure{Class: db.FailPassword, Message: "the server could not prove that it knows the password"}
	case ctx.Err() != nil, isTimeout(err):
		return &db.Failure{Class: db.FailTimeout, Message: "the database did not answer in time"}
	}
	return &db.Failure{Class: db.FailConnection, Message: "the other side ended the connection or is not a database of this kind"}
}

// server turns what a database said into a failure, or returns nil.
func server(err error, sql string) *db.Failure {
	var p *pgconn.PgError
	if errors.As(err, &p) {
		return fromPostgres(p)
	}
	var m *my.MySQLError
	if errors.As(err, &m) {
		return fromMySQL(m, sql)
	}
	return nil
}

func lost(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, driver.ErrBadConn) ||
		errors.Is(err, my.ErrInvalidConn) || errors.Is(err, pgconn.ErrConnClosed) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) || isTimeout(err)
}

func gone() *db.Failure {
	return &db.Failure{Class: db.FailConnection, Message: "the connection to the database ended"}
}

// running explains an error of a statement. ctx tells whether it was stopped.
func running(ctx context.Context, err error, sql string) error {
	if err == nil {
		return nil
	}
	if f := db.Failed(err); f != nil {
		return f
	}
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil { // the database noticed it first
		return &db.Failure{Class: db.FailTimeout, Message: "time limit"}
	}
	f := server(err, sql)
	// A statement that failed by itself at the last moment keeps its reason.
	if ctx.Err() != nil && (f == nil || f.Class == db.FailStopped || f.Class == db.FailTimeout) {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return &db.Failure{Class: db.FailTimeout, Message: "time limit"}
		}
		return &db.Failure{Class: db.FailStopped, Message: "stopped"}
	}
	if f != nil {
		return f
	}
	if lost(err) {
		return gone()
	}
	return &db.Failure{Class: db.FailOther, Message: short(err.Error())}
}

// Classes by the full SQLSTATE, then by its first two characters.
var states = map[string]string{
	"42601": db.FailSyntax, "42703": db.FailColumn, "42P01": db.FailTable, "3F000": db.FailTable,
	"23505": db.FailUnique, "23503": db.FailReference, "23001": db.FailReference, "23502": db.FailEmpty, "23514": db.FailCheck, "23P01": db.FailUnique,
	"42501": db.FailDenied, "25006": db.FailReadOnly, "57014": db.FailStopped, "55P03": db.FailLock, "40P01": db.FailDeadlock, "40001": db.FailLock,
	"28P01": db.FailPassword, "3D000": db.FailDatabase, "53300": db.FailMany, "53400": db.FailMany,
	"57P01": db.FailConnection, "57P02": db.FailConnection, "57P03": db.FailConnection, "57P05": db.FailConnection, "25P03": db.FailConnection, "25P04": db.FailConnection,
	"53100": db.FailSpace, "XX001": db.FailDamaged, "XX002": db.FailDamaged, "42804": db.FailValue, "42846": db.FailValue, "42P18": db.FailValue, "42883": db.FailOther,
	"55000": db.FailOther,
}

var families = map[string]string{"22": db.FailValue, "08": db.FailConnection, "42": db.FailSyntax}

func fromPostgres(p *pgconn.PgError) *db.Failure {
	f := &db.Failure{Class: db.FailOther, Code: p.Code, Message: p.Message, Detail: p.Detail, Hint: p.Hint, Position: int(p.Position),
		Schema: p.SchemaName, Table: p.TableName, Column: p.ColumnName, Constraint: p.ConstraintName}
	if c, ok := states[p.Code]; ok {
		f.Class = c
	} else if c, ok := families[p.Code[:min(2, len(p.Code))]]; ok {
		f.Class = c
	}
	switch {
	// One number for "no rule lets you in" and "this role may not sign in".
	// The words are translated, the place in the program is not.
	case p.Code == "28000" && p.Routine == "ClientAuthentication":
		f.Class = db.FailAddress
	case p.Code == "28000":
		f.Class = db.FailDenied
	}
	if f.Detail == "" && f.Position == 0 {
		f.Detail = p.Where
	}
	return f
}

var numbers = map[uint16]string{
	1064: db.FailSyntax, 1149: db.FailSyntax, 1065: db.FailSyntax,
	1054: db.FailColumn, 1146: db.FailTable, 1051: db.FailTable, 1109: db.FailTable,
	1062: db.FailUnique, 1586: db.FailUnique, 1022: db.FailUnique, 1169: db.FailUnique,
	1216: db.FailReference, 1217: db.FailReference, 1451: db.FailReference, 1452: db.FailReference,
	1048: db.FailEmpty, 1364: db.FailEmpty, 1263: db.FailEmpty, 3819: db.FailCheck, 4025: db.FailCheck,
	1264: db.FailValue, 1265: db.FailValue, 1366: db.FailValue, 1406: db.FailValue, 1292: db.FailValue, 1367: db.FailValue, 1411: db.FailValue, 1441: db.FailValue, 1690: db.FailValue, 3140: db.FailValue, 3141: db.FailValue,
	1044: db.FailDenied, 1142: db.FailDenied, 1143: db.FailDenied, 1227: db.FailDenied, 1370: db.FailDenied, 1410: db.FailDenied, 1396: db.FailDenied, 1290: db.FailDenied,
	1792: db.FailReadOnly, 1836: db.FailReadOnly, 3024: db.FailTimeout, 1969: db.FailTimeout, 1317: db.FailStopped, 1205: db.FailLock, 3572: db.FailLock, 1213: db.FailDeadlock,
	1045: db.FailPassword, 1698: db.FailPassword, 1862: db.FailPassword, 1820: db.FailPassword, 3118: db.FailDenied, 4151: db.FailDenied, 1130: db.FailAddress, 1129: db.FailAddress, 3159: db.FailNoTLS,
	1049: db.FailDatabase, 1046: db.FailDatabase, 1040: db.FailMany, 1203: db.FailMany, 1226: db.FailMany, 1053: db.FailConnection, 1927: db.FailConnection, 4031: db.FailConnection,
	1021: db.FailSpace, 1114: db.FailSpace, 3170: db.FailSpace, 1034: db.FailDamaged, 1035: db.FailDamaged, 1194: db.FailDamaged, 1195: db.FailDamaged,
}

var (
	quoted    = regexp.MustCompile(`'([^']*)'`)
	near      = regexp.MustCompile(`(?s)near '(.*)' at line (\d+)$`)
	checked   = regexp.MustCompile("^CONSTRAINT `([^`]+)` failed for `([^`]+)`\\.`([^`]+)`")
	reference = regexp.MustCompile("\\(`([^`]+)`\\.`([^`]+)`, CONSTRAINT `([^`]+)` FOREIGN KEY \\(`([^`]+)`")
)

func fromMySQL(m *my.MySQLError, sql string) *db.Failure {
	f := &db.Failure{Class: numbers[m.Number], Code: strconv.Itoa(int(m.Number)), Message: m.Message}
	if f.Class == "" {
		f.Class = db.FailOther
	}
	// MySQL has the details only in its words.
	names := quoted.FindAllStringSubmatch(m.Message, -1)
	first := func() string {
		if len(names) == 0 {
			return ""
		}
		return names[0][1]
	}
	switch m.Number {
	case 1064:
		f.Position = position(m.Message, sql)
	case 1054:
		_, f.Column = cut(first())
		if i := strings.Index(sql, f.Column); f.Column != "" && i >= 0 && strings.Count(sql, f.Column) == 1 {
			f.Position = utf8.RuneCountInString(sql[:i]) + 1
		}
	case 1048, 1364, 1264, 1265, 1406:
		f.Column = first()
	case 1366, 1292:
		if i := strings.Index(m.Message, "for column "); i >= 0 {
			f.Column = strings.Trim(strings.Fields(m.Message[i+11:] + " ?")[0], "'`")
			if j := strings.LastIndex(f.Column, "`"); j >= 0 { // MariaDB names all three
				f.Column = f.Column[j+1:]
			}
		}
	case 1146, 1051:
		f.Schema, f.Table = cut(first())
	case 1062:
		if len(names) > 0 {
			f.Table, f.Constraint = cut(names[len(names)-1][1])
		}
	case 4025: // MariaDB: CONSTRAINT `positive` failed for `shop`.`child`
		if x := checked.FindStringSubmatch(m.Message); x != nil {
			f.Constraint, f.Schema, f.Table = x[1], x[2], x[3]
		}
	case 3819:
		f.Constraint = first()
	case 1451, 1452:
		if x := reference.FindStringSubmatch(m.Message); x != nil {
			f.Schema, f.Table, f.Constraint, f.Column = x[1], x[2], x[3], x[4]
		}
	}
	return f
}

func cut(name string) (before, last string) {
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		return name[:i], name[i+1:]
	}
	return "", name
}

// position finds the place that a message means: the rest of the statement
// from the wrong word on, and the line of it.
func position(message, sql string) int {
	x := near.FindStringSubmatch(message)
	if x == nil || sql == "" {
		return 0
	}
	line, _ := strconv.Atoi(x[2])
	from := 0
	for range line - 1 {
		i := strings.IndexByte(sql[from:], '\n')
		if i < 0 {
			return 0
		}
		from += i + 1
	}
	if x[1] == "" {
		return utf8.RuneCountInString(sql) + 1
	}
	i := strings.LastIndex(sql, x[1]) // the message has the rest, so the last place counts
	if len(x[1]) >= 80 {              // or only its beginning
		if i = strings.Index(sql[from:], x[1]); i >= 0 {
			i += from
		}
	}
	if i < from {
		return 0
	}
	return utf8.RuneCountInString(sql[:i]) + 1
}
