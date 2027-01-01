package iam

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// Everybody is signed out at once (IAM-17). Speed is more important than
// precision: the action looks for nobody, it ends all sessions, and it pauses
// what would cost days to set up again.

// Pausable is what another module stops in an emergency: incoming webhooks,
// links to files. It keeps the pause in its own records, so that it holds
// after a restart.
type Pausable interface {
	// PauseAll stops everything that is not stopped yet and returns it. Name is
	// what people see in the list. It must finish within ten seconds.
	PauseAll(ctx context.Context) ([]core.Object, error)
	// Release lets one of them work again. One that no longer exists is no error.
	Release(ctx context.Context, id string) error
}

type pausable struct {
	kind string
	part Pausable
}

// Pauses adds something that stops in an emergency. kind is a short word such
// as "webhook"; the page has a text for it. Call it while modules register.
func (m *Module) Pauses(kind string, p Pausable) { m.parts = append(m.parts, pausable{kind, p}) }

const (
	undoTime  = 10 * time.Minute
	partsTime = 8 * time.Second
)

type EmergencyIn struct {
	Reason string `json:"reason"`
	Keep   string `json:"keep,omitempty"`   // session, if left out, or nothing
	Tokens string `json:"tokens,omitempty"` // pause, if left out, or revoke
}

// Object is what has to be typed.
func (EmergencyIn) Object() core.Object { return core.Object{Kind: "server", Name: "everyone"} }

// EmergencyNumbers is what was affected.
type EmergencyNumbers struct {
	Sessions int `json:"sessions"`
	People   int `json:"people"`
	Tokens   int `json:"tokens"`
	Others   int `json:"others"` // webhooks, links
}

type Emergency struct {
	ID      string           `json:"id"`
	Reason  string           `json:"reason"`
	By      string           `json:"by"`
	At      string           `json:"at"`
	Keep    string           `json:"keep"`
	Tokens  string           `json:"tokens"`
	Numbers EmergencyNumbers `json:"numbers"`
	// UndoUntil is when the time ends in which everything can be released
	// together.
	UndoUntil string `json:"undoUntil"`
}

// Paused is one thing that waits for its release.
type Paused struct {
	Kind string `json:"kind"` // token, webhook, link
	ID   string `json:"id"`
	Name string `json:"name"`
	// Of is the person of a token.
	Of string `json:"of,omitempty"`
	At string `json:"at"`
	// UsedAt is the last use before the pause, TriedAt the last attempt since.
	UsedAt  string `json:"usedAt,omitempty"`
	TriedAt string `json:"triedAt,omitempty"`
}

func (p Paused) Object() core.Object { return core.Object{Kind: p.Kind, ID: p.ID, Name: p.Name} }

type EmergencyState struct {
	Now    *Emergency `json:"now"`
	Paused []Paused   `json:"paused"`
	// Would is what a start would affect.
	Would EmergencyNumbers `json:"would"`
	// MayEnd is true for Owners.
	MayEnd bool `json:"mayEnd"`
	// Stopped is the sentence of IAM-17-E1, if programs asked in vain.
	Stopped *fault.Fault `json:"stopped,omitempty"`
}

type EmergencyOut struct {
	Numbers EmergencyNumbers `json:"numbers"`
	// SignedOut says that the acting session has ended as well.
	SignedOut bool `json:"signedOut"`
	// Left names kinds of things that could not be paused.
	Left []string `json:"left"`
}

func (m *Module) registerEmergency() {
	a := func(name string, r core.Risk) core.Action {
		return core.Action{Name: name, Feature: "IAM-17", Permission: emergency, Risk: r}
	}
	core.Handle(m.k, a("iam.emergency.get", core.View), m.emergencyState)
	start := a("iam.emergency.start", core.Critical)
	start.Timeout = time.Minute
	core.Handle(m.k, start, m.startEmergency)
	release := a("iam.emergency.release", core.Change)
	release.Fresh = core.Yes
	core.Handle(m.k, release, func(c *core.Ctx, in Paused) (empty, error) { return empty{}, m.releasePaused(c, in) })
	all := a("iam.emergency.release-all", core.Change)
	all.Fresh = core.Yes
	core.Handle(m.k, all, m.releaseAll)
	end := a("iam.emergency.end", core.Change)
	end.Fresh = core.Yes
	core.Handle(m.k, end, m.endEmergency)
}

