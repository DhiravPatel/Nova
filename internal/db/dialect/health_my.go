package dialect

import (
	"context"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/db"
)

// processes is the list of connections. The old place still exists in new
// versions of MySQL, but holds a lock over all of them while it is read.
func (d *lang) processes() string {
	if !d.maria() && d.num >= 80022 {
		return "performance_schema.processlist"
	}
	return "information_schema.PROCESSLIST"
}

func (d *lang) myHealth(ctx context.Context, r Runner, h *Health) error {
	l, err := ask(ctx, r, "SHOW GLOBAL STATUS")
	if err != nil {
		return err
	}
	s := map[string]string{}
	for _, x := range l {
		s[strings.ToLower(x[0])] = x[1]
	}
	at := func(n string) int64 { return number(s[n]) }
	h.Connections, h.Active, h.Waiting = int(at("threads_connected")), int(at("threads_running"))-1, int(at("innodb_row_lock_current_waits"))
	h.Commits, h.Rollbacks, h.Deadlocks = at("com_commit"), at("com_rollback"), at("innodb_deadlocks")
	if n := at("innodb_buffer_pool_read_requests"); n > 0 {
		h.Hit = max(0, 1-float64(at("innodb_buffer_pool_reads"))/float64(n))
	}
	l, err = ask(ctx, r, "SELECT @@max_connections, @@performance_schema, DATE_FORMAT(UTC_TIMESTAMP() - INTERVAL "+max(s["uptime"], "0")+" SECOND, '%Y-%m-%dT%H:%i:%sZ')")
	if err != nil {
		return err
	}
	if len(l) > 0 {
		h.ConnectionsMax, h.SlowKnown, h.StartedAt = int(number(l[0][0])), yes(l[0][1]), l[0][2]
	}
	if h.Deadlocks < 0 { // MySQL counts them elsewhere
		if l, err = may(ctx, r, "SELECT `COUNT` FROM information_schema.INNODB_METRICS WHERE NAME = 'lock_deadlocks' AND STATUS = 'enabled'"); err != nil {
			return err
		} else if len(l) > 0 {
			h.Deadlocks = number(l[0][0])
		}
	}
	steps, err := d.mySteps(ctx, r)
	if err != nil {
		return err
	}
	if steps != nil {
		if l, err = ask(ctx, r, "SELECT ID, COMMAND FROM "+d.processes()+" WHERE ID <> CONNECTION_ID()"); err != nil {
			return err
		}
		h.OldestOpenSec, h.OpenIdle = 0, 0
		for _, x := range l {
			if s, ok := steps[x[0]]; ok {
				h.OldestOpenSec = max(h.OldestOpenSec, s.ms/1000)
				if x[1] == "Sleep" {
					h.OpenIdle++
				}
			}
		}
	}
	l, err = may(ctx, r, `SELECT COALESCE(MAX(TIME), 0) FROM `+d.processes()+` WHERE COMMAND IN ('Query','Execute') AND ID <> CONNECTION_ID()`)
	if err != nil {
		return err
	}
	if len(l) > 0 {
		h.LongestSec = number(l[0][0])
	}

	// Sizes and counters come from the statistics that MySQL keeps for a day.
	l, err = ask(ctx, r, `SELECT COALESCE(SUM(DATA_LENGTH + INDEX_LENGTH), 0) FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE()`)
	if err != nil {
		return err
	}
	if len(l) > 0 {
		h.Bytes = number(l[0][0])
	}
	l, err = ask(ctx, r, `SELECT CONCAT(t.TABLE_SCHEMA, '.', t.TABLE_NAME, '.', c.COLUMN_NAME), t.AUTO_INCREMENT / (CASE c.DATA_TYPE WHEN 'tinyint' THEN 127 WHEN 'smallint' THEN 32767 WHEN 'mediumint' THEN 8388607 WHEN 'int' THEN 2147483647 ELSE 9223372036854775807 END
 * IF(c.COLUMN_TYPE LIKE '%unsigned%', 2, 1)) AS used
FROM information_schema.TABLES t JOIN information_schema.COLUMNS c ON c.TABLE_SCHEMA = t.TABLE_SCHEMA AND c.TABLE_NAME = t.TABLE_NAME AND c.EXTRA LIKE '%auto_increment%'
WHERE t.TABLE_SCHEMA = DATABASE() AND t.AUTO_INCREMENT IS NOT NULL ORDER BY used DESC LIMIT 10`)
	if err != nil {
		return err
	}
	for _, x := range l {
		h.Counters = append(h.Counters, Counter{What: "column", Name: x[0], Used: fraction(x[1])})
	}

	q, delay := "SHOW REPLICA STATUS", []string{"Seconds_Behind_Source", "Seconds_Behind_Master"}
	if !d.since(80022, 100501) {
		q = "SHOW SLAVE STATUS"
	}
	x, err := r.All(ctx, query30(q))
	if err == nil && len(x.Rows) > 0 {
		h.Follows = true
		for i, c := range x.Columns {
			if slices.Contains(delay, c.Name) && !x.Rows[0][i].Null {
				h.DelaySec = number(x.Rows[0][i].Text)
			}
		}
	}
	// Who follows is seen by the connections that read the log. How far they
	// are is known only on the other side.
	l, err = may(ctx, r, `SELECT COALESCE(NULLIF(HOST, ''), USER), COALESCE(STATE, '') FROM `+d.processes()+` WHERE COMMAND LIKE 'Binlog Dump%' ORDER BY 1`)
	for _, x := range l {
		host, _ := address(x[0])
		h.Followers = append(h.Followers, Follower{Name: host, State: x[1], DelaySec: -1, Bytes: -1})
	}
	return err
}

