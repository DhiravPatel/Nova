package recipe

import (
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
)

// Every value that reaches a command or a statement went through one of these.
// None accepts a sign that means something to a shell, to SQL, to a connection
// string or to an option, and none may begin with "-".
var (
	instance = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,38}[a-z0-9])?$`)
	fresh    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)
	present  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,62}$`)
	account  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,30}$`)
	admitted = regexp.MustCompile(`^nova_[a-z0-9_]{1,26}$`)
	made     = regexp.MustCompile(`^[A-Za-z0-9_-]{20,128}$`)
	verifier = regexp.MustCompile(`^SCRAM-SHA-256\$[1-9][0-9]{3,6}:[A-Za-z0-9+/]{8,88}={0,2}\$[A-Za-z0-9+/]{43}=:[A-Za-z0-9+/]{43}=$`)
	project  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
)

// Names that belong to the databases themselves.
var takenAccounts = []string{"postgres", "root", "mysql", "mariadb", "default", "admin", "public", "healthcheck", prober, "nova_root", "none", "user", "current_user", "session_user"}
var takenDatabases = []string{"postgres", "template0", "template1", "mysql", "sys", "information_schema", "performance_schema", "admin", "local", "config"}

func check(ok bool, field, message string) error {
	if ok {
		return nil
	}
	return fault.Invalid(field, message)
}

// Name of an installed database, which becomes a part of names in the engine.
func Name(s string) error {
	return check(instance.MatchString(s), "name", "Use up to 40 small letters, digits and hyphens.")
}

// NewDatabase is the name of a database that NOVA creates.
func NewDatabase(field, s string) error {
	return check(fresh.MatchString(s) && !slices.Contains(takenDatabases, s) && !strings.HasPrefix(s, "pg_"), field, "Use small letters, digits and underscores, and begin with a letter.")
}

// Database is one that exists already and may have been named by others.
func Database(field, s string) error {
	return check(present.MatchString(s), field, "NOVA cannot copy a database with this name. It takes letters, digits, underscores and hyphens.")
}

// NewAccount is the name of an account for an application.
func NewAccount(s string) error {
	return check(account.MatchString(s) && !slices.Contains(takenAccounts, s) && !strings.HasPrefix(s, "pg_"), "user", "Use small letters, digits and underscores, and begin with a letter.")
}

// Admitted is the only kind of account that is created or reset in a database
// that belongs to others.
func Admitted(s string) error {
	return check(admitted.MatchString(s) && !slices.Contains(takenAccounts, s), "account", "NOVA only creates accounts whose names begin with nova_.")
}

// Account exists already.
func Account(s string) error {
	return check(present.MatchString(s), "user", "NOVA cannot use an account with this name here.")
}

// NewPassword was made by NOVA. Its signs need no quoting anywhere.
func NewPassword(field, s string) error {
	return check(made.MatchString(s), field, "A new password has 20 to 128 letters, digits, underscores and hyphens.")
}

// Password was chosen by others. It never becomes a part of a statement or of
// an argument.
func Password(s string) error {
	return check(len(s) <= 1024 && !strings.ContainsAny(s, "\x00\r\n"), "password", "This password cannot be used.")
}

// ScramVerifier is a password of PostgreSQL that cannot be read back.
func ScramVerifier(s string) error {
	return check(verifier.MatchString(s), "verifier", "This is not a SCRAM-SHA-256 verifier.")
}

func Project(s string) error {
	return check(s == "" || project.MatchString(s), "project", "This is not the name of a project.")
}

// Port may be opened by programs without rights.
func Port(n int) error {
	return check(n >= 1024 && n <= 65535, "port", "Choose a port from 1024 to 65535.")
}
