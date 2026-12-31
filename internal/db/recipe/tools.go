package recipe

import (
	"bytes"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
)

// Command is a program with everything it gets. Argv is seen by every account
// of the server in the list of programs, so no password is in it. Env can be
// read only by the same account and by root; Stdin by nobody.
type Command struct {
	Argv  []string
	Env   []string
	Stdin string // comes before anything else that is sent to it
}

// Access opens a database. It comes from Core for one operation.
type Access struct {
	User     string `json:"user"`
	Password string `json:"password,omitempty"`
}

func (a Access) check() error {
	if err := Account(a.User); err != nil {
		return err
	}
	return Password(a.Password)
}

func unsupported(what string) error {
	return fault.New(422, "DBS-KIND", what, "Choose another way.")
}

// secret hands over the password in the way that the tools of a kind read it.
func (a Access) secret(kind string, c *Command) {
	switch {
	case a.Password == "":
	case kind == Postgres:
		c.Env = append(c.Env, "PGPASSWORD="+a.Password)
	case kind == MySQL || kind == MariaDB:
		c.Env = append(c.Env, "MYSQL_PWD="+a.Password)
	case kind == Valkey:
		c.Env = append(c.Env, "VALKEYCLI_AUTH="+a.Password, "REDISCLI_AUTH="+a.Password)
	case kind == Redis:
		c.Env = append(c.Env, "REDISCLI_AUTH="+a.Password)
	}
}

func client(kind string) (shell, dump string) {
	if kind == MariaDB {
		return "mariadb", "mariadb-dump"
	}
	return "mysql", "mysqldump"
}

// Dump writes a copy of one database to its output. at are arguments that say
// where the server is, such as a socket; they are fixed by the caller.
func Dump(kind, database string, a Access, structure bool, at ...string) (c Command, err error) {
	if err := a.check(); err != nil {
		return c, err
	}
	if kind != Valkey && kind != Redis {
		if err := Database("database", database); err != nil {
			return c, err
		}
	} else if database != "" || structure {
		return c, fault.Invalid("database", "Here the whole content is copied at once.")
	}
	switch kind {
	case Postgres:
		c.Argv = append([]string{"pg_dump"}, at...)
		// Not compressed: the vault does that, and finds equal parts only so.
		c.Argv = append(c.Argv, "--format=custom", "--compress=0", "--no-password", "--lock-wait-timeout=60000", "--username="+a.User)
		if structure {
			c.Argv = append(c.Argv, "--schema-only")
		}
		c.Argv = append(c.Argv, "--dbname="+database)
	case MySQL, MariaDB:
		_, tool := client(kind)
		c.Argv = append([]string{tool}, at...)
		c.Argv = append(c.Argv, "--user="+a.User, "--single-transaction", "--quick", "--routines", "--triggers", "--events", "--hex-blob", "--no-tablespaces", "--default-character-set=utf8mb4")
		if kind == MySQL {
			c.Argv = append(c.Argv, "--set-gtid-purged=OFF")
		}
		if structure {
			c.Argv = append(c.Argv, "--no-data")
		}
		c.Argv = append(c.Argv, "--", database)
	case Valkey, Redis:
		c.Argv = append([]string{kind + "-cli"}, at...)
		c.Argv = append(c.Argv, "--no-auth-warning", "--user", a.User, "--rdb", "-")
	case MongoDB:
		if structure {
			return c, unsupported("MongoDB has no structure that could be copied without its content.")
		}
		c.Argv = append([]string{"mongodump"}, at...)
		c.Argv = append(c.Argv, "--quiet", "--username="+a.User, "--authenticationDatabase=admin", "--db="+database, "--archive")
		c.Stdin = a.Password + "\n"
	default:
		return c, unsupported("NOVA cannot copy this kind of database.")
	}
	a.secret(kind, &c)
	return c, nil
}

