package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
)

type Event struct {
	ID     int64  `json:"id"`
	At     string `json:"at"`
	Name   string `json:"name"`
	Module string `json:"module"`
	Object Object `json:"object"`
	Data   Data   `json:"data"`
	// Person limits an event to one person, if set.
	Person string `json:"-"`
}

var eventSteps = []string{`
CREATE TABLE events (
  id INTEGER PRIMARY KEY AUTOINCREMENT, at TEXT NOT NULL, name TEXT NOT NULL, module TEXT NOT NULL,
  person TEXT NOT NULL, object TEXT NOT NULL, data TEXT NOT NULL
) STRICT;
CREATE INDEX events_at ON events(at);
`}

const eventLife = 24 * time.Hour

type listener struct {
	pattern string
	fn      func(context.Context, Event)
	ch      chan Event
}

type Events struct {
	s   *Store
	log *slog.Logger

	mu        sync.Mutex
	listeners []*listener
	watchers  map[chan struct{}]struct{}
}

// Match supports "file.trashed", "file.*" and "*".
func Match(pattern, name string) bool {
	if pattern == "*" || pattern == name {
		return true
	}
	p, ok := strings.CutSuffix(pattern, "*")
	return ok && strings.HasPrefix(name, p)
}

func (e *Events) on(ctx context.Context, wg *sync.WaitGroup, ready <-chan struct{}, pattern string, fn func(context.Context, Event)) {
	l := &listener{pattern: pattern, fn: fn, ch: make(chan Event, 256)}
	e.mu.Lock()
	e.listeners = append(e.listeners, l)
	e.mu.Unlock()
	wg.Go(func() {
		select {
		case <-ready:
		case <-ctx.Done():
			return
		}
		for {
			select {
			case <-ctx.Done():
				return
			case ev := <-l.ch:
				func() {
					defer func() {
						if v := recover(); v != nil {
							e.log.Error("listener failed", "event", ev.Name, "panic", v)
						}
					}()
					fn(ctx, ev)
				}()
			}
		}
	})
}

func (e *Events) emit(ctx context.Context, ev Event) {
	def, ok := catalog.Events[ev.Name]
	if !ok {
		e.log.Error("event is not in the catalogue", "event", ev.Name)
		if testingMode.Load() {
			panic("event is not in the catalogue: " + ev.Name)
		}
		return
	}
	if len(def.By) >= 3 {
		ev.Module = def.By[:3]
	}
	ev.At = Now()
	if ev.Data == nil {
		ev.Data = Data{}
	}
	o, _ := json.Marshal(ev.Object)
	d, err := json.Marshal(ev.Data)
	if err != nil {
		e.log.Error("event cannot be written", "event", ev.Name, "err", err)
		return
	}
	r, err := e.s.Exec(context.WithoutCancel(ctx), `INSERT INTO events (at,name,module,person,object,data) VALUES (?,?,?,?,?,?)`,
		ev.At, ev.Name, ev.Module, ev.Person, string(o), string(d))
	if err != nil {
		e.log.Error("event was not stored", "event", ev.Name, "err", err)
	} else {
		ev.ID, _ = r.LastInsertId()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, l := range e.listeners {
		if Match(l.pattern, ev.Name) {
			select {
			case l.ch <- ev:
			default:
				e.log.Warn("listener is too slow, event left out", "event", ev.Name, "pattern", l.pattern)
			}
		}
	}
	for w := range e.watchers {
		select {
		case w <- struct{}{}:
		default:
		}
	}
}

// Since returns stored events after a number, oldest first. complete is false
// when events in between have already been removed.
func (e *Events) Since(ctx context.Context, after int64, limit int) (list []Event, complete bool, err error) {
	var first sql.NullInt64
	if err := e.s.Read().QueryRowContext(ctx, `SELECT min(id) FROM events`).Scan(&first); err != nil {
		return nil, false, err
	}
	complete = !first.Valid || after >= first.Int64-1
	rows, err := e.s.Read().QueryContext(ctx, `SELECT id,at,name,module,person,object,data FROM events WHERE id > ? ORDER BY id LIMIT ?`, after, limit)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var ev Event
		var o, d string
		if err := rows.Scan(&ev.ID, &ev.At, &ev.Name, &ev.Module, &ev.Person, &o, &d); err != nil {
			return nil, false, err
		}
		if err := joinErr(json.Unmarshal([]byte(o), &ev.Object), json.Unmarshal([]byte(d), &ev.Data)); err != nil {
			return nil, false, err
		}
		list = append(list, ev)
	}
	return list, complete, rows.Err()
}

func (e *Events) Last(ctx context.Context) (id int64) {
	_ = e.s.Read().QueryRowContext(ctx, `SELECT coalesce(max(id),0) FROM events`).Scan(&id)
	return id
}

// watch signals that something new is stored.
func (e *Events) watch() (<-chan struct{}, func()) {
	c := make(chan struct{}, 1)
	e.mu.Lock()
	e.watchers[c] = struct{}{}
	e.mu.Unlock()
	return c, func() { e.mu.Lock(); delete(e.watchers, c); e.mu.Unlock() }
}

func (e *Events) clean(ctx context.Context) error {
	_, err := e.s.Exec(ctx, `DELETE FROM events WHERE at < ?`, FormatTime(time.Now().Add(-eventLife)))
	return err
}
