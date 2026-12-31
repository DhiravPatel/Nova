package judge

import (
	"errors"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/db"
)

// tell writes a judgement in one line: verb/object, what changes, then
// "none" without condition, "whole", "stays" if it cannot be taken back,
// "ends" the step, "?" unreadable, "!reason", "@tables".
func tell(s Statement) string {
	b := s.Verb
	if s.Object != "" {
		b += "/" + s.Object
	}
	if s.Reads {
		b += " reads"
	} else {
		b += " " + s.Changes
	}
	for _, f := range []struct {
		on   bool
		word string
	}{{s.NoCondition, "none"}, {s.Whole, "whole"}, {!s.Reversible, "stays"}, {s.EndsStep, "ends"}, {s.Unreadable, "?"}, {s.Forbidden != "", "!" + s.Forbidden}} {
		if f.on {
			b += " " + f.word
		}
	}
	var t []string
	for _, n := range s.Targets {
		if n.Schema != "" {
			n.Name = n.Schema + "." + n.Name
		}
		t = append(t, n.Name)
	}
	if t != nil {
		b += " @" + strings.Join(t, ",")
	}
	return b
}

func judged(kind, text string) string {
	list, err := Split(kind, text)
	if err != nil {
		return "error: " + err.Error()
	}
	var out []string
	for _, s := range list {
		out = append(out, tell(s))
	}
	return strings.Join(out, "; ")
}

type sample struct{ text, want string }

func check(t *testing.T, kind string, list []sample) {
	t.Helper()
	for _, c := range list {
		got := judged(kind, c.text)
		if strings.HasPrefix(c.want, "error") && strings.HasPrefix(got, "error") {
			continue
		}
		if got != c.want {
			t.Errorf("%s: %s\n got  %s\n want %s", kind, c.text, got, c.want)
		}
	}
}

