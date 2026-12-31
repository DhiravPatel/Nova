package dbs

import (
	"net"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

var ports = map[string]int{db.Postgres: 5432, db.MySQL: 3306, db.MariaDB: 3306}

// schemes are the first words of addresses. Many programs add the name of
// their driver after a plus sign.
var schemes = map[string]string{"postgres": db.Postgres, "postgresql": db.Postgres, "pgsql": db.Postgres, "cockroachdb": "", "mysql": db.MySQL, "mysql2": db.MySQL, "mariadb": db.MariaDB,
	"sqlite": db.SQLite, "sqlite3": db.SQLite, "file": db.SQLite}

// parts of a line that names a database.
type parts struct {
	Kind, Host, Database, User, Password, TLS, File string
	Port                                            int
	Options                                         []string // that NOVA does not use
}

var goForm = regexp.MustCompile(`^(?:([^:@]*)(?::(.*))?@)?tcp\(([^)]*)\)/([^?]*)(?:\?(.*))?$`)

// takeApart reads the forms in which people keep the address of a database:
// an address with a scheme, with or without "jdbc:", the words of libpq
// (host=… user=…), and the form of Go for MySQL. Passwords often hold signs
// that would have to be escaped and are not, so the line is cut by hand.
func takeApart(line string) (p parts, err error) {
	bad := fault.Invalid("line", "NOVA cannot read this address. Enter its parts one by one.")
	line = strings.Trim(strings.TrimSpace(line), `"'`)
	if n, v, ok := strings.Cut(line, "="); ok && regexp.MustCompile(`^(export )?[A-Z][A-Z0-9_]*$`).MatchString(n) {
		line = strings.Trim(v, `"'`) // a line of an environment file
	}
	if len(line) == 0 || len(line) > 4096 || strings.ContainsAny(line, "\n\r\x00") {
		return p, bad
	}
	line = strings.TrimPrefix(line, "jdbc:")
	if x := goForm.FindStringSubmatch(line); x != nil {
		p = parts{Kind: db.MySQL, User: x[1], Password: x[2], Database: x[4]}
		if err := p.place(x[3]); err != nil {
			return p, bad
		}
		p.options(x[5])
		return p.finish(), nil
	}
	scheme, rest, ok := strings.Cut(line, ":")
	if ok && !strings.ContainsAny(scheme, " =") {
		word, _, _ := strings.Cut(strings.ToLower(scheme), "+")
		if p.Kind, ok = schemes[word]; !ok || p.Kind == "" {
			return p, bad
		}
		if p.Kind == db.SQLite {
			// sqlite:///a/b, sqlite:////a/b, sqlite:/a/b, file:/a/b
			p.File, _, _ = strings.Cut(strings.TrimPrefix(rest, "//"), "?")
			p.File = path.Clean("/" + strings.TrimLeft(p.File, "/"))
			return p, nil
		}
		rest, ok = strings.CutPrefix(rest, "//")
		if !ok {
			return p, bad
		}
		// The last @ before the options ends the password, whatever it holds.
		if i := strings.LastIndexByte(rest, '@'); i >= 0 && (strings.IndexByte(rest, '?') < 0 || i < strings.LastIndexByte(rest, '?')) {
			user, pass, _ := strings.Cut(rest[:i], ":")
			p.User, p.Password, rest = plain(user), plain(pass), rest[i+1:]
		}
		rest, q, _ := strings.Cut(rest, "?")
		host, name, _ := strings.Cut(rest, "/")
		p.Database = plain(name)
		if err := p.place(host); err != nil {
			return p, bad
		}
		p.options(q)
		return p.finish(), nil
	}
	words, ok := pairs(line)
	if !ok {
		return p, bad
	}
	p.Kind = db.Postgres
	for _, w := range words {
		switch w[0] {
		case "host", "hostaddr":
			p.Host = w[1]
		case "port":
			if p.Port, err = strconv.Atoi(w[1]); err != nil {
				return p, bad
			}
		case "dbname":
			p.Database = w[1]
		case "user":
			p.User = w[1]
		case "password":
			p.Password = w[1]
		case "sslmode":
			p.TLS = tlsOf(w[1])
		default:
			p.Options = append(p.Options, w[0])
		}
	}
	return p.finish(), nil
}

// plain undoes the escaping of an address, if it is one.
func plain(s string) string {
	if v, err := url.PathUnescape(s); err == nil {
		return v
	}
	return s
}

func (p *parts) place(s string) error {
	if i := strings.IndexByte(s, ','); i >= 0 {
		s = s[:i] // several servers: the first one
	}
	h, port, err := net.SplitHostPort(s)
	if err != nil {
		p.Host = strings.Trim(s, "[]")
		return nil //nolint:nilerr // without a port
	}
	p.Host = h
	if port == "" {
		return nil
	}
	p.Port, err = strconv.Atoi(port)
	return err
}

func (p *parts) options(q string) {
	v, err := url.ParseQuery(q)
	if err != nil {
		return
	}
	for n, x := range v {
		switch strings.ToLower(n) {
		case "sslmode", "ssl-mode", "tls", "ssl", "usessl":
			p.TLS = tlsOf(x[0])
		case "user", "username":
			p.User = x[0]
		case "password":
			p.Password = x[0]
		case "host":
			p.Host = x[0]
		default:
			p.Options = append(p.Options, n)
		}
	}
}

func tlsOf(s string) string {
	switch strings.ToLower(strings.ReplaceAll(s, "_", "-")) {
	case "disable", "disabled", "false", "0", "allow", "prefer", "preferred":
		return db.Plain
	case "verify-ca", "verify-full", "verify-identity":
		return db.Verified
	}
	return db.Encrypted
}

func (p parts) finish() parts {
	if p.Port == 0 {
		p.Port = ports[p.Kind]
	}
	if p.Host == "" {
		p.Host = "127.0.0.1"
	}
	if p.Options == nil {
		p.Options = []string{}
	}
	return p
}

// pairs reads name=value words, in which a value may stand in quotes.
func pairs(s string) (out [][2]string, ok bool) {
	for s = strings.TrimSpace(s); s != ""; s = strings.TrimSpace(s) {
		n, rest, found := strings.Cut(s, "=")
		if n = strings.TrimSpace(n); !found || n == "" || strings.ContainsAny(n, " '") {
			return nil, false
		}
		rest = strings.TrimLeft(rest, " ")
		var v strings.Builder
		quoted, i := strings.HasPrefix(rest, "'"), 0
		if quoted {
			i = 1
		}
		closed := !quoted
		for ; i < len(rest); i++ {
			ch := rest[i]
			if ch == '\\' && i+1 < len(rest) {
				i++
				v.WriteByte(rest[i])
				continue
			}
			if quoted && ch == '\'' {
				closed = true
				i++
				break
			}
			if !quoted && ch == ' ' {
				break
			}
			v.WriteByte(ch)
		}
		if !closed {
			return nil, false
		}
		out = append(out, [2]string{strings.ToLower(n), v.String()})
		s = rest[i:]
	}
	return out, len(out) > 0
}

var hostRule = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._:-]{0,252}[A-Za-z0-9])?$`)

// checkPlace refuses what cannot be an address, before anything is dialled.
func checkPlace(field, host string, port int) error {
	if !hostRule.MatchString(host) {
		return fault.Invalid(field+"host", "Enter a name such as db.example.com, or an address.")
	}
	if port < 1 || port > 65535 {
		return fault.Invalid(field+"port", "Enter a port from 1 to 65535.")
	}
	return nil
}