// running returns the emergency that nobody has ended yet, or nil.
func (m *Module) running(ctx context.Context) (*Emergency, error) {
	var e Emergency
	var numbers string
	err := m.k.DB().QueryRowContext(ctx, `SELECT id, reason, by_name, at, keep, tokens, numbers FROM iam_emergency WHERE ended_at = ''`).
		Scan(&e.ID, &e.Reason, &e.By, &e.At, &e.Keep, &e.Tokens, &numbers)
	if errNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	e.UndoUntil = core.FormatTime(core.ParseTime(e.At).Add(undoTime))
	return &e, json.Unmarshal([]byte(numbers), &e.Numbers)
}

func (m *Module) paused(ctx context.Context) ([]Paused, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT 'token', t.id, t.name, i.name, t.paused_at, t.used_at, t.missed_at FROM iam_token t JOIN iam_identity i ON i.id = t.person
	    WHERE t.state = 'paused' AND t.paused_why = 'emergency'
	  UNION ALL SELECT kind, id, name, '', at, '', '' FROM iam_paused ORDER BY 1, 7 DESC, 6 DESC, 3`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Paused{}
	for rows.Next() {
		var p Paused
		if err := rows.Scan(&p.Kind, &p.ID, &p.Name, &p.Of, &p.At, &p.UsedAt, &p.TriedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

var numbersInWords = []string{"No", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten"}

// integrations is the sentence of IAM-17-E1 with the real number.
func integrations(n int) *fault.Fault {
	f := *fault.Spec("IAM-17-E1")
	word := fmt.Sprint(n)
	if n < len(numbersInWords) {
		word = numbersInWords[n]
	}
	f.Message = strings.Replace(f.Message, "Three", word, 1)
	if n == 1 {
		f.Message = "One integration stopped because its token is paused."
	}
	return &f
}

func (m *Module) emergencyState(c *core.Ctx, _ empty) (out EmergencyState, err error) {
	if out.Now, err = m.running(c); err != nil {
		return out, err
	}
	if out.Paused, err = m.paused(c); err != nil {
		return out, err
	}
	tried := 0
	for _, p := range out.Paused {
		if p.TriedAt != "" {
			tried++
		}
	}
	if tried > 0 {
		out.Stopped = integrations(tried)
	}
	out.MayEnd = rank(c.Person) == 0
	err = m.k.DB().QueryRowContext(c, `SELECT count(*), count(DISTINCT person), (SELECT count(*) FROM iam_token WHERE state = 'active') FROM iam_session WHERE state <> 'ended'`).
		Scan(&out.Would.Sessions, &out.Would.People, &out.Would.Tokens)
	return out, err
}

func (m *Module) startEmergency(c *core.Ctx, in EmergencyIn) (out EmergencyOut, err error) {
	reason := strings.TrimSpace(in.Reason)
	if n := utf8.RuneCountInString(reason); n < 3 || n > 200 || !printable(reason) {
		return out, fault.Invalid("reason", "Say in one sentence why, with at most 200 characters.")
	}
	if in.Keep == "" {
		in.Keep = "session"
	}
	if in.Tokens == "" {
		in.Tokens = "pause"
	}
	if in.Keep != "session" && in.Keep != "nothing" {
		return out, fault.Invalid("keep", "Keep your own session, or nothing.")
	}
	if in.Tokens != "pause" && in.Tokens != "revoke" {
		return out, fault.Invalid("tokens", "Pause the access tokens, or revoke them.")
	}
	m.together.Lock()
	defer m.together.Unlock()
	id, now := core.NewID(), core.FormatTime(m.now())
	mine := ""
	if in.Keep == "session" {
		mine = c.Session.ID
	}
	// From here on it is carried through, whatever happens to the one who asked.
	ctx := context.WithoutCancel(c)
	err = m.k.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE iam_emergency SET ended_at = ?, ended_by = ? WHERE ended_at = ''`, now, "a new start"); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO iam_emergency (id,reason,person,by_name,at,keep,tokens) VALUES (?,?,?,?,?,?,?)`, id, reason, c.Person.ID, c.Person.Name, now, in.Keep, in.Tokens)
		return err
	})
	if err != nil {
		return out, err
	}
	if err := m.k.DB().QueryRowContext(ctx, `SELECT count(DISTINCT person) FROM iam_session WHERE state <> 'ended' AND id <> ?`, mine).Scan(&out.Numbers.People); err != nil {
		return out, err
	}
	// Tokens first: a program is faster than a person.
	if in.Tokens == "revoke" {
		out.Numbers.Tokens, err = m.endTokens(ctx, `id <> ?`, "emergency", c.Person.ID, c.Person.Name, mine)
	} else {
		out.Numbers.Tokens, err = m.pauseTokens(ctx, mine)
	}
	if err != nil {
		return out, err
	}
	if out.Numbers.Sessions, err = m.end(ctx, ending{except: mine, reason: "emergency", by: c.Person.ID, byName: c.Person.Name}); err != nil {
		return out, err
	}
	out.Numbers.Others, out.Left = m.pauseParts(ctx, now)
	if in.Keep == "nothing" {
		c.ClearSession()
		out.SignedOut = true
	}
	b, _ := json.Marshal(out.Numbers)
	if _, err := m.k.Records.Exec(ctx, `UPDATE iam_emergency SET numbers = ? WHERE id = ?`, string(b), id); err != nil {
		return out, err
	}
	for k, v := range map[string]any{"reason": reason, "keep": in.Keep, "tokens": in.Tokens, "sessions": out.Numbers.Sessions, "people": out.Numbers.People, "stoppedTokens": out.Numbers.Tokens, "stoppedOthers": out.Numbers.Others} {
		c.Note(k, v)
	}
	m.k.Emit("access.emergency-started", core.Object{Kind: "emergency", ID: id}, core.Data{"reason": reason, "by": c.Person.Name, "sessions": out.Numbers.Sessions, "tokens": out.Numbers.Tokens, "others": out.Numbers.Others, "how": in.Tokens})
	if d, ok := core.Use[*dsk.Desk](m.k, "desk"); ok {
		if err := d.TellAll(ctx, dsk.Note{Cause: emergencyCause, Need: emergency, Severity: "critical", Kind: dsk.KindNews, Module: "IAM", Title: c.Person.Name + " signed everyone out",
			Body: "Reason: " + reason + " What was paused waits for its release under Account, Emergency."}); err != nil {
			m.k.Log.Warn("the emergency could not be announced", "err", err)
		}
	}
	return out, nil
}

const emergencyCause = "iam.emergency"

// pauseTokens pauses every token but one.
func (m *Module) pauseTokens(ctx context.Context, except string) (int, error) {
	var list []string
	err := m.k.Tx(ctx, func(tx *sql.Tx) error {
		list = nil
		rows, err := tx.Query(`UPDATE iam_token SET state = 'paused', paused_why = 'emergency', paused_at = ?, missed_at = '' WHERE state = 'active' AND id <> ? RETURNING id`, core.FormatTime(m.now()), except)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			list = append(list, id)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		// One that its own limits had stopped needs the stronger release now.
		_, err = tx.Exec(`UPDATE iam_token SET paused_why = 'emergency' WHERE state = 'paused'`)
		return err
	})
	for _, id := range list {
		m.k.EndSession(id)
	}
	return len(list), err
}

// pauseParts stops what other modules have, all at the same time. One that
// does not answer in time does not hold up the others.
func (m *Module) pauseParts(ctx context.Context, now string) (n int, left []string) {
	left = []string{}
	ctx, stop := context.WithTimeout(ctx, partsTime)
	defer stop()
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, p := range m.parts {
		wg.Go(func() {
			list, err := p.part.PauseAll(ctx)
			for _, o := range list {
				if _, e := m.k.Records.Exec(context.WithoutCancel(ctx), `INSERT INTO iam_paused (kind,id,name,at) VALUES (?,?,?,?) ON CONFLICT DO UPDATE SET name = excluded.name, at = excluded.at`, p.kind, o.ID, o.Name, now); e != nil {
					err = e
				}
			}
			mu.Lock()
			defer mu.Unlock()
			n += len(list)
			if err != nil {
				m.k.Log.Error("something could not be paused in the emergency", "kind", p.kind, "err", err)
				left = append(left, p.kind)
			}
		})
	}
	wg.Wait()
	return n, left
}

func (m *Module) releasePaused(c *core.Ctx, in Paused) error {
	if in.Kind == "token" {
		if c.Person.Program != nil && c.Person.Program.ID == in.ID {
			return fault.Forbidden(emergency)
		}
		r, err := m.k.Records.Exec(c, `UPDATE iam_token SET state = 'active', paused_why = '', paused_at = '', missed_at = '' WHERE id = ? AND name = ? AND state = 'paused' AND paused_why = 'emergency'`, in.ID, in.Name)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return fault.NotFound()
		}
		return nil
	}
	var found int
	err := m.k.DB().QueryRowContext(c, `SELECT 1 FROM iam_paused WHERE kind = ? AND id = ? AND name = ?`, in.Kind, in.ID, in.Name).Scan(&found)
	if errNoRows(err) {
		return fault.NotFound()
	}
	if err != nil {
		return err
	}
	for _, p := range m.parts {
		if p.kind == in.Kind {
			if err := p.part.Release(c, in.ID); err != nil {
				return err
			}
		}
	}
	_, err = m.k.Records.Exec(c, `DELETE FROM iam_paused WHERE kind = ? AND id = ?`, in.Kind, in.ID)
	return err
}

// releaseAll is for a start by mistake: only for ten minutes, later each thing
// needs its own decision.
func (m *Module) releaseAll(c *core.Ctx, _ empty) (out EndOut, err error) {
	e, err := m.running(c)
	if err != nil {
		return out, err
	}
	if e == nil || m.now().After(core.ParseTime(e.UndoUntil)) {
		return out, fault.New(409, "IAM-RELEASE-ONE-BY-ONE", "The ten minutes in which everything can be released together are over.", "Release what you need one by one.")
	}
	list, err := m.paused(c)
	if err != nil {
		return out, err
	}
	for _, p := range list {
		if err := m.releasePaused(c, p); err != nil && fault.From(err).Code != fault.NotFound().Code {
			c.Note("released", out.Ended)
			return out, err
		}
		out.Ended++
	}
	c.Note("released", out.Ended)
	return out, nil
}

func (m *Module) endEmergency(c *core.Ctx, _ empty) (empty, error) {
	if rank(c.Person) != 0 || c.Person.Program != nil {
		return empty{}, fault.New(403, "IAM-OWNER-ENDS", "Only an Owner can end the emergency.", "Ask an Owner of this server.")
	}
	r, err := m.k.Records.Exec(c, `UPDATE iam_emergency SET ended_at = ?, ended_by = ? WHERE ended_at = ''`, core.FormatTime(m.now()), c.Person.Name)
	if err != nil {
		return empty{}, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return empty{}, fault.NotFound()
	}
	if d, ok := core.Use[*dsk.Desk](m.k, "desk"); ok {
		_ = d.Settle(c, emergencyCause, c.Person.Name)
	}
	return empty{}, nil
}

// missed notes that a program asks in vain because its token is paused.
func (m *Module) missed(ctx context.Context, id string, now time.Time) {
	if _, err := m.k.Records.Exec(context.WithoutCancel(ctx), `UPDATE iam_token SET missed_at = ? WHERE id = ? AND state = 'paused' AND missed_at < ?`, core.FormatTime(now), id, core.FormatTime(now.Add(-time.Minute))); err != nil {
		m.k.Log.Warn("the attempt of a paused access token was not noted", "err", err)
	}
}

// needsSecond tells whether a password alone is not enough because of an
// emergency. An Owner without anything stronger still comes in through the
// tunnel, or nobody could end it.
func (m *Module) needsSecond(ctx context.Context, p *person) (bool, error) {
	e, err := m.running(ctx)
	return e != nil && rank(&p.Person) != 0, err
}
