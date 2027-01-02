package alr

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
)

// The sign of life (ALR-09). A server that is gone cannot say so. NOVA sends
// "I am alive" to another place, and that place has to raise the alarm when
// nothing arrives. NOVA cannot do that part, and it says so until a person has
// seen the alarm with their own eyes.

// States of the proof.
const (
	lifeNew    = "new"    // never tried
	lifeTrying = "trying" // the signal is stopped on purpose
	lifeProven = "proven"
	lifeFailed = "failed" // no alarm came
)

const (
	lifeKey   = "life"
	maxSign   = 1024          // bytes, ALR-09
	tryAtMost = 3 * time.Hour // then the signs go on, whoever forgot
)

// life is stored as a whole. The address is sealed: whoever knows it could
// send signs in place of this server.
type life struct {
	Sealed []byte `json:"sealed"`
	Hint   string `json:"hint"`
	Proof  string `json:"proof"`
	// Proven is when a person confirmed the alarm, Tried when the signal was
	// stopped for it.
	Proven string `json:"proven,omitempty"`
	Tried  string `json:"tried,omitempty"`
	Good   string `json:"good,omitempty"` // last sign that was accepted
	Last   string `json:"last,omitempty"` // last attempt
	Failed int    `json:"failed"`
	Reason string `json:"reason,omitempty"`
	By     string `json:"by,omitempty"`
	// Away: planned silence until then, told to the other place.
	Away string `json:"away,omitempty"`

	busy bool
}

type lifeOut struct {
	On      bool   `json:"on"`
	Hint    string `json:"hint,omitempty"`
	Minutes int    `json:"minutes"`
	Proof   string `json:"proof"`
	Proven  string `json:"proven,omitempty"`
	Tried   string `json:"tried,omitempty"`
	// Alarm is when the other place should have noticed during a trial.
	Alarm   string       `json:"alarm,omitempty"`
	Good    string       `json:"good,omitempty"`
	Failed  int          `json:"failed"`
	Reason  string       `json:"reason,omitempty"`
	Away    string       `json:"away,omitempty"`
	Example string       `json:"example"` // exactly what is sent
	Notice  *fault.Fault `json:"notice,omitempty"`
}

func (m *Module) loadLife(ctx context.Context) error {
	m.life = life{Proof: lifeNew}
	if s := m.meta(ctx, lifeKey); s != "" {
		return json.Unmarshal([]byte(s), &m.life)
	}
	return nil
}

func (m *Module) saveLife(ctx context.Context) {
	b, _ := json.Marshal(m.life)
	m.setMeta(context.WithoutCancel(ctx), lifeKey, string(b))
}

func (m *Module) lifeEvery() time.Duration {
	return time.Duration(m.k.Settings.Int("alr.sign-of-life")) * time.Minute
}

// sign is the whole message: that the server lives and how its most important
// parts are. No name, no address, no project.
type sign struct {
	Nova     int               `json:"nova"` // version of this form
	Alive    bool              `json:"alive"`
	At       string            `json:"at"`
	EverySec int               `json:"everySec"`
	State    string            `json:"state"` // ok, warning or critical
	Parts    map[string]string `json:"parts"`
	// PauseSec announces a planned silence, such as a restart.
	PauseSec int `json:"pauseSec,omitempty"`
}

// sign is made with the lock held.
func (m *Module) sign(pause time.Duration) []byte {
	s := sign{Nova: 1, Alive: true, At: core.FormatTime(m.now()), EverySec: int(m.lifeEvery().Seconds()), State: "ok", Parts: map[string]string{"disk": "ok", "memory": "ok", "services": "ok", "backups": "ok"}, PauseSec: int(pause.Seconds())}
	worse := func(part, sev string) {
		v := map[string]string{Notice: "ok", Warning: "warning", Critical: "critical"}[sev]
		rank := map[string]int{"ok": 0, "warning": 1, "critical": 2}
		if part != "" && rank[v] > rank[s.Parts[part]] {
			s.Parts[part] = v
		}
		if rank[v] > rank[s.State] {
			s.State = v
		}
	}
	for _, a := range m.live {
		if !a.active() {
			continue
		}
		switch a.Rule {
		case diskFull, diskWill, diskFiles:
			worse("disk", a.Severity)
		case memPress, stopped, nearLimit:
			worse("memory", a.Severity)
		case svcFailed, unhealthy, restarting:
			worse("services", a.Severity)
		case bkpMissing, bkpTest, bkpUnusual:
			worse("backups", a.Severity)
		default:
			worse("", a.Severity)
		}
	}
	b, _ := json.Marshal(s)
	return b
}