// Load reads a copy of the database from into the empty database to.
func Load(kind, from, to string, a Access, structure bool, at ...string) (c Command, err error) {
	if err := a.check(); err != nil {
		return c, err
	}
	if err := NewDatabase("to", to); err != nil {
		return c, err
	}
	if structure && kind != Postgres {
		return c, unsupported("From a copy of this kind the structure cannot be taken alone.")
	}
	switch kind {
	case Postgres:
		c.Argv = append([]string{"pg_restore"}, at...)
		c.Argv = append(c.Argv, "--format=custom", "--exit-on-error", "--no-password", "--username="+a.User)
		if structure {
			c.Argv = append(c.Argv, "--schema-only")
		}
		c.Argv = append(c.Argv, "--dbname="+to)
	case MySQL, MariaDB:
		tool, _ := client(kind)
		c.Argv = append([]string{tool}, at...)
		// binary-mode switches off the client's own commands. Without it, a
		// line of the copy could start a program ("\!").
		c.Argv = append(c.Argv, "--user="+a.User, "--batch", "--binary-mode", "--default-character-set=utf8mb4", "--database="+to)
	case MongoDB:
		if err := Database("from", from); err != nil {
			return c, err
		}
		c.Argv = append([]string{"mongorestore"}, at...)
		c.Argv = append(c.Argv, "--quiet", "--username="+a.User, "--authenticationDatabase=admin", "--stopOnError", "--nsInclude="+from+".*", "--nsFrom="+from+".*", "--nsTo="+to+".*", "--archive")
		c.Stdin = a.Password + "\n"
	case Valkey, Redis:
		return c, unsupported("This database has no second place beside its content, so a copy cannot be read into it while it runs.")
	default:
		return c, unsupported("NOVA cannot read copies of this kind of database.")
	}
	a.secret(kind, &c)
	return c, nil
}

// Script runs statements of this package and prints plain rows.
func Script(kind, text string, a Access, at ...string) (c Command, err error) {
	if err := a.check(); err != nil {
		return c, err
	}
	switch kind {
	case Postgres:
		c.Argv = append([]string{"psql"}, at...)
		c.Argv = append(c.Argv, "--no-psqlrc", "--quiet", "--tuples-only", "--no-align", "--no-password", "--set=ON_ERROR_STOP=1", "--username="+a.User, "--dbname=postgres", "--file=-")
	case MySQL, MariaDB:
		tool, _ := client(kind)
		c.Argv = append([]string{tool}, at...)
		c.Argv = append(c.Argv, "--user="+a.User, "--batch", "--skip-column-names", "--binary-mode", "--default-character-set=utf8mb4")
	case MongoDB:
		c.Argv = append([]string{"mongosh"}, at...)
		c.Argv = append(c.Argv, "--quiet", "--norc", "--nodb", "--file", "/dev/stdin")
		text = "db = connect('mongodb://127.0.0.1:27017/admin'); db.auth(" + js(a.User) + ", " + js(a.Password) + ");\n" + text
	default:
		return c, unsupported("This kind of database has no statements.")
	}
	c.Stdin = text
	a.secret(kind, &c)
	return c, nil
}

// Words is what a program said about its failure. The client of MariaDB repeats
// the failed statement between two lines before that; it is left out, as it can
// hold what people have stored.
func Words(said string) string {
	const line = "--------------\n"
	if i := strings.LastIndex(said, line); i >= 0 {
		said = said[i+len(line):]
	}
	return strings.TrimSpace(said)
}

// Tail is how much of the end of a copy Complete wants to see.
const Tail = 256

// Complete tells whether a copy is whole, as far as its end shows it. The
// text of MySQL could be cut anywhere and still be read without a complaint;
// the other forms notice it themselves.
func Complete(kind string, tail []byte) bool {
	if kind != MySQL && kind != MariaDB {
		return true
	}
	return bytes.Contains(tail, []byte("\n-- Dump completed"))
}
