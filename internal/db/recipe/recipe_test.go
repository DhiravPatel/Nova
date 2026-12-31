package recipe

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/db"
)

func TestKindsAreThoseOfPackageDB(t *testing.T) {
	if Postgres != db.Postgres || MySQL != db.MySQL || MariaDB != db.MariaDB {
		t.Error("two words for one kind")
	}
}

func TestDBS03_T06_ClosedListOfVersions(t *testing.T) {
	var all []string
	for _, i := range Images {
		all = append(all, i.Kind+" "+i.Version)
		if !strings.HasPrefix(i.Image, "docker.io/") || strings.ContainsAny(i.Image, ":@") || len(i.Check) == 0 || i.StopSec < 30 || i.Port == 0 {
			t.Errorf("%+v", i)
		}
		if _, err := Tune(i.Kind, Small, i.NeedsMB); err != nil {
			t.Error(i.Kind, err)
		}
	}
	want := []string{"postgresql 18", "postgresql 17", "postgresql 16", "mysql 8.4", "mariadb 11.8", "mariadb 11.4", "valkey 9", "valkey 8", "redis 8", "mongodb 8.0"}
	if !slices.Equal(all, want) {
		t.Errorf("%q", all)
	}
	for _, x := range [][2]string{{MySQL, "8.0"}, {Postgres, "13"}, {Postgres, ""}, {"", "18"}, {"sqlite", "3"}, {Postgres, "18-alpine"}, {Postgres, "latest"}} {
		if _, ok := Find(x[0], x[1]); ok {
			t.Error(x)
		}
	}
	// The place of the data changed with 18. With the old one, everything
	// would be lost when the container is exchanged.
	if a, _ := Find(Postgres, "18"); a.Data != "/var/lib/postgresql" {
		t.Error(a.Data)
	}
	if a, _ := Find(Postgres, "17"); a.Data != "/var/lib/postgresql/data" {
		t.Error(a.Data)
	}
}

func TestNames(t *testing.T) {
	hostile := []string{"", "-x", "--help", "a b", "a;b", "a'b", `a"b`, "a`b", "a\\b", "a\nb", "a\x00b", "a$b", "a=b", "a/b", "../a", "a:b", "ä", "a%b", "a\n", "$(id)", "postgresql://x", strings.Repeat("a", 200)}
	for what, f := range map[string]func(string) error{
		"name": Name, "new database": func(s string) error { return NewDatabase("x", s) }, "database": func(s string) error { return Database("x", s) },
		"new account": NewAccount, "admitted": Admitted, "account": Account, "verifier": ScramVerifier,
		"new password": func(s string) error { return NewPassword("x", s) },
		"project": func(s string) error {
			if s == "" {
				return errEmpty
			}
			return Project(s)
		},
	} {
		for _, s := range hostile {
			if f(s) == nil {
				t.Errorf("%s: %q", what, s)
			}
		}
	}
	for _, s := range []string{"postgres", "root", "mysql", "pg_read_all_data", "nova_health", "default", "Shop", "public"} {
		if NewAccount(s) == nil {
			t.Error(s)
		}
	}
	for _, s := range []string{"postgres", "template1", "mysql", "admin", "pg_x", "Shop"} {
		if NewDatabase("x", s) == nil {
			t.Error(s)
		}
	}
	for _, s := range []string{"shop", "postgres", "nova", "nova_", "NOVA_x", "nova_health", "nova_root", "nova_" + strings.Repeat("a", 27)} {
		if Admitted(s) == nil {
			t.Error(s)
		}
	}
	for _, s := range []string{"a\nb", "a\rb", "a\x00", strings.Repeat("a", 1025)} {
		if Password(s) == nil {
			t.Errorf("%q", s)
		}
	}
	for _, n := range []int{-1, 0, 80, 1023, 65536} {
		if Port(n) == nil {
			t.Error(n)
		}
	}
	for _, err := range []error{Name("shop-2"), NewDatabase("x", "shop_data"), Database("x", "Old-Shop"), NewAccount("shop"), Admitted("nova_studio"), Password(`it's "free" $x`), Port(5432), Project("shop.app"), ScramVerifier(Verifier(strings.Repeat("a", 20)))} {
		if err != nil {
			t.Error(err)
		}
	}
}