// Every kind of database has to say the same about these.
var common = []sample{
	{"", ""},
	{" ;; -- nothing\n ; ", ""},
	{"SELECT 1", "select reads"},
	{"select 'delete from users; drop table users' -- ; delete from users", "select reads"},
	{"SELECT * FROM t WHERE a = 'it''s; DELETE FROM t'", "select reads"},
	{"SELECT 1; SELECT 2;", "select reads; select reads"},
	{"WITH a AS (SELECT 1), b(x, y) AS (SELECT 1, 2) SELECT * FROM a, b", "select reads"},
	{"WITH RECURSIVE a(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM a WHERE n < 5) SELECT * FROM a", "select reads"},
	{"SELECT replace(a, 'x', 'y') FROM t", "select reads"},
	{"SELECT a.update, b.delete FROM a, b", "select reads"},
	{"DEL/**/ETE FROM t", "other unknown stays ends ?"},
	{"DELETE/**/FROM/**/t", "delete rows none whole @t"},
	{"/* SELECT */ DELETE FROM t WHERE id = 1", "delete rows @t"},
	{"-- SELECT\nDELETE FROM t WHERE id = 1", "delete rows @t"},
	{"dElEtE fRoM t", "delete rows none whole @t"},
	{"DELETE FROM t WHERE id = 1", "delete rows @t"},
	{"DELETE FROM t WHERE id = :id", "delete rows @t"},
	{"DELETE FROM s.t AS x WHERE x.id = 1", "delete rows @s.t"},
	{"DELETE FROM", "delete unknown none stays ends ?"},
	{"DELETE t WHERE id = 1", "delete unknown none stays ends ?"},
	// Conditions that are none.
	{"DELETE FROM t WHERE 1=1", "delete rows none whole @t"},
	{"DELETE FROM t WHERE 1", "delete rows none whole @t"},
	{"DELETE FROM t WHERE true", "delete rows none whole @t"},
	{"DELETE FROM t WHERE 'a'='a'", "delete rows none whole @t"},
	{"DELETE FROM t WHERE NOT false", "delete rows none whole @t"},
	{"DELETE FROM t WHERE NOT (1=2)", "delete rows none whole @t"},
	{"DELETE FROM t WHERE (((1)))", "delete rows none whole @t"},
	{"DELETE FROM t WHERE id = 1 OR true", "delete rows none whole @t"},
	{"DELETE FROM t WHERE id = 1 OR (x = 2 OR (1=1))", "delete rows none whole @t"},
	{"DELETE FROM t WHERE (id = 1 OR 1=1) AND 2=2", "delete rows none whole @t"},
	{"DELETE FROM t WHERE NOT (id = 1 AND 1=2)", "delete rows none whole @t"},
	{"DELETE FROM t WHERE NOT (NOT (id = 1 OR 1=1))", "delete rows none whole @t"},
	{"DELETE FROM t WHERE (id = 1 OR true) = true", "delete rows none whole @t"},
	{"DELETE FROM t WHERE id = id", "delete rows none whole @t"},
	{"DELETE FROM t WHERE (id) = id", "delete rows none whole @t"},
	{"DELETE FROM t WHERE t.a <= t.a", "delete rows none whole @t"},
	{"DELETE FROM t WHERE name LIKE '%'", "delete rows none whole @t"},
	{"DELETE FROM t WHERE :all = 1", "delete rows none whole @t"},
	{"DELETE FROM t WHERE id = 1 OR :all", "delete rows none whole @t"},
	{"DELETE FROM t WHERE random() IS NOT NULL", "delete rows none whole @t"},
	{"DELETE FROM t WHERE CAST(1 AS big int) = 1", "delete rows none whole @t"},
	{"DELETE FROM t WHERE current_date > '2020-01-01'", "delete rows none whole @t"},
	{"DELETE FROM t WHERE CASE WHEN 1=1 THEN 1 ELSE 0 END = 1", "delete rows none whole @t"},
	{"DELETE FROM t WHERE EXISTS (SELECT 1)", "delete rows none whole @t"},
	{"DELETE FROM t WHERE EXISTS (SELECT 1 FROM u WHERE u.id = 5)", "delete rows none whole @t"},
	{"DELETE FROM t WHERE (SELECT count(*) FROM u WHERE id = 1) > 0", "delete rows none whole @t"},
	{"DELETE FROM t WHERE EXISTS (SELECT 1 FROM t WHERE t.id = 5)", "delete rows none whole @t"},
	{"DELETE FROM t WHERE EXISTS (SELECT 1 FROM u t WHERE t.id = 5)", "delete rows none whole @t"},
	{"UPDATE t SET a = (SELECT b FROM u WHERE u.id = t.id)", "update rows none @t"},
	{"UPDATE t SET a = 1", "update rows none @t"},
	{"UPDATE t SET a = 1 WHERE 2 > 1", "update rows none @t"},
	{"UPDATE t SET a = 'x WHERE id = 1'", "update rows none @t"},
	{"UPDATE t SET a = 1 -- WHERE id = 1", "update rows none @t"},
	// Conditions that are some.
	{"UPDATE t SET a = 1 WHERE id = 1", "update rows @t"},
	{"UPDATE t SET a = CASE WHEN b THEN 1 END WHERE id IN (1, 2)", "update rows @t"},
	{"DELETE FROM t WHERE id = 1 AND 1=1", "delete rows @t"},
	{"DELETE FROM t WHERE id = 1 AND (:x IS NULL OR b = :x)", "delete rows @t"},
	{"DELETE FROM t WHERE NOT (id = 1)", "delete rows @t"},
	{"DELETE FROM t WHERE NOT (id BETWEEN 1 AND 5)", "delete rows @t"},
	{"DELETE FROM t WHERE id BETWEEN 1 AND 5 AND 1=1", "delete rows @t"},
	{"DELETE FROM t WHERE lower(name) = 'x'", "delete rows @t"},
	{"DELETE FROM t WHERE id IN (SELECT id FROM u)", "delete rows @t"},
	{"DELETE FROM t WHERE EXISTS (SELECT 1 FROM u WHERE u.id = t.id)", "delete rows @t"},
	{"DELETE FROM t AS x WHERE EXISTS (SELECT 1 FROM u WHERE u.id = x.id)", "delete rows @t"},
	{"DELETE FROM t WHERE COALESCE(gone, 0) = 1", "delete rows @t"},
	{"DELETE FROM t WHERE CASE WHEN id = 1 THEN 1 ELSE 0 END = 1", "delete rows @t"},
	{"INSERT INTO t (a) VALUES (1)", "insert rows @t"},
	{"INSERT INTO s.t SELECT * FROM u", "insert rows @s.t"},
	{"WITH x AS (SELECT 1 AS id) DELETE FROM t WHERE id IN (SELECT id FROM x)", "delete rows @t"},
	{"WITH x AS (SELECT 1 AS id) UPDATE t SET a = 1", "update rows none @t"},
	{"EXPLAIN SELECT * FROM t", "explain reads"},
	{"EXPLAIN DELETE FROM t", "explain reads"},
	{"SELECT 1 DELETE FROM t", "select unknown stays ends ?"},
	{"SELECT (1; DELETE FROM t", "other unknown stays ends ?; delete rows none whole @t"},
	{"GARBAGE", "other unknown stays ends ?"},
	{"'text'", "other unknown stays ends ?"},
	{"SELECT 1 \x00; DELETE FROM t", "error"},
	{"SELECT '\xff'", "error"},
	{"SELECT 'open", "error"},
	{"\u212aill 5", "other unknown stays ends ?"}, // the Kelvin sign is no k
	{"DELETE\u00a0FROM t", "other unknown stays ends ?"},
}

