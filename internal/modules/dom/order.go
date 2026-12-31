package dom

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	entry "github.com/nova-desktop/nova/internal/helper/entrance/api"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/names"
)

const orderTime = 10 * time.Minute

// remember changes only what the records know and visitors do not see, such
// as a failed attempt. It needs no web server.
func (m *Module) remember(c *core.Ctx, fn func(*draft) error) error {
	m.turn.Lock()
	defer m.turn.Unlock()
	d := m.draft()
	if err := fn(d); err != nil {
		return err
	}
	return m.commit(c.With(context.WithoutCancel(c)), d, 0, "")
}

// order gets a certificate for an address and puts it into use. by is true if
// a person asked for it now.
//
// The helper makes the key and gives out a request; `nova names` proves the
// names and receives the chain; the helper stores the chain; the planner puts
// it into use. The chain is remembered as soon as it is there, so that a crash
// or a refusal by the web server costs no second order at the authority.
func (m *Module) order(c *core.Ctx, id string, by bool, step func(string)) error {
	select { // one after the other, because authorities count
	case m.ordering <- struct{}{}:
		defer func() { <-m.ordering }()
	case <-c.Done():
		return c.Err()
	}
	r := m.get(id)
	if r == nil || r.State == off {
		return nil
	}
	q := m.certOf(r)
	if _, yes := m.need(r, q); !yes && !by {
		return nil // somebody was faster
	}
	if e, err := m.entrance(c, false); err != nil {
		return err
	} else if e == nil {
		return noEntrance()
	}
	if q == nil {
		q = &cert{ID: core.NewID(), Address: id, Names: r.Names, State: requested, Authority: "", Next: ""}
	}
	first := !q.issued()
	attempt := core.NewID()
	if first && q.State == requested {
		attempt = q.ID
	}
	err := m.remember(c, func(d *draft) error {
		r, err := d.edit(id)
		if err != nil {
			return err
		}
		x := d.cert(q.ID)
		if x == nil {
			y := *q
			x = &y
			d.addCert(x)
			r.Certificate = x.ID
		}
		if x.State == valid {
			return x.become(due)
		}
		return nil
	})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(c, orderTime)
	defer cancel()
	s, chain, who, err := m.obtain(c.With(ctx), r, q, attempt, step)
	if err == nil {
		step("Putting it into use")
		err = m.install(c, r, s, chain, who)
	}
	if err != nil {
		if c.Err() != nil { // stopped, or NOVA ends: that is no failed attempt
			return c.Err()
		}
		return m.missed(c, r, err)
	}
	return nil
}

// obtain returns a stored certificate, from a former attempt if one is left.
func (m *Module) obtain(c *core.Ctx, r *record, q *cert, attempt string, step func(string)) (s entry.Stored, chain string, who authority, err error) {
	if who, err = m.authority(c); err != nil {
		return
	}
	if id, old, ok := m.left(c, r, who); ok {
		if s, err = core.Call[entry.Stored](c, c.Helper(), entry.OpStore, entry.StoreIn{ID: id, Chain: old}); err == nil {
			s.ID = id
			return s, old, who, nil
		}
		if c.Err() != nil || errors.Is(err, fault.Unavailable("")) {
			return
		}
		m.k.Log.Warn("the certificate of a former attempt does not fit any more", "address", r.name(), "err", err)
		if _, err = m.k.Records.Exec(c, `DELETE FROM dom_trying WHERE id=?`, id); err != nil {
			return
		}
	}
	expect := []string{}
	if self, err := m.selfs(c); err == nil && r.Shield == "" {
		expect = append(append(expect, self.V4...), self.V6...)
	}
	step("Making a key")
	key, err := core.Call[entry.KeyOut](c, c.Helper(), entry.OpKey, entry.KeyIn{ID: attempt, Names: r.Names})
	if err != nil {
		return
	}
	in := names.OrderIn{Names: r.Names, Request: key.Request, Expect: expect}
	// The authority allows few failures for a name. So whatever is new is
	// tried first where failures cost nothing.
	if !who.own && (!q.issued() || !q.fits(r.Names)) {
		step("Trying it with the test authority")
		test := authority{Authority: names.Authority{Directory: m.rehearsal}, contact: who.contact}
		in.Rehearse = true
		_, err = m.request(c, test, in, step)
		if f := fault.From(err); err != nil && f.Code != names.FaultAway && f.Code != names.FaultRefused && f.Code != names.FaultLimit {
			return // the trial itself being out of order says nothing about us
		}
		in.Rehearse = false
	}
	if q.Leaf != "" && q.Directory == who.Directory {
		in.Replaces = q.Leaf
	}
	last, err := m.request(c, who, in, step)
	if err != nil {
		return
	}
	chain = last.Chain
	if _, err = leafOf(chain); err != nil {
		return
	}
	if _, err = m.k.Records.Exec(context.WithoutCancel(c), `INSERT OR REPLACE INTO dom_trying VALUES (?,?,?,?,?,?)`, attempt, r.ID, who.Directory, who.own, chain, core.Now()); err != nil {
		return
	}
	step("Storing it")
	s, err = core.Call[entry.Stored](c, c.Helper(), entry.OpStore, entry.StoreIn{ID: attempt, Chain: chain})
	s.ID = attempt
	return
}

