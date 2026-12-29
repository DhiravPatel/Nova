package sto

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/sto/stoapi"
)

const keepMaps = 10 // of one folder and person

// running is a count that is going on.
type running struct {
	mu  sync.Mutex
	job core.JobInfo
	m   *stoapi.Map
}

type mapIn struct {
	Path Name `json:"path"`
}

func (i mapIn) Object() core.Object {
	return core.Object{Kind: "folder", ID: i.Path.Wire(), Name: i.Path.Base().Display()}
}

// mapOut is the newest count of a folder by this person.
type mapOut struct {
	// State: none, running, done.
	State string `json:"state"`
	Job   string `json:"job,omitempty"`
	At    string `json:"at,omitempty"`
	// Since is the time of the older count that Growth refers to.
	Since string `json:"since,omitempty"`
	*stoapi.Map
}

// counting registers STO-02.
func (m *module) counting() {
	core.Handle(m.k, core.Action{Name: "disks.map.start", Feature: "STO-02"}, m.startMap)
	core.Handle(m.k, core.Action{Name: "disks.map", Feature: "STO-02"}, m.showMap)
}

func (m *module) startMap(c *core.Ctx, in mapIn) (core.JobInfo, error) {
	if err := in.Path.CheckPath(); err != nil {
		return core.JobInfo{}, err
	}
	who := c.Person.ID
	id := who + "|" + in.Path.Wire()
	r := &running{}
	m.mu.Lock()
	for k, o := range m.maps { // one count for each person
		if k == id {
			m.mu.Unlock()
			o.mu.Lock()
			defer o.mu.Unlock()
			return o.job, nil
		}
		if len(k) > len(who) && k[:len(who)+1] == who+"|" {
			m.mu.Unlock()
			return core.JobInfo{}, fault.New(409, "STO-COUNTING", "Another folder is being counted for you right now.", "Wait until it is finished, or stop it.")
		}
	}
	m.maps[id] = r
	m.mu.Unlock()
	r.mu.Lock()
	defer r.mu.Unlock()
	info, err := m.k.Jobs.Start(c, core.JobSpec{Kind: "disks.map", Title: "Count “" + in.Path.Base().Display() + "”", Object: in.Object(), CanStop: true,
		StopEffect: "Counting ends. Nothing on the disk changes."}, func(j *core.Job) (any, error) {
		defer func() {
			m.mu.Lock()
			delete(m.maps, id)
			m.mu.Unlock()
		}()
		call, err := core.Open(j.Ctx, j.Worker(), "sto.map", stoapi.MapIn{Path: in.Path})
		if err != nil {
			return nil, err
		}
		defer call.Close()
		var last *stoapi.Map
		for {
			f, err := call.Recv()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				if j.Err() != nil {
					err = j.Err()
				}
				return nil, err
			}
			x := new(stoapi.Map)
			if f.Message == nil || json.Unmarshal(f.Message, x) != nil {
				continue
			}
			last = x
			r.mu.Lock()
			r.m = x
			r.mu.Unlock()
			if x.Used > 0 && x.Tree != nil {
				j.Progress(min(x.Tree.Size, x.Used), x.Used, "bytes")
			} else {
				j.Progress(x.Files, 0, "files")
			}
			if x.Now != "" {
				j.Step(x.Now.Display())
			}
		}
		if last == nil || !last.Done {
			return nil, errors.New("the count ended too early")
		}
		m.store(j, who, in.Path, last)
		return core.Data{"files": last.Files, "size": last.Tree.Size}, nil
	})
	if err != nil {
		m.mu.Lock()
		delete(m.maps, id)
		m.mu.Unlock()
		return info, err
	}
	r.job = info
	return info, nil
}

func (m *module) store(ctx context.Context, who string, p Name, x *stoapi.Map) {
	b, err := json.Marshal(x)
	if err == nil {
		err = m.k.Volatile.Tx(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO sto_maps VALUES (?,?,?,?)`, who, p.Wire(), core.FormatTime(m.now()), string(b)); err != nil {
				return err
			}
			if _, err := tx.Exec(`DELETE FROM sto_maps WHERE person=? AND path=? AND at NOT IN (SELECT at FROM sto_maps WHERE person=? AND path=? ORDER BY at DESC LIMIT ?)`,
				who, p.Wire(), who, p.Wire(), keepMaps); err != nil {
				return err
			}
			_, err := tx.Exec(`DELETE FROM sto_maps WHERE at < ?`, core.FormatTime(m.now().AddDate(0, 0, -keepDays)))
			return err
		})
	}
	if err != nil {
		m.k.Log.Warn("a count could not be kept", "err", err)
	}
}

func (m *module) showMap(c *core.Ctx, in mapIn) (*mapOut, error) {
	if err := in.Path.CheckPath(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	r := m.maps[c.Person.ID+"|"+in.Path.Wire()]
	m.mu.Unlock()
	if r != nil {
		r.mu.Lock()
		defer r.mu.Unlock()
		return &mapOut{State: "running", Job: r.job.ID, Map: r.m}, nil
	}
	rows, err := m.k.Volatile.Read().QueryContext(c, `SELECT at, map FROM sto_maps WHERE person=? AND path=? ORDER BY at DESC`, c.Person.ID, in.Path.Wire())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := &mapOut{State: "none"}
	var old string
	var newest time.Time
	for rows.Next() {
		var at, raw string
		if err := rows.Scan(&at, &raw); err != nil {
			return nil, err
		}
		if out.Map == nil {
			out.State, out.At = "done", at
			newest = core.ParseTime(at)
			if err := json.Unmarshal([]byte(raw), &out.Map); err != nil {
				return nil, err
			}
			continue
		}
		out.Since, old = at, raw
		if newest.Sub(core.ParseTime(at)) > 6*24*time.Hour {
			break // what has grown since last week is the most useful question
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if old != "" {
		var was stoapi.Map
		if json.Unmarshal([]byte(old), &was) == nil && was.Tree != nil {
			grow(out.Tree, was.Tree)
		}
	}
	return out, nil
}

// grow compares two counts. A part that had no name before was small then.
func grow(n, was *stoapi.Node) {
	d := n.Size - was.Size
	n.Growth = &d
	old := map[Name]*stoapi.Node{}
	for _, o := range was.Inside {
		if o.Kind != "rest" {
			old[o.Name] = o
		}
	}
	for _, x := range n.Inside {
		switch o := old[x.Name]; {
		case x.Kind == "rest":
		case o != nil && o.Kind == x.Kind:
			grow(x, o)
		case len(was.Inside) > 0:
			g := x.Size
			x.Growth = &g
		}
	}
}
