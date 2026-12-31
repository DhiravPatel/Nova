package dialect

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

// countersMax is how many of the fullest counters are told.
const countersMax = 10

func (d *lang) Health(ctx context.Context, r Runner) (Health, error) {
	h := Health{Connections: -1, ConnectionsMax: -1, Active: -1, Waiting: -1, OpenIdle: -1, OldestOpenSec: -1, LongestSec: -1, Hit: -1, Commits: -1, Rollbacks: -1, Deadlocks: -1,
		Bytes: -1, Dead: -1, DelaySec: -1, Counters: []Counter{}, Followers: []Follower{}}
	var err error
	switch {
	case d.pg():
		err = d.pgHealth(ctx, r, &h)
	case d.my():
		err = d.myHealth(ctx, r, &h)
	default:
		var l [][]string
		if l, err = ask(ctx, r, "SELECT p.page_count * z.page_size, f.freelist_count * 1.0 / max(p.page_count, 1) FROM pragma_page_count p, pragma_page_size z, pragma_freelist_count f"); err == nil && len(l) > 0 {
			h.Bytes, h.Dead = number(l[0][0]), fraction(l[0][1])
		}
	}
	slices.SortStableFunc(h.Counters, func(a, b Counter) int { return cmp.Compare(b.Used, a.Used) })
	if len(h.Counters) > countersMax {
		h.Counters = h.Counters[:countersMax]
	}
	return h, err
}

// may asks a question that needs more rights than every account has. Without
// them the answer is simply missing.
func may(ctx context.Context, r Runner, sql string) ([][]string, error) {
	l, err := ask(ctx, r, sql)
	if db.Is(err, db.FailDenied, db.FailTable, db.FailColumn) {
		return nil, nil
	}
	return l, err
}

// query is a word for the kind of a statement: select, update, …
func query(text string) string {
	for _, t := range liteTokens(text) {
		if t.word != "(" && !t.quoted {
			return t.word
		}
	}
	return ""
}

func (d *lang) SlowQueries(ctx context.Context, r Runner, n int) ([]Slow, error) {
	out := []Slow{}
	n = min(max(n, 1), 500)
	unknown := fault.Spec("DBS-15-E1")
	var q string
	switch {
	case d.pg():
		l, err := ask(ctx, r, pgStatements)
		if err != nil {
			return out, err
		}
		if len(l) == 0 {
			return out, unknown
		}
		q = `SELECT s.query, sum(s.calls)::bigint, sum(s.total_exec_time), sum(s.total_exec_time) / greatest(sum(s.calls), 1), sum(s.rows)::bigint FROM ` + d.q(l[0][0]) + `.pg_stat_statements s
WHERE s.dbid = (SELECT oid FROM pg_catalog.pg_database WHERE datname = current_database()) GROUP BY 1 ORDER BY 3 DESC LIMIT ` + strconv.Itoa(n)
	case d.my():
		l, err := ask(ctx, r, "SELECT @@performance_schema")
		if err != nil {
			return out, err
		}
		if len(l) == 0 || !yes(l[0][0]) {
			return out, unknown
		}
		// The times are kept in millionths of a millionth of a second.
		q = `SELECT DIGEST_TEXT, SUM(COUNT_STAR), SUM(SUM_TIMER_WAIT) / 1e9, SUM(SUM_TIMER_WAIT) / GREATEST(SUM(COUNT_STAR), 1) / 1e9, SUM(SUM_ROWS_SENT + SUM_ROWS_AFFECTED)
FROM performance_schema.events_statements_summary_by_digest WHERE SCHEMA_NAME = DATABASE() AND DIGEST_TEXT IS NOT NULL GROUP BY 1 ORDER BY 3 DESC LIMIT ` + strconv.Itoa(n)
	default:
		return out, unknown
	}
	l, err := ask(ctx, r, q)
	if err != nil {
		if d.pg() && db.Failed(err) != nil && db.Failed(err).Code == "55000" { // installed, but not loaded
			return out, unknown
		}
		return out, err
	}
	for _, x := range l {
		out = append(out, Slow{Text: x[0], Calls: number(x[1]), TotalMs: fraction(x[2]), MeanMs: fraction(x[3]), Rows: number(x[4])})
	}
	return out, nil
}

func (d *lang) Activity(ctx context.Context, r Runner) ([]Activity, error) {
	switch {
	case d.pg():
		return d.pgActivity(ctx, r)
	case d.my():
		return d.myActivity(ctx, r)
	}
	return []Activity{}, nil
}

func (d *lang) End(id int64, connection bool) (Statement, error) {
	n := strconv.FormatInt(id, 10)
	switch {
	case d.lite():
		return Statement{}, fault.New(422, "DBS-NO-CONNECTIONS", "A SQLite file has no connections that could be ended.", "Stop the program that uses the file.")
	case id <= 0:
		return Statement{}, fault.Invalid("id", "There is no such connection.")
	case d.pg() && connection:
		return plain("SELECT pg_catalog.pg_terminate_backend(" + n + ")"), nil
	case d.pg():
		return plain("SELECT pg_catalog.pg_cancel_backend(" + n + ")"), nil
	case connection:
		return plain("KILL CONNECTION " + n), nil
	}
	return plain("KILL QUERY " + n), nil
}

// address takes "10.0.0.1:5000" or "[::1]:5000" apart.
func address(s string) (string, int) {
	i := strings.LastIndexByte(s, ':')
	if i < 0 {
		return s, 0
	}
	n, err := strconv.Atoi(s[i+1:])
	if err != nil {
		return s, 0
	}
	return strings.Trim(s[:i], "[]"), n
}
