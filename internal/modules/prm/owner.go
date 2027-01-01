package prm

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

const offerLife = 72 * time.Hour

type Offer struct {
	ID     string `json:"id"`
	From   Who    `json:"from"`
	To     Who    `json:"to"`
	How    string `json:"how"`
	Role   string `json:"role,omitempty"`
	At     string `json:"at"`
	Until  string `json:"until"`
	State  string `json:"state"`
	ToMe   bool   `json:"toMe"`
	FromMe bool   `json:"fromMe"`
}

type Ownership struct {
	Owners      []Who    `json:"owners"`
	Offers      []Offer  `json:"offers"`
	NotIncluded []string `json:"notIncluded"`
}

type OfferIn struct {
	Person string `json:"person"`
	Name   string `json:"name"`
	How    string `json:"how"`
	Role   string `json:"role,omitempty"`
}

func (i OfferIn) Object() core.Object { return person(i.Person, i.Name) }

type AcceptOfferIn struct {
	ID     string `json:"id"`
	Server string `json:"server"` // its name, as the question shows it
}

func (i AcceptOfferIn) Object() core.Object {
	return core.Object{Kind: "server", ID: "server", Name: i.Server}
}

func (m *Module) registerOwnership() {
	own := func(name string, risk core.Risk, fresh core.Tri) core.Action {
		return core.Action{Name: name, Feature: "PRM-13", Permission: core.SignedIn, Risk: risk, Fresh: fresh}
	}
	core.Handle(m.k, own("prm.ownership.get", core.View, core.No), m.ownership)
	core.Handle(m.k, core.Action{Name: "prm.ownership.offer", Feature: "PRM-13"}, m.offer)
	core.Handle(m.k, own("prm.ownership.accept", core.Critical, core.Yes), m.acceptOffer)
	core.Handle(m.k, own("prm.ownership.decline", core.Change, core.No), func(c *core.Ctx, in OneIn) (Offer, error) { return m.endOffer(c, in.ID, "declined") })
	core.Handle(m.k, own("prm.ownership.withdraw", core.Change, core.No), func(c *core.Ctx, in OneIn) (Offer, error) { return m.endOffer(c, in.ID, "withdrawn") })
}

func offers(ctx context.Context, q query, me, tail string, args ...any) ([]Offer, error) {
	rows, err := q.QueryContext(ctx, `SELECT id, giver, giver_name, taker, taker_name, how, role, at, until, state FROM prm_offer `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Offer{}
	for rows.Next() {
		var o Offer
		if err := rows.Scan(&o.ID, &o.From.ID, &o.From.Name, &o.To.ID, &o.To.Name, &o.How, &o.Role, &o.At, &o.Until, &o.State); err != nil {
			return nil, err
		}
		o.ToMe, o.FromMe = o.To.ID == me, o.From.ID == me
		out = append(out, o)
	}
	return out, rows.Err()
}

func (o Offer) late(now time.Time) bool { return !now.Before(core.ParseTime(o.Until)) }

func (o Offer) object() core.Object { return core.Object{Kind: "ownership", ID: o.ID, Name: o.To.Name} }

func (m *Module) ownership(c *core.Ctx, _ struct{}) (out Ownership, err error) {
	out = Ownership{Owners: []Who{}, NotIncluded: []string{"cloud", "domain", "code", "backup-key", "ssh"}}
	l, err := m.iam.Owners(c)
	if err != nil {
		return out, err
	}
	for _, o := range l {
		out.Owners = append(out.Owners, Who{o.ID, o.Name})
	}
	// Two people agree on this; others see the result.
	tail, args := `WHERE giver = ?1 OR taker = ?1 ORDER BY state <> 'open', at DESC, id LIMIT 50`, []any{c.Person.ID}
	if c.MayAll(manage) {
		tail, args = `ORDER BY state <> 'open', at DESC, id LIMIT 50`, nil
	}
	if out.Offers, err = offers(c, m.k.DB(), c.Person.ID, tail, args...); err != nil {
		return out, err
	}
	for i := range out.Offers {
		if o := &out.Offers[i]; o.State == "open" && o.late(m.now()) {
			o.State = "expired"
		}
	}
	return out, nil
}

func (m *Module) offer(c *core.Ctx, in OfferIn) (o Offer, err error) {
	p, err := m.other(c, in.Person, in.Name)
	if err != nil {
		return o, err
	}
	if p.State != "active" {
		return o, fault.New(409, "PRM-IS-SUSPENDED", "This person is suspended.", "Let the person return first.")
	}
	if slices.Contains(p.Roles, "Owner") {
		return o, fault.New(409, "PRM-IS-OWNER", "This person is an Owner already.", "Nothing has to be done.")
	}
	switch in.How {
	case "add":
		if in.Role != "" {
			return o, fault.Invalid("role", "You stay Owner, so there is no other role.")
		}
	case "replace":
		if !slices.Contains([]string{"", "Administrator", "Viewer"}, in.Role) {
			return o, fault.Invalid("role", "Choose Administrator, Viewer or none.")
		}
	default:
		return o, fault.Invalid("how", "Choose one of the two ways.")
	}
	// A raised or a borrowed ownership does not exist, but the records decide.
	if err := m.bothStrong(c, m.k.DB(), c.Person.ID, p.ID); err != nil {
		return o, err
	}
	o = Offer{ID: core.NewID(), From: Who{c.Person.ID, c.Person.Name}, To: Who{p.ID, p.Name}, How: in.How, Role: in.Role, At: core.FormatTime(m.now()), Until: core.FormatTime(m.now().Add(offerLife)), State: "open", FromMe: true}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE prm_offer SET state = 'expired', ended_at = ?1 WHERE state = 'open' AND until <= ?1`, core.FormatTime(m.now())); err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM prm_offer WHERE state = 'open' AND (taker = ?1 OR giver = ?2)`, p.ID, c.Person.ID).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return fault.New(409, "PRM-OFFER-OPEN", "An offer is still open.", "Wait for the answer, or withdraw it first.")
		}
		_, err := tx.Exec(`INSERT INTO prm_offer (id, giver, giver_name, taker, taker_name, how, role, at, until) VALUES (?,?,?,?,?,?,?,?,?)`, o.ID, o.From.ID, o.From.Name, o.To.ID, o.To.Name, o.How, o.Role, o.At, o.Until)
		return err
	})
	if err != nil {
		return o, err
	}
	c.Note("how", o.How)
	c.Note("ownRole", o.Role)
	c.Note("until", o.Until)
	m.changedOffer(o, "offered")
	m.tell(c, p.ID, dsk.Note{Cause: "offer:" + o.ID, Kind: dsk.KindRequest, Severity: dsk.Warning, Object: o.object(), Title: c.Person.Name + " offers you the ownership of this server.", Body: "The offer is open for 72 hours. Read in People what changes."})
	return o, nil
}

