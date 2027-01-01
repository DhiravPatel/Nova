package ctr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// Limits (CTR-09): what a container uses over a week, a suggestion from that,
// and the change, which works at once without a restart.

const (
	measureEvery = 30 * time.Second
	bucket       = 10 * time.Minute
	needLife     = 7 * 24 * time.Hour
	limitWatch   = time.Hour
	mib          = 1 << 20
)

// measure keeps the highest use of every ten minutes.
func (m *Module) measure(ctx context.Context) {
	use := m.use()
	if len(use) == 0 {
		return
	}
	now := time.Now()
	at := now.Truncate(bucket).Unix()
	err := m.k.Volatile.Tx(ctx, func(tx *sql.Tx) error {
		for id, n := range use {
			if _, err := tx.Exec(`INSERT INTO ctr_need VALUES (?1,?2,?3,?3,?4) ON CONFLICT(container,at) DO UPDATE SET cpu=cpu*0.95+excluded.cpu*0.05, top=max(top,excluded.top), memory=max(memory,excluded.memory)`, id, at, n.CPU, int64(n.Memory)); err != nil {
				return err
			}
		}
		if now.Minute() != 0 {
			return nil
		}
		_, err := tx.Exec(`DELETE FROM ctr_need WHERE at < ?`, now.Add(-needLife).Unix())
		return err
	})
	if err != nil {
		m.k.Log.Warn("the use of containers was not stored", "err", err)
	}
}

// Point is the highest use within ten minutes or more.
type Point struct {
	At     string  `json:"at"`
	CPU    float64 `json:"cpu"` // processors
	Memory int64   `json:"memory"`
}

type NeedsOut struct {
	Memory int64   `json:"memory"` // limits; 0 is none
	CPUs   float64 `json:"cpus"`
	Now    *Need   `json:"now,omitempty"`
	Points []Point `json:"points"`
	// Highest use within the last seven days.
	PeakMemory int64   `json:"peakMemory"`
	PeakCPU    float64 `json:"peakCpu"`
	// Since tells how much of the seven days is known.
	Since string `json:"since,omitempty"`
	// Suggestions with a margin; 0 if too little is known.
	SuggestMemory int64   `json:"suggestMemory"`
	SuggestCPUs   float64 `json:"suggestCpus"`
	// Kills are the times when the limit for memory ended the program.
	Kills []string `json:"kills"`
	// Before is there as long as the last change can be undone.
	Before *api.Limits `json:"before,omitempty"`
	// Reads: programs that look at their memory only once, when they start.
	Reads bool `json:"reads,omitempty"`
}

// needs is asked by the page every few seconds.
func (m *Module) needs(c *core.Ctx, in api.Ref) (out NeedsOut, err error) {
	if _, err := m.known(in.Engine); err != nil {
		return out, err
	}
	r, _, ok := m.row(in.Engine, in.ID)
	if !ok {
		return out, m.vanished(c, in)
	}
	out = NeedsOut{Memory: r.MemoryLimit, CPUs: r.CPULimit, Points: []Point{}, Kills: []string{}, Reads: startsOnce(r.Image)}
	if n, ok := m.use()[r.ID]; ok {
		out.Now = &n
	}
	rows, err := m.k.Volatile.Read().QueryContext(c, `SELECT at,top,memory FROM ctr_need WHERE container=? AND at >= ? ORDER BY at`, r.ID, time.Now().Add(-needLife).Unix())
	if err != nil {
		return out, err
	}
	defer rows.Close()
	all := []Point{}
	for rows.Next() {
		var at int64
		var p Point
		if err := rows.Scan(&at, &p.CPU, &p.Memory); err != nil {
			return out, err
		}
		p.At, p.CPU = core.FormatTime(time.Unix(at, 0)), p.CPU/100
		out.PeakMemory, out.PeakCPU = max(out.PeakMemory, p.Memory), max(out.PeakCPU, p.CPU)
		all = append(all, p)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if len(all) > 0 {
		out.Since = all[0].At
	}
	out.Points = thin(all, 200)
	if len(all) >= 6 { // an hour
		out.SuggestMemory, out.SuggestCPUs = suggestMemory(out.PeakMemory), suggestCPUs(out.PeakCPU)
	}
	if out.Kills, err = m.kills(c, r.ID); err != nil {
		return out, err
	}
	var before string
	switch err := m.k.DB().QueryRowContext(c, `SELECT before FROM ctr_limit WHERE container=?`, r.ID).Scan(&before); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return out, err
	default:
		out.Before = &api.Limits{}
		if err := json.Unmarshal([]byte(before), out.Before); err != nil {
			return out, err
		}
	}
	return out, nil
}

func (m *Module) kills(c context.Context, id string) ([]string, error) {
	out := []string{}
	rows, err := m.k.Volatile.Read().QueryContext(c, `SELECT at FROM ctr_history WHERE container=? AND reason='memory' AND at >= ? ORDER BY n DESC LIMIT 50`, id, core.FormatTime(time.Now().Add(-needLife)))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var at string
		if err := rows.Scan(&at); err != nil {
			return out, err
		}
		out = append(out, at)
	}
	return out, rows.Err()
}

// thin joins neighbours and keeps the highest of them.
func thin(l []Point, most int) []Point {
	if len(l) <= most {
		return l
	}
	out := []Point{}
	step := (len(l) + most - 1) / most
	for i := 0; i < len(l); i += step {
		p := l[i]
		for _, q := range l[i:min(i+step, len(l))] {
			p.CPU, p.Memory = max(p.CPU, q.CPU), max(p.Memory, q.Memory)
		}
		out = append(out, p)
	}
	return out
}

