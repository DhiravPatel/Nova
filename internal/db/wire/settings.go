package wire

import (
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/db"
)

// Core takes statements apart before it hands them over (internal/db/judge).
// That is only safe if the database cuts them into words in the same way, and
// that depends on settings of the session. So each session forces them, reads
// them back, and is refused if they do not hold. If a statement changes one of
// them later, it is set right again before anything else runs, and the person
// is told.

func unsafe(what string) error {
	return &db.Failure{Class: db.FailOther, Message: "the session does not keep a setting that NOVA needs to check statements: " + what}
}

func changedSetting(what string) error {
	return &db.Failure{Class: db.FailOther, Message: "NOVA needs this setting to check statements, so it was set back: " + what}
}

// PostgreSQL reports both of these by itself at every change, so looking at
// them costs nothing. backslash_quote only decides whether \' is refused.
func (e *postgres) kept() string {
	if v := e.c.ParameterStatus("standard_conforming_strings"); v != "on" {
		return "standard_conforming_strings"
	}
	if v := e.c.ParameterStatus("client_encoding"); v != "UTF8" {
		return "client_encoding"
	}
	return ""
}

func (e *postgres) force() error {
	r, err := e.c.Exec(background, "SET standard_conforming_strings = on; SET backslash_quote = safe_encoding; SET client_encoding = 'UTF8'; "+
		"SELECT current_setting('standard_conforming_strings'), current_setting('backslash_quote'), current_setting('client_encoding')").ReadAll()
	if err != nil {
		return err
	}
	if row := r[len(r)-1].Rows; len(row) != 1 || len(row[0]) != 3 || string(row[0][0]) != "on" || string(row[0][1]) != "safe_encoding" || string(row[0][2]) != "UTF8" {
		return unsafe("standard_conforming_strings, backslash_quote or client_encoding")
	}
	if what := e.kept(); what != "" {
		return unsafe(what)
	}
	return nil
}

// Modes of MySQL and MariaDB that change what a quote, a backslash, || or a
// word before a bracket means, and the collections that contain them.
var otherWords = map[string]bool{"NO_BACKSLASH_ESCAPES": true, "ANSI_QUOTES": true, "PIPES_AS_CONCAT": true, "IGNORE_SPACE": true,
	"ANSI": true, "ORACLE": true, "MSSQL": true, "DB2": true, "MAXDB": true, "POSTGRESQL": true}

var modeWord = regexp.MustCompile(`^[A-Z0-9_]+$`)

// modes splits sql_mode into what stays and what has to go.
func modes(s string) (stay, away []string) {
	for m := range strings.SplitSeq(strings.ToUpper(s), ",") {
		switch {
		case m == "":
		case otherWords[m] || !modeWord.MatchString(m):
			away = append(away, m)
		default:
			stay = append(stay, m)
		}
	}
	return stay, away
}

const mySettings = "SELECT @@session.sql_mode, @@session.character_set_client, @@session.character_set_connection, COALESCE(@@session.character_set_results, '')"

// lookAt returns the modes that may stay and what is wrong.
func (e *mysql) lookAt() (stay []string, wrong string, err error) {
	r, err := e.row(mySettings)
	if err != nil {
		return nil, "", err
	}
	stay, bad := modes(r[0])
	if len(bad) > 0 {
		return stay, "sql_mode with " + strings.Join(bad, ", "), nil
	}
	for _, c := range r[1:] {
		if c != "utf8mb4" {
			return stay, "the character set " + c, nil
		}
	}
	return stay, "", nil
}

func (e *mysql) set(stay []string) error {
	if err := e.exec("SET SESSION sql_mode = '" + strings.Join(stay, ",") + "'"); err != nil {
		return err
	}
	return e.exec("SET NAMES utf8mb4")
}

func strict(l []string) bool {
	return slices.Contains(l, "STRICT_TRANS_TABLES") || slices.Contains(l, "STRICT_ALL_TABLES")
}

// force keeps the other modes of the server and makes sure that a value that
// does not fit is refused instead of changed.
func (e *mysql) force() error {
	stay, _, err := e.lookAt()
	if err != nil {
		return err
	}
	if !strict(stay) {
		stay = append(stay, "STRICT_TRANS_TABLES")
	}
	if err := e.set(stay); err != nil {
		return err
	}
	now, wrong, err := e.lookAt()
	if err == nil && wrong == "" && !strict(now) {
		wrong = "sql_mode without a strict mode"
	}
	if err == nil && wrong != "" {
		err = unsafe(wrong)
	}
	return err
}

// keep is asked after statements that can change settings.
func (e *mysql) keep() error {
	stay, wrong, err := e.lookAt()
	if err != nil || wrong == "" {
		return err
	}
	if err := e.set(stay); err != nil {
		return err
	}
	if _, still, err := e.lookAt(); err != nil || still != "" {
		e.drop() // nothing more may run here
		return unsafe(wrong)
	}
	return changedSetting(wrong)
}