var errEmpty = check(false, "", "")

func TestVerifier(t *testing.T) {
	// RFC 7677, chapter 3: the password "pencil".
	salt := []byte{0x5b, 0x6d, 0x99, 0x68, 0x9d, 0x12, 0x35, 0x8e, 0xec, 0xa0, 0x4b, 0x14, 0x12, 0x36, 0xfa, 0x81}
	want := "SCRAM-SHA-256$4096:W22ZaJ0SNY7soEsUEjb6gQ==$WG5d8oPm3OtcPnkdi4Uo7BkeZkBFzpcXkuLmtbsT4qY=:wfPLwcE6nTWhTAmQ7tl2KeoiWGPlZqQxSrmfPwDl2dU="
	if got := verifierOf("pencil", salt, 4096); got != want {
		t.Error(got)
	}
}

func TestDBS03_Tune(t *testing.T) {
	get := func(kind, size string, mb int) map[string]string {
		l, err := Tune(kind, size, mb)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		for _, s := range l {
			m[s.Name] = s.Value
		}
		return m
	}
	for _, x := range []struct {
		kind, size string
		mb         int
		want       map[string]string
	}{
		{Postgres, Small, 256, map[string]string{"shared_buffers": "64MB", "effective_cache_size": "192MB", "work_mem": "1MB", "maintenance_work_mem": "16MB", "max_connections": "50"}},
		{Postgres, Large, 8192, map[string]string{"shared_buffers": "2048MB", "effective_cache_size": "6144MB", "work_mem": "10MB", "maintenance_work_mem": "512MB", "max_connections": "200"}},
		{Postgres, Large, 65536, map[string]string{"maintenance_work_mem": "1024MB"}},
		{MySQL, Small, 512, map[string]string{"innodb_buffer_pool_size": "128M", "performance_schema": "OFF", "mysqlx": "OFF"}},
		{MySQL, Normal, 2048, map[string]string{"innodb_buffer_pool_size": "1024M", "performance_schema": "", "innodb_redo_log_capacity": "512M"}},
		{MariaDB, Normal, 1024, map[string]string{"innodb_buffer_pool_size": "512M", "innodb_log_file_size": "128M", "max_connections": "100"}},
		{Valkey, Small, 100, map[string]string{"maxmemory": "70mb", "maxmemory-policy": "noeviction", "appendonly": "yes"}},
		{MongoDB, Small, 768, map[string]string{"wiredTigerCacheSizeGB": "0.25"}},
		{MongoDB, Large, 8448, map[string]string{"wiredTigerCacheSizeGB": "4.00"}},
	} {
		got := get(x.kind, x.size, x.mb)
		for k, v := range x.want {
			if got[k] != v {
				t.Errorf("%s %d: %s is %q, expected %q", x.kind, x.mb, k, got[k], v)
			}
		}
	}
	// Even with every connection busy, the memory of PostgreSQL suffices.
	for mb := 256; mb < 1<<20; mb *= 2 {
		for _, size := range []string{Small, Normal, Large} {
			m := get(Postgres, size, mb)
			n := func(k string) int { v, _ := strconv.Atoi(strings.TrimSuffix(m[k], "MB")); return v }
			if n("shared_buffers")+n("work_mem")*n("max_connections") > mb+64 {
				t.Error(mb, size, m)
			}
		}
	}
	for _, x := range []struct {
		kind, size string
		mb         int
	}{{Postgres, "", 512}, {Postgres, "huge", 512}, {Postgres, Small, 0}, {Postgres, Small, -5}, {Postgres, Small, 1 << 21}, {"x", Small, 512}} {
		if _, err := Tune(x.kind, x.size, x.mb); err == nil {
			t.Error(x)
		}
	}
	l, _ := Tune(MySQL, Small, 512)
	if a := Args(MySQL, l); !slices.Contains(a, "--disable-log-bin") || !slices.Contains(a, "--max_connections=50") {
		t.Error(a)
	}
	l, _ = Tune(Postgres, Small, 256)
	if f := File(Postgres, l); !strings.Contains(f, "\nshared_buffers = '64MB'\n") {
		t.Error(f)
	}
}

