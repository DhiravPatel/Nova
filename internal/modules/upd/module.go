// Package upd is the UPD module of Core: it knows about new versions, asks
// the Updater for an exchange, and evaluates warnings about holes.
package upd

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	helper "github.com/nova-desktop/nova/internal/helper/upd"
	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/updater"
)

// Settings and their values.
const (
	keyCheck    = "upd.check"
	keyWhen     = "upd.install-new-versions-of-nova"
	keyWindow   = "upd.window-hour"
	keyWatch    = "upd.watch-after-an-update"
	keyCritical = "upd.critical-holes"

	byHand       = "by hand"
	tellMe       = "tell me"
	securitySelf = "security by itself"
	inWindow     = "everything in the window"
	closeIt      = "close the function"
	updateIt     = "tell me and update"
)

const jobKind = "upd.install"

type module struct {
	k   *core.Kernel
	now func() time.Time

	looking sync.Mutex

	mu     sync.RWMutex
	closed map[string]error // module or feature -> what people read

	looks sync.Mutex // one try of an earlier version at a time
	self  *self      // health of NOVA itself
	errs  *ring      // the last errors of Core
	facts facts      // packages for support
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	m := &module{k: k, now: time.Now, closed: map[string]error{}, errs: &ring{}}
	m.self = newSelf(m)
	k.Log = slog.New(&listener{k.Log.Handler(), m.errs})
	if err := k.Migrate("UPD", []string{`CREATE TABLE upd_facts (key TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT`}); err != nil {
		return err
	}
	for _, s := range []core.SettingDef{
		{Key: keyCheck, Kind: core.Choice, Default: "daily", Options: []string{"daily", "weekly", byHand}, Module: "UPD",
			Name: "Look for new versions", Meaning: "How often NOVA asks for the signed list of versions. Only its version and channel are sent."},
		{Key: keyWhen, Kind: core.Choice, Default: securitySelf, Options: []string{tellMe, securitySelf, inWindow}},
		{Key: keyWindow, Kind: core.Int, Default: 3, Min: 0, Max: 23, Module: "UPD",
			Name: "Hour of the update window", Meaning: "Updates that wait for the window begin in this hour of the server's day"},
		{Key: keyWatch, Kind: core.Int, Default: 5, Min: 2, Max: 60, Unit: "minutes"},
		{Key: keyCritical, Kind: core.Choice, Default: updateIt, Options: []string{tellMe, closeIt, updateIt}},
		{Key: keyChannel, Kind: core.Choice, Default: m.firstChannel(), Options: channels, Changed: m.look},
	} {
		if err := k.Setting(s); err != nil {
			return err
		}
	}
	k.EventsNeed("UPD", "server.update")
	k.Closed = m.isClosed
	k.Jobs.Resumable(jobKind, m.follow)
	m.actions()
	m.channelActions()
	m.earlierActions()
	m.safeActions()
	m.selfActions()
	m.factsActions()
	k.OnStart(func(ctx context.Context) error {
		m.look(ctx)
		m.safeTold(ctx)
		k.Every(time.Minute, m.tick)
		k.Every(time.Minute, m.self.tick)
		return nil
	})
	return nil
}

func (m *module) fact(ctx context.Context, key string) string {
	var v string
	_ = m.k.DB().QueryRowContext(ctx, `SELECT value FROM upd_facts WHERE key=?`, key).Scan(&v)
	return v
}

