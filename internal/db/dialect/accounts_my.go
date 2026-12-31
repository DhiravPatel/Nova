package dialect

import (
	"context"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/db"
)

var myReserved = []string{"mysql.sys", "mysql.session", "mysql.infoschema", "mariadb.sys"}

func (d *lang) myAccounts(ctx context.Context, r Runner) ([]Account, error) {
	// MariaDB keeps everything in one JSON and roles as such; in MySQL a role is
	// an account that is locked and was given to others.
	q := `SELECT u.User, u.Host, u.plugin, u.authentication_string <> '', u.account_locked = 'Y', EXISTS (SELECT 1 FROM mysql.role_edges e WHERE e.FROM_USER = u.User AND e.FROM_HOST = u.Host),
 u.max_user_connections, (SELECT JSON_ARRAYAGG(e.FROM_USER) FROM mysql.role_edges e WHERE e.TO_USER = u.User AND e.TO_HOST = u.Host) FROM mysql.user u ORDER BY 1, 2`
	if d.maria() {
		q = `SELECT u.User, u.Host, COALESCE(JSON_VALUE(u.Priv, '$.plugin'), ''), COALESCE(JSON_VALUE(u.Priv, '$.authentication_string'), '') <> '', COALESCE(JSON_VALUE(u.Priv, '$.account_locked'), 'false') IN ('1', 'true'),
 COALESCE(JSON_VALUE(u.Priv, '$.is_role'), 'false') IN ('1', 'true'), COALESCE(JSON_VALUE(u.Priv, '$.max_user_connections'), 0), (SELECT JSON_ARRAYAGG(m.Role) FROM mysql.roles_mapping m WHERE m.User = u.User AND m.Host = u.Host) FROM mysql.global_priv u ORDER BY 1, 2`
	}
	l, err := ask(ctx, r, q)
	if err != nil {
		return nil, err
	}
	type right struct {
		admin, write, read, whole bool
		databases, text           []string
	}
	given := map[string]*right{}
	of := func(grantee string) *right {
		if given[grantee] == nil {
			given[grantee] = &right{}
		}
		return given[grantee]
	}
	for _, q := range []string{
		"SELECT GRANTEE, '', '', GROUP_CONCAT(PRIVILEGE_TYPE ORDER BY 1 SEPARATOR ','), MAX(IS_GRANTABLE) FROM information_schema.USER_PRIVILEGES GROUP BY 1",
		"SELECT GRANTEE, TABLE_SCHEMA, '*', GROUP_CONCAT(PRIVILEGE_TYPE ORDER BY 1 SEPARATOR ','), MAX(IS_GRANTABLE) FROM information_schema.SCHEMA_PRIVILEGES GROUP BY 1, 2",
		"SELECT GRANTEE, TABLE_SCHEMA, TABLE_NAME, GROUP_CONCAT(PRIVILEGE_TYPE ORDER BY 1 SEPARATOR ','), MAX(IS_GRANTABLE) FROM information_schema.TABLE_PRIVILEGES GROUP BY 1, 2, 3",
	} {
		x, err := ask(ctx, r, q)
		if err != nil {
			return nil, err
		}
		for _, y := range x {
			g, p := of(y[0]), strings.Split(y[3], ",")
			has := func(l ...string) bool {
				return slices.ContainsFunc(p, func(s string) bool { return slices.Contains(l, s) })
			}
			if y[1] == "" {
				if len(p) == 1 && p[0] == "USAGE" {
					continue
				}
				g.whole = g.whole || has("SELECT", "INSERT", "UPDATE", "DELETE")
				g.admin = g.admin || yes(y[4]) || has("SUPER", "CREATE USER", "SHUTDOWN", "FILE", "SYSTEM_USER")
				g.text = append(g.text, short60(p)+" on *.*")
			} else {
				db := strings.NewReplacer(`\_`, "_", `\%`, "%").Replace(y[1])
				if !slices.Contains(g.databases, db) {
					g.databases = append(g.databases, db)
				}
				g.text = append(g.text, short60(p)+" on "+db+"."+y[2])
			}
			g.write, g.read = g.write || has("INSERT", "UPDATE", "DELETE"), g.read || has("SELECT")
		}
	}
	sessions := map[string]int64{}
	q = "SELECT USER, COUNT(*) FROM " + d.processes() + " WHERE ID <> CONNECTION_ID() GROUP BY 1"
	if x, err := ask(ctx, r, q); err == nil {
		for _, y := range x {
			sessions[y[0]] = number(y[1])
		}
	} else if !db.Is(err, db.FailDenied) {
		return nil, err
	}
	// Whoever is named as the maker of a view or function owns it, in a way:
	// it stops working without the account.
	owns := map[string]int64{}
	x, err := ask(ctx, r, `SELECT k.d, COUNT(*) FROM (SELECT DEFINER AS d FROM information_schema.VIEWS UNION ALL SELECT DEFINER FROM information_schema.ROUTINES
 UNION ALL SELECT DEFINER FROM information_schema.TRIGGERS UNION ALL SELECT DEFINER FROM information_schema.EVENTS) k GROUP BY 1`)
	if err != nil {
		return nil, err
	}
	for _, y := range x {
		owns[y[0]] = number(y[1])
	}
	out := make([]Account, 0, len(l))
	for _, x := range l {
		w := Who{x[0], x[1]}
		role := yes(x[5])
		g := of("'" + x[0] + "'@'" + x[1] + "'")
		a := Account{Name: x[0], Host: x[1], CanLogin: !yes(x[4]) && !role, Password: "set", Owns: int(owns[x[0]+"@"+x[1]]), Databases: append([]string{}, g.databases...), Members: names(x[7]),
			Sessions: int(sessions[x[0]]), Limit: int(number(x[6])), System: slices.Contains(myReserved, x[0]), Me: d.me(w), Weak: []string{}, Rights: append([]string{}, g.text...)}
		if g.whole {
			a.Databases = append([]string{"*"}, a.Databases...)
		}
		if a.Limit <= 0 {
			a.Limit = -1
		}
		switch x[2] {
		case "", "caching_sha2_password", "sha256_password", "mysql_native_password", "mysql_old_password", "ed25519", "parsec":
			if !yes(x[3]) {
				a.Password = "none"
			}
		default: // auth_socket, LDAP and others know the person from elsewhere
			a.Password = "outside"
		}
		switch {
		case g.admin:
			a.Kind = "admin"
		case role:
			a.Kind = "group"
		case a.Owns > 0:
			a.Kind = "own"
		case g.write:
			a.Kind = "app"
		case g.read:
			a.Kind = "read"
		case len(a.Members) > 0 || len(g.text) > 0:
			a.Kind = "other"
		default:
			a.Kind = "none"
		}
		if a.CanLogin {
			if a.Password == "none" {
				a.Weak = append(a.Weak, "no-password")
			}
			if g.admin && a.Name != "root" && !a.System {
				a.Weak = append(a.Weak, "too-many-rights")
			}
			if a.Host == "%" {
				a.Weak = append(a.Weak, "from-anywhere")
			}
			if x[2] == "mysql_old_password" || x[2] == "mysql_native_password" && !d.maria() {
				a.Weak = append(a.Weak, "old-password-method")
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// short60 keeps a list of rights readable.
func short60(p []string) string {
	if len(p) > 12 {
		return strings.Join(p[:12], ", ") + ", …"
	}
	return strings.Join(p, ", ")
}

var wild = regexp.MustCompile(`([\\_%])`)

func (d *lang) myGrants(ctx context.Context, r Runner, w Who, g Grant, x *Rights) error {
	who := " TO " + d.who(w)
	rights := "SELECT, SHOW VIEW"
	switch g.Kind {
	case "app":
		rights = "SELECT, INSERT, UPDATE, DELETE, EXECUTE"
	case "own":
		rights = "ALL PRIVILEGES"
	}
	add := func(s string) { x.Statements = append(x.Statements, plain(s)) }
	single := strings.ReplaceAll(rights, ", EXECUTE", "") // belongs to functions
	databases := g.Schemas
	if len(databases) == 0 {
		databases = []string{g.Database}
	}
	tables := g.Tables
	if len(tables) == 0 && !g.Future && g.Kind != "own" {
		for _, s := range databases {
			l, err := ask(ctx, r, "SELECT TABLE_SCHEMA, TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? ORDER BY 2", s)
			if err != nil {
				return err
			}
			for _, y := range l {
				tables = append(tables, Name{y[0], y[1]})
			}
		}
	} else if len(tables) == 0 {
		for _, s := range databases {
			// Here _ and % would stand for other databases too.
			add("GRANT " + rights + " ON " + d.q(wild.ReplaceAllString(s, `\$1`)) + ".*" + who)
		}
	}
	for _, t := range tables {
		add("GRANT " + single + " ON " + d.n(t) + who)
	}
	return nil
}