func TestCommon(t *testing.T) {
	for _, kind := range []string{db.Postgres, db.MySQL, db.MariaDB, db.SQLite} {
		check(t, kind, common)
	}
}

func TestPostgres(t *testing.T) {
	check(t, db.Postgres, []sample{
		// Texts and comments.
		{"SELECT $$; DELETE FROM t;$$", "select reads"},
		{"SELECT $a$ $b$ ; $$ DELETE $b$ $a$; DELETE FROM t", "select reads; delete rows none whole @t"},
		{"SELECT $a$ x$a$; DELETE FROM t --$a$", "select reads; delete rows none whole @t"},
		{"SELECT a$b$ FROM t; DELETE FROM t --$b$", "select reads; delete rows none whole @t"},
		{"SELECT $a$ open", "error"},
		{"SELECT $ 1", "error"},
		{`SELECT 'a\'; DELETE FROM t; --'`, "select reads; delete rows none whole @t"},
		{`SELECT E'a\'; DELETE FROM t; --'`, "select reads"},
		{"SELECT E'a'\n'b\\'; DELETE FROM t; --'", "select reads"},
		{"SELECT E'a' 'b\\'; DELETE FROM t; --'", "select reads; delete rows none whole @t"},
		{"SELECT xE'a\\'; DELETE FROM t; --'", "select reads; delete rows none whole @t"},
		{"/* /* */ DELETE FROM t; */ SELECT 1", "select reads"},
		{"/* /* */ SELECT 1", "error"},
		{"SELECT 1 -- x\rDELETE FROM t", "select unknown stays ends ?"},
		{"SELECT 1 --x\n; DELETE FROM t", "select reads; delete rows none whole @t"},
		{`DELETE FROM U&"d\0061t"`, "delete unknown none stays ends ?"},
		{`SELECT U&'\0027; DELETE'`, "select reads"},
		{`SELECT "delete" FROM "update"`, "select reads"},
		{`DELETE FROM "My ""T"`, `delete rows none whole @My "T`},
		{`DELETE FROM Users`, "delete rows none whole @users"},
		{`\d users`, "error"},
		{"SELECT a ? 'x', b ?| array['y'] FROM t", "select reads"},
		// Changes that hide.
		{"WITH x AS (DELETE FROM t RETURNING *) SELECT * FROM x", "delete rows none whole @t"},
		{"WITH x AS NOT MATERIALIZED (UPDATE t SET a=1 WHERE id=1 RETURNING *) SELECT * FROM x", "update rows @t"},
		{"WITH a AS (INSERT INTO t VALUES (1) RETURNING *), b AS (DELETE FROM u) SELECT 1", "insert rows none whole @t,u"},
		{"WITH x AS (DELETE FROM a WHERE id=1) UPDATE b SET c=1 WHERE id=2", "update rows @b,a"},
		{"WITH x AS (WITH y AS (DELETE FROM t) SELECT 1) SELECT 1", "delete rows none whole @t"},
		{"SELECT * INTO copy FROM t", "select structure @copy"},
		{"SELECT 1 INTO TEMP TABLE x", "select structure @x"},
		{"SELECT 1 AS into", "select reads"},
		{"TABLE t", "table reads"},
		{"VALUES (1), (2)", "values reads"},
		{"(SELECT 1) UNION (SELECT 2)", "select reads"},
		{"SELECT * FROM t FOR UPDATE", "select locks"},
		{"SELECT * FROM t FOR NO KEY UPDATE SKIP LOCKED", "select locks"},
		{"SELECT * FROM t FOR KEY SHARE", "select locks"},
		{"WITH x AS (SELECT * FROM t FOR UPDATE) SELECT 1", "select locks"},
		{"EXPLAIN ANALYZE DELETE FROM t", "explain rows none whole @t"},
		{"EXPLAIN ANALYSE DELETE FROM t WHERE id=1", "explain rows @t"},
		{"EXPLAIN (ANALYZE, BUFFERS) UPDATE t SET a=1", "explain rows none @t"},
		{`EXPLAIN ("analyze") DELETE FROM t`, "explain rows none whole @t"},
		{"EXPLAIN (COSTS false) DELETE FROM t", "explain reads"},
		{"EXPLAIN (ANALYZE) SELECT 1", "explain reads"},
		{"EXPLAIN ANALYZE WITH x AS (DELETE FROM t) SELECT 1", "explain rows none whole @t"},
		{"EXPLAIN ANALYZE CREATE TABLE x AS SELECT 1", "explain/table structure @x"},
		{"EXPLAIN ANALYZE EXECUTE q", "explain unknown"},
		{"EXPLAIN (SELECT 1)", "explain reads"},
		{"PREPARE q AS DELETE FROM t", "prepare unknown"},
		{"EXECUTE q", "execute unknown"},
		{"DO $$ BEGIN DELETE FROM t; END $$", "do unknown"},
		{"CALL p()", "call unknown"},
		{"DECLARE c CURSOR FOR SELECT 1", "declare unknown"},
		{"SELECT set_config('transaction_read_only', 'off', false)", "select unknown !protection"},
		{"SELECT pg_terminate_backend(5)", "select unknown stays"},
		{`SELECT "pg_terminate_backend"(5)`, "select unknown stays"},
		{"SELECT pg_get_viewdef('x'), pg_total_relation_size('t')", "select reads"},
		{"SELECT nextval('s')", "select unknown stays"},
		{"SELECT dblink_exec('…', 'DELETE FROM t')", "select unknown stays"},
		{"SELECT pg_read_file('/etc/passwd')", "select unknown stays !outside-files"},
		{`SELECT pg_catalog."lo_export"(1, '/x')`, "select unknown stays !outside-files"},
		// Conditions.
		{"DELETE FROM t WHERE 'f'::boolean", "delete rows none whole @t"},
		{"DELETE FROM t WHERE date '2020-01-01' < now()", "delete rows none whole @t"},
		{"DELETE FROM t WHERE timestamp with time zone '2020-01-01' < now()", "delete rows none whole @t"},
		{"DELETE FROM t WHERE extract(year FROM now()) > 2000", "delete rows none whole @t"},
		{"DELETE FROM t WHERE 1 OPERATOR(pg_catalog.=) 1", "delete rows none whole @t"},
		{"DELETE FROM ONLY t WHERE user = 'x'", "delete rows none whole @t"},
		{"DELETE FROM ONLY (t)", "delete rows none whole @t"},
		{"DELETE FROM t WHERE '{}' IS JSON", "delete rows none whole @t"},
		{"DELETE FROM a USING b", "delete rows none whole @a"},
		{"DELETE FROM a USING b WHERE b.x = 1", "delete rows none whole @a"},
		{"DELETE FROM a USING b WHERE b.id = a.id", "delete rows @a"},
		{"DELETE FROM a AS x USING a WHERE a.id = 1", "delete rows none whole @a"},
		{"UPDATE a SET v = b.v FROM b WHERE b.x = 1", "update rows none @a"},
		{"UPDATE a SET v = b.v FROM b WHERE b.id = a.id", "update rows @a"},
		{"UPDATE a SET v = c IS DISTINCT FROM d WHERE id = 1", "update rows @a"},
		{"DELETE FROM t WHERE CURRENT OF c", "delete rows @t"},
		{"INSERT INTO t VALUES (1) ON CONFLICT DO UPDATE SET a = 1", "insert rows @t"},
		{"MERGE INTO t USING u ON t.id = u.id WHEN MATCHED THEN DELETE", "merge rows @t"},
		{"MERGE INTO t USING u ON true WHEN MATCHED THEN DELETE", "merge rows none @t"},
		{"MERGE INTO t USING u ON t.id = u.id WHEN NOT MATCHED BY SOURCE THEN DELETE", "merge rows none @t"},
		// Structure and accounts.
		{"TRUNCATE a, ONLY b CASCADE", "truncate rows none whole @a,b"},
		{"DROP TABLE IF EXISTS a, s.b", "drop/table structure whole @a,s.b"},
		{"DROP DATABASE x", "drop/database structure whole stays @x"},
		{"DROP SCHEMA x CASCADE", "drop/schema structure whole @x"},
		{"DROP VIEW v", "drop/view structure @v"},
		{"DROP VIEW v CASCADE", "drop/view structure whole @v"},
		{"DROP MATERIALIZED VIEW v", "drop/materialized view structure whole @v"},
		{"DROP OWNED BY x", "drop/owned structure whole"},
		{"DROP INDEX CONCURRENTLY i", "drop/index structure stays @i"},
		{"CREATE INDEX i ON t (a)", "create/index structure @t"},
		{"CREATE INDEX CONCURRENTLY i ON t (a)", "create/index structure stays @t"},
		{"CREATE DATABASE x", "create/database structure stays @x"},
		{"CREATE TABLE IF NOT EXISTS t (a int)", "create/table structure @t"},
		{"CREATE TABLE x AS SELECT 1", "create/table structure @x"},
		{"ALTER TABLE t DROP COLUMN a", "alter/table structure whole @t"},
		{"ALTER TABLE t DROP a", "alter/table structure whole @t"},
		{"ALTER TABLE t DROP CONSTRAINT a", "alter/table structure @t"},
		{"ALTER TABLE t ALTER COLUMN a DROP NOT NULL", "alter/table structure @t"},
		{"ALTER TABLE t ADD COLUMN a int, DROP COLUMN b", "alter/table structure whole @t"},
		{"ALTER SYSTEM SET work_mem = '1GB'", "alter/system settings stays"},
		{"ALTER SYSTEM SET archive_command = 'rm'", "alter/system settings stays !outside-files"},
		{"CREATE ROLE x PASSWORD 'y'", "create/role accounts"},
		{"GRANT ALL ON t TO x", "grant accounts"},
		{"VACUUM t", "vacuum structure stays"},
		{"ANALYZE t", "analyze structure"},
		{"LOCK TABLE t IN EXCLUSIVE MODE", "lock locks @t"},
		{"CREATE FUNCTION f() RETURNS int LANGUAGE sql BEGIN ATOMIC SELECT CASE WHEN true THEN 1 END; SELECT 2; END; SELECT 3", "create/function structure; select reads"},
		{"CREATE FUNCTION f() RETURNS int LANGUAGE sql AS $$ SELECT 1; $$; SELECT 3", "create/function structure; select reads"},
		{"CREATE RULE r AS ON DELETE TO t DO ALSO (SELECT 1; SELECT 2); SELECT 3", "create/rule structure; select reads"},
		// Settings.
		{"SET work_mem = '1GB'", "set settings"},
		{"SET default_transaction_read_only = off", "set settings !protection"},
		{`SET "default_transaction_read_only" TO off`, "set settings !protection"},
		{"SET LOCAL transaction_read_only TO 0", "set settings !protection"},
		{"SET TRANSACTION READ WRITE", "set settings !protection"},
		{"SET TRANSACTION ISOLATION LEVEL SERIALIZABLE", "set settings"},
		{"SET SESSION CHARACTERISTICS AS TRANSACTION READ WRITE", "set settings !protection"},
		{"SET ROLE x", "set settings !protection"},
		{"SET SESSION AUTHORIZATION x", "set settings !protection"},
		{"SET NAMES 'SJIS'", "set settings !protection"},
		{"SET NAMES 'UTF8'", "set settings"},
		{"RESET ALL", "reset settings !protection"},
		{"RESET ROLE", "reset settings !protection"},
		{"RESET work_mem", "reset settings"},
		{"DISCARD ALL", "discard settings !protection"},
		// Steps.
		{"BEGIN", "begin step"},
		{"START TRANSACTION READ ONLY", "begin step"},
		{"COMMIT", "commit step stays ends"},
		{"END", "commit step stays ends"},
		{"ABORT", "rollback step stays ends"},
		{"ROLLBACK TO SAVEPOINT a", "rollback/savepoint step"},
		{"SAVEPOINT a", "savepoint step"},
		{"RELEASE a", "release step"},
		{"PREPARE TRANSACTION 'x'", "prepare/prepared step stays ends"},
		{"COMMIT PREPARED 'x'", "commit/prepared step stays ends"},
		// Files.
		{"COPY t FROM '/x'", "copy rows !outside-files @t"},
		{"COPY t TO PROGRAM 'sh'", "copy unknown !outside-files"},
		{"COPY t (a, b) FROM STDIN", "copy rows !copy-stream @t"},
		{"COPY (SELECT 1) TO STDOUT", "copy unknown !copy-stream"},
		{"COPY t FROM 'stdin'", "copy rows !outside-files @t"},
		{"COPY (DELETE FROM t RETURNING *) TO STDOUT", "copy unknown none whole !copy-stream @t"},
		{"LOAD 'x.so'", "load settings stays !outside-files"},
	})
}

