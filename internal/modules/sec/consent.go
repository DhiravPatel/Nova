package sec

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/sec/fw"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// A consent that was given before (PRV-08, "close at once"). Every change of
// the firewall asks for a fresh identity. Nobody is there when a new port is
// closed by itself, so somebody who may change the firewall agrees beforehand,
// with a fresh identity, to exactly this one thing: a door that has just
// opened is closed for the internet. The consent ends when it is withdrawn, and
// when the person who gave it leaves or loses the right.
//
// The safety timer counts here as well (SEC-R1). Nobody can switch it off:
// unless somebody confirms from a new connection, the door opens again.
const (
	closeMinutes = 10 // the longest time that the safety timer allows
	autoClosed   = "security.firewall.closed"
)

var consentObject = core.Object{Kind: "firewall", ID: "new-ports", Name: "new ports"}

// Consent tells who has agreed, and when.
type Consent struct {
	On bool   `json:"on"`
	By string `json:"by,omitempty"`
	At string `json:"at,omitempty"`

	person string
}

// Closer closes a new door by itself:
//
//	if x, ok := core.Use[sec.Closer](k, "sec.closer"); ok { ... }
type Closer interface {
	// Agreed tells whether the consent counts at this moment.
	Agreed(ctx context.Context) Consent
	// CloseNew closes one door for the internet. The private network keeps its
	// way. Doors for SSH and for visitors of websites are refused, and those
	// that somebody has opened here on purpose.
	CloseNew(ctx context.Context, port int, program string) (Applied, error)
}

// Shared is a preview that people outside can open at this moment (PRV-03).
// PRV provides the list as "prv.shared", a func() []sec.Shared.
type Shared struct {
	Port     int    `json:"port"`
	Kind     string `json:"kind"`
	Audience string `json:"audience"` // members or link
	May      string `json:"may"`
	Password bool   `json:"password"`
	By       string `json:"by"`
	Until    string `json:"until"`
}

func (m *Module) shared() []Shared {
	if fn, ok := core.Use[func() []Shared](m.k, "prv.shared"); ok {
		return some(fn())
	}
	return []Shared{}
}

// meant tells whether somebody has marked the program at this port as one that
// shall be open, with a reason (PRV-08).
func (m *Module) meant(proto string, port int) bool {
	x, ok := core.Use[interface{ Expected(port int) bool }](m.k, "prv")
	return ok && proto == "tcp" && x.Expected(port)
}

func (m *Module) consent(ctx context.Context) (out Consent, err error) {
	err = m.k.DB().QueryRowContext(ctx, `SELECT person, name, at FROM sec_consent WHERE what = 'close-new'`).Scan(&out.person, &out.By, &out.At)
	if errors.Is(err, sql.ErrNoRows) {
		return Consent{}, nil
	}
	out.On = err == nil
	return out, err
}

// Agreed looks at the right of the person again each time.
func (m *Module) Agreed(ctx context.Context) Consent {
	x, err := m.consent(ctx)
	if err != nil || !x.On {
		if err != nil {
			m.k.Log.Error("a consent cannot be read", "err", err)
		}
		return Consent{}
	}
	p, err := m.k.IDs.Person(ctx, x.person)
	if err == nil && p.State == "active" && m.k.Everywhere(p, "security.firewall") {
		return x
	}
	if err != nil && fault.From(err).Code != "NOT-FOUND" {
		return Consent{} // not known now, so nothing happens by itself
	}
	m.withdraw(ctx, x)
	return Consent{}
}

// withdraw ends a consent whose giver may not give it any more.
func (m *Module) withdraw(ctx context.Context, x Consent) {
	if err := m.forgetConsent(ctx); err != nil {
		m.k.Log.Error("a consent was not withdrawn", "err", err)
		return
	}
	c := m.k.System(ctx, "security.consent.ended", "SEC-02")
	c.Target = consentObject
	if err := c.Record("done", core.Data{"given by": x.By}); err != nil {
		m.k.Log.Error("the end of a consent is not in the audit log", "err", err)
	}
	m.tellWall(ctx, dsk.Note{Cause: "sec:consent", Severity: dsk.Warning, Title: "New ports are no longer closed by themselves.", Body: x.By + " had agreed to it, and may not change the firewall any more. Somebody else can agree."})
}

func (m *Module) forgetConsent(ctx context.Context) error {
	_, err := m.k.Records.Exec(ctx, `DELETE FROM sec_consent WHERE what = 'close-new'`)
	return err
}