// left finds a chain that was issued but never came into use.
func (m *Module) left(ctx context.Context, r *record, who authority) (id, chain string, ok bool) {
	err := m.k.DB().QueryRowContext(ctx, `SELECT id, chain FROM dom_trying WHERE address=? AND authority=? ORDER BY at DESC LIMIT 1`, r.ID, who.Directory).Scan(&id, &chain)
	if err != nil {
		return "", "", false
	}
	leaf, err := leafOf(chain)
	if err != nil || !latest(leaf.NotBefore, leaf.NotAfter).After(m.now()) {
		return "", "", false
	}
	l := &cert{Names: leaf.DNSNames}
	return id, chain, l.fits(r.Names)
}

func (m *Module) request(c *core.Ctx, who authority, in names.OrderIn, step func(string)) (names.OrderStep, error) {
	in.Authority = who.Authority
	for again := false; ; again = true {
		key, err := m.accountKey(c, who)
		if err != nil {
			return names.OrderStep{}, err
		}
		in.Key = key
		last, err := m.stream(c, in, step)
		if f := fault.From(err); err != nil && !again && f.Code == names.FaultRefused && f.Data["type"] == "accountDoesNotExist" {
			if err := m.forgetAccount(c, who.Directory); err != nil {
				return last, err
			}
			continue
		}
		return last, err
	}
}

func (m *Module) stream(ctx context.Context, in names.OrderIn, step func(string)) (last names.OrderStep, err error) {
	call, err := m.openNames(ctx, names.OpOrder, in)
	if err != nil {
		return last, err
	}
	defer call.Close()
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if ctx.Err() != nil {
				err = ctx.Err()
			}
			return last, err
		}
		if err := json.Unmarshal(f.Message, &last); err != nil {
			return last, err
		}
		switch last.Step {
		case "proof":
			step("Proving " + shown(last.Name))
		case "issuing":
			step("Waiting for the certificate")
		}
	}
	if in.Rehearse && last.Rehearsed || last.Chain != "" {
		return last, nil
	}
	return last, fault.Unavailable(namesPart)
}

// install puts a stored certificate into use. Only after the web server shows
// it does it count as valid, and the former one as replaced.
func (m *Module) install(c *core.Ctx, r *record, s entry.Stored, chain string, who authority) error {
	var before string
	err := m.exchange(c, func(d *draft) error {
		x, err := d.edit(r.ID)
		if err != nil {
			return err
		}
		if x.State == off {
			return isOff()
		}
		before = x.State
		old := d.cert(x.Certificate)
		n := &cert{ID: s.ID, Address: r.ID, State: requested}
		if old != nil && old.ID == s.ID {
			n = old
		} else {
			d.addCert(n)
			if old != nil && old.Address == r.ID {
				if err := old.become(replaced); err != nil {
					return err
				}
				if old.issued() {
					n.Former = old.ID
				}
				old.Former, old.Next, old.Problem = "", "", nil
			}
		}
		n.Names, n.Start, n.End, n.Leaf, n.Chain = s.Names, s.Start, s.End, s.Leaf, chain
		n.Authority, n.Directory, n.Own = who.label(), who.Directory, who.own
		n.Attempts, n.Problem, n.Told, n.Again = 0, nil, "", ""
		if err := n.become(valid); err != nil {
			return err
		}
		n.plan()
		x.Certificate = n.ID
		x.become(works, nil)
		id := s.ID
		d.step(func(tx *sql.Tx) error {
			_, err := tx.Exec(`DELETE FROM dom_trying WHERE address=? OR id=?`, r.ID, id)
			return err
		})
		return nil
	})
	if err != nil {
		return err
	}
	c.Note("names", s.Names)
	c.Note("authority", who.label())
	c.Note("method", "web")
	c.Note("end", s.End)
	if c.Person == nil {
		if err := m.k.Audit.System(c, "domains.certificate.renew", "DOM-03", r.object(), core.Data{"names": s.Names, "authority": who.label(), "method": "web", "end": s.End}); err != nil {
			m.k.Log.Error("a renewed certificate was not recorded", "err", err)
		}
	}
	c.EmitFor("certificate.renewed", r.object(), core.Data{"names": s.Names, "end": s.End})
	if before != works {
		c.EmitFor("domain.connected", r.object(), m.connectedData(r, valid))
		m.tell(c, r.Person, dsk.Note{Cause: "dom-connected:" + r.ID, Severity: "info", Title: shown(r.name()) + " works", Body: "Visitors reach it with a certificate.", Object: r.object()})
	}
	return nil
}

