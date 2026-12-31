package dialect

import (
	"context"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

func (d *lang) pgAccounts(ctx context.Context, r Runner) ([]Account, error) {
	// Owned objects are counted in all databases of the server.
	l, err := ask(ctx, r, `SELECT r.oid, r.rolname, r.rolsuper::int, (r.rolcreaterole OR r.rolcreatedb OR r.rolreplication OR r.rolbypassrls)::int, r.rolcanlogin::int, r.rolconnlimit,
 CASE WHEN r.rolvaliduntil IS NOT NULL AND isfinite(r.rolvaliduntil) THEN to_char(r.rolvaliduntil AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"') END,
 (SELECT count(*) FROM pg_catalog.pg_shdepend s WHERE s.refclassid = 'pg_catalog.pg_authid'::regclass AND s.refobjid = r.oid AND s.deptype = 'o'),
 (SELECT count(*) FROM pg_catalog.pg_stat_activity a WHERE a.usesysid = r.oid AND a.pid <> pg_catalog.pg_backend_pid()),
 (SELECT count(*) FROM pg_catalog.pg_stat_activity a WHERE a.usesysid = r.oid AND a.client_addr IS NOT NULL AND a.pid <> pg_catalog.pg_backend_pid()),
 (r.rolname = current_user)::int, (r.oid < 16384)::int,
 (SELECT json_agg(d.datname ORDER BY d.datname) FROM pg_catalog.pg_database d WHERE r.rolcanlogin AND d.datallowconn AND NOT d.datistemplate AND pg_catalog.has_database_privilege(r.oid, d.oid, 'CONNECT')),
 (SELECT json_agg(g.rolname ORDER BY g.rolname) FROM pg_catalog.pg_auth_members m JOIN pg_catalog.pg_roles g ON g.oid = m.roleid WHERE m.member = r.oid)
FROM pg_catalog.pg_roles r ORDER BY r.rolname`)
	if err != nil {
		return nil, err
	}
	// What somebody was given in this database, by the lists of rights alone.
	rights, err := ask(ctx, r, `SELECT coalesce(g.rolname, ''), bool_or(a.privilege_type IN ('INSERT','UPDATE','DELETE'))::int, bool_or(a.privilege_type = 'SELECT')::int, count(DISTINCT c.oid), json_agg(DISTINCT a.privilege_type)
FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace CROSS JOIN LATERAL pg_catalog.aclexplode(c.relacl) a LEFT JOIN pg_catalog.pg_roles g ON g.oid = a.grantee
WHERE c.relkind IN ('r','p','v','m','f') AND a.grantee <> c.relowner AND `+pgOwn+` GROUP BY 1`)
	if err != nil {
		return nil, err
	}
	type right struct {
		write, read bool
		text        string
	}
	given := map[string]right{}
	for _, x := range rights {
		given[x[0]] = right{yes(x[1]), yes(x[2]), strings.Join(names(x[4]), ", ") + " on " + x[3] + " tables of " + d.hello.Database}
	}
	given["pg_read_all_data"], given["pg_write_all_data"] = right{read: true}, right{write: true}

	// Only administrators may look whether there is a password.
	stored := map[string]string{}
	known := false
	if x, err := ask(ctx, r, `SELECT rolname, CASE WHEN rolpassword IS NULL THEN 'none' WHEN rolpassword LIKE 'md5%' THEN 'old' ELSE 'set' END FROM pg_catalog.pg_authid`); err == nil {
		known = true
		for _, y := range x {
			stored[y[0]] = y[1]
		}
	} else if !db.Is(err, db.FailDenied) {
		return nil, err
	}
	// Without a password one gets in only where the rules ask for none.
	trust := false
	if x, err := ask(ctx, r, `SELECT count(*) FROM pg_catalog.pg_hba_file_rules WHERE auth_method = 'trust' AND type <> 'local'`); err == nil {
		trust = len(x) > 0 && number(x[0][0]) > 0
	} else if !db.Is(err, db.FailDenied) {
		return nil, err
	}

	member := map[string][]string{}
	for _, x := range l {
		member[x[1]] = names(x[13])
	}
	out := make([]Account, 0, len(l))
	for _, x := range l {
		a := Account{Name: x[1], CanLogin: yes(x[4]), Limit: int(number(x[5])), Until: x[6], Owns: int(number(x[7])), Sessions: int(number(x[8])), Me: yes(x[10]), System: yes(x[11]),
			Databases: names(x[12]), Members: member[x[1]], Password: "unknown", Weak: []string{}, Rights: []string{}}
		all := []string{a.Name}
		for i := 0; i < len(all); i++ {
			for _, g := range member[all[i]] {
				if !slices.Contains(all, g) {
					all = append(all, g)
				}
			}
		}
		write, read := given[""].write, given[""].read
		for _, g := range all {
			write, read = write || given[g].write, read || given[g].read
		}
		super := yes(x[2])
		switch {
		case super || yes(x[3]):
			a.Kind = "admin"
		case !a.CanLogin:
			a.Kind = "group"
		case a.Owns > 0:
			a.Kind = "own"
		case write:
			a.Kind = "app"
		case read:
			a.Kind = "read"
		default:
			a.Kind = "none"
		}
		if super {
			a.Rights = append(a.Rights, "SUPERUSER")
		} else if yes(x[3]) {
			a.Rights = append(a.Rights, "CREATEROLE, CREATEDB, REPLICATION or BYPASSRLS")
		}
		if t := given[a.Name].text; t != "" {
			a.Rights = append(a.Rights, t)
		}
		if known {
			switch stored[a.Name] {
			case "set", "old":
				a.Password = "set"
			default:
				a.Password = "outside"
				if trust || !a.CanLogin {
					a.Password = "none"
				}
			}
		}
		if a.CanLogin {
			if a.Password == "none" {
				a.Weak = append(a.Weak, "no-password")
			}
			// The first administrator is normal, a program that uses it is not.
			if super && (!a.System || number(x[9]) > 0) {
				a.Weak = append(a.Weak, "too-many-rights")
			}
			if stored[a.Name] == "old" {
				a.Weak = append(a.Weak, "old-password-method")
			}
		}
		out = append(out, a)
	}
	return out, nil
}

func (d *lang) pgGrants(ctx context.Context, r Runner, w Who, g Grant, x *Rights) error {
	if g.Database != d.hello.Database {
		return fault.Invalid("database", "Rights inside of a database can only be given by a connection to it.")
	}
	who := d.who(w)
	add := func(s string) { x.Statements = append(x.Statements, plain(s)) }
	l, err := ask(ctx, r, `SELECT n.nspname, (EXISTS (SELECT 1 FROM pg_catalog.aclexplode(n.nspacl) a WHERE a.grantee = 0 AND a.privilege_type = 'CREATE'))::int
FROM pg_catalog.pg_namespace n WHERE `+pgOwn+` ORDER BY 1`)
	if err != nil {
		return err
	}
	open := map[string]bool{}
	all := []string{}
	for _, y := range l {
		all, open[y[0]] = append(all, y[0]), yes(y[1])
	}
	for _, s := range g.Schemas {
		if !slices.Contains(all, s) {
			return fault.Invalid("schemas", "There is no schema "+s+".")
		}
	}
	if len(g.Schemas) > 0 {
		all = g.Schemas
	}
	add("GRANT CONNECT ON DATABASE " + d.q(g.Database) + " TO " + who)
	rows := "SELECT"
	if g.Kind != "read" {
		rows = "SELECT, INSERT, UPDATE, DELETE"
	}
	if len(g.Tables) > 0 {
		seen := map[string]bool{}
		for _, t := range g.Tables {
			if !seen[t.Schema] {
				seen[t.Schema] = true
				add("GRANT USAGE ON SCHEMA " + d.q(t.Schema) + " TO " + who)
			}
			add("GRANT " + rows + " ON TABLE " + d.n(t) + " TO " + who)
		}
		if g.Kind == "read" {
			return nil
		}
		// Numbers for new rows come from sequences that belong to the tables.
		q, err := ask(ctx, r, `SELECT DISTINCT tn.nspname, t.relname, sn.nspname, s.relname FROM pg_catalog.pg_class s JOIN pg_catalog.pg_namespace sn ON sn.oid = s.relnamespace
 JOIN pg_catalog.pg_depend p ON p.classid = 'pg_catalog.pg_class'::regclass AND p.objid = s.oid AND p.refclassid = 'pg_catalog.pg_class'::regclass AND p.deptype IN ('a','i')
 JOIN pg_catalog.pg_class t ON t.oid = p.refobjid JOIN pg_catalog.pg_namespace tn ON tn.oid = t.relnamespace WHERE s.relkind = 'S'`)
		if err != nil {
			return err
		}
		for _, y := range q {
			if slices.Contains(g.Tables, Name{y[0], y[1]}) {
				add("GRANT USAGE, SELECT ON SEQUENCE " + d.n(Name{y[2], y[3]}) + " TO " + who)
			}
		}
		return nil
	}
	for _, s := range all {
		usage := "USAGE"
		if g.Kind == "own" {
			usage = "USAGE, CREATE"
		} else if open[s] {
			x.Open = append(x.Open, s)
		}
		add("GRANT " + usage + " ON SCHEMA " + d.q(s) + " TO " + who)
		add("GRANT " + rows + " ON ALL TABLES IN SCHEMA " + d.q(s) + " TO " + who)
		if g.Kind != "read" {
			add("GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA " + d.q(s) + " TO " + who)
		}
	}
	if !g.Future {
		return nil
	}
	// Rights for later tables belong to the one who will create them. That is
	// who owns the tables, the schema or the database now, or who is connected.
	l, err = ask(ctx, r, `SELECT DISTINCT n.nspname, r.rolname, pg_catalog.pg_has_role(r.oid, 'USAGE')::int FROM pg_catalog.pg_namespace n
 CROSS JOIN LATERAL (SELECT c.relowner FROM pg_catalog.pg_class c WHERE c.relnamespace = n.oid AND c.relkind IN ('r','p','v','m','f','S') UNION SELECT n.nspowner
  UNION SELECT d.datdba FROM pg_catalog.pg_database d WHERE d.datname = current_database() UNION SELECT u.oid FROM pg_catalog.pg_roles u WHERE u.rolname = current_user) o(id)
 JOIN pg_catalog.pg_roles r ON r.oid = o.id WHERE `+pgOwn+` AND r.rolname !~ '^pg_' AND r.rolname <> $1::text ORDER BY 1, 2`, w.Name)
	if err != nil {
		return err
	}
	for _, y := range l {
		if !slices.Contains(all, y[0]) {
			continue
		}
		if !yes(y[2]) {
			if !slices.Contains(x.Owners, y[1]) {
				x.Owners = append(x.Owners, y[1])
			}
			continue
		}
		head := "ALTER DEFAULT PRIVILEGES FOR ROLE " + d.q(y[1]) + " IN SCHEMA " + d.q(y[0]) + " GRANT "
		add(head + rows + " ON TABLES TO " + who)
		if g.Kind != "read" {
			add(head + "USAGE, SELECT ON SEQUENCES TO " + who)
		}
	}
	return nil
}
