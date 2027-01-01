package dom

import (
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	entry "github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/names"
)

// States of a certificate (chapter "Life cycle: Certificate").
const (
	requested = "requested"
	valid     = "valid"
	due       = "due"
	failed    = "failing"
	expired   = "expired"
	replaced  = "replaced"
)

// Every other change is refused. The last one is not in the specification's
// table, but its way back needs it: the former certificate returns while it is
// still good.
var changes = map[string][]string{
	requested: {valid, failed},
	valid:     {due},
	due:       {replaced, failed},
	failed:    {replaced, expired},
	expired:   {replaced},
	replaced:  {valid},
}

// cert is one issued certificate, or the first attempt to get one. A renewal
// makes a new one with a new key, so the former stays complete for the way back.
type cert struct {
	ID        string   `json:"id"`
	Address   string   `json:"address"`
	Names     []string `json:"names"`
	Authority string   `json:"authority"`           // for people
	Directory string   `json:"directory,omitempty"` // empty if it was taken over
	Own       bool     `json:"own"`
	Start     string   `json:"start,omitempty"` // empty until it is issued
	End       string   `json:"end,omitempty"`
	State     string   `json:"state"`
	Leaf      string   `json:"leaf,omitempty"`
	Chain     string   `json:"chain,omitempty"`
	// Next attempt, or renewal.
	Next     string       `json:"next,omitempty"`
	Attempts int          `json:"attempts"` // failed ones in a row
	Problem  *fault.Fault `json:"problem,omitempty"`
	Former   string       `json:"former,omitempty"`
	// What the authority advises, and when to ask again.
	Advised string `json:"advised,omitempty"` // the chosen moment
	Window  string `json:"window,omitempty"`
	Again   string `json:"again,omitempty"`
	// Told: the event about this trouble was sent.
	Told string `json:"told,omitempty"`
}

func (q *cert) become(state string) error {
	if q.State == state {
		return nil
	}
	if !slices.Contains(changes[q.State], state) {
		return fault.New(409, "DOM-CERTIFICATE-STATE", "The certificate cannot become “"+state+"” while it is “"+q.State+"”.", "Load the page again.")
	}
	q.State = state
	return nil
}

func (q *cert) issued() bool { return q != nil && q.Start != "" }

func (q *cert) good(now time.Time) bool { return q.issued() && core.ParseTime(q.End).After(now) }

// fits tells whether a certificate holds all names of an address.
func (q *cert) fits(l []string) bool {
	return !slices.ContainsFunc(l, func(n string) bool { return !covers(q.Names, n) })
}

func (m *Module) readCertificates(ctx context.Context) (map[string]*cert, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT record FROM dom_certificate`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]*cert{}
	for rows.Next() {
		var s string
		q := &cert{}
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(s), q); err != nil {
			return nil, err
		}
		out[q.ID] = q
	}
	return out, rows.Err()
}

func putCertificate(tx *sql.Tx, q *cert) error {
	b, err := json.Marshal(q)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO dom_certificate VALUES (?,?,?,?,?) ON CONFLICT DO UPDATE SET address=excluded.address, state=excluded.state, ends=excluded.ends, record=excluded.record`, q.ID, q.Address, q.State, q.End, string(b))
	return err
}

func (m *Module) certOf(r *record) *cert {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.certs[r.Certificate]
}

func (m *Module) certificateView(r *record) *Certificate {
	m.mu.RLock()
	defer m.mu.RUnlock()
	q := m.certs[r.Certificate]
	if q == nil {
		return nil
	}
	c := &Certificate{ID: q.ID, Names: append([]string{}, q.Names...), Authority: q.Authority, Method: "web", Start: q.Start, End: q.End, State: q.State, Next: q.Next, Attempts: q.Attempts, Problem: q.Problem, Own: q.Own}
	if f := m.certs[q.Former]; f.good(m.now()) && f.fits(r.Names) {
		c.Former = &Former{f.ID, f.End}
	}
	return c
}

