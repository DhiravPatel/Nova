package alr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/rpc"
)

const together = 3 * time.Second // alerts within this time share a message

// pauses between two attempts. They reach over a day, because a network that
// was away for a night must not cost an alert; after the last one the message
// counts as failed.
var pauses = []time.Duration{10 * time.Second, time.Minute, 5 * time.Minute, 15 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 12 * time.Hour}

func (m *Module) look() (name, label string) {
	if fn, ok := core.Use[func() core.Data](m.k, "server.look"); ok {
		d := fn()
		name, _ = d["name"].(string)
		label, _ = d["label"].(string)
	}
	if name == "" {
		name, _ = os.Hostname()
	}
	return name, label
}

func (m *Module) message(kind string, l []told) Message {
	name, label := m.look()
	msg := Message{Kind: kind, Server: name, Label: label, Link: m.address(), At: core.FormatTime(m.now()), Severity: Notice, Alerts: []AlertInMail{}}
	// The most important one first, good news last.
	slices.SortStableFunc(l, func(a, b told) int {
		w := func(t told) int {
			if t.what == "resolved" {
				return 0
			}
			n := 2 * severityRank(t.Severity)
			if t.Cause == "" { // the cause stands above its consequences
				n++
			}
			return n
		}
		return w(b) - w(a)
	})
	for _, t := range l {
		if t.what != "resolved" && severityRank(t.Severity) > severityRank(msg.Severity) {
			msg.Severity = t.Severity
		}
		if len(msg.Alerts) == mostAlerts {
			msg.More++
			continue
		}
		msg.Alerts = append(msg.Alerts, inMail(t))
	}
	return msg
}

