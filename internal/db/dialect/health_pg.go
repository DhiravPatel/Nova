package dialect

import (
	"context"
	"encoding/json"
)

// pgStatements finds the extension that records queries.
const pgStatements = `SELECT n.nspname FROM pg_catalog.pg_extension e JOIN pg_catalog.pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'pg_stat_statements'`

func (d *lang) pgHealth(ctx context.Context, r Runner, h *Health) error {
	l, err := ask(ctx, r, `WITH a AS MATERIALIZED (SELECT state, wait_event_type, xact_start, query_start, backend_type, pid FROM pg_catalog.pg_stat_activity)
SELECT (SELECT count(*) FROM a WHERE backend_type = 'client backend'), current_setting('max_connections')::int - current_setting('superuser_reserved_connections')::int,
 (SELECT count(*) FROM a WHERE state = 'active' AND backend_type = 'client backend' AND pid <> pg_catalog.pg_backend_pid()), (SELECT count(*) FROM a WHERE wait_event_type = 'Lock'),
 (SELECT count(*) FROM a WHERE state LIKE 'idle in transaction%'),
 (SELECT coalesce(max(extract(epoch FROM clock_timestamp() - xact_start)), 0)::bigint FROM a WHERE backend_type = 'client backend' AND pid <> pg_catalog.pg_backend_pid()),
 (SELECT coalesce(max(extract(epoch FROM clock_timestamp() - query_start)), 0)::bigint FROM a WHERE state = 'active' AND backend_type = 'client backend' AND pid <> pg_catalog.pg_backend_pid()),
 s.blks_hit::float8 / nullif(s.blks_hit + s.blks_read, 0), s.xact_commit, s.xact_rollback, s.deadlocks, pg_catalog.pg_database_size(s.datid), pg_catalog.pg_is_in_recovery()::int,
 CASE WHEN pg_catalog.pg_is_in_recovery() THEN CASE WHEN pg_catalog.pg_last_wal_receive_lsn() = pg_catalog.pg_last_wal_replay_lsn() THEN 0 ELSE extract(epoch FROM clock_timestamp() - pg_catalog.pg_last_xact_replay_timestamp())::bigint END END,
 to_char(pg_catalog.pg_postmaster_start_time() AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
 (SELECT max(greatest(age(d.datfrozenxid) / 2147483648.0, mxid_age(d.datminmxid) / 2147483648.0)) FROM pg_catalog.pg_database d),
 (current_setting('pg_stat_statements.max', true) IS NOT NULL)::int
FROM pg_catalog.pg_stat_database s WHERE s.datname = current_database()`)
	if err != nil {
		return err
	}
	if len(l) == 0 {
		return nil
	}
	x := l[0]
	h.Connections, h.ConnectionsMax, h.Active, h.Waiting, h.OpenIdle = int(number(x[0])), int(number(x[1])), int(number(x[2])), int(number(x[3])), int(number(x[4]))
	h.OldestOpenSec, h.LongestSec, h.Hit = number(x[5]), number(x[6]), fraction(x[7])
	h.Commits, h.Rollbacks, h.Deadlocks, h.Bytes = number(x[8]), number(x[9]), number(x[10]), number(x[11])
	h.Follows, h.DelaySec, h.StartedAt = yes(x[12]), number(x[13]), x[14]
	h.Counters = append(h.Counters, Counter{What: "transactions", Used: fraction(x[15])})
	if yes(x[16]) {
		if l, err = ask(ctx, r, pgStatements); err != nil {
			return err
		}
		h.SlowKnown = len(l) > 0
	}

	// Small tables have a large share quickly; that means nothing.
	l, err = ask(ctx, r, `SELECT schemaname, relname, n_dead_tup::float8 / (n_live_tup + n_dead_tup) FROM pg_catalog.pg_stat_user_tables WHERE n_dead_tup > 1000 ORDER BY 3 DESC LIMIT 1`)
	if err != nil {
		return err
	}
	h.Dead = 0
	if len(l) > 0 {
		h.Dead, h.DeadTable = fraction(l[0][2]), &Name{l[0][0], l[0][1]}
	}

	// A counter ends at its own limit or at that of the column, which is mostly
	// lower. Sequences that somebody changes right now are left out.
	l, err = ask(ctx, r, `SELECT tn.nspname || '.' || t.relname || '.' || a.attname, pg_catalog.pg_sequence_last_value(s.seqrelid)::float8
 / least(s.seqmax, CASE a.atttypid WHEN 'int2'::regtype THEN 32767 WHEN 'int4'::regtype THEN 2147483647 ELSE 9223372036854775807 END)::float8
FROM pg_catalog.pg_sequence s JOIN pg_catalog.pg_class q ON q.oid = s.seqrelid AND q.relpersistence <> 't'
JOIN pg_catalog.pg_depend p ON p.classid = 'pg_catalog.pg_class'::regclass AND p.objid = s.seqrelid AND p.refclassid = 'pg_catalog.pg_class'::regclass AND p.deptype IN ('a','i') AND p.refobjsubid > 0
JOIN pg_catalog.pg_class t ON t.oid = p.refobjid JOIN pg_catalog.pg_namespace tn ON tn.oid = t.relnamespace JOIN pg_catalog.pg_attribute a ON a.attrelid = t.oid AND a.attnum = p.refobjsubid
WHERE s.seqincrement > 0 AND NOT s.seqcycle AND CASE WHEN pg_catalog.has_sequence_privilege(s.seqrelid, 'SELECT, USAGE') THEN pg_catalog.pg_sequence_last_value(s.seqrelid) IS NOT NULL ELSE false END
 AND s.seqrelid NOT IN (SELECT relation FROM pg_catalog.pg_locks WHERE mode = 'AccessExclusiveLock' AND relation IS NOT NULL)
ORDER BY 2 DESC LIMIT 10`)
	if err != nil {
		return err
	}
	for _, x := range l {
		h.Counters = append(h.Counters, Counter{What: "column", Name: x[0], Used: fraction(x[1])})
	}

	l, err = may(ctx, r, `SELECT coalesce(nullif(application_name, ''), host(client_addr), 'unknown'), coalesce(state, 'unknown'), coalesce(extract(epoch FROM replay_lag), 0)::bigint,
 CASE WHEN pg_catalog.pg_is_in_recovery() THEN -1 ELSE coalesce(pg_catalog.pg_wal_lsn_diff(pg_catalog.pg_current_wal_lsn(), replay_lsn), -1)::bigint END FROM pg_catalog.pg_stat_replication ORDER BY 1`)
	for _, x := range l {
		h.Followers = append(h.Followers, Follower{Name: x[0], State: x[1], DelaySec: number(x[2]), Bytes: number(x[3])})
	}
	return err
}