func TestCommandsHoldNoSecretsAndNoOptions(t *testing.T) {
	const word = "s3cret'\"$(id) --x"
	a := Access{"boss", word}
	for _, k := range []string{Postgres, MySQL, MariaDB, Valkey, Redis, MongoDB} {
		var l []Command
		if k == Valkey || k == Redis {
			c, err := Dump(k, "", a, false)
			if err != nil {
				t.Fatal(err)
			}
			l = append(l, c)
			if _, err := Load(k, "", "x", a, false); err == nil {
				t.Error("a load beside the content of ", k)
			}
			if _, err := Dump(k, "0", a, false); err == nil {
				t.Error("a database of ", k)
			}
		} else {
			d, err := Dump(k, "Shop-1", a, false)
			if err != nil {
				t.Fatal(err)
			}
			r, err := Load(k, "Shop-1", "shop_2", a, false)
			if err != nil {
				t.Fatal(err)
			}
			s, err := Script(k, "x", a)
			if err != nil {
				t.Fatal(err)
			}
			l = append(l, d, r, s)
			for _, bad := range []string{"", "-x", "--file=/etc/shadow", "a b", "host=x dbname=y", "a/../b", "*"} {
				if _, err := Dump(k, bad, a, false); err == nil {
					t.Errorf("%s: dump of %q", k, bad)
				}
				if _, err := Load(k, "a", bad, a, false); err == nil {
					t.Errorf("%s: load into %q", k, bad)
				}
				if _, err := Create(k, "x", bad); err == nil && bad != "" {
					t.Errorf("%s: like %q", k, bad)
				}
			}
		}
		for _, c := range l {
			if strings.Contains(strings.Join(c.Argv, " "), "s3cret") {
				t.Errorf("%q", c.Argv)
			}
			if !strings.Contains(strings.Join(c.Env, " ")+c.Stdin, "s3cret") {
				t.Errorf("the password is missing: %q", c.Argv)
			}
		}
	}
	for _, bad := range []Access{{"", ""}, {"-u", ""}, {"a b", ""}, {"a", "x\ny"}} {
		if _, err := Dump(Postgres, "x", bad, false); err == nil {
			t.Errorf("%+v", bad)
		}
	}
	// A line of a copy must never start a program.
	for _, k := range []string{MySQL, MariaDB} {
		if c, _ := Load(k, "", "x", Access{User: "a"}, false); !slices.Contains(c.Argv, "--binary-mode") {
			t.Errorf("%q", c.Argv)
		}
	}
}

func TestDBS01_AdmitStatements(t *testing.T) {
	v, word := Verifier("abcdefghijabcdefghij"), "abcdefghijabcdefghij"
	for _, x := range [][3]string{{"shop", v, Read}, {"nova_x", "plain", Read}, {"nova_x", v, "all"}, {"nova_x", v, ""}, {"nova_x'; --", v, Read}, {"nova_x", v + "'", Read}} {
		if _, err := AdmitPostgres(x[0], x[1], x[2]); err == nil {
			t.Error(x)
		}
	}
	for _, x := range [][3]string{{"root", word, Read}, {"nova_x", "short", Read}, {"nova_x", word + "'", Read}, {"nova_x", word, "all"}} {
		if _, err := AdmitMySQL(x[0], x[1], x[2], nil, "localhost"); err == nil {
			t.Error(x)
		}
	}
	s, _ := AdmitPostgres("nova_x", v, Read)
	if strings.Contains(s, " SUPERUSER") || strings.Contains(s, "GRANT pg_read_all_data, pg_write_all_data") || !strings.Contains(s, "read_only = on") {
		t.Error(s)
	}
	// Names of others are quoted, and _ does not stand for any sign.
	s, _ = AdmitMySQL("nova_x", word, Write, []string{"my_shop", "a`b", "bad\nname"}, "localhost")
	if !strings.Contains(s, "ON `my\\_shop`.* TO") || !strings.Contains(s, "ON `a``b`.* TO") || strings.Contains(s, "bad") || strings.Contains(s, "INSERT, UPDATE, DELETE, EXECUTE, CREATE TEMPORARY TABLES, LOCK TABLES ON *.*") {
		t.Error(s)
	}
}