// suggestMemory adds half to the highest use and rounds up to a step that
// people would write.
func suggestMemory(peak int64) int64 {
	if peak <= 0 {
		return 0
	}
	n, step := int64(math.Ceil(float64(peak)*1.5/mib)), int64(32)
	switch {
	case n > 4096:
		step = 512
	case n > 1024:
		step = 128
	case n > 256:
		step = 64
	}
	return max((n+step-1)/step*step, 32) * mib
}

func suggestCPUs(peak float64) float64 {
	if peak <= 0 {
		return 0
	}
	return max(math.Ceil(peak*1.5*4)/4, 0.25)
}

type LimitsIn struct {
	api.Ref
	Memory *int64   `json:"memory,omitempty"` // bytes
	CPUs   *float64 `json:"cpus,omitempty"`
}

func (i LimitsIn) Object() core.Object {
	return core.Object{Kind: "container", ID: i.ID, Name: i.Name}
}

func (m *Module) setLimits(c *core.Ctx, in LimitsIn) (api.LimitsOut, error) {
	return m.limitTo(c, in, false)
}

func (m *Module) limitTo(c *core.Ctx, in LimitsIn, back bool) (out api.LimitsOut, err error) {
	r, err := m.rowFor(c, in.Ref)
	if err != nil {
		return out, err
	}
	if err := m.ours(&r); err != nil {
		return out, err
	}
	if in.Memory == nil && in.CPUs == nil {
		return out, fault.Invalid("memory", "Choose a limit.")
	}
	if n, ok := m.use()[r.ID]; ok && in.Memory != nil && *in.Memory > 0 && r.Status == "running" && int64(n.Memory) >= *in.Memory {
		f := fault.Spec("CTR-09-E1").With("uses", n.Memory).With("suggest", suggestMemory(int64(n.Memory))).With("field", "memory")
		f.Message = fmt.Sprintf("It uses %s now. A limit of %s would stop it.", megabytes(int64(n.Memory)), megabytes(*in.Memory))
		return out, f
	}
	out, err = core.Call[api.LimitsOut](c, c.Broker(), api.OpLimits, api.LimitsIn{Ref: r.ref(), Memory: in.Memory, CPUs: in.CPUs, Rules: m.facts(c), Who: m.who(c, "", false)})
	if err != nil {
		return out, err
	}
	c.Note("before", out.Before)
	c.Note("after", out.After)
	a, _ := json.Marshal(out.Before)
	b, _ := json.Marshal(out.After)
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		if back {
			_, err := tx.Exec(`DELETE FROM ctr_limit WHERE container=?`, r.ID)
			return err
		}
		_, err := tx.Exec(`INSERT INTO ctr_limit VALUES (?,?,?,?,?,?) ON CONFLICT(container) DO UPDATE SET before=excluded.before, after=excluded.after, at=excluded.at, person=excluded.person`, r.ID, r.Engine, string(a), string(b), core.Now(), c.Person.ID)
		return err
	})
	if err != nil {
		return out, err
	}
	c.EmitFor("container.limits-changed", m.object(&r), core.Data{"before": out.Before, "after": out.After})
	m.refresh()
	return out, nil
}

func (m *Module) limitsBack(c *core.Ctx, in backIn) (out api.LimitsOut, err error) {
	var raw string
	if err := m.k.DB().QueryRowContext(c, `SELECT before FROM ctr_limit WHERE container=?`, in.ID).Scan(&raw); errors.Is(err, sql.ErrNoRows) {
		return out, fault.New(404, "CTR-NO-WAY-BACK", "The earlier limits are no longer known.", "Choose limits by hand.")
	} else if err != nil {
		return out, err
	}
	var l api.Limits
	if err := json.Unmarshal([]byte(raw), &l); err != nil {
		return out, err
	}
	return m.limitTo(c, LimitsIn{Ref: in.Ref, Memory: &l.Memory, CPUs: &l.CPUs}, true)
}

type backIn struct{ api.Ref }

func (i backIn) Object() core.Object {
	return core.Object{Kind: "container", ID: i.ID, Name: i.Name}
}

// limitTrouble tells the person who set a limit if it ended the program within
// the next hour.
func (m *Module) limitTrouble(r *Row) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var person, at string
	if m.k.DB().QueryRowContext(ctx, `SELECT person,at FROM ctr_limit WHERE container=?`, r.ID).Scan(&person, &at) != nil || time.Since(core.ParseTime(at)) > limitWatch {
		return
	}
	d, ok := core.Use[*dsk.Desk](m.k, "desk")
	if !ok {
		return
	}
	err := d.Tell(ctx, person, dsk.Note{Cause: "ctr.limit " + r.ID, Need: "containers.read", Severity: dsk.Warning, Kind: dsk.KindNews, Module: "CTR",
		Title: "The new limit stopped “" + r.Name + "”", Body: "It needed more memory than the limit allows. Set a higher limit, or go back to the former one.", Object: m.object(r)})
	if err != nil {
		m.k.Log.Warn("nobody was told about a limit that is too low", "err", err)
	}
}

func megabytes(n int64) string {
	if n >= 10<<30 {
		return strconv.FormatInt((n+1<<29)>>30, 10) + " GB"
	}
	return strconv.FormatInt((n+1<<19)>>20, 10) + " MB"
}

func count(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}

// startsOnce tells of programs that size themselves when they start, so that
// another limit needs a restart to be of use.
func startsOnce(image string) bool {
	_, name := guard.ImageName(image)
	for _, w := range []string{"java", "jdk", "jre", "temurin", "corretto", "tomcat", "elastic", "opensearch", "kafka", "jenkins", "postgres", "mysql", "mariadb", "mongo", "mssql", "oracle"} {
		if strings.Contains(name, w) {
			return true
		}
	}
	return false
}