// ---- when to renew ---------------------------------------------------------------

// latest is the last moment at which a renewal begins: after two thirds of
// the lifetime, and never so late that three attempts would not fit before
// the end (DOM-R2). The pauses between them are 1, 2 and 4 hours.
func latest(start, end time.Time) time.Time {
	life := end.Sub(start)
	if life <= briefLife {
		return start.Add(life * 2 / 5) // after two to three days of six (INS-09)
	}
	room := max(life/3, min(24*time.Hour, life/2))
	return end.Add(-room)
}

func (q *cert) plan() {
	start, end := core.ParseTime(q.Start), core.ParseTime(q.End)
	t := latest(start, end)
	if a := core.ParseTime(q.Advised); !a.IsZero() && a.Before(t) {
		// Advice that has already passed when a certificate comes would order
		// the next one at once, and so on without an end.
		t = a
		if first := start.Add(min(24*time.Hour, end.Sub(start)/3)); t.Before(first) {
			t = first
		}
	}
	q.Next = core.FormatTime(t)
}

var pauses = []time.Duration{time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 12 * time.Hour, 24 * time.Hour}

// pause follows the failed attempt number n. Near the end of a certificate it
// is shorter, so that more attempts fit in.
func pause(n int, left time.Duration) time.Duration {
	p := pauses[min(max(n, 1), len(pauses))-1]
	if left > 0 {
		p = min(p, max(left/4, 5*time.Minute))
	}
	return p
}

// used is the used part of the lifetime in percent.
func (q *cert) used(now time.Time) float64 {
	if !q.issued() {
		return 0
	}
	s, e := core.ParseTime(q.Start), core.ParseTime(q.End)
	if !e.After(s) {
		return 100
	}
	return 100 * float64(now.Sub(s)) / float64(e.Sub(s))
}

// advise asks the authority when to renew. It may call for an early exchange
// after an incident, so it is asked again and again.
func (m *Module) advise(c *core.Ctx, q *cert) {
	if q.Directory == "" || q.Leaf == "" || q.State != valid {
		return
	}
	now := m.now()
	if q.Again != "" && core.ParseTime(q.Again).After(now) {
		return
	}
	who, err := m.authorityAt(c, q.Directory)
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(c, 40*time.Second)
	a, err := m.names.Advice(ctx, names.AdviceIn{Authority: who, Leaf: q.Leaf})
	cancel()
	if c.Err() != nil {
		return
	}
	again := now.Add(6 * time.Hour)
	if err == nil && a.Again != "" {
		if t := core.ParseTime(a.Again); !t.IsZero() {
			again = t
		}
	}
	// A short lifetime needs the question more often.
	again = clamp(again, now.Add(time.Hour), now.Add(24*time.Hour))
	window := ""
	if err == nil && a.Known && !core.ParseTime(a.Start).IsZero() && !core.ParseTime(a.End).IsZero() {
		window = a.Start + " " + a.End
	}
	err = m.remember(c, func(d *draft) error {
		x := d.cert(q.ID)
		if x == nil || x.State != valid {
			return nil
		}
		x.Again = core.FormatTime(again)
		if window != "" && window != x.Window {
			x.Window, x.Advised = window, core.FormatTime(moment(core.ParseTime(a.Start), core.ParseTime(a.End)))
			x.plan()
		}
		return nil
	})
	if err != nil {
		m.k.Log.Warn("the advice for a certificate was not stored", "err", err)
	}
}

func clamp(t, from, to time.Time) time.Time {
	if t.Before(from) {
		return from
	}
	if t.After(to) {
		return to
	}
	return t
}

// moment is a random one, so that not all servers come at once.
func moment(from, to time.Time) time.Time {
	if !to.After(from) {
		return from
	}
	return from.Add(time.Duration(rand.Int64N(int64(to.Sub(from))))) //nolint:gosec // only spreads the load
}