// signs sends the signs of life.
func (m *Module) signs(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	// A restart that was announced is over as soon as NOVA runs again.
	m.back()
	for {
		m.signTurn(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (m *Module) signTurn(ctx context.Context) {
	m.mu.Lock()
	l, every, now := &m.life, m.lifeEvery(), m.now()
	if l.Proof == lifeTrying && now.Sub(core.ParseTime(l.Tried)) > tryAtMost {
		// Nobody has answered. A forgotten trial must not become the real silence.
		l.Proof = lifeFailed
		m.saveLife(ctx)
		m.changed()
	}
	if len(l.Sealed) == 0 || every == 0 || l.Proof == lifeTrying || l.busy || now.Before(core.ParseTime(l.Away)) {
		m.mu.Unlock()
		return
	}
	wait := every
	if l.Failed > 0 { // a short failure of the network should not become an alarm there
		wait = min(every, time.Minute)
	}
	if last := core.ParseTime(l.Last); l.Last != "" && now.Sub(last) < wait-time.Second && !last.After(now) {
		m.mu.Unlock()
		return
	}
	l.busy = true
	body := m.sign(0)
	m.mu.Unlock()
	m.sendSign(ctx, body)
}

// sendSign hands one sign to the sender and notes the result.
func (m *Module) sendSign(ctx context.Context, body []byte) {
	m.mu.Lock()
	sealed := m.life.Sealed
	m.mu.Unlock()
	u, err := m.box.Open(sealed, "alr_life", "address")
	if err == nil {
		err = m.ask(ctx, sender.OpPost, sender.Post{URL: string(u), Body: body})
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	l := &m.life
	l.busy = false
	if ctx.Err() != nil || string(l.Sealed) != string(sealed) {
		return
	}
	server := core.Object{Kind: "server", ID: "server"}
	l.Last = core.FormatTime(m.now())
	if err == nil {
		l.Good, l.Failed, l.Reason = l.Last, 0, ""
		m.saveLife(ctx)
		delete(m.held, key(silent, server))
		m.quick[key(silent, server)] = true
		m.changed()
		return
	}
	l.Failed++
	l.Reason = fault.From(err).Message
	m.saveLife(ctx)
	m.changed()
	if l.Failed < 2 {
		return
	}
	detail := "Two signs of life could not be sent. Perhaps only the connection between both places is affected: " + l.Reason
	if l.Failed == 2 {
		m.k.Emit("heartbeat.missing", server, core.Data{"last": l.Good, "state": "connection", "reason": l.Reason})
	}
	m.hold(silent, server, 0, detail, "")
}

// away tells the other place about a planned silence. A plain service that
// only counts signs cannot understand it; its waiting time has to be longer
// than a restart.
func (m *Module) away(ctx context.Context, d time.Duration) {
	m.mu.Lock()
	if len(m.life.Sealed) == 0 || m.lifeEvery() == 0 || m.life.Proof == lifeTrying {
		m.mu.Unlock()
		return
	}
	body := m.sign(d)
	m.life.Away = core.FormatTime(m.now().Add(d))
	m.life.busy = true
	m.mu.Unlock()
	m.sendSign(ctx, body)
}

// back ends a planned silence; the next sign goes out at once.
func (m *Module) back() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.life.Away != "" {
		m.life.Away, m.life.Last = "", ""
		m.saveLife(context.Background())
	}
}

func (m *Module) lifeNow() lifeOut {
	l := m.life
	out := lifeOut{On: len(l.Sealed) > 0 && m.lifeEvery() > 0, Hint: l.Hint, Minutes: m.k.Settings.Int("alr.sign-of-life"), Proof: l.Proof, Proven: l.Proven, Tried: l.Tried, Good: l.Good, Failed: l.Failed, Reason: l.Reason, Away: l.Away, Example: string(m.sign(0))}
	if out.Proof == "" {
		out.Proof = lifeNew
	}
	if l.Proof == lifeTrying {
		out.Alarm = core.FormatTime(core.ParseTime(l.Tried).Add(2*m.lifeEvery() + time.Minute))
	}
	if l.Proof == lifeFailed {
		out.Notice = fault.Spec("ALR-09-E1")
	}
	return out
}

func (m *Module) lifeActions() {
	target := core.Object{Kind: "sign-of-life", ID: "sign-of-life", Name: "Sign of life"}
	act := func(name string, risk core.Risk, fn func(c *core.Ctx, l *life) error) {
		core.Handle(m.k, core.Action{Name: name, Feature: "ALR-09", Permission: "alerts.manage", Risk: risk}, func(c *core.Ctx, _ struct{}) (lifeOut, error) {
			m.mu.Lock()
			defer m.mu.Unlock()
			if fn != nil {
				c.Target = target
				if err := fn(c, &m.life); err != nil {
					return lifeOut{}, err
				}
				m.saveLife(c)
				m.changed()
			}
			return m.lifeNow(), nil
		})
	}
	act("alerts.life", core.View, nil)
	core.Handle(m.k, core.Action{Name: "alerts.life.set", Feature: "ALR-09", Permission: "alerts.manage", Risk: core.Change, Timeout: 40 * time.Second}, func(c *core.Ctx, in struct {
		// URL is empty to keep the address.
		URL     string `json:"url"`
		Minutes int    `json:"minutes"`
	}) (lifeOut, error) {
		c.Target = target
		if in.Minutes < 1 || in.Minutes > 60 {
			return lifeOut{}, fault.Invalid("minutes", "Choose between 1 and 60 minutes.")
		}
		m.mu.Lock()
		had := len(m.life.Sealed) > 0
		m.mu.Unlock()
		if in.URL == "" && !had {
			return lifeOut{}, fault.Invalid("url", "Enter the address that the other place gave you.")
		}
		var host string
		if in.URL != "" {
			in.URL = strings.TrimSpace(in.URL)
			u, err := sender.CheckURL(in.URL)
			if err != nil {
				return lifeOut{}, err
			}
			if err := outside(u); err != nil {
				return lifeOut{}, err
			}
			host = u.Host
			// One sign at once: a typing mistake is seen now and not at night.
			m.mu.Lock()
			body := m.sign(0)
			m.mu.Unlock()
			if err := m.ask(c, sender.OpPost, sender.Post{URL: in.URL, Body: body}); err != nil {
				return lifeOut{}, err
			}
		}
		if _, err := m.k.Settings.Set(c, c.Person.ID, "", "alr.sign-of-life", in.Minutes); err != nil {
			return lifeOut{}, err
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		if in.URL != "" {
			now := core.FormatTime(m.now())
			m.life = life{Sealed: m.box.Seal([]byte(in.URL), "alr_life", "address"), Hint: host, Proof: lifeNew, Good: now, Last: now, By: c.Person.Name}
		}
		c.Note("to", m.life.Hint)
		c.Note("minutes", in.Minutes)
		m.saveLife(c)
		m.changed()
		return m.lifeNow(), nil
	})
	act("alerts.life.off", core.Change, func(c *core.Ctx, l *life) error {
		c.Note("to", l.Hint)
		*l = life{Proof: lifeNew}
		server := core.Object{Kind: "server", ID: "server"}
		delete(m.held, key(silent, server))
		m.quick[key(silent, server)] = true
		m.poke()
		return nil
	})
	act("alerts.life.try", core.Change, func(c *core.Ctx, l *life) error {
		if len(l.Sealed) == 0 || m.lifeEvery() == 0 {
			return fault.New(409, "ALR-NO-LIFE", "No sign of life is set up.", "Enter the address of the other place first.")
		}
		if l.Failed > 0 {
			return fault.New(409, "ALR-LIFE-FAILS", "The last sign did not arrive, so a trial would prove nothing.", "Repair the connection first.")
		}
		l.Proof, l.Tried = lifeTrying, core.FormatTime(m.now())
		return nil
	})
	core.Handle(m.k, core.Action{Name: "alerts.life.confirm", Feature: "ALR-09", Permission: "alerts.manage", Risk: core.Change}, func(c *core.Ctx, in struct {
		// Arrived: a person has seen the alarm of the other place.
		Arrived bool `json:"arrived"`
	}) (lifeOut, error) {
		c.Target = target
		m.mu.Lock()
		defer m.mu.Unlock()
		l := &m.life
		if l.Proof != lifeTrying && (l.Proof != lifeFailed || !in.Arrived || l.Tried == "") {
			return lifeOut{}, fault.New(409, "ALR-NO-TRIAL", "No trial is running.", "Start one first.")
		}
		l.Proof, l.Last = lifeFailed, "" // in both cases the signs go on at once
		if in.Arrived {
			l.Proof, l.Proven = lifeProven, core.FormatTime(m.now())
		}
		c.Note("arrived", in.Arrived)
		m.saveLife(c)
		m.changed()
		return m.lifeNow(), nil
	})
}

// outside refuses an address that obviously stays here. The sender checks the
// real address once more when it connects.
func outside(u *url.URL) error {
	if h := u.Hostname(); h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") || !strings.ContainsAny(h, ".:") {
		return fault.Invalid("url", "This address is inside. A place that falls silent together with this server cannot notice it.")
	}
	return nil
}

// Proven tells the readiness list whether the silence of this server would be
// noticed.
func (m *Module) Proven() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.life.Proof == lifeProven && len(m.life.Sealed) > 0 && m.lifeEvery() > 0
}