// bothStrong asks for a strong way to sign in on both sides.
func (m *Module) bothStrong(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, giver, taker string) error {
	for _, id := range []string{taker, giver} {
		ok, err := m.iam.Strong(ctx, q, id)
		if err != nil {
			return err
		}
		if !ok && id == giver {
			return fault.New(403, "PRM-13-WEAK", "The present Owner needs a passkey or an authenticator app first.", "Set one up on the page of the account.")
		}
		if !ok {
			return fault.Spec("PRM-13-E2").WithStatus(409).With("field", "person")
		}
	}
	return nil
}

// changedOffer lets the pages of both sides read again.
func (m *Module) changedOffer(o Offer, how string) {
	for _, id := range []string{o.From.ID, o.To.ID} {
		m.k.EmitTo(id, "server.ownership-changed", o.object(), core.Data{"before": o.From.Name, "after": o.To.Name, "how": how})
	}
}

func (m *Module) openOffer(c *core.Ctx, id string) (Offer, error) {
	l, err := offers(c, m.k.DB(), c.Person.ID, `WHERE id = ?`, id)
	if err != nil {
		return Offer{}, err
	}
	if len(l) != 1 || !l[0].ToMe && !l[0].FromMe {
		return Offer{}, fault.NotFound()
	}
	if l[0].State != "open" || l[0].late(m.now()) {
		return l[0], fault.Spec("PRM-13-E1").WithStatus(409)
	}
	return l[0], nil
}

func closeOffer(tx *sql.Tx, id, state string, now time.Time) error {
	r, err := tx.Exec(`UPDATE prm_offer SET state = ?1, ended_at = ?2 WHERE id = ?3 AND state = 'open' AND (until > ?2 OR ?1 <> 'accepted')`, state, core.FormatTime(now), id)
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil || n != 1 {
		return errors.Join(err, fault.Spec("PRM-13-E1").WithStatus(409))
	}
	return nil
}

func (m *Module) endOffer(c *core.Ctx, id, state string) (Offer, error) {
	o, err := m.openOffer(c, id)
	if err != nil {
		return o, err
	}
	if state == "declined" && !o.ToMe || state == "withdrawn" && !o.FromMe {
		return o, fault.NotFound()
	}
	if err := m.k.Tx(c, func(tx *sql.Tx) error { return closeOffer(tx, id, state, m.now()) }); err != nil {
		return o, err
	}
	o.State = state
	c.Target = o.object()
	c.Note("from", o.From.Name)
	c.Note("to", o.To.Name)
	m.changedOffer(o, state)
	m.settle(c, "offer:"+o.ID, c.Person.Name)
	if state == "declined" {
		m.tell(c, o.From.ID, dsk.Note{Kind: dsk.KindNews, Severity: dsk.Info, Object: o.object(), Title: o.To.Name + " declined the ownership.", Body: "Nothing has changed."})
	}
	return o, nil
}