// ---- which one is next -------------------------------------------------------------

// need tells whether something has to happen for the certificate of an
// address now. A lower rank is more urgent.
func (m *Module) need(r *record, q *cert) (rank int, yes bool) {
	if r.State == off || r.State == waiting {
		return 0, false
	}
	now := m.now()
	ready := func() bool { return q.Next == "" || !core.ParseTime(q.Next).After(now) }
	switch {
	case q == nil:
		return 1, true
	case q.issued() && !core.ParseTime(q.End).After(now):
		return 0, q.State == valid || ready()
	case q.State == requested:
		return 1, ready()
	case q.State == failed && !q.issued():
		return 1, ready()
	case q.Address != r.ID || !q.fits(r.Names):
		return 2, q.Attempts == 0 || ready()
	}
	return 3, ready()
}

// queue lists what is due: expired ones first, then new addresses, then the
// others, and among equals the one with the most visitors (DOM-03-T05).
func (m *Module) dueNow(ctx context.Context) []string {
	type one struct {
		id       string
		rank     int
		visitors int64
	}
	var l []one
	for _, r := range m.list() {
		if rank, yes := m.need(r, m.certOf(r)); yes {
			l = append(l, one{r.ID, rank, 0})
		}
	}
	if len(l) > 1 {
		n := m.requests(ctx, 7*24*time.Hour)
		for i := range l {
			l[i].visitors = n[l[i].id]
		}
	}
	slices.SortStableFunc(l, func(a, b one) int {
		if a.rank != b.rank {
			return a.rank - b.rank
		}
		return int(min(max(b.visitors-a.visitors, -1), 1))
	})
	out := make([]string, len(l))
	for i, x := range l {
		out[i] = x.id
	}
	return out
}

// renewals looks every minute, and at once when an address is ready.
func (m *Module) renewals(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		m.renewDue(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-m.busy:
		}
	}
}

func (m *Module) hurry() {
	select {
	case m.busy <- struct{}{}:
	default:
	}
}

func (m *Module) renewDue(ctx context.Context) {
	defer func() {
		if v := recover(); v != nil {
			m.k.Log.Error("the renewal of certificates failed", "panic", v)
		}
	}()
	if len(m.list()) == 0 {
		return
	}
	c := m.k.System(ctx, "domains.certificate.renew", "DOM-03")
	if e, err := m.entrance(c, false); err != nil || e == nil || !e.Running {
		return // without a web server no name can be proven
	}
	for _, id := range m.dueNow(ctx) {
		if ctx.Err() != nil {
			return
		}
		if err := m.order(c, id, false, func(string) {}); err != nil && ctx.Err() == nil {
			m.k.Log.Info("a certificate was not renewed", "address", id, "err", err)
		}
	}
	for _, r := range m.list() {
		// An answer can take seconds, and somebody may wait for a new address.
		if len(m.busy) > 0 || ctx.Err() != nil {
			return
		}
		if q := m.certOf(r); q != nil && r.State != off {
			m.advise(c, q)
		}
	}
}

// leafOf reads the first certificate of a chain.
func leafOf(chain string) (*x509.Certificate, error) {
	b, _ := pem.Decode([]byte(chain))
	if b == nil || b.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("the chain has no certificate")
	}
	return x509.ParseCertificate(b.Bytes)
}

// ---- actions -------------------------------------------------------------------------

