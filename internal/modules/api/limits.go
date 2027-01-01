package api

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

// Limits of programs (API-05). Every token has an allowance that refills
// evenly. All tokens of one person together have four of them, and the same
// changing function takes at most a fifth, so that a program in a loop cannot
// restart something all day. What is refused is counted too: a program that
// does not listen is paused, and its person is told.
const (
	forPerson   = 4
	forFunction = 5
	atOnce      = 24 // wishes of all programs at the same moment
	readAtOnce  = 12 // of them, those that only read
	deafLeast   = 100
)

type bucket struct {
	left float64
	at   time.Duration
}

// take removes one and returns how long the next one takes if none is left.
func (b *bucket) take(most int, now time.Duration) (wait time.Duration) {
	perSecond := float64(most) / 60
	b.left = min(float64(most), b.left+(now-b.at).Seconds()*perSecond)
	b.at = now
	if b.left < 1 {
		return time.Duration((1 - b.left) / perSecond * float64(time.Second))
	}
	b.left--
	return 0
}

type counted struct {
	bucket
	functions map[string]*bucket
	deaf      int // refused requests since from
	from      time.Duration
}

func seconds(d time.Duration) int { return max(1, int(math.Ceil(d.Seconds()))) }

func tooMany(wait time.Duration, limit int) error {
	n := seconds(wait)
	f := fault.Spec("API-05-E1").WithStatus(429).With("wait", n).With("limit", limit)
	f.Message = fmt.Sprintf("Too many requests. Try again in %d seconds.", n)
	if n == 1 {
		f.Message = "Too many requests. Try again in 1 second."
	}
	return f
}

// count is core.Kernel.Programs.
func (m *Module) count(c *core.Ctx) (done func(), a *core.Allowance, err error) {
	if c.Meta.Way() == "companion" && iam.Public(c.Meta) && !m.k.Settings.Bool(setCompanion) {
		return nil, nil, fault.New(403, "API-COMPANION-OFF", "The command-line companion cannot be used from outside on this server.", "Use it on the server itself or through the SSH tunnel, or ask an administrator.")
	}
	limit, now, token := m.k.Settings.Int(setRequests), m.tick(), c.Session.ID
	read := c.Action.Risk <= core.View

	m.mu.Lock()
	t := m.tokens[token]
	if t == nil {
		t = &counted{bucket: bucket{float64(limit), now}, functions: map[string]*bucket{}, from: now}
		m.tokens[token] = t
	}
	p := m.people[c.Person.ID]
	if p == nil {
		p = &bucket{float64(limit * forPerson), now}
		m.people[c.Person.ID] = p
	}
	wait := t.take(limit, now)
	if wait == 0 {
		wait = p.take(limit*forPerson, now)
	}
	if wait == 0 && !read {
		f := t.functions[c.Action.Name]
		share := max(2, limit/forFunction)
		if f == nil {
			f = &bucket{float64(share), now}
			t.functions[c.Action.Name] = f
		}
		wait = f.take(share, now)
	}
	if wait > 0 {
		if now-t.from > time.Minute {
			t.deaf, t.from = 0, now
		}
		t.deaf++
		stop := t.deaf >= max(limit, deafLeast)
		if stop {
			t.deaf = 0
		}
		m.mu.Unlock()
		if stop {
			m.pause(c)
		}
		return nil, nil, tooMany(wait, limit)
	}
	a = &core.Allowance{Limit: limit, Left: int(t.left), Reset: int(math.Ceil((float64(limit) - t.left) * 60 / float64(limit)))}
	// People are not counted here at all, so they always come first.
	if m.running >= atOnce || read && m.reading >= readAtOnce {
		m.mu.Unlock()
		return nil, nil, fault.New(503, "API-BUSY", "The server has too much to do for programs right now.", "Try again in a few seconds.").With("wait", 2)
	}
	m.running++
	if read {
		m.reading++
	}
	m.mu.Unlock()
	if c.Action.Ends != nil || c.Action.Trial {
		m.uses(c)
	}
	return func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		m.running--
		if read {
			m.reading--
		}
	}, a, nil
}

// pause stops a program that does not listen.
func (m *Module) pause(c *core.Ctx) {
	if m.iam == nil {
		return
	}
	ctx := context.WithoutCancel(c)
	person, name, err := m.iam.PauseToken(ctx, c.Session.ID, "limits")
	if err != nil {
		return // somebody else was faster, or it has ended
	}
	o := core.Object{Kind: "token", ID: c.Session.ID, Name: name}
	if err := m.k.Audit.System(ctx, "api.token.pause", "API-05", o, core.Data{"person": c.Person.Name, "limit": m.k.Settings.Int(setRequests)}); err != nil {
		m.k.Log.Error("the pause of an access token could not be recorded", "err", err)
	}
	if d, ok := core.Use[*dsk.Desk](m.k, "desk"); ok {
		err := d.Tell(ctx, person, dsk.Note{Cause: "token-paused:" + o.ID, Module: "API", Severity: dsk.Warning, Kind: dsk.KindNews, Object: o,
			Title: "The access token “" + name + "” was paused.", Body: "The program that uses it ignored the limit of requests. Correct the program, then release the token."})
		if err != nil {
			m.k.Log.Warn("the pause of an access token was not told", "err", err)
		}
	}
}

// uses notes who still uses a function that ends, at most once a minute.
func (m *Module) uses(c *core.Ctx) {
	key, now := c.Session.ID+" "+c.Action.Name, m.tick()
	m.mu.Lock()
	last, seen := m.noted[key]
	if seen && now-last < time.Minute {
		m.mu.Unlock()
		return
	}
	m.noted[key] = now
	m.mu.Unlock()
	at := core.Now()
	if _, err := m.k.Records.Exec(context.WithoutCancel(c), `INSERT INTO api_use VALUES (?1,?2,?3,?4,1,?5,?5) ON CONFLICT DO UPDATE SET count = count + 1, last_at = ?5, name = ?3`,
		c.Session.ID, c.Action.Name, c.Person.Program.Name, c.Person.ID, at); err != nil {
		m.k.Log.Warn("the use of a function could not be noted", "err", err)
	}
}

func (m *Module) clean(ctx context.Context) {
	now := m.tick()
	m.mu.Lock()
	for id, t := range m.tokens {
		if now-t.at > time.Hour {
			delete(m.tokens, id)
		}
	}
	for id, p := range m.people {
		if now-p.at > time.Hour {
			delete(m.people, id)
		}
	}
	for k, at := range m.noted {
		if now-at > time.Hour {
			delete(m.noted, k)
		}
	}
	m.mu.Unlock()
	if _, err := m.k.Records.Exec(ctx, `DELETE FROM api_use WHERE last_at < ?`, core.FormatTime(time.Now().Add(-400*24*time.Hour))); err != nil {
		m.k.Log.Warn("old uses could not be removed", "err", err)
	}
}