type myStep struct {
	ms    int64
	state string
}

// mySteps are the open steps by connection, nil if they may not be seen.
// InnoDB brings its list up to date only if nobody has read it for a tenth of a
// second.
func (d *lang) mySteps(ctx context.Context, r Runner) (map[string]myStep, error) {
	l, err := ask(ctx, r, `SELECT trx_mysql_thread_id, TIMESTAMPDIFF(MICROSECOND, trx_started, NOW()) DIV 1000, trx_state FROM information_schema.INNODB_TRX`)
	if f := db.Failed(err); f != nil && f.Code == "3854" && !d.maria() {
		// The list holds the queries too, and MySQL refuses all of it if there are
		// bytes in one of them that are no text. Then the other list has to do.
		l, err = ask(ctx, r, `SELECT t.PROCESSLIST_ID, e.TIMER_WAIT DIV 1000000000, e.STATE FROM performance_schema.events_transactions_current e
 JOIN performance_schema.threads t ON t.THREAD_ID = e.THREAD_ID WHERE e.STATE = 'ACTIVE' AND t.PROCESSLIST_ID IS NOT NULL`)
	}
	if db.Is(err, db.FailDenied, db.FailTable) {
		return nil, nil
	}
	steps := make(map[string]myStep, len(l))
	for _, x := range l {
		steps[x[0]] = myStep{max(number(x[1]), 1), x[2]}
	}
	return steps, err
}

