package recipe

import (
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
)

// Rights of an account that is admitted.
const (
	Read  = "read"
	Write = "write"
	Admin = "admin"
)

// prober is the account of the health check in Valkey and Redis.
const prober = "nova_health"

// The names below were checked by names.go and hold none of the signs that are
// quoted here; the quotes are the second lock.
func ident(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func tick(s string) string  { return "`" + strings.ReplaceAll(s, "`", "``") + "`" }
func literal(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, `\`, ``), "'", "''") + "'"
}
func js(s string) string { b, _ := json.Marshal(s); return string(b) }

// pattern is a name in GRANT, where _ and % would stand for any sign.
func pattern(s string) string { return strings.NewReplacer("_", `\_`, "%", `\%`).Replace(tick(s)) }

// Verifier makes what PostgreSQL stores instead of the password, so that the
// password reaches neither its log nor the text of a statement.
func Verifier(password string) string {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	return verifierOf(password, salt, 4096)
}

func verifierOf(password string, salt []byte, rounds int) string {
	salted, _ := pbkdf2.Key(sha256.New, password, salt, rounds, 32) // the lengths are fixed
	mac := func(text string) []byte { h := hmac.New(sha256.New, salted); h.Write([]byte(text)); return h.Sum(nil) }
	stored := sha256.Sum256(mac("Client Key"))
	b := base64.StdEncoding.EncodeToString
	return "SCRAM-SHA-256$4096:" + b(salt) + "$" + b(stored[:]) + ":" + b(mac("Server Key"))
}

// Application creates a database and the account of an application, which owns
// it and nothing else. hosts are where it may come from (MySQL).
func Application(kind, database, user, password string, hosts ...string) (string, error) {
	for _, err := range []error{NewDatabase("database", database), NewAccount(user), NewPassword("password", password)} {
		if err != nil {
			return "", err
		}
	}
	switch kind {
	case Postgres:
		return "CREATE ROLE " + ident(user) + " LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION PASSWORD " + literal(Verifier(password)) + ";\n" +
			"CREATE DATABASE " + ident(database) + " OWNER " + ident(user) + " TEMPLATE template0 ENCODING 'UTF8';\n" +
			"REVOKE ALL ON DATABASE " + ident(database) + " FROM PUBLIC;\n", nil
	case MySQL, MariaDB:
		s := "CREATE DATABASE " + tick(database) + " CHARACTER SET utf8mb4;\n"
		for _, h := range hosts {
			who := literal(user) + "@" + literal(h)
			s += "CREATE USER " + who + " IDENTIFIED BY " + literal(password) + ";\nGRANT ALL PRIVILEGES ON " + pattern(database) + ".* TO " + who + ";\n"
		}
		return s, nil
	case MongoDB:
		d := js(database)
		return "db.getSiblingDB(" + d + ").createUser({user: " + js(user) + ", pwd: " + js(password) + ", roles: [{role: 'readWrite', db: " + d + "}, {role: 'dbAdmin', db: " + d + "}]});\n", nil
	}
	return "", unsupported("This kind of database has no statements.")
}

// Accounts is the part of the settings of Valkey and Redis that names the
// accounts. Only fingerprints of the passwords are written.
func Accounts(admin, user, password string) (string, error) {
	for _, err := range []error{NewPassword("adminPassword", admin), NewAccount(user), NewPassword("password", password)} {
		if err != nil {
			return "", err
		}
	}
	print := func(s string) string { h := sha256.Sum256([]byte(s)); return "#" + hex.EncodeToString(h[:]) }
	return "user default on " + print(admin) + " ~* &* +@all\n" +
		// Libraries ask for "info" when they connect.
		"user " + user + " on " + print(password) + " ~* &* +@all -@admin -@dangerous +info\n" +
		"user " + prober + " on nopass -@all +ping\n", nil
}

// Exists prints 1 if there is a database of this name.
func Exists(kind, database string) string {
	switch kind {
	case Postgres:
		return "SELECT 1 FROM pg_catalog.pg_database WHERE datname = " + literal(database) + ";\n"
	case MongoDB:
		return "if (db.adminCommand({listDatabases: 1, nameOnly: true}).databases.some(d => d.name.toLowerCase() === " + js(strings.ToLower(database)) + ")) print(1);\n"
	}
	return "SELECT 1 FROM information_schema.schemata WHERE schema_name = " + literal(database) + ";\n"
}

// Create makes an empty database for a copy. It fails if the name is taken.
// like is a present one whose owner and character set are taken over.
func Create(kind, database, like string) (string, error) {
	if err := NewDatabase("to", database); err != nil {
		return "", err
	}
	if like != "" {
		if err := Database("like", like); err != nil {
			return "", err
		}
	}
	switch {
	case kind == Postgres && like == "":
		return "CREATE DATABASE " + ident(database) + " TEMPLATE template0;\n", nil
	case kind == Postgres:
		return "SELECT format('CREATE DATABASE %I TEMPLATE template0 OWNER %I ENCODING %L LC_COLLATE %L LC_CTYPE %L', " + literal(database) +
			", r.rolname, pg_encoding_to_char(d.encoding), d.datcollate, d.datctype) FROM pg_catalog.pg_database d JOIN pg_catalog.pg_roles r ON r.oid = d.datdba WHERE d.datname = " + literal(like) + " \\gexec\n" +
			"REVOKE ALL ON DATABASE " + ident(database) + " FROM PUBLIC;\n", nil
	case kind == MongoDB:
		return "", nil // it comes into being with its first content
	case like == "":
		return "CREATE DATABASE " + tick(database) + " CHARACTER SET utf8mb4;\n", nil
	}
	return "SET @s = (SELECT CONCAT('CREATE DATABASE " + tick(database) + " CHARACTER SET ', default_character_set_name, ' COLLATE ', default_collation_name) FROM information_schema.schemata WHERE schema_name = " + literal(like) + ");\n" +
		"PREPARE s FROM @s;\nEXECUTE s;\n", nil
}

// Users asks who may do what in the database like (MySQL). Alike makes the
// same rights for a copy of it from the answer: an application, and the views
// and procedures in its name, then work there as in the original. In
// PostgreSQL the owner is enough, and Create sets it.
func Users(kind, like string) string {
	if like == "" || kind != MySQL && kind != MariaDB {
		return ""
	}
	return "SET SESSION group_concat_max_len = 65536;\nSELECT GROUP_CONCAT(privilege_type), grantee FROM information_schema.schema_privileges " +
		"WHERE REPLACE(table_schema, CHAR(92), '') = " + literal(like) + " GROUP BY grantee;\n"
}

var right = regexp.MustCompile(`^([A-Z ,]{3,900})\t('[A-Za-z0-9_.@-]{1,80}'@'[A-Za-z0-9_.:%/-]{1,255}')$`)

// Alike leaves out accounts with other signs in their names.
func Alike(database, answer string) string {
	s := ""
	for l := range strings.Lines(answer) {
		if m := right.FindStringSubmatch(strings.TrimSpace(l)); m != nil {
			s += "GRANT " + m[1] + " ON " + pattern(database) + ".* TO " + m[2] + ";\n"
		}
	}
	return s
}

// Drop takes a database away that Create has just made.
func Drop(kind, database string) string {
	switch kind {
	case Postgres:
		return "DROP DATABASE " + ident(database) + " WITH (FORCE);\n"
	case MongoDB:
		return "db.getSiblingDB(" + js(database) + ").dropDatabase();\n"
	}
	return "DROP DATABASE " + tick(database) + ";\n"
}

// AdmitPostgres creates an account of NOVA or gives it new rights and a new
// password. What it could do before is taken away first.
func AdmitPostgres(name, verifier, rights string) (string, error) {
	if err := Admitted(name); err != nil {
		return "", err
	}
	if err := ScramVerifier(verifier); err != nil {
		return "", err
	}
	who, super, more := ident(name), "NOSUPERUSER", ""
	// Databases may have taken the right to connect from everybody, as those of
	// NOVA do.
	connect := "SELECT format('GRANT CONNECT ON DATABASE %I TO " + who + "', datname) FROM pg_catalog.pg_database WHERE datallowconn \\gexec\n"
	switch rights {
	case Read:
		// A lock against mistakes beside the missing rights.
		more = "GRANT pg_read_all_data, pg_monitor TO " + who + ";\nALTER ROLE " + who + " SET default_transaction_read_only = on;\n"
	case Write:
		more = "GRANT pg_read_all_data, pg_write_all_data, pg_monitor TO " + who + ";\n"
	case Admin:
		super = "SUPERUSER"
	default:
		return "", badRights()
	}
	return "BEGIN;\nDO $nova$ BEGIN IF NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname = " + literal(name) + ") THEN CREATE ROLE " + who + "; END IF; END $nova$;\n" +
		"ALTER ROLE " + who + " WITH LOGIN " + super + " NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD " + literal(verifier) + ";\n" +
		"ALTER ROLE " + who + " RESET ALL;\n" +
		"SELECT format('REVOKE %I FROM " + who + "', rolname) FROM pg_catalog.pg_roles WHERE rolname IN ('pg_read_all_data', 'pg_write_all_data', 'pg_monitor') \\gexec\n" + more + connect + "COMMIT;\n", nil
}

func badRights() error { return fault.Invalid("rights", "Choose read, write or admin.") }

// Databases lists the ones that belong to people (MySQL).
const Databases = "SELECT schema_name FROM information_schema.schemata WHERE schema_name NOT IN ('mysql', 'sys', 'information_schema', 'performance_schema');\n"

// AdmitMySQL does the same for MySQL and MariaDB. Reading and writing are
// granted for each present database and not for all: whoever may write into
// the database "mysql" can make itself an administrator.
func AdmitMySQL(name, password, rights string, databases []string, hosts ...string) (string, error) {
	if err := Admitted(name); err != nil {
		return "", err
	}
	if err := NewPassword("password", password); err != nil {
		return "", err
	}
	grant, ok := map[string]string{Read: "SELECT, SHOW VIEW", Write: "SELECT, SHOW VIEW, INSERT, UPDATE, DELETE, EXECUTE, CREATE TEMPORARY TABLES, LOCK TABLES", Admin: ""}[rights]
	if !ok {
		return "", badRights()
	}
	s := ""
	for _, h := range hosts {
		who := literal(name) + "@" + literal(h)
		s += "CREATE USER IF NOT EXISTS " + who + " IDENTIFIED BY " + literal(password) + ";\nALTER USER " + who + " IDENTIFIED BY " + literal(password) + ";\n" +
			"REVOKE ALL PRIVILEGES, GRANT OPTION FROM " + who + ";\n"
		if rights == Admin {
			s += "GRANT ALL PRIVILEGES ON *.* TO " + who + " WITH GRANT OPTION;\n"
			continue
		}
		s += "GRANT PROCESS ON *.* TO " + who + ";\n"
		for _, d := range databases {
			if d != "" && !strings.ContainsAny(d, "\x00\n\r\t\\") {
				s += "GRANT " + grant + " ON " + pattern(d) + ".* TO " + who + ";\n"
			}
		}
	}
	return s, nil
}

// ---- Accounts for one copy (MySQL and MariaDB of the system) ----------------

var carrier = regexp.MustCompile(`^nova_copy_[0-9a-f]{12}$`)

// Carrier makes an account that lives as long as one copy, with a password
// that nobody else knows. Its program can then run without the rights of the
// server's administrator. to is the new database that it may fill, or "" for
// an account that only reads. version is what the database says about itself.
func Carrier(kind, version, name, password, to string) (string, error) {
	if !carrier.MatchString(name) {
		return "", fault.Invalid("account", "This is not the name of an account for a copy.")
	}
	if err := NewPassword("password", password); err != nil {
		return "", err
	}
	who := literal(name) + "@'localhost'"
	s := "CREATE USER " + who + " IDENTIFIED BY " + literal(password) + ";\n"
	if to == "" {
		return s + "GRANT SELECT, SHOW VIEW, TRIGGER, EVENT, LOCK TABLES ON *.* TO " + who + ";\n", nil
	}
	if err := NewDatabase("to", to); err != nil {
		return "", err
	}
	// The copy names who its views, triggers and procedures belong to. Setting
	// that is a right of its own in every version.
	more := "SUPER, SET USER"
	if kind == MySQL {
		more = "SUPER, SYSTEM_USER, SET_USER_ID"
		if major, rest, _ := strings.Cut(version, "."); major != "8" || !strings.HasPrefix(rest, "0.") {
			more = "SUPER, SYSTEM_USER, SET_ANY_DEFINER, ALLOW_NONEXISTENT_DEFINER"
		}
	}
	return s + "GRANT ALL PRIVILEGES ON " + pattern(to) + ".* TO " + who + ";\nGRANT " + more + " ON *.* TO " + who + ";\n", nil
}

// Carriers lists accounts of copies that were cut off by a crash.
const Carriers = "SELECT user FROM mysql.user WHERE user LIKE 'nova\\_copy\\_%';\n"

// DropCarrier is "" for any other name.
func DropCarrier(name string) string {
	if !carrier.MatchString(name) {
		return ""
	}
	return "DROP USER IF EXISTS " + literal(name) + "@'localhost';\n"
}
