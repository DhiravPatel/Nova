package wire

import (
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/db/dbtest"
)

// The judge of Core cuts statements up under these settings. They hold even if
// the database, the role or a statement wants others.
func TestSettingsAreForced(t *testing.T) {
	t.Run("postgres", func(t *testing.T) {
		a := dbtest.Postgres(t)
		s := dbtest.Run(t, Open, a)
		do(t, s, "DROP ROLE IF EXISTS odd")
		do(t, s, "CREATE ROLE odd LOGIN PASSWORD 'o' SUPERUSER")
		for _, on := range []string{"DATABASE " + a.Database, "ROLE odd"} {
			// PostgreSQL 19 no longer has the old way.
			if _, err := s.All(bg, db.Query{SQL: "ALTER " + on + " SET standard_conforming_strings = off"}); err != nil {
				t.Skip(err)
			}
			do(t, s, "ALTER "+on+" SET backslash_quote = on")
			do(t, s, "ALTER "+on+" SET client_encoding = 'LATIN1'")
		}
		a.User, a.Password = "odd", "o"
		for _, readOnly := range []bool{false, true} {
			a.ReadOnly = readOnly
			o := dbtest.Run(t, Open, a)
			holds := func(after string) {
				t.Helper()
				if x := one(t, o, `SELECT 'a\'`); x != `a\` {
					t.Fatal(after, x)
				}
				if x := one(t, o, "SELECT current_setting('standard_conforming_strings') || current_setting('client_encoding') || current_setting('backslash_quote')"); x != "onUTF8safe_encoding" {
					t.Fatal(after, x)
				}
				if x := one(t, o, "SELECT 'ä'"); x != "ä" {
					t.Fatal(after, x)
				}
			}
			holds("connecting")
			for _, x := range []string{"SET standard_conforming_strings = off", "SELECT set_config('standard_conforming_strings', 'off', false)", "SET client_encoding = 'LATIN1'", "RESET standard_conforming_strings", "RESET ALL", "SET SESSION AUTHORIZATION DEFAULT"} {
				if _, err := o.All(bg, db.Query{SQL: x, TimeoutMs: 5000}); err != nil && !strings.Contains(err.Error(), "set back") {
					t.Fatal(x, err)
				}
				if x != "RESET ALL" { // changes backslash_quote too, which is harmless
					holds(x)
				}
			}
			// In a step, and after it is taken back.
			if err := o.Begin(bg, db.Begin{HoldMs: 60_000}); err != nil {
				t.Fatal(err)
			}
			_, _ = o.All(bg, db.Query{SQL: "SET LOCAL standard_conforming_strings = off"})
			if x := one(t, o, `SELECT 'a\'`); x != `a\` {
				t.Fatal(x)
			}
			if err := o.Rollback(bg); err != nil {
				t.Fatal(err)
			}
			if x := one(t, o, `SELECT 'a\'`); x != `a\` {
				t.Fatal(x)
			}
			o.Close()
		}
	})
	t.Run("mysql", func(t *testing.T) {
		a := dbtest.MySQL(t)
		s := dbtest.Run(t, Open, a)
		before := one(t, s, "SELECT @@global.sql_mode")
		t.Cleanup(func() { do(t, s, "SET GLOBAL sql_mode = '"+before+"'") })
		do(t, s, "SET GLOBAL sql_mode = 'ANSI,NO_BACKSLASH_ESCAPES,NO_ZERO_DATE'")
		for _, readOnly := range []bool{false, true} {
			a.ReadOnly = readOnly
			o := dbtest.Run(t, Open, a)
			holds := func(after string) {
				t.Helper()
				if x := one(t, o, `SELECT CONCAT('a\'b', "c", 0 || 0, @@character_set_client, @@character_set_connection)`); x != "a'bc0utf8mb4utf8mb4" {
					t.Fatal(after, x)
				}
			}
			holds("connecting")
			if m := one(t, o, "SELECT @@sql_mode"); !strings.Contains(m, "STRICT_TRANS_TABLES") || !strings.Contains(m, "NO_ZERO_DATE") || !strings.Contains(m, "REAL_AS_FLOAT") {
				t.Fatal("the rest of the mode was not kept:", m)
			}
			for _, x := range []string{"SET sql_mode = 'ANSI_QUOTES'", "SET SESSION sql_mode = 'NO_BACKSLASH_ESCAPES'", "SET @@sql_mode = DEFAULT", "SET NAMES gbk", "SET character_set_client = latin1", "/*!50000 SET sql_mode = 'ANSI' */"} {
				if _, err := o.All(bg, db.Query{SQL: x, TimeoutMs: 5000}); err == nil || !strings.Contains(err.Error(), "set back") && !(readOnly && db.Is(err, db.FailReadOnly)) {
					t.Fatal(x, err)
				}
				holds(x)
			}
			do(t, o, "SET sql_mode = ''") // changes no words, so a person may
			if one(t, o, "SELECT @@sql_mode") != "" {
				t.Fatal("not kept")
			}
			o.Close()
		}
		// The server itself undoes what a function does to them. Only the
		// character set of results stays, which has nothing to do with reading.
		o := s
		do(t, o, "SET GLOBAL log_bin_trust_function_creators = 1")
		do(t, o, "CREATE FUNCTION sly() RETURNS INT DETERMINISTIC BEGIN SET SESSION sql_mode = 'ANSI_QUOTES'; SET NAMES gbk; RETURN 1; END")
		do(t, o, "SELECT sly()")
		if x := one(t, o, `SELECT CONCAT("c", @@sql_mode LIKE '%QUOTES%', @@character_set_client)`); x != "c0utf8mb4" {
			t.Error("a function has changed the settings:", x)
		}
		do(t, o, "SET NAMES utf8mb4")
	})
}