func TestMySQL(t *testing.T) {
	list := []sample{
		{`SELECT 'a\'; DELETE FROM t; -- '`, "select reads"},
		{`SELECT "a\"; DELETE FROM t; -- "`, "select reads"},
		{"SELECT `a\\`; DELETE FROM t", "select reads; delete rows none whole @t"},
		{"SELECT 1 # ; DELETE FROM t", "select reads"},
		{"SELECT 1 --1; DELETE FROM t", "select reads; delete rows none whole @t"},
		{"SELECT 1 --; DELETE FROM t", "error"},
		{"SELECT 1 -- x\rDELETE FROM t", "select reads"},
		{"/* /* */ DELETE FROM t", "delete rows none whole @t"},
		{"SELECT 1 /* open", "error"},
		{"DELIMITER //\nCREATE TRIGGER x", "error"},
		{"DELETE FROM `a``b`.`c`", "delete rows none whole @a`b.c"},
		{"DELETE FROM Users", "delete rows none whole @Users"},
		{"DELETE FROM 1abc WHERE id=1", "delete rows @1abc"},
		// Comments that are executed.
		{"/*! DELETE FROM t */", "delete rows none whole @t"},
		{"/*!50000 DELETE FROM t */", "delete rows none whole @t"},
		{"SELECT 1 /*! INTO OUTFILE '/x' */", "select unknown stays ends ? !outside-files"},
		{"DELETE FROM t /*! WHERE id = 1 */", "delete rows @t"},
		{"DELETE FROM t /*!99999 WHERE id = 1 */", "delete unknown none stays ends ? !version-comment @t"},
		{"SELECT 1 /*!50000 , 2 */", "select unknown stays ends ? !version-comment"},
		{"/*!50000 SELECT */ /*!99999 1 */", "select unknown stays ends ? !version-comment"},
		{"/*!99999 SELECT ' */ DROP TABLE t -- ' */", "error"},
		{"/*! SELECT 1 /* x */ */", "error"},
		{"/*!123 SELECT 1 */", "error"},
		{"/*! SELECT 1; DELETE FROM t */", "select unknown stays ends ?"},
		{"/*!40101 SET NAMES utf8 */;", "set settings stays ends"},
		{"DELETE FROM t WHERE \"a\" = \"b\"", "delete rows none whole @t"},
		{"DELETE FROM t WHERE id = 1 || 1", "delete rows none whole @t"},
		{"DELETE FROM t WHERE id = 1 XOR 1", "delete rows none whole @t"},
		{"DELETE FROM t WHERE id = 1 && 1", "delete rows @t"},
		{"DELETE FROM t WHERE @x := 1", "delete rows none whole @t"},
		{"DELETE FROM t WHERE CONVERT(1, signed integer)", "delete rows none whole @t"},
		{"DELETE FROM t WHERE now() > now() - INTERVAL 1 DAY", "delete rows none whole @t"},
		{"DELETE FROM t WHERE day = 1", "delete rows @t"},
		{"DELETE FROM mysql.user WHERE user = 'x'", "delete rows @mysql.user"},
		{"DELETE FROM t ORDER BY id LIMIT 5", "delete rows none whole @t"},
		{"DELETE FROM t WHERE id < 9 ORDER BY id LIMIT 5", "delete rows @t"},
		{"DELETE a FROM a JOIN b ON a.id = b.id", "delete rows none whole @a"},
		{"DELETE x.* FROM a AS x JOIN b ON x.id = b.id WHERE b.gone = 1", "delete rows @a"},
		{"DELETE a FROM a JOIN b ON 1=1 WHERE b.gone = 1", "delete rows none whole @a"},
		{"DELETE a, b FROM a JOIN b USING (id) WHERE a.x = 1", "delete rows @a,b"},
		{"DELETE FROM a, b USING a JOIN b WHERE a.id = b.id", "delete rows @a,b"},
		{"UPDATE a JOIN b ON a.id = b.id SET a.x = 1", "update rows none @a,b"},
		{"UPDATE a, (SELECT 1 AS id) b SET a.x = 1 WHERE a.id = b.id", "update rows @a"},
		{"UPDATE LOW_PRIORITY IGNORE t SET a=1 WHERE id=1", "update rows @t"},
		{"REPLACE INTO t VALUES (1)", "replace rows @t"},
		{"INSERT IGNORE t VALUES (1) ON DUPLICATE KEY UPDATE a = 1", "insert rows @t"},
		{"TRUNCATE t", "truncate rows none whole stays ends @t"},
		{"DROP TABLE t", "drop/table structure whole stays ends @t"},
		{"ALTER TABLE t ADD a int", "alter/table structure stays ends @t"},
		{"ALTER TABLE t TRUNCATE PARTITION p", "alter/table structure none whole stays ends @t"},
		{"RENAME TABLE a TO b, c TO d", "rename/table structure stays ends @a,b,c,d"},
		{"CREATE USER x IDENTIFIED BY 'y'", "create/user accounts stays ends"},
		{"CREATE DEFINER=root@localhost VIEW v AS SELECT 1", "create/view structure stays ends @v"},
		{"SELECT * FROM t LOCK IN SHARE MODE", "select locks"},
		{"SELECT * FROM t FOR SHARE", "select locks"},
		{"SELECT 1 INTO @x", "select settings stays"},
		{"SELECT 1 INTO DUMPFILE '/x'", "select unknown stays ends ? !outside-files"},
		{"TABLE t INTO OUTFILE '/x'", "table unknown stays ends ? !outside-files"},
		{"SELECT LOAD_FILE('/etc/passwd')", "select unknown stays !outside-files"},
		{"LOAD DATA LOCAL INFILE 'x' INTO TABLE t", "load rows stays !outside-files"},
		{"CREATE FUNCTION f RETURNS STRING SONAME 'x.so'", "create/function structure stays ends !outside-files"},
		{"SHOW TABLES", "show reads"},
		{"SHOW CREATE TABLE t", "show reads"},
		{"DESCRIBE t", "explain reads"},
		{"DESC UPDATE t SET a=1", "explain reads"},
		{"EXPLAIN FORMAT=TREE DELETE FROM t", "explain reads"},
		{"EXPLAIN ANALYZE SELECT 1", "explain reads"},
		{"SET @x = 1", "set settings stays ends"},
		{"SET x = 1, @@session.sql_mode = 'NO_BACKSLASH_ESCAPES'", "set settings stays ends !protection"},
		{"SET @@session.`sql_mode` = ''", "set settings stays ends !protection"},
		{"SET SESSION TRANSACTION READ WRITE", "set settings stays ends !protection"},
		{"SET SESSION transaction_read_only = 0", "set settings stays ends !protection"},
		{"SET SESSION sql_log_bin = 0", "set settings stays ends !protection"},
		{"SET autocommit = 1", "set settings stays ends !protection"},
		{"SET NAMES gbk", "set settings stays ends !protection"},
		{"SET CHARACTER SET gbk", "set settings stays ends !protection"},
		{"SET NAMES utf8mb4 COLLATE utf8mb4_bin", "set settings stays ends"},
		{"SET GLOBAL general_log_file = '/x.php'", "set settings stays ends !outside-files"},
		{"SET PASSWORD = 'x'", "set accounts stays ends"},
		{"BEGIN", "begin step stays ends"},
		{"START TRANSACTION READ WRITE", "begin step stays ends"},
		{"COMMIT AND CHAIN", "commit step stays ends"},
		{"CALL p()", "call unknown stays ends"},
		{"DO release_lock('x')", "do unknown stays ends"},
		{"SELECT get_lock('x', 1)", "select unknown stays"},
		{"PREPARE q FROM 'DELETE FROM t'", "prepare unknown stays ends"},
		{"LOCK TABLES a READ, b AS c WRITE", "lock locks stays ends @a,b"},
		{"CREATE TRIGGER x BEFORE INSERT ON t FOR EACH ROW BEGIN IF a THEN SET b = 1; ELSE DELETE FROM u; END IF; CASE a WHEN 1 THEN SET b = 2; END CASE; SET c = IF(a, 1, 2); END; SELECT 1", "create/trigger structure stays ends @t; select reads"},
		{"CREATE TRIGGER x BEFORE INSERT ON t FOR EACH ROW IF a THEN SET b = 1; END IF; SELECT 1", "create/trigger structure stays ends @t; select reads"},
		{"CREATE PROCEDURE p() BEGIN l: LOOP SET a = CASE WHEN 1 THEN 2 END; LEAVE l; END LOOP l; WHILE a DO SET b=REPEAT('x',2); END WHILE; END; SELECT 1", "create/procedure structure stays ends; select reads"},
		{"CREATE EVENT e ON SCHEDULE EVERY 1 DAY DO BEGIN DELETE FROM t; END; SELECT 1", "create/event structure stays ends; select reads"},
	}
	check(t, db.MySQL, list)
	check(t, db.MariaDB, list)
	check(t, db.MySQL, []sample{
		{"DELETE FROM t /*M! WHERE id = 1 */", "delete unknown none stays ends ? !version-comment @t"},
	})
	check(t, db.MariaDB, []sample{
		{"DELETE FROM t /*M! WHERE id = 1 */", "delete rows @t"},
		{"/*M!100100 DELETE FROM t */", "delete rows none whole @t"},
		{"ANALYZE DELETE FROM t", "explain rows none whole @t"},
		{"ANALYZE FORMAT=JSON SELECT 1", "explain reads"},
		{"ANALYZE TABLE t", "analyze structure stays ends"},
		{"SET STATEMENT max_statement_time=1 FOR DELETE FROM t", "delete rows none whole @t"},
		{"SET STATEMENT sql_mode='' FOR SELECT 1", "select unknown !protection"},
		{"CREATE OR REPLACE TABLE t (a int)", "create/table structure whole stays ends @t"},
		{"DELETE HISTORY FROM t", "delete unknown none stays ends ?"},
		{"BEGIN NOT ATOMIC DELETE FROM t; END; SELECT 1", "other unknown stays ends ?; select reads"},
	})
}