func TestCarrier(t *testing.T) {
	const name, word = "nova_copy_0123456789ab", "abcdefghijabcdefghij"
	for _, x := range [][3]string{{"nova_copy_x", word, ""}, {"root", word, ""}, {name + "'", word, ""}, {name, "short", ""}, {name, word, "mysql"}, {name, word, "-x"}} {
		if _, err := Carrier(MySQL, "8.4.7", x[0], x[1], x[2]); err == nil {
			t.Error(x)
		}
	}
	s, _ := Carrier(MySQL, "8.4.7", name, word, "")
	if strings.Contains(s, "INSERT") || strings.Contains(s, "SUPER") || strings.Contains(s, "ALL PRIVILEGES") {
		t.Error(s)
	}
	for version, right := range map[string]string{"8.0.40": "SET_USER_ID", "8.4.7": "SET_ANY_DEFINER", "9.7.0": "SET_ANY_DEFINER"} {
		if s, _ := Carrier(MySQL, version, name, word, "my_copy"); !strings.Contains(s, right) || !strings.Contains(s, "ALL PRIVILEGES ON `my\\_copy`.* TO") {
			t.Error(version, s)
		}
	}
	if DropCarrier("root") != "" || DropCarrier("nova_x") != "" || DropCarrier(name) == "" {
		t.Error("the wrong account is dropped")
	}
}

func TestAlike(t *testing.T) {
	if Users(Postgres, "shop") != "" || Users(MySQL, "") != "" {
		t.Error("asked for nothing")
	}
	got := Alike("shop_copy", "SELECT,SHOW VIEW\t'shop'@'%'\nSELECT\t'a'b'@'%'\nSELECT ON *.* TO x; --\t'a'@'%'\nSELECT\t'a'@'%'; DROP DATABASE x\nSELECT\n")
	if got != "GRANT SELECT,SHOW VIEW ON `shop\\_copy`.* TO 'shop'@'%';\n" {
		t.Error(got)
	}
}

func TestDBS01_Recognise(t *testing.T) {
	for _, x := range []struct {
		image, env, kind, version string
		port                      int
	}{
		{"postgres:17", "PG_MAJOR=17 PG_VERSION=17.6-1.pgdg13+1 POSTGRES_PASSWORD=x", Postgres, "17.6", 5432},
		{"docker.io/library/mariadb@sha256:aa", "MARIADB_VERSION=1:11.8.2+maria~ubu2404 MYSQL_DATABASE=x", MariaDB, "11.8.2", 3306},
		{"mysql:8.4", "MYSQL_VERSION=8.4.7-1.el9", MySQL, "8.4.7", 3306},
		{"registry.example:5000/our/db@sha256:aa", "PG_VERSION=16.1", Postgres, "16.1", 5432},
		{"valkey/valkey:9", "", Valkey, "9", 6379},
		{"redis", "REDIS_VERSION=8.0.1", Redis, "8.0.1", 6379},
		{"mongo:8.0", "MONGO_VERSION=8.0.4", MongoDB, "8.0.4", 27017},
		{"our/backup", "PG_VERSION=16.1", "", "", 0}, // built on the image, opens nothing
		{"our/app", "", "", "", 5432},
		{"postgres-exporter:1", "", "", "", 9187},
	} {
		k, ok := Recognise(x.image, strings.Fields(x.env), func(p int) bool { return p == x.port })
		if ok != (x.kind != "") || k.Kind != x.kind || k.Version != x.version {
			t.Errorf("%s: %+v", x.image, k)
		}
		if strings.Contains(strings.Join(k.Access, " "), "=") {
			t.Error("values are shown")
		}
	}
}

func TestWords(t *testing.T) {
	for in, want := range map[string]string{"--------------\nINSERT INTO people VALUES('Anna')\n--------------\n\nERROR 1064 at line 3": "ERROR 1064 at line 3", "pg_dump: error": "pg_dump: error", "": ""} {
		if got := Words(in); got != want {
			t.Errorf("%q", got)
		}
	}
}

func TestComplete(t *testing.T) {
	if Complete(MySQL, []byte("INSERT INTO x")) || Complete(MariaDB, nil) || !Complete(MySQL, []byte("\n-- Dump completed on 2026-01-01")) || !Complete(Postgres, nil) {
		t.Error("the end of a copy is judged wrongly")
	}
}