func (m *Module) tellWall(ctx context.Context, n dsk.Note) {
	d, ok := core.Use[*dsk.Desk](m.k, "desk")
	if !ok {
		return
	}
	n.Need, n.Kind, n.Module, n.Object = "security.firewall", dsk.KindNews, "SEC", wallObject
	if err := d.TellAll(ctx, n); err != nil {
		m.k.Log.Error("a message about the firewall was not stored", "err", err)
	}
}

// CloseNew implements Closer.
func (m *Module) CloseNew(ctx context.Context, port int, program string) (Applied, error) {
	x := m.Agreed(ctx)
	if !x.On {
		return Applied{}, fault.New(403, "SEC-NO-CONSENT", "Nobody has agreed that ports are closed by themselves.", "Close the port in the Security Center.")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	c := m.k.System(ctx, autoClosed, "SEC-02")
	c.Target = doorObject("tcp", port)
	out, err := m.closeNew(c, port, program, x)
	d := core.Data{"port": port, "agreed by": x.By, "agreed at": x.At}
	phase := "done"
	if err != nil {
		phase = "failed"
		d["error"] = fault.From(err).Code
		if d["error"] == "SAFETY-BUSY" { // it is tried again, and would fill the records
			return out, err
		}
	} else {
		d["change"] = out.ID
	}
	if e := c.Record(phase, d); e != nil {
		m.k.Log.Error("a port that was closed by itself is not in the audit log", "err", e)
	}
	return out, err
}

func (m *Module) closeNew(c *core.Ctx, port int, program string, x Consent) (out Applied, err error) {
	f, err := m.look(c)
	if err != nil {
		return out, err
	}
	refuse := func(why string) (Applied, error) {
		return out, fault.New(409, "SEC-NOT-BY-ITSELF", "Port "+itoa(port)+" is not closed by itself. "+why, "Decide about it in the Security Center.")
	}
	if port == 22 || port == 80 || port == 443 || slices.Contains(f.SSH, port) {
		return refuse("People come in there.")
	}
	i := slices.IndexFunc(f.Doors, func(d secapi.Door) bool { return d.Proto == "tcp" && d.Port == port })
	if i < 0 || !f.Doors[i].Listens || f.Doors[i].Inside || world(f.Doors[i].Reach) == "no" {
		return refuse("Nobody in the internet reaches it now.")
	}
	if w := f.Doors[i].Wish; w != nil && w.Now(m.now()).Who != fw.Private && w.Now(m.now()).Who != fw.Nobody {
		return refuse("Somebody has opened it on purpose.")
	}
	in := DoorIn{Proto: "tcp", Port: port, Who: fw.Private, Reason: "closed by itself, as " + x.By + " has agreed"}
	if r := []rune(in.Reason); len(r) > 200 {
		in.Reason = string(r[:200])
	}
	ch, err := m.change(c, in, f)
	if err != nil {
		return out, err
	}
	ch.Minutes = closeMinutes
	if out, err = m.apply(c, ch, in.Reason, false); err != nil {
		return out, err
	}
	if program == "" {
		program = "A program"
	}
	m.tellWall(c, dsk.Note{Cause: "sec:closed:" + itoa(port), Severity: dsk.Warning, Title: "Port " + itoa(port) + " was closed for the internet.",
		Body: program + " had opened it. Confirm it in the Security Center from a new SSH connection within " + itoa(closeMinutes) + " minutes. Otherwise the port opens again."})
	return out, nil
}

type consentIn struct{}

func (consentIn) Object() core.Object { return consentObject }

func (m *Module) registerConsent() {
	core.Handle(m.k, core.Action{Name: "security.consent.get", Feature: "SEC-02", Permission: "security.read", Risk: core.View}, func(c *core.Ctx, _ empty) (Consent, error) {
		return m.Agreed(c), nil
	})
	// Critical with a fresh identity, like every change of the firewall.
	core.Handle(m.k, core.Action{Name: "security.consent.give", Feature: "SEC-02"}, func(c *core.Ctx, _ consentIn) (Consent, error) {
		out := Consent{On: true, By: c.Person.Name, At: core.FormatTime(m.now()), person: c.Person.ID}
		_, err := m.k.Records.Exec(c, `INSERT INTO sec_consent VALUES ('close-new',?,?,?) ON CONFLICT DO UPDATE SET person = excluded.person, name = excluded.name, at = excluded.at`, out.person, out.By, out.At)
		return out, err
	})
	// It only takes away, so it asks for nothing.
	core.Handle(m.k, core.Action{Name: "security.consent.withdraw", Feature: "SEC-02", Risk: core.Change, Fresh: core.No}, func(c *core.Ctx, _ empty) (Consent, error) {
		c.Target = consentObject
		return Consent{}, m.forgetConsent(c)
	})
	m.k.Provide("sec.closer", Closer(m))
}