func (m *Module) certificateActions() {
	core.Handle(m.k, core.Action{Name: "domains.certificate.renew", Feature: "DOM-03"}, func(c *core.Ctx, in idIn) (core.JobInfo, error) {
		r, err := m.reach(c, in.ID)
		if err != nil {
			return core.JobInfo{}, err
		}
		if r.State == off {
			return core.JobInfo{}, isOff()
		}
		q := m.certOf(r)
		if q != nil && q.Attempts > 0 && q.Problem != nil && (q.Problem.Code == "DOM-03-E2") && !core.ParseTime(q.Next).Before(m.now()) {
			return core.JobInfo{}, q.Problem // the authority would only count one more
		}
		c.Note("names", r.Names)
		return m.k.Jobs.Start(c, core.JobSpec{Kind: "domains.certificate.renew", Title: "Get the certificate of " + shown(r.name()), Object: r.object(), CanStop: true,
			StopEffect: "The present certificate stays in use.", Locks: []string{"certificate:" + r.ID}}, func(j *core.Job) (any, error) {
			if err := m.order(j.Ctx, r.ID, true, j.Step); err != nil {
				return nil, err
			}
			return map[string]any{"address": m.view(j.Ctx, m.get(r.ID), nil)}, nil
		})
	})
	core.Handle(m.k, core.Action{Name: "domains.certificate.back", Feature: "DOM-03", Timeout: time.Minute}, m.certificateBack)
	core.Handle(m.k, core.Action{Name: "domains.authority.get", Feature: "DOM-03", Permission: "domains.read", Risk: core.View}, func(c *core.Ctx, _ struct{}) (AuthorityView, error) {
		a, err := m.authority(c)
		if err != nil {
			return AuthorityView{}, err
		}
		return a.view(), nil
	})
	core.Handle(m.k, core.Action{Name: "domains.authority.set", Feature: "DOM-03", Timeout: 90 * time.Second}, m.setAuthority)
}

type addressOut struct {
	Address Address `json:"address"`
}

func (m *Module) certificateBack(c *core.Ctx, in idIn) (out addressOut, err error) {
	r, err := m.reach(c, in.ID)
	if err != nil {
		return out, err
	}
	if r.State == off {
		return out, isOff()
	}
	gone := fault.New(409, "DOM-NO-FORMER", "There is no former certificate that is still valid.", "Request a new one instead.")
	q := m.certOf(r)
	if q == nil {
		return out, gone
	}
	m.mu.RLock()
	f := m.certs[q.Former]
	m.mu.RUnlock()
	if !f.good(m.now()) || !f.fits(r.Names) {
		return out, gone
	}
	// The helper takes it again only if its key is still there and fits.
	chain := f.Chain
	if chain == "" {
		chain = f.Leaf
	}
	if _, err := core.Call[entry.Stored](c, c.Helper(), entry.OpStore, entry.StoreIn{ID: f.ID, Chain: chain}); err != nil {
		return out, err
	}
	err = m.exchange(c, func(d *draft) error {
		r, err := d.edit(in.ID)
		if err != nil {
			return err
		}
		now, old := d.cert(r.Certificate), d.cert(f.ID)
		if now == nil || old == nil || now.ID != q.ID {
			return fault.New(409, "CHANGED", "The certificate has changed meanwhile.", "Look at it again.")
		}
		for _, s := range []string{due, replaced} {
			if now.State == failed || now.State == expired {
				s = replaced
			}
			if err := now.become(s); err != nil {
				return err
			}
		}
		if err := old.become(valid); err != nil {
			return err
		}
		old.Former, now.Former = now.ID, ""
		old.Attempts, old.Problem, old.Advised, old.Window = 0, nil, "", ""
		// Its time for a renewal may have come already. It was chosen on
		// purpose, so it is only exchanged again when it has to be.
		end := core.ParseTime(old.End)
		left := end.Sub(m.now())
		old.Next = core.FormatTime(end.Add(-min(left/2, 24*time.Hour)))
		old.Again = old.Next
		r.Certificate = old.ID
		return nil
	})
	if err != nil {
		return out, err
	}
	c.Note("names", f.Names)
	c.Note("end", f.End)
	c.EmitFor("certificate.renewed", r.object(), core.Data{"names": f.Names, "end": f.End, "former": true})
	out.Address = m.view(c, m.get(in.ID), nil)
	return out, nil
}