// acceptOffer switches both roles in one step of the records: either all of it
// happens or nothing. The new Owner comes first, so there is never none.
func (m *Module) acceptOffer(c *core.Ctx, in AcceptOfferIn) (Offer, error) {
	o, err := m.openOffer(c, in.ID)
	if err != nil {
		return o, err
	}
	if !o.ToMe {
		return o, fault.NotFound()
	}
	if in.Server != m.iam.Server(c.Meta).Name {
		return o, fault.Invalid("server", "This is not the name of the server.")
	}
	whole := core.Scope{Kind: core.ScopeEverything}
	alone := false
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		alone = false
		if err := closeOffer(tx, o.ID, "accepted", m.now()); err != nil {
			return err
		}
		if err := m.bothStrong(c, tx, o.From.ID, o.To.ID); err != nil {
			return err
		}
		held, err := m.iam.Rights(c, tx, `WHERE person IN (SELECT id FROM iam_owner WHERE id = ?1) AND person = ?1 AND ended_at = ''`, o.From.ID)
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(held, func(g iam.Right) bool { return g.Role == "Owner" }) {
			return errVoidOffer // whoever offered it does not have it any more
		}
		give := func(to, role string, by Who) error {
			_, err := m.iam.Give(tx, to, iam.Right{Grant: core.Grant{Role: role, Scope: whole, Since: m.now(), By: by.Name}, GivenBy: by.ID})
			return err
		}
		if err := give(o.To.ID, "Owner", o.From); err != nil {
			return err
		}
		if o.How != "replace" {
			return nil
		}
		if o.Role != "" {
			if err := give(o.From.ID, o.Role, o.To); err != nil {
				return err
			}
		}
		alone = o.Role == ""
		for _, g := range held {
			// Without a new role nothing stays; with one, only the ownership ends.
			if g.Role == "Owner" || o.Role == "" {
				if _, err := m.iam.EndRight(tx, g.ID, o.To.ID, "handover"); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return o, err
	}
	if alone {
		// Nothing is left for the former Owner, so the door closes as well.
		if _, err := m.iam.Suspend(c, o.From.ID); err != nil {
			m.k.Log.Error("a former Owner without rights could not be suspended", "err", err)
		}
	}
	o.State = "accepted"
	c.Note("from", o.From)
	c.Note("to", o.To)
	c.Note("how", o.How)
	c.Note("offeredAt", o.At)
	c.Emit("server.ownership-changed", core.Data{"before": o.From.Name, "after": o.To.Name, "how": o.How})
	m.changedOffer(o, "accepted")
	m.settle(c, "offer:"+o.ID, c.Person.Name)
	m.k.Recheck(c, o.From.ID)
	m.k.Recheck(c, o.To.ID)
	body := "Both are Owners now."
	if o.How == "replace" {
		body = o.From.Name + " is not Owner any more."
	}
	m.tellManagers(c, o.To.ID, dsk.Note{Kind: dsk.KindNews, Severity: dsk.Warning, Object: person(o.To.ID, o.To.Name), Title: o.To.Name + " accepted the ownership of this server.", Body: body})
	return o, nil
}

var errVoidOffer = fault.New(409, "PRM-OFFER-VOID", "Whoever offered the ownership is not an Owner any more.", "Ask a present Owner.")

func (m *Module) expireOffers(ctx context.Context) error {
	l, err := offers(ctx, m.k.DB(), "", `WHERE state = 'open' AND until <= ?`, core.FormatTime(m.now()))
	if err != nil {
		return err
	}
	for _, o := range l {
		if err := m.k.Tx(ctx, func(tx *sql.Tx) error { return closeOffer(tx, o.ID, "expired", m.now()) }); err != nil {
			return err
		}
		c := m.k.System(ctx, "prm.ownership.expire", "PRM-13")
		c.Target = o.object()
		_ = c.Record("done", core.Data{"from": o.From.Name, "to": o.To.Name})
		m.changedOffer(o, "expired")
		m.settle(ctx, "offer:"+o.ID, "")
		m.tell(ctx, o.From.ID, dsk.Note{Kind: dsk.KindNews, Severity: dsk.Info, Object: o.object(), Title: fault.Spec("PRM-13-E1").Message, Body: "The offer to " + o.To.Name + " has ended after 72 hours."})
	}
	return nil
}