func (m *Module) connectedData(r *record, state string) core.Data {
	t := ""
	if len(r.Routes) > 0 {
		t = m.see(m.around(), mainRoute(r).Target).Label
	}
	return core.Data{"name": r.name(), "target": t, "certificate": state}
}

// missed notes a failed attempt and says when the next one is.
func (m *Module) missed(c *core.Ctx, r *record, cause error) error {
	now := m.now()
	f := readable(fault.From(cause), r)
	var q cert
	var news, fatal bool
	err := m.remember(c, func(d *draft) error {
		x, err := d.edit(r.ID)
		if err != nil {
			return err
		}
		y := d.cert(x.Certificate)
		if y == nil {
			return nil
		}
		y.Attempts++
		left := time.Duration(0)
		if y.issued() {
			left = core.ParseTime(y.End).Sub(now)
		}
		next := now.Add(pause(y.Attempts, left))
		if s, _ := f.Data["again"].(string); s != "" {
			if t := core.ParseTime(s); t.After(now) {
				next = t
			}
		}
		y.Next = core.FormatTime(next)
		if y.State == requested || y.State == due {
			if err := y.become(failed); err != nil {
				return err
			}
		}
		if y.State == failed && y.issued() && left <= 0 {
			if err := y.become(expired); err != nil {
				return err
			}
		}
		f = f.With("again", y.Next)
		y.Problem = f
		// Visitors with a good certificate notice nothing yet.
		if !y.good(now) {
			fatal = x.State != failing
			x.become(failing, f)
		}
		news = y.Told != f.Code && (!y.issued() || y.used(now) >= 100.0*2/3)
		if news {
			y.Told = f.Code
		}
		q = *y
		return nil
	})
	if err != nil {
		return err
	}
	if q.ID == "" {
		return f
	}
	if c.Person == nil {
		if err := m.k.Audit.System(c, "domains.certificate.renew", "DOM-03", r.object(), core.Data{"names": r.Names, "method": "web", "error": f.Code, "again": q.Next}); err != nil {
			m.k.Log.Error("a failed certificate was not recorded", "err", err)
		}
	}
	if news || fatal {
		c.EmitFor("certificate.failing", r.object(), core.Data{"names": r.Names, "code": f.Code, "end": q.End, "again": q.Next})
		person := r.Person
		if q.issued() {
			person = "" // by now everybody who can help should know
		}
		m.tell(c, person, dsk.Note{Cause: "dom-certificate:" + r.ID, Severity: "warning", Title: "The certificate of " + shown(r.name()) + " could not be obtained", Body: f.Message + " " + f.Next, Object: r.object()})
	}
	return f
}

// readable gives a refusal of the authority the words of the specification.
func readable(f *fault.Fault, r *record) *fault.Fault {
	carry := func(g *fault.Fault, next string) *fault.Fault {
		for k, v := range f.Data {
			g = g.With(k, v)
		}
		if f.Detail != "" {
			g = g.WithDetail(f.Detail)
		}
		g.Next = next
		return g
	}
	text := func(k string) string { s, _ := f.Data[k].(string); return s }
	switch f.Code {
	case names.FaultProof:
		n := shown(text("name"))
		if n == "" {
			n = shown(r.name())
		}
		next := "Look at the details. NOVA tries again by itself."
		switch text("cause") {
		case "closed":
			next = "Port 80 of “" + n + "” cannot be reached from the internet. Open it in the firewall of this server and in that of your provider. NOVA tries again by itself."
		case "elsewhere":
			next = "“" + n + "” leads to another server. Correct its record at the provider of the domain."
			if l, ok := f.Data["leads"].([]any); ok && len(l) > 0 {
				next = fmt.Sprintf("“%s” leads to %v. Correct its record at the provider of the domain.", n, l[0])
			}
		case "redirect":
			next = "“" + n + "” answers with a redirect that leads away from this server. Look for a service in front of it that redirects to https."
		case "wrong":
			next = "Another program answered for “" + n + "”. Look for another web server or a service in front of this one."
		case "dns":
			next = "The name servers of “" + n + "” did not answer properly. Look at the records of the domain."
		}
		return carry(fault.Spec("DOM-03-E1"), next)
	case names.FaultLimit:
		next := "NOVA tries again by itself. The present certificate stays in use."
		if a := text("again"); a != "" {
			next = "NOVA tries again at the time shown here. The present certificate stays in use."
		}
		return carry(fault.Spec("DOM-03-E2"), next)
	case names.FaultForbids:
		next := "Change the CAA record of “" + shown(text("name")) + "” at the provider of the domain, or choose the authority that it names."
		if l, ok := f.Data["allowed"].([]any); ok && len(l) > 0 {
			next = "Add a CAA record for “" + shown(text("name")) + "” with the value 0 issue \"" + fmt.Sprint(l[0]) + "\", or choose the authority that is allowed there."
		}
		return carry(fault.Spec("DOM-03-E3"), next)
	}
	return f
}