func (m *module) setFact(ctx context.Context, key, value string) error {
	return m.k.Tx(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO upd_facts VALUES (?,?) ON CONFLICT DO UPDATE SET value=excluded.value`, key, value)
		return err
	})
}

// once is true for the first call with a key.
func (m *module) once(ctx context.Context, key string) bool {
	if m.fact(ctx, key) != "" {
		return false
	}
	return m.setFact(ctx, key, core.Now()) == nil
}

func (m *module) release() install.Release {
	r, err := install.LoadRelease(m.k.Dirs)
	if err != nil {
		r.Channel = "stable" // development, without an installed release file
	}
	return r
}

// tick asks for the lists when it is time and acts on what they say.
func (m *module) tick(ctx context.Context) {
	what := ""
	every := map[string]time.Duration{"daily": 24 * time.Hour, "weekly": 7 * 24 * time.Hour}[m.k.Settings.String(keyCheck)]
	if every > 0 {
		// Critical warnings are asked for every hour, in a small file of their own.
		if m.due(ctx, updater.NoticesAsked, time.Hour) {
			what = updater.NoticesAsked
		}
		if m.due(ctx, updater.Versions, every) {
			what = "all"
		}
	}
	if what != "" {
		c := m.k.System(ctx, "upd.check", "UPD-01")
		if _, err := core.Call[struct{}](c, c.Helper(), helper.OpFetch, helper.FetchIn{What: what}); err != nil {
			m.k.Log.Warn("the lists of versions and warnings were not fetched", "err", err)
		}
	}
	m.look(ctx)
}

// due plans the next request for a random minute, so that not all servers
// ask at the same time.
func (m *module) due(ctx context.Context, what string, every time.Duration) bool {
	now := m.now()
	at := core.ParseTime(m.fact(ctx, "next:"+what))
	if now.Before(at) && at.Sub(now) <= every+every/2 {
		return false
	}
	return m.setFact(ctx, "next:"+what, core.FormatTime(now.Add(every/2+rand.N(every)))) == nil //nolint:gosec // spreads requests, nothing secret
}

// look compares the present lists and the state of the Updater with what was
// already announced.
func (m *module) look(ctx context.Context) {
	m.looking.Lock()
	defer m.looking.Unlock()
	st, err := updater.LoadStatus(m.k.Dirs)
	if err != nil {
		m.k.Log.Error("the state of the Updater cannot be read", "err", err)
		return
	}
	m.ended(ctx)
	m.repaired(ctx)
	m.channelEnds(ctx, st)
	offer := st.Offer(m.k.Version, m.channel())
	if offer != nil && m.once(ctx, "offered:"+offer.Version) {
		urgency := "normal"
		switch {
		case offer.Critical:
			urgency = "critical"
		case offer.Security:
			urgency = "security"
		}
		m.k.Emit("update.nova-available", core.Object{Kind: "version", ID: offer.Version, Name: offer.Version},
			core.Data{"version": offer.Version, "urgency": urgency, "reasons": reasons(offer.Notes)})
	}
	notices := m.notices(st)
	m.decide(ctx, notices, offer)
}

func reasons(notes []updater.Text) []string {
	out := []string{}
	for _, n := range notes {
		if n.Kind == "security" || n.Kind == "changed" {
			out = append(out, n.Text)
		}
	}
	return out
}

// ended announces the end of an update exactly once.
func (m *module) ended(ctx context.Context) {
	s, err := updater.LoadState(m.k.Dirs)
	if err != nil || s.ID == "" || !s.Over() || !m.once(ctx, "ended:"+s.ID) {
		return
	}
	o := core.Object{Kind: "version", ID: s.To, Name: s.To}
	d := core.Data{"from": s.From, "to": s.To, "result": s.Phase, "reason": s.Reason, "interruptedMs": s.DownMs}
	if err := m.k.Audit.System(ctx, jobKind, "UPD-02", o, d); err != nil {
		m.k.Log.Error("the result of the update was not recorded", "err", err)
	}
	m.k.Emit("nova.updated", o, d)
	m.wentBack(ctx, s)
}

// Told is a warning as this server sees it.
type Told struct {
	updater.Notice
	Concerned bool   `json:"concerned"`
	Why       string `json:"why"`
	Urgency   string `json:"urgency"` // lower than the severity behind a tunnel
	Closed    bool   `json:"closed"`
	Lifted    bool   `json:"lifted"`
	Message   string `json:"message,omitempty"`
}

var lower = map[string]string{"critical": "high", "high": "medium", "medium": "low", "low": "low"}

func (m *module) notices(st updater.Status) []Told {
	out := []Told{}
	if st.Notices == nil {
		return out
	}
	// Alpha knows only the tunnel. The module for connections says so if a
	// server can be reached from outside.
	public, _ := core.Use[func() bool](m.k, "ins.public")
	tunnel := public == nil || !public()
	for _, n := range st.Notices.Notices {
		t := Told{Notice: n, Urgency: n.Severity}
		t.Concerned, t.Why = m.concerns(n)
		if tunnel && t.Concerned {
			t.Urgency = lower[n.Severity]
			t.Why += " It can only be reached through a tunnel, so the hole is harder to use here."
		}
		out = append(out, t)
	}
	return out
}

// concerns compares a hole with the version and the settings of this server.
func (m *module) concerns(n updater.Notice) (bool, string) {
	own := m.k.Version
	if n.Before != "" && updater.Compare(own, n.Before) >= 0 {
		return false, "This server is not affected, because version " + own + " no longer has the hole."
	}
	if n.Since != "" && updater.Compare(own, n.Since) < 0 {
		return false, "This server is not affected, because version " + own + " does not have the hole yet."
	}
	if len(n.Settings) == 0 {
		return true, "This server is affected, because it runs version " + own + "."
	}
	for _, s := range n.Settings {
		d, ok := m.k.Settings.Def(s.Key)
		if !ok {
			continue
		}
		v, _ := m.k.Settings.Get("", s.Key)
		for _, want := range s.Values {
			if !d.Personal && fmt.Sprint(v) == want {
				return true, "This server is affected, because “" + d.Name + "” is set to " + want + "."
			}
		}
	}
	return false, "This server is not affected, because the function is not in use with the settings that the hole needs."
}

// own parts that a warning can never close, because they are the way out.
var open = map[string]bool{"IAM": true, "UPD": true, "INS": true, "SET": true, "DSK": true, "AUD": true, "PRM": true}

func (m *module) isClosed(feature string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.closed) == 0 {
		return nil
	}
	mod, _, _ := strings.Cut(feature, "-")
	if err := m.closed[mod]; err != nil {
		return err
	}
	return m.closed[feature]
}

// decide tells people about a hole once and carries out what was decided in a
// calm hour.
func (m *module) decide(ctx context.Context, notices []Told, offer *updater.Version) {
	choice := m.k.Settings.String(keyCritical)
	closed := map[string]error{}
	hurry := false
	for i := range notices {
		n := &notices[i]
		m.measure(ctx, n, choice, offer)
		if m.once(ctx, fmt.Sprintf("told:%s:%v", n.ID, n.Concerned)) {
			measure := "none"
			if n.Closed {
				measure = "closed"
			}
			m.k.Emit("nova.security-notice", core.Object{Kind: "notice", ID: n.ID, Name: n.Title},
				core.Data{"severity": n.Severity, "urgency": n.Urgency, "version": m.k.Version, "concerned": n.Concerned, "why": n.Why, "measure": measure, "message": n.Message})
		}
		if n.Closed {
			for _, f := range n.Close {
				if mod, _, _ := strings.Cut(f, "-"); !open[mod] {
					closed[f] = fault.New(503, "UPD-04-E1", n.Message, "It is reversed when the correction is installed. "+n.Text).With("notice", n.ID)
				}
			}
		}
		hurry = hurry || (n.Concerned && n.Severity == "critical" && choice == updateIt && offer != nil && n.Fixed != "" && updater.Compare(offer.Version, n.Fixed) >= 0)
	}
	m.mu.Lock()
	m.closed = closed
	m.mu.Unlock()
	if offer == nil {
		return
	}
	when := m.k.Settings.String(keyWhen)
	if hurry || (when == securitySelf && offer.Security) || (when == inWindow && (offer.Security || m.now().Hour() == m.k.Settings.Int(keyWindow))) {
		m.byItself(ctx, offer)
	}
}

// measure decides whether the affected function is closed for now: if that
// was chosen, or if the update that was chosen does not exist yet.
func (m *module) measure(ctx context.Context, n *Told, choice string, offer *updater.Version) {
	n.Lifted = m.fact(ctx, "lifted:"+n.ID) != ""
	if !n.Concerned || n.Severity != "critical" || len(n.Close) == 0 || choice == tellMe || n.Lifted {
		return
	}
	fixed := offer != nil && n.Fixed != "" && updater.Compare(offer.Version, n.Fixed) >= 0
	if choice == updateIt && fixed {
		return
	}
	n.Closed = true
	name := n.CloseAs
	if name == "" {
		name = strings.Join(n.Close, ", ")
	}
	n.Message = strings.Replace(fault.Spec("UPD-04-E1").Message, "Previews", name, 1)
	if fixed {
		n.Message = strings.Replace(n.Message, "There is no correction yet.", "The correction waits to be installed.", 1)
	}
}

// byItself starts an update without a person, once for each version.
func (m *module) byItself(ctx context.Context, v *updater.Version) {
	if m.paused(ctx) {
		return // somebody went back; the next step is theirs
	}
	if !m.once(ctx, "by-itself:"+v.Version) {
		return // it was tried; if it returned, a person decides
	}
	c := m.k.System(ctx, "upd.install", "UPD-02")
	if _, err := m.start(c, updater.Task{Do: "install", Version: v.Version, WatchMin: m.k.Settings.Int(keyWatch)}); err != nil {
		m.k.Log.Error("the update did not start", "version", v.Version, "err", err)
	}
}

func (m *module) start(c *core.Ctx, t updater.Task) (core.JobInfo, error) {
	title := "Update NOVA to " + t.Version
	if t.Do == "back" {
		title = "Go back to NOVA " + t.Version
	}
	return m.k.Jobs.Start(c, core.JobSpec{Kind: jobKind, Title: title, Object: core.Object{Kind: "version", ID: t.Version, Name: t.Version},
		StopEffect: "An update cannot be stopped. It returns by itself if something is wrong.", Locks: []string{"nova"}, Params: t}, m.follow)
}

var steps = map[string]string{
	updater.Available: "Fetching and checking the new version",
	updater.Prepared:  "Testing the new version with a copy of the records",
	updater.Trial:     "Testing the new version with a copy of the records",
	updater.Switching: "Switching over; this page connects again by itself",
	updater.Watched:   "The new version answers and is being watched",
	updater.Returning: "Returning to the version before",
}

// follow asks for the exchange and then follows the Updater's state. Core
// itself is restarted in the middle; after that this begins again.
func (m *module) follow(j *core.Job) (any, error) {
	var t updater.Task
	if err := json.Unmarshal(j.Params, &t); err != nil {
		return nil, err
	}
	begun := core.ParseTime(j.Info().StartedAt)
	mine := func() (updater.State, bool) {
		s, err := updater.LoadState(m.k.Dirs)
		return s, err == nil && s.To == t.Version && !s.Started.Before(begun.Add(-time.Second))
	}
	if _, ok := mine(); !ok {
		if err := m.quiet(j); err != nil {
			return nil, err
		}
		j.Step(steps[updater.Available])
		if _, err := core.Call[struct{}](j.Ctx, j.Helper(), helper.OpExchange, t); err != nil {
			return nil, err
		}
	}
	limit := time.Now().Add(time.Duration(t.WatchMin)*time.Minute + 30*time.Minute)
	for {
		s, ok := mine()
		if ok {
			j.Step(steps[s.Phase])
			switch s.Phase {
			case updater.Kept:
				m.ended(j)
				return s, nil
			case updater.Returned, updater.Failed:
				m.ended(j)
				if s.Code != "" {
					return nil, fault.Spec(s.Code).WithDetail(s.Reason)
				}
				return nil, fault.New(409, "UPD-NOT-STARTED", "NOVA was not updated, and nothing was changed.", s.Reason).WithDetail(s.Reason)
			}
		}
		if time.Now().After(limit) {
			return nil, fault.New(504, "UPD-NO-ANSWER", "The Updater does not answer.", "Look at it on the server: sudo journalctl -u nova-updater")
		}
		select {
		case <-j.Done():
			return nil, j.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// quiet waits up to ten minutes until no other job works.
func (m *module) quiet(j *core.Job) error {
	for end := time.Now().Add(10 * time.Minute); ; {
		l, err := m.k.Jobs.List(j, `WHERE ended_at='' AND kind<>?`, jobKind)
		if err != nil || len(l) == 0 || time.Now().After(end) {
			return err
		}
		j.Step("Waiting for: " + l[0].Title)
		select {
		case <-j.Done():
			return j.Err()
		case <-time.After(2 * time.Second):
		}
	}
}