// flush writes one delivery for each channel from what gathered in the last
// seconds.
func (m *Module) flush(ctx context.Context, now time.Time) {
	if len(m.group) == 0 || now.Sub(m.groupAt) < together {
		return
	}
	// What ended before anybody was told outside is no message at all.
	last := map[string]told{}
	first := map[string]string{}
	var order []string
	for _, t := range m.group {
		if _, ok := last[t.ID]; !ok {
			order = append(order, t.ID)
			first[t.ID] = t.what
		}
		last[t.ID] = t
	}
	chs, err := m.channels(ctx, `WHERE removed_at='' AND proven_at<>''`)
	if err != nil { // the next look tries again
		m.k.Log.Error("channels cannot be read", "err", err)
		return
	}
	for _, t := range last { // later looks know more about what belongs together
		if a := m.find(t.ID); a != nil && a.active() && t.what != "resolved" {
			if m.floods.By != byNothing && m.covered(a) {
				a.Quiet = true
			}
			t.Cause, t.Quiet = a.Cause, a.Quiet
			last[t.ID] = t
		}
	}
	var puts []delivery
	kept := map[*Window][]Kept{}
	for _, ch := range chs {
		bundles := map[string][]told{}
		var names []string
		quiet := m.quietFor(ch.person, "", now)
		for _, id := range order {
			t := last[id]
			if severityRank(t.Severity) < severityRank(ch.Severity) || t.Rule == channelBad && t.Object.ID == ch.ID || t.what == "resolved" && first[id] == "open" {
				continue
			}
			if r := m.rule(t.Rule); r != nil && r.Own != nil && !slices.Contains(r.Own.Channels, ch.ID) {
				continue // an own rule names its ways
			}
			if t.Quiet && !m.together(t, order) {
				continue // the message about the cause said it
			}
			if quiet != nil && (t.Severity != Critical || quiet.Hold) {
				if t.what == "open" || t.what == "again" {
					k := Kept{core.FormatTime(now), t.Rule, t.Title, t.Severity, t.Object}
					if !slices.Contains(kept[quiet], k) { // somebody can have several channels
						kept[quiet] = append(kept[quiet], k)
					}
				}
				continue
			}
			b := m.bundle(t)
			if bundles[b] == nil {
				names = append(names, b)
			}
			bundles[b] = append(bundles[b], t)
		}
		for _, b := range names {
			parts := [][]told{bundles[b]}
			if ch.Kind == "pagerduty" { // it needs every alert, not their number
				parts = slices.Collect(slices.Chunk(bundles[b], mostAlerts))
			}
			for _, l := range parts {
				d, err := m.delivery(ch.ID, m.message(kindOf(l), l))
				if err != nil {
					m.k.Log.Error("a message cannot be written", "err", err)
					continue
				}
				puts = append(puts, d)
			}
		}
	}
	// The deliveries and the note that they are written belong together: after a
	// restart nothing is missing and nothing is said twice.
	err = m.k.Tx(context.WithoutCancel(ctx), func(tx *sql.Tx) error {
		for _, d := range puts {
			if err := d.insert(tx.Exec); err != nil {
				return err
			}
		}
		for _, id := range order {
			if _, err := tx.Exec(`UPDATE alr_alert SET info=json_remove(info,'$.untold') WHERE id=?`, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil { // the next look tries again
		m.k.Log.Error("deliveries were not stored", "err", err)
		return
	}
	m.group = nil
	for _, a := range m.live {
		if slices.Contains(order, a.ID) {
			a.Untold = nil
		}
	}
	for w, l := range kept {
		if l = l[:min(len(l), max(0, mostKept-len(w.Kept)))]; len(l) > 0 {
			w.Kept = append(w.Kept, l...)
			m.saveWindow(ctx, w)
		}
	}
	if len(puts) > 0 {
		m.postman()
	}
}

// together tells whether the cause of an alert goes out in the same moment;
// then both stand in one message.
func (m *Module) together(t told, order []string) bool {
	a := m.find(t.ID)
	return a != nil && m.root(a).ID != a.ID && slices.Contains(order, m.root(a).ID)
}

func kindOf(l []told) string {
	all := func(what string) bool {
		return !slices.ContainsFunc(l, func(t told) bool { return t.what != what })
	}
	switch {
	case all("resolved"):
		return "resolved"
	case all("taken"):
		return "taken"
	}
	return "alert"
}

func (m *Module) enqueue(ctx context.Context, channel string, msg Message) error {
	_, err := m.put(ctx, channel, msg)
	return err
}

// put is enqueue and returns the identity of the delivery.
func (m *Module) put(ctx context.Context, channel string, msg Message) (string, error) {
	d, err := m.delivery(channel, msg)
	if err != nil {
		return "", err
	}
	err = d.insert(func(q string, args ...any) (sql.Result, error) {
		return m.k.Records.Exec(context.WithoutCancel(ctx), q, args...)
	})
	m.postman()
	return d.ID, err
}

func (m *Module) delivery(channel string, msg Message) (delivery, error) {
	b, err := json.Marshal(msg)
	now := core.FormatTime(m.now())
	return delivery{ID: core.NewID(), Channel: channel, At: now, Kind: msg.Kind, Severity: msg.Severity, Title: msg.Subject(), NextAt: now, message: string(b)}, err
}

func (d *delivery) insert(exec func(string, ...any) (sql.Result, error)) error {
	_, err := exec(`INSERT INTO alr_delivery VALUES (?,?,?,?,?,'waiting',?,?,0,?,'','')`, d.ID, d.Channel, d.At, d.Kind, d.Severity, d.Title, d.message, d.NextAt)
	return err
}

func (m *Module) postman() {
	select {
	case m.post <- struct{}{}:
	default:
	}
}

type delivery struct {
	ID       string          `json:"id"`
	Channel  string          `json:"channel"`
	At       string          `json:"at"`
	Kind     string          `json:"kind"`
	Severity string          `json:"severity"`
	State    string          `json:"state"`
	Title    string          `json:"title"`
	Attempts int             `json:"attempts"`
	NextAt   string          `json:"nextAt,omitempty"`
	SentAt   string          `json:"sentAt,omitempty"`
	Error    json.RawMessage `json:"error,omitempty"`

	message string
}

func (m *Module) deliveries(ctx context.Context, tail string, args ...any) ([]delivery, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id,channel,at,kind,severity,state,title,message,attempts,next_at,sent_at,error FROM alr_delivery `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []delivery{}
	for rows.Next() {
		var d delivery
		var e string
		if err := rows.Scan(&d.ID, &d.Channel, &d.At, &d.Kind, &d.Severity, &d.State, &d.Title, &d.message, &d.Attempts, &d.NextAt, &d.SentAt, &e); err != nil {
			return nil, err
		}
		if e != "" {
			d.Error = json.RawMessage(e)
		}
		if d.State != "waiting" {
			d.NextAt = ""
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// due are the waiting deliveries of each channel whose time has come.
func (m *Module) due(ctx context.Context) map[string][]delivery {
	l, err := m.deliveries(ctx, `WHERE state='waiting' AND next_at <= ? AND channel IN (SELECT id FROM alr_channel WHERE removed_at='') ORDER BY at LIMIT 500`, core.FormatTime(m.now()))
	if err != nil && ctx.Err() == nil {
		m.k.Log.Error("deliveries cannot be read", "err", err)
	}
	by := map[string][]delivery{}
	for _, d := range l {
		by[d.Channel] = append(by[d.Channel], d)
	}
	return by
}

// deliver runs beside the rules, so that a slow channel delays neither them
// nor the other channels.
func (m *Module) deliver(ctx context.Context) {
	busy := map[string]bool{}
	done := make(chan string)
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		by := m.due(ctx)
		for id, l := range by {
			if busy[id] || len(busy) >= 8 {
				continue
			}
			busy[id] = true
			m.k.Go(func(ctx context.Context) {
				defer func() {
					select {
					case done <- id:
					case <-ctx.Done():
					}
				}()
				m.channelTurn(ctx, id, l)
			})
		}
		select {
		case <-ctx.Done():
			return
		case id := <-done:
			delete(busy, id)
		case <-m.post:
		case <-t.C:
		}
	}
}

func (m *Module) channelTurn(ctx context.Context, id string, l []delivery) {
	ch, err := m.channel(ctx, id)
	if err != nil {
		return
	}
	// The limit holds back everything below critical and joins it later.
	limit := m.k.Settings.Int("alr.messages-per-hour-and-channel")
	var critical, rest []delivery
	for _, d := range l {
		if d.Severity == Critical {
			critical = append(critical, d)
		} else {
			rest = append(rest, d)
		}
	}
	if len(rest) > 0 {
		var n int
		var oldest sql.NullString
		err := m.k.DB().QueryRowContext(ctx, `SELECT count(*), min(sent_at) FROM alr_delivery WHERE channel=? AND state='sent' AND severity<>'critical' AND sent_at > ?`, id, core.FormatTime(m.now().Add(-time.Hour))).Scan(&n, &oldest)
		if err != nil {
			return
		}
		rest = m.join(ctx, rest, ch.Kind == "pagerduty") // it counts every alert
		if free := max(0, limit-n); len(rest) > free {
			next := m.now().Add(10 * time.Minute) // more than the limit at once
			if t := core.ParseTime(oldest.String).Add(time.Hour + time.Second); free == 0 && t.After(m.now()) {
				next = t
			}
			for _, d := range rest[free:] {
				m.setDelivery(ctx, d.ID, "waiting", d.Attempts, core.FormatTime(next), "", nil)
			}
			rest = rest[:free]
		}
	}
	// After a night without a network many critical ones can wait as well. They
	// are joined too, but never so that one of them is only counted.
	for _, d := range append(m.join(ctx, critical, true), rest...) {
		if ctx.Err() != nil || !m.attempt(ctx, ch, d) {
			return
		}
	}
}

// join puts waiting messages with alerts into as few as possible. Others, such
// as a summary, stay by themselves. whole: every alert has to keep its place.
func (m *Module) join(ctx context.Context, l []delivery, whole bool) []delivery {
	var out, run []delivery
	known := map[string]bool{}
	flush := func() {
		if len(run) > 1 {
			run = m.combine(ctx, run)
		}
		out = append(out, run...)
		run = nil
		clear(known)
	}
	var single []delivery
	for _, d := range l {
		var msg Message
		if json.Unmarshal([]byte(d.message), &msg) != nil || len(msg.Alerts) == 0 {
			single = append(single, d)
			continue
		}
		more := 0
		for _, a := range msg.Alerts {
			if !known[a.ID] {
				more++
			}
		}
		if whole && len(known)+more > mostAlerts {
			flush()
		}
		for _, a := range msg.Alerts {
			known[a.ID] = true
		}
		run = append(run, d)
	}
	flush()
	return append(out, single...)
}

func (m *Module) combine(ctx context.Context, l []delivery) []delivery {
	var all Message
	tried := 0
	for i, d := range l {
		tried = max(tried, d.Attempts)
		var msg Message
		if json.Unmarshal([]byte(d.message), &msg) != nil {
			return l
		}
		if i == 0 {
			all = msg
			continue
		}
		if severityRank(msg.Severity) > severityRank(all.Severity) {
			all.Severity = msg.Severity
		}
		if msg.Kind != all.Kind {
			all.Kind = "alert"
		}
		// The newest state of an alert counts.
		for _, a := range msg.Alerts {
			all.Alerts = slices.DeleteFunc(all.Alerts, func(b AlertInMail) bool { return b.ID == a.ID })
			all.Alerts = append(all.Alerts, a)
		}
		all.More += msg.More
	}
	slices.SortStableFunc(all.Alerts, func(a, b AlertInMail) int {
		w := func(x AlertInMail) int {
			if x.What == "resolved" {
				return 0
			}
			return severityRank(x.Severity)
		}
		return w(b) - w(a)
	})
	if n := len(all.Alerts) - mostAlerts; n > 0 {
		all.Alerts, all.More = all.Alerts[:mostAlerts], all.More+n
	}
	last := l[len(l)-1]
	b, _ := json.Marshal(all)
	last.message, last.Title = string(b), all.Subject()
	// A new alert does not inherit the last attempt of an old one.
	last.Attempts = min(tried, len(pauses)-3)
	err := m.k.Tx(ctx, func(tx *sql.Tx) error {
		for _, d := range l[:len(l)-1] {
			if _, err := tx.Exec(`UPDATE alr_delivery SET state='combined' WHERE id=?`, d.ID); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`UPDATE alr_delivery SET message=?, title=?, severity=?, kind=? WHERE id=?`, last.message, last.Title, all.Severity, all.Kind, last.ID)
		return err
	})
	if err != nil {
		return l
	}
	return []delivery{last}
}

func (m *Module) setDelivery(ctx context.Context, id, state string, attempts int, next, sent string, f *fault.Fault) {
	e := ""
	if f != nil {
		b, _ := json.Marshal(f)
		e = string(b)
	}
	if _, err := m.k.Records.Exec(context.WithoutCancel(ctx), `UPDATE alr_delivery SET state=?, attempts=?, next_at=?, sent_at=?, error=? WHERE id=?`, state, attempts, next, sent, e, id); err != nil {
		m.k.Log.Error("delivery was not stored", "err", err)
	}
	m.changed()
}

// attempt tells whether the channel is worth another message now.
func (m *Module) attempt(ctx context.Context, ch *Channel, d delivery) bool {
	var msg Message
	if err := json.Unmarshal([]byte(d.message), &msg); err != nil {
		m.setDelivery(ctx, d.ID, "failed", d.Attempts, "", "", fault.From(err))
		return true
	}
	err := m.send(ctx, ch, msg, d.ID)
	if ctx.Err() != nil {
		return false
	}
	now := m.now()
	if err == nil {
		m.setDelivery(ctx, d.ID, "sent", d.Attempts+1, "", core.FormatTime(now), nil)
		m.result(ctx, ch, nil)
		return true
	}
	f := fault.From(err)
	again, _ := f.Data["again"].(bool)
	if n, _ := f.Data["status"].(float64); n == 429 {
		m.hold429(ctx, ch, d, f)
		return false
	}
	if again && d.Attempts < len(pauses) {
		wait := pauses[d.Attempts]
		if ms, ok := f.Data["afterMs"].(float64); ok {
			wait = max(wait, time.Duration(ms)*time.Millisecond)
		}
		m.setDelivery(ctx, d.ID, "waiting", d.Attempts+1, core.FormatTime(now.Add(wait)), "", f)
		// After a few minutes of silence people should know.
		if d.Attempts+1 >= 3 {
			m.result(ctx, ch, err)
		}
		return false
	}
	m.setDelivery(ctx, d.ID, "failed", d.Attempts+1, "", "", f)
	m.result(ctx, ch, err)
	return false
}

// hold429 waits as long as the other side asks for. Everything for this
// channel waits with it, so that afterwards the most important one goes first
// and the rest travels in one message (ALR-08-E1).
func (m *Module) hold429(ctx context.Context, ch *Channel, d delivery, was *fault.Fault) {
	wait := time.Minute
	if ms, ok := was.Data["afterMs"].(float64); ok {
		wait = min(max(wait, time.Duration(ms)*time.Millisecond), 6*time.Hour)
	}
	until := core.FormatTime(m.now().Add(wait))
	f := fault.Spec("ALR-08-E1").With("until", until).With("again", true)
	// It counts as no attempt: the message is fine, only the moment is not.
	m.setDelivery(ctx, d.ID, "waiting", d.Attempts, until, "", f)
	if _, err := m.k.Records.Exec(context.WithoutCancel(ctx), `UPDATE alr_delivery SET next_at=? WHERE channel=? AND state='waiting' AND next_at<?`, until, ch.ID, until); err != nil {
		m.k.Log.Error("delivery was not stored", "err", err)
	}
	if m.now().Sub(core.ParseTime(d.At)) > 2*time.Hour {
		m.result(ctx, ch, f) // for so long it is as good as broken
	}
}

// result keeps the state of a channel. A failing channel is itself an alert
// on the remaining ones (ALR-R5).
func (m *Module) result(ctx context.Context, ch *Channel, err error) {
	now := core.FormatTime(m.now())
	wctx := context.WithoutCancel(ctx)
	if err == nil {
		_, e := m.k.Records.Exec(wctx, `UPDATE alr_channel SET good_at=?, bad_at='', reason='' WHERE id=?`, now, ch.ID)
		if e == nil {
			m.Clear(channelBad, ch.object())
		}
		m.changed()
		return
	}
	f := fault.From(err)
	_, _ = m.k.Records.Exec(wctx, `UPDATE alr_channel SET bad_at=CASE WHEN bad_at='' THEN ? ELSE bad_at END, reason=? WHERE id=?`, now, f.Message, ch.ID)
	if ch.ProvenAt != "" { // one that never worked is only a mistake while typing
		m.Raise(channelBad, ch.object(), 0, f.Message)
		if ch.BadAt == "" {
			m.k.Emit("alert.channel-failed", ch.object(), core.Data{"kind": ch.Kind, "reason": f.Message})
		}
	}
	m.changed()
}

// send hands a message to the sender and waits for its answer.
func (m *Module) send(ctx context.Context, ch *Channel, msg Message, id string) error {
	sec, err := m.secret(ch)
	if err != nil {
		return err
	}
	if ch.Kind == "email" {
		b, err := mailBody(msg, id, ch.Config.From, ch.Config.To, m.now())
		if err != nil {
			return err
		}
		c := ch.Config
		return m.ask(ctx, sender.OpMail, sender.Mail{Host: c.Host, Port: c.Port, Security: c.Security, User: c.User, Password: sec.Password, From: c.From, To: c.To, Message: b, OwnNetwork: c.OwnNetwork})
	}
	l, err := posts(ch.Kind, ch.Config, sec, msg, id, m.now())
	if err != nil {
		return err
	}
	for _, p := range l {
		if err := m.ask(ctx, sender.OpPost, p); err != nil {
			return err
		}
	}
	return nil
}

func (m *Module) ask(ctx context.Context, op string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 28*time.Second)
	defer cancel()
	_, err = rpc.Do(ctx, m.dial, rpc.Request{Op: op, Params: b})
	var f *fault.Fault
	if err != nil && !errors.As(err, &f) {
		return fault.Unavailable("The sender of messages").With("again", true)
	}
	return err
}

// regular repeats the tests and the reminder that nobody can be reached.
func (m *Module) regular(ctx context.Context) {
	every := 30 * 24 * time.Hour
	if m.k.Settings.String("alr.test-channels") == "weekly" {
		every = 7 * 24 * time.Hour
	}
	l, err := m.channels(ctx, `WHERE removed_at='' AND proven_at<>'' AND tested_at < ?`, core.FormatTime(m.now().Add(-every)))
	if err != nil {
		return
	}
	for _, ch := range l {
		if _, err := m.k.Records.Exec(ctx, `UPDATE alr_channel SET tested_at=? WHERE id=?`, core.FormatTime(m.now()), ch.ID); err == nil {
			_ = m.enqueue(ctx, ch.ID, m.message("test", nil))
		}
	}
	m.remind(ctx)
}

const offer = "alr:no-channel"

// reachable tells whether anybody can be reached away from the desktop.
func (m *Module) reachable(ctx context.Context) bool {
	var n int
	_ = m.k.DB().QueryRowContext(ctx, `SELECT count(*) FROM alr_channel WHERE removed_at='' AND proven_at<>'' AND bad_at=''`).Scan(&n)
	return n > 0
}

// remind offers the page of channels once a week until a way is proven.
func (m *Module) remind(ctx context.Context) {
	d, ok := core.Use[*dsk.Desk](m.k, "desk")
	if !ok {
		return
	}
	if m.reachable(ctx) {
		_ = d.Settle(ctx, offer, "")
		return
	}
	if last := m.meta(ctx, "offered"); last != "" && m.now().Sub(core.ParseTime(last)) < 7*24*time.Hour {
		return
	}
	people, err := dsk.People(ctx, m.k)
	if err != nil || !slices.ContainsFunc(people, func(p *core.Person) bool { return m.k.Allowed(p, "alerts.channels") }) {
		return // nobody is there yet
	}
	f := fault.Spec("ALR-01-E1")
	if d.TellAll(ctx, dsk.Note{Cause: offer, Need: "alerts.channels", Severity: dsk.Info, Kind: dsk.KindNews, Module: "ALR", Title: f.Message, Body: "Add a way that reaches you away from it.",
		Object: core.Object{Kind: "alert-channels", ID: "channels", Name: "Channels"}}) == nil {
		m.setMeta(ctx, "offered", core.FormatTime(m.now()))
	}
}