func (d *lang) pgActivity(ctx context.Context, r Runner) ([]Activity, error) {
	out := []Activity{}
	l, err := ask(ctx, r, `SELECT a.pid, coalesce(a.usename, ''), coalesce(a.datname, ''), coalesce(a.application_name, ''), coalesce(host(a.client_addr), ''), coalesce(a.client_port, 0), coalesce(a.state, ''), coalesce(a.query, ''),
 coalesce(extract(epoch FROM clock_timestamp() - a.state_change) * 1000, 0)::bigint, coalesce(extract(epoch FROM clock_timestamp() - a.xact_start) * 1000, 0)::bigint,
 CASE WHEN a.wait_event_type = 'Lock' THEN array_to_json(ARRAY(SELECT DISTINCT b FROM unnest(pg_catalog.pg_blocking_pids(a.pid)) b ORDER BY b)) END,
 CASE WHEN a.wait_event_type = 'Lock' THEN coalesce((SELECT CASE WHEN c.relname IS NOT NULL THEN n.nspname || '.' || c.relname ELSE k.locktype END FROM pg_catalog.pg_locks k
  LEFT JOIN pg_catalog.pg_class c ON c.oid = k.relation AND k.database = (SELECT oid FROM pg_catalog.pg_database WHERE datname = current_database()) LEFT JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace WHERE k.pid = a.pid AND NOT k.granted LIMIT 1), '') ELSE '' END,
 a.backend_type
FROM pg_catalog.pg_stat_activity a WHERE a.pid <> pg_catalog.pg_backend_pid() ORDER BY a.xact_start NULLS LAST, a.pid`)
	if err != nil {
		return out, err
	}
	for _, x := range l {
		a := Activity{ID: number(x[0]), User: x[1], Database: x[2], Program: x[3], Address: x[4], Port: int(max(number(x[5]), 0)), Text: x[7], SinceMs: max(number(x[8]), 0), OpenMs: max(number(x[9]), 0), BlockedBy: []int64{}, WaitsFor: x[11]}
		if x[10] != "" {
			_ = json.Unmarshal([]byte(x[10]), &a.BlockedBy)
		}
		switch x[6] {
		case "active", "fastpath function call":
			a.State = "running"
		case "idle in transaction", "idle in transaction (aborted)":
			a.State = "open"
		case "idle":
			a.State = "idle"
		default:
			a.State = "other"
		}
		a.Kind = query(a.Text)
		a.System = x[12] != "client backend"
		a.Backup = a.Program == "pg_dump" || a.Program == "pg_dumpall" || a.Program == "pg_basebackup"
		out = append(out, a)
	}
	return out, nil
}