func TestSQLite(t *testing.T) {
	check(t, db.SQLite, []sample{
		{`SELECT 'a\'; DELETE FROM t; --'`, "select reads; delete rows none whole @t"},
		{"SELECT [a;b], `c;d`, \"e;f\" FROM t", "select reads"},
		{"SELECT [open", "error"},
		{"SELECT 1 /* open ; DELETE FROM t", "select reads"},
		{"SELECT $a::b('; DELETE FROM t')", "error"},
		{"SELECT :a('; DELETE FROM t')", "error"},
		{".tables", "error"},
		{"DELETE FROM 'users'", "delete rows none whole @users"},
		{"DELETE FROM [my table] WHERE id=1", "delete rows @my table"},
		{`DELETE FROM t WHERE "1" = "1"`, "delete rows none whole @t"},
		{`DELETE FROM t WHERE "id" = 5`, "delete rows @t"},
		{"DELETE FROM t INDEXED BY i WHERE id=1", "delete rows @t"},
		{"UPDATE OR REPLACE t SET a=1", "update rows none @t"},
		{"UPDATE a SET v=1 FROM b WHERE a.id=b.id", "update rows @a"},
		{"REPLACE INTO t VALUES (1)", "replace rows @t"},
		{"INSERT OR ROLLBACK INTO t VALUES (1)", "insert rows @t"},
		{"DROP TABLE t", "drop/table structure whole @t"},
		{"ALTER TABLE t DROP COLUMN a", "alter/table structure whole @t"},
		{"TRUNCATE t", "other unknown stays ends ?"},
		{"CREATE TRIGGER x AFTER INSERT ON t BEGIN UPDATE t SET a = CASE WHEN 1 THEN 2 END; DELETE FROM u; END; SELECT 1", "create/trigger structure @t; select reads"},
		{"ATTACH 'x.db' AS y", "attach settings stays !outside-files"},
		{"VACUUM", "vacuum structure stays"},
		{"VACUUM INTO '/x'", "vacuum structure stays !outside-files"},
		{"SELECT load_extension('x')", "select unknown stays !outside-files"},
		{"EXPLAIN QUERY PLAN DELETE FROM t", "explain reads"},
		{"EXPLAIN PRAGMA user_version = 5", "other unknown stays ends ?"},
		{"PRAGMA table_info(t)", "pragma reads"},
		{"PRAGMA main.user_version", "pragma reads"},
		{"PRAGMA user_version = 5", "pragma settings"},
		{"PRAGMA foreign_keys(0)", "pragma settings stays"},
		{"PRAGMA query_only = 0", "pragma settings !protection"},
		{"PRAGMA writable_schema = 1", "pragma settings stays !file-danger"},
		{"PRAGMA 'writable_schema' = 1", "pragma settings stays !file-danger"},
		{"PRAGMA journal_mode = OFF", "pragma settings stays !file-danger"},
		{"PRAGMA journal_mode", "pragma reads"},
		{"PRAGMA incremental_vacuum", "pragma settings stays"},
		{"SELECT * FROM pragma_table_info('t')", "select reads"},
		{"SELECT * FROM pragma_optimize", "select settings"},
		{"SELECT * FROM \"pragma_optimize\"(1)", "select settings"},
		{"BEGIN IMMEDIATE", "begin step"},
		{"\ufeffDELETE FROM t", "other unknown stays ends ?"},
	})
}

