package mon

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

// The space that the folders of projects take (MON-08). Counting reads every
// folder once, so it happens once a day, one project after the other, with the
// Linux account of the project. Volumes and databases are not in the number:
// Containers and Databases show them.

var spaceSteps = []string{`
CREATE TABLE mon_space (
  project TEXT NOT NULL, day INTEGER NOT NULL, at TEXT NOT NULL, bytes INTEGER NOT NULL, unread INTEGER NOT NULL,
  PRIMARY KEY (project, day)
) STRICT, WITHOUT ROWID;
`}

const (
	spaceEvery = 24 * time.Hour
	spaceLimit = 15 * time.Minute // for one project
)

// grounds tells which projects there are and where (PRJ).
type grounds interface {
	// Below tells the projects by their folders.
	Below(path string) map[string]core.Object
	Account(project string) string
}

// plot is the folder of a project.
type plot struct {
	core.Object
	dir, account string
}

func (m *Module) plots() ([]plot, bool) {
	g, ok := core.Use[grounds](m.k, "prj.where")
	if !ok {
		return nil, false
	}
	out := []plot{}
	for dir, o := range g.Below("/") {
		if a := g.Account(o.ID); a != "" {
			out = append(out, plot{o, dir, a})
		}
	}
	slices.SortFunc(out, func(a, b plot) int { return strings.Compare(a.dir, b.dir) })
	return out, true
}

// space is the latest count of one project.
type space struct {
	bytes, unread int64
	at            string
	// was is the count at the beginning of the period; -1 without one.
	was int64
}

func (m *Module) registerSpace() {
	core.Handle(m.k, core.Action{Name: "mon.space.count", Feature: "MON-08"}, m.countNow)
}

// countNow counts the projects that the person may see.
func (m *Module) countNow(c *core.Ctx, _ struct{}) (core.JobInfo, error) {
	all, ok := m.plots()
	if !ok {
		return core.JobInfo{}, fault.Unavailable("Projects")
	}
	l := []plot{}
	for _, p := range all {
		if c.MayIn("projects.read", p.ID) {
			l = append(l, p)
		}
	}
	if !m.spacing.TryLock() {
		return core.JobInfo{}, fault.New(409, "MON-COUNTING", "The space is being counted right now.", "The new numbers appear by themselves.")
	}
	info, err := m.k.Jobs.Start(c, core.JobSpec{Kind: "mon.space", Title: "Count the space of projects", CanStop: true,
		StopEffect: "Counting ends. The numbers that are there stay."}, func(j *core.Job) (any, error) {
		defer m.spacing.Unlock()
		missed := 0
		for i, p := range l {
			j.Progress(int64(i), int64(len(l)), "projects")
			j.Step(p.Name)
			if err := m.countOne(j.Ctx, p); err != nil {
				if j.Err() != nil {
					return nil, j.Err()
				}
				missed++
			}
		}
		return core.Data{"projects": len(l), "missed": missed}, nil
	})
	if err != nil {
		m.spacing.Unlock()
	}
	return info, err
}

// countDue counts what was not counted for a day.
func (m *Module) countDue(ctx context.Context) {
	all, ok := m.plots()
	if !ok || !m.spacing.TryLock() {
		return
	}
	defer m.spacing.Unlock()
	now := m.now()
	got, err := m.spaces(ctx, now)
	if err != nil {
		m.k.Log.Warn("the space of projects could not be read", "err", err)
		return
	}
	for _, p := range all {
		if x, ok := got[p.ID]; ok && now.Sub(core.ParseTime(x.at)) < spaceEvery {
			continue
		}
		if err := m.countOne(ctx, p); err != nil && ctx.Err() == nil {
			m.k.Log.Info("the space of a project was not counted", "project", p.ID, "err", err)
		}
		if ctx.Err() != nil {
			return
		}
	}
	if _, err := m.k.Volatile.Exec(ctx, `DELETE FROM mon_space WHERE day < ?`, now.Add(-daysKept).Unix()); err != nil && ctx.Err() == nil {
		m.k.Log.Warn("old numbers of space were not removed", "err", err)
	}
}

func (m *Module) countOne(ctx context.Context, p plot) error {
	limited, cancel := context.WithTimeout(ctx, spaceLimit)
	defer cancel()
	c := m.k.System(limited, "mon.space", "MON-08")
	call, err := core.Open(c, c.WorkerOf(p.account), "sto.map", stoapi.MapIn{Path: safefs.Name(p.dir)})
	if err != nil {
		return err
	}
	defer call.Close()
	var last stoapi.Map
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if f.Message != nil {
			last = stoapi.Map{}
			if err := json.Unmarshal(f.Message, &last); err != nil {
				return err
			}
		}
	}
	if !last.Done || last.Tree == nil {
		return errors.New("the count ended too early")
	}
	now := m.now()
	_, err = m.k.Volatile.Exec(c, `INSERT OR REPLACE INTO mon_space VALUES (?,?,?,?,?)`, p.ID, now.Unix()/daily*daily, core.FormatTime(now), last.Tree.Size, last.Unread)
	return err
}

// spaces returns the latest count of each project, and the one at the
// beginning of the period to compare with.
func (m *Module) spaces(ctx context.Context, from time.Time) (map[string]space, error) {
	rows, err := m.k.Volatile.Read().QueryContext(ctx, `SELECT s.project, s.at, s.bytes, s.unread,
		(SELECT o.bytes FROM mon_space o WHERE o.project = s.project AND o.day <= ? AND o.day < s.day ORDER BY o.day DESC LIMIT 1)
		FROM mon_space s WHERE s.day = (SELECT max(day) FROM mon_space x WHERE x.project = s.project)`, from.Unix()/daily*daily)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]space{}
	for rows.Next() {
		var id string
		x := space{was: -1}
		var was sql.NullInt64
		if err := rows.Scan(&id, &x.at, &x.bytes, &x.unread, &was); err != nil {
			return nil, err
		}
		if was.Valid {
			x.was = was.Int64
		}
		out[id] = x
	}
	return out, rows.Err()
}