func (d *lang) myActivity(ctx context.Context, r Runner) ([]Activity, error) {
	out := []Activity{}
	steps, err := d.mySteps(ctx, r)
	if err != nil {
		return out, err
	}
	blocked, thing := map[string][]int64{}, map[string]string{}
	waits := func(q string) error {
		x, err := may(ctx, r, q)
		for _, y := range x {
			if n := number(y[1]); n > 0 && y[0] != y[1] && !slices.Contains(blocked[y[0]], n) {
				blocked[y[0]] = append(blocked[y[0]], n)
			}
			thing[y[0]] = y[2]
		}
		return err
	}
	if d.maria() {
		err = waits(`SELECT w.trx_mysql_thread_id, b.trx_mysql_thread_id, REPLACE(COALESCE(k.lock_table, ''), '` + "`" + `', '') FROM information_schema.INNODB_LOCK_WAITS l JOIN information_schema.INNODB_TRX w ON w.trx_id = l.requesting_trx_id
 JOIN information_schema.INNODB_TRX b ON b.trx_id = l.blocking_trx_id LEFT JOIN information_schema.INNODB_LOCKS k ON k.lock_id = l.requested_lock_id`)
	} else {
		err = waits(`SELECT w.PROCESSLIST_ID, b.PROCESSLIST_ID, CONCAT(k.OBJECT_SCHEMA, '.', k.OBJECT_NAME) FROM performance_schema.data_lock_waits l JOIN performance_schema.threads w ON w.THREAD_ID = l.REQUESTING_THREAD_ID
 JOIN performance_schema.threads b ON b.THREAD_ID = l.BLOCKING_THREAD_ID JOIN performance_schema.data_locks k ON k.ENGINE_LOCK_ID = l.REQUESTING_ENGINE_LOCK_ID`)
	}
	if err != nil {
		return out, err
	}
	// ALTER and others wait for everybody who has used the table in an open
	// step; whoever comes later waits for them. MariaDB keeps no such list
	// unless a plugin is installed.
	if !d.maria() {
		err = waits(`SELECT w.PROCESSLIST_ID, b.PROCESSLIST_ID, CONCAT_WS('.', m.OBJECT_SCHEMA, m.OBJECT_NAME) FROM performance_schema.metadata_locks m JOIN performance_schema.metadata_locks o
  ON o.OBJECT_TYPE = m.OBJECT_TYPE AND o.OBJECT_SCHEMA <=> m.OBJECT_SCHEMA AND o.OBJECT_NAME <=> m.OBJECT_NAME AND o.OWNER_THREAD_ID <> m.OWNER_THREAD_ID
  AND (m.LOCK_TYPE = 'EXCLUSIVE' AND o.LOCK_STATUS = 'GRANTED' OR m.LOCK_TYPE <> 'EXCLUSIVE' AND (o.LOCK_TYPE = 'EXCLUSIVE' OR o.LOCK_STATUS = 'GRANTED' AND o.LOCK_TYPE IN ('SHARED_NO_WRITE','SHARED_NO_READ_WRITE','SHARED_READ_ONLY')))
 JOIN performance_schema.threads w ON w.THREAD_ID = m.OWNER_THREAD_ID JOIN performance_schema.threads b ON b.THREAD_ID = o.OWNER_THREAD_ID WHERE m.LOCK_STATUS = 'PENDING'`)
		if err != nil {
			return out, err
		}
	}
	// The connections come last: whoever waits has its statement by then.
	l, err := ask(ctx, r, `SELECT ID, USER, HOST, COALESCE(DB, ''), COMMAND, TIME * 1000, COALESCE(STATE, ''), COALESCE(INFO, '') FROM `+d.processes()+` WHERE ID <> CONNECTION_ID() ORDER BY TIME DESC, ID`)
	if err != nil {
		return out, err
	}
	for _, x := range l {
		a := Activity{ID: number(x[0]), User: x[1], Database: x[3], Text: x[7], SinceMs: max(number(x[5]), 0), BlockedBy: []int64{}, WaitsFor: thing[x[0]]}
		a.Address, a.Port = address(x[2])
		if b := blocked[x[0]]; b != nil {
			slices.Sort(b)
			a.BlockedBy = b
		}
		s, inside := steps[x[0]]
		a.OpenMs = s.ms
		switch {
		case s.state == "ROLLING BACK" || strings.Contains(strings.ToLower(x[6]), "rolling back"):
			a.State = "undoing"
		case x[4] == "Sleep" && inside:
			a.State = "open"
		case x[4] == "Sleep":
			a.State = "idle"
		case x[4] == "Query" || x[4] == "Execute" || x[4] == "Prepare" || x[4] == "Fetch":
			a.State = "running"
		default:
			a.State = "other"
		}
		if x[4] == "Sleep" { // it was let through in the meantime
			a.BlockedBy, a.WaitsFor = []int64{}, ""
		}
		a.Kind = query(a.Text)
		a.System = x[4] == "Daemon" || x[1] == "system user" || x[1] == "event_scheduler"
		// mysqldump reads whole tables with this remark.
		a.Backup = strings.Contains(a.Text, "/*!40001 SQL_NO_CACHE */")
		out = append(out, a)
	}
	return out, nil
}