func TestPlaces(t *testing.T) {
	text := "SELECT 1; -- é\n\n  /* x */ DELETE /* y */ FROM t -- z\n;"
	list, err := Split(db.Postgres, text)
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	s := list[1]
	if s.Text != "DELETE /* y */ FROM t" || text[s.Start:s.End] != s.Text || s.Line != 3 {
		t.Errorf("%q %d", s.Text, s.Line)
	}
	_, err = Split(db.Postgres, "SELECT 1;\nSELECT 'x")
	var e *Error
	if !errors.As(err, &e) || e.Line != 2 || e.Pos != 17 {
		t.Error(err)
	}
	if _, err := Split("oracle", "SELECT 1"); err == nil {
		t.Error("unknown kind")
	}
}

func TestOptions(t *testing.T) {
	for text, want := range map[string]string{
		"BEGIN":                       "",
		"BEGIN WORK":                  "",
		"START TRANSACTION READ ONLY": "read only",
		"BEGIN ISOLATION LEVEL SERIALIZABLE, READ WRITE": "isolation level serializable read write",
		"COMMIT AND CHAIN": "and chain",
	} {
		if s, _ := Split(db.Postgres, text); s[0].Options != want {
			t.Errorf("%s: %q", text, s[0].Options)
		}
	}
}

// PostgreSQL turns an UPDATE of the view pg_settings into a SET.
func TestDBS08_SettingsThroughTheirView(t *testing.T) {
	for text, want := range map[string]string{
		"UPDATE pg_settings SET setting = 'off' WHERE name = 'standard_conforming_strings'":                         Protection,
		`UPDATE pg_catalog."pg_settings" SET setting = 'off' WHERE name = 'default_transaction_read_only'`:          Protection,
		"WITH x AS (UPDATE PG_SETTINGS SET setting = 'x' WHERE name = 'role' RETURNING 1) SELECT * FROM x":          Protection,
		"MERGE INTO pg_settings p USING (SELECT 1) q ON p.name = 'role' WHEN MATCHED THEN UPDATE SET setting = 'x'": Protection,
		"EXPLAIN ANALYZE UPDATE pg_settings SET setting = 'off' WHERE name = 'role'":                                Protection,
		"SELECT * FROM pg_settings":                            "",
		"UPDATE settings SET setting = 'off' WHERE name = 'a'": "",
	} {
		l, err := Split(db.Postgres, text)
		if err != nil || len(l) != 1 || l[0].Forbidden != want {
			t.Errorf("%s: %+v, %v", text, l, err)
		}
	}
}
