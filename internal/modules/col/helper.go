package col

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/prm"
	"github.com/nova-desktop/nova/internal/modules/scr"
)

// Outside helpers (COL-07): an invitation for one project that ends by itself,
// a sign for everybody that a guest is here, and at the end a list of what the
// guest did and could know.

const (
	helpSee      = "see"      // the project and shared shells, without typing
	helpTogether = "together" // typing in shells that somebody shares
	helpAlone    = "alone"    // works in the project under an account of their own
)

// Helper is one visit.
type Helper struct {
	ID       string      `json:"id"`
	Name     string      `json:"name"`
	Person   string      `json:"person,omitempty"`
	Project  core.Object `json:"project"`
	May      string      `json:"may"`
	Host     string      `json:"host"`
	State    string      `json:"state"` // invited, here, over
	Created  string      `json:"createdAt"`
	Until    string      `json:"until"`
	JoinedAt string      `json:"joinedAt,omitempty"`
	EndedAt  string      `json:"endedAt,omitempty"`
	EndedBy  string      `json:"endedBy,omitempty"` // empty: by its time
	Report   *Visit      `json:"report,omitempty"`

	invitation, host string
}

// Visit is the closing list.
type Visit struct {
	Did []Deed `json:"did"`
	// More deeds than the list holds are in the audit log.
	More    bool        `json:"more"`
	Secrets []scr.Shown `json:"secrets"`
}

type Deed struct {
	Action string `json:"action"`
	Object string `json:"object"`
	Count  int    `json:"count"`
	At     string `json:"at"` // the last time
	Failed bool   `json:"failed,omitempty"`
}

type HelperIn struct {
	Project string `json:"project"`
	Name    string `json:"name"`
	May     string `json:"may"`
	Minutes int    `json:"minutes"`
	// Account of the server for working alone; empty makes a new one.
	Account string `json:"account,omitempty"`
}

// Object is what has to be typed: the name of the helper.
func (in HelperIn) Object() core.Object {
	return core.Object{Kind: "project", ID: in.Project, Name: strings.TrimSpace(in.Name), Project: in.Project}
}

type HelperOut struct {
	Helper Helper `json:"helper"`
	Token  string `json:"token"` // for the link; shown once
	Tunnel bool   `json:"tunnel"`
}

type HelperMore struct {
	ID      string `json:"id"`
	Project string `json:"project"`
	Name    string `json:"name"`
	May     string `json:"may"`
	Minutes int    `json:"minutes"` // from now
}

func (in HelperMore) Object() core.Object {
	return core.Object{Kind: "project", ID: in.Project, Name: in.Name, Project: in.Project}
}

type HelperOf struct {
	ID      string `json:"id"`
	Project string `json:"project"`
}

func (in HelperOf) Object() core.Object {
	return core.Object{Kind: "project", ID: in.Project, Project: in.Project}
}

func (m *Module) registerHelpers() {
	k := m.k
	core.Handle(k, core.Action{Name: "helper.list", Feature: "COL-07", Risk: core.View, Fresh: core.No}, func(c *core.Ctx, _ struct{}) ([]Helper, error) {
		l, err := m.helpers(c, `ORDER BY created_at DESC LIMIT 200`)
		if err != nil {
			return nil, err
		}
		return slices.DeleteFunc(l, func(h Helper) bool { return !c.MayIn("collab.guest", h.Project.ID) }), nil
	})
	core.Handle(k, core.Action{Name: "helper.invite", Feature: "COL-07", Secret: true}, m.letIn)
	core.Handle(k, core.Action{Name: "helper.change", Feature: "COL-07"}, m.moreFor)
	core.Handle(k, core.Action{Name: "helper.end", Feature: "COL-07", Risk: core.Change, Fresh: core.No}, func(c *core.Ctx, in HelperOf) (Helper, error) {
		h, err := m.helper(c, in)
		if err != nil {
			return h, err
		}
		c.Note("helper", h.Name)
		if h.EndedAt != "" {
			return h, nil
		}
		a, err := m.prm()
		if err != nil {
			return h, err
		}
		if err := a.EndHelper(c, h.Project, h.invitation, h.Person); err != nil {
			return h, err
		}
		return m.closeVisit(c, h, c.Person.Name)
	})
	k.On("person.joined", func(ctx context.Context, _ core.Event) { m.visits(ctx) })
	k.On("person.role-changed", func(ctx context.Context, _ core.Event) { m.checkShares(ctx) })
	k.Every(30*time.Second, m.visits)
}

func (m *Module) prm() (*prm.Module, error) {
	p, ok := core.Use[*prm.Module](m.k, "prm")
	if !ok {
		return nil, fault.Unavailable("people")
	}
	return p, nil
}

func (m *Module) helpers(ctx context.Context, tail string, args ...any) ([]Helper, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, invitation, person, name, project, project_name, may, host, host_name, created_at, until, joined_at, ended_at, ended_by, report FROM col_helper `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Helper{}
	for rows.Next() {
		var h Helper
		var report string
		h.Project.Kind = "project"
		if err := rows.Scan(&h.ID, &h.invitation, &h.Person, &h.Name, &h.Project.ID, &h.Project.Name, &h.May, &h.host, &h.Host, &h.Created, &h.Until, &h.JoinedAt, &h.EndedAt, &h.EndedBy, &report); err != nil {
			return nil, err
		}
		h.Project.Project = h.Project.ID
		switch {
		case h.EndedAt != "":
			h.State = "over"
		case h.JoinedAt != "":
			h.State = "here"
		default:
			h.State = "invited"
		}
		if report != "" {
			_ = json.Unmarshal([]byte(report), &h.Report)
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (m *Module) helper(c *core.Ctx, in HelperOf) (Helper, error) {
	l, err := m.helpers(c, `WHERE id=? AND project=?`, in.ID, in.Project)
	if err != nil {
		return Helper{}, err
	}
	if len(l) != 1 || !c.MayIn("collab.guest", l[0].Project.ID) {
		return Helper{}, fault.NotFound()
	}
	return l[0], nil
}

func roleOf(may string) string {
	if may == helpAlone {
		return "Developer"
	}
	return "Guest"
}

func (m *Module) checkVisit(may string, minutes int) (time.Time, error) {
	if !m.k.Settings.Bool(setHelpers) {
		return time.Time{}, fault.New(409, "COL-HELPERS-OFF", "Outside helpers are switched off on this server.", "An Owner can allow them in the settings.")
	}
	if may != helpSee && may != helpTogether && may != helpAlone {
		return time.Time{}, fault.Invalid("may", "Choose seeing, typing together or working alone.")
	}
	if minutes < 15 || minutes > 24*60 {
		return time.Time{}, fault.Invalid("minutes", "Choose 15 minutes to 24 hours.")
	}
	return m.now().Add(time.Duration(minutes) * time.Minute).UTC().Truncate(time.Second), nil
}

func (m *Module) letIn(c *core.Ctx, in HelperIn) (out HelperOut, err error) {
	p, err := m.locate(c, c.Person, "project", in.Project)
	if err != nil {
		return out, err
	}
	until, err := m.checkVisit(in.May, in.Minutes)
	if err != nil {
		return out, err
	}
	if in.Account != "" && in.May != helpAlone {
		return out, fault.Invalid("account", "Only somebody who works alone needs an account.")
	}
	a, err := m.prm()
	if err != nil {
		return out, err
	}
	account := prm.AccountIn{How: "none"}
	switch {
	case in.Account != "":
		account = prm.AccountIn{How: "existing", Name: in.Account}
	case in.May == helpAlone:
		account = prm.AccountIn{How: "new"}
	}
	i, err := a.InviteHelper(c, p, in.Name, roleOf(in.May), until, account)
	if err != nil && fault.From(err).Code == "PRM-02-E1" {
		return out, fault.Spec("COL-07-E1").WithStatus(409).With("field", "account")
	}
	if err != nil {
		return out, err
	}
	c.Target = p
	c.Note("helper", i.Invitation.Name)
	c.Note("may", in.May)
	c.Note("until", core.FormatTime(until))
	h := Helper{ID: core.NewID(), Name: i.Invitation.Name, Project: p, May: in.May, Host: c.Person.Name, State: "invited", Created: core.Now(), Until: core.FormatTime(until), invitation: i.Invitation.ID, host: c.Person.ID}
	// An invitation that takes the place of an earlier one ends its visit.
	if _, err := m.k.Records.Exec(c, `UPDATE col_helper SET ended_at=?, ended_by=? WHERE invitation=? AND ended_at=''`, core.Now(), c.Person.Name, h.invitation); err != nil {
		return out, err
	}
	if _, err := m.k.Records.Exec(c, `INSERT INTO col_helper VALUES (?,?,'',?,?,?,?,?,?,?,?,'','','','')`, h.ID, h.invitation, h.Name, p.ID, p.Name, h.May, h.host, h.Host, h.Created, h.Until); err != nil {
		return out, err
	}
	return HelperOut{h, i.Token, i.Tunnel}, nil
}

// moreFor changes what a guest may do, or how long. It asks for the same as
// letting somebody in.
func (m *Module) moreFor(c *core.Ctx, in HelperMore) (Helper, error) {
	h, err := m.helper(c, HelperOf{in.ID, in.Project})
	if err != nil {
		return h, err
	}
	if h.State != "here" || in.Name != h.Name {
		return h, fault.New(409, "COL-NO-VISIT", "This guest is not here.", "Look at the list again.")
	}
	until, err := m.checkVisit(in.May, in.Minutes)
	if err != nil {
		return h, err
	}
	a, err := m.prm()
	if err != nil {
		return h, err
	}
	// Without a Linux account they work in NOVA only, which is less and not more.
	if _, err := a.SetMember(c, h.Project, h.Person, roleOf(in.May), until, true); err != nil {
		return h, err
	}
	c.Note("before", h.May)
	c.Note("after", in.May)
	c.Note("until", core.FormatTime(until))
	h.Until = core.FormatTime(until)
	// What they could do before belongs to the closing list as well.
	most := h.May
	if h.May != helpAlone {
		most = in.May
	}
	h.May = in.May
	_, err = m.k.Records.Exec(c, `UPDATE col_helper SET may=?, until=? WHERE id=?`, most, h.Until, h.ID)
	return h, err
}

// visits follows invitations that were accepted and visits that are over.
func (m *Module) visits(ctx context.Context) {
	l, err := m.helpers(ctx, `WHERE ended_at=''`)
	if err != nil {
		if ctx.Err() == nil {
			m.k.Log.Warn("the guests were not looked at", "err", err)
		}
		return
	}
	a, err := m.prm()
	if err != nil || len(l) == 0 {
		return
	}
	for _, h := range l {
		if h.Person == "" {
			state, person, err := a.Invited(ctx, h.invitation)
			if err != nil {
				continue
			}
			switch {
			case person != "":
				h.Person, h.JoinedAt = person, core.Now()
				r, err := m.k.Records.Exec(ctx, `UPDATE col_helper SET person=?, joined_at=? WHERE id=? AND person=''`, h.Person, h.JoinedAt, h.ID)
				if err != nil {
					continue
				}
				if n, _ := r.RowsAffected(); n == 1 {
					m.k.Emit("guest.joined", h.Project, core.Data{"helper": h.Name, "person": h.Person, "scope": h.Project.ID, "until": h.Until, "may": h.May})
					m.tell(ctx, h.host, dsk.Note{Kind: dsk.KindNews, Severity: dsk.Info, Object: h.Project, Title: h.Name + " has joined as a guest", Body: "They can be here until their time ends. You can end it at any time."})
				}
			case state != "open":
				_, _ = m.closeVisit(ctx, h, "")
				continue
			}
		}
		if m.now().Before(core.ParseTime(h.Until)) {
			continue
		}
		// The right has ended by its own clock. This writes it down.
		if _, err := m.closeVisit(ctx, h, ""); err != nil {
			m.k.Log.Warn("the end of a visit was not written down", "err", err)
		}
	}
}

// closeVisit makes the closing list and gives it to the host.
func (m *Module) closeVisit(ctx context.Context, h Helper, by string) (Helper, error) {
	h.EndedAt, h.EndedBy, h.State = core.Now(), by, "over"
	v := Visit{Did: []Deed{}, Secrets: []scr.Shown{}}
	if h.Person != "" {
		rows, err := m.k.Audit.Query(ctx, `WHERE person = ? AND at >= ? AND phase <> 'intent' ORDER BY seq DESC LIMIT 2000`, h.Person, h.JoinedAt)
		if err != nil {
			return h, err
		}
		v.More = len(rows) == 2000
		for _, r := range rows {
			failed := r.Phase != "done"
			if i := slices.IndexFunc(v.Did, func(d Deed) bool { return d.Action == r.Action && d.Object == r.Object.Name && d.Failed == failed }); i >= 0 {
				v.Did[i].Count++
				continue
			}
			if len(v.Did) == 200 {
				v.More = true
				break
			}
			v.Did = append(v.Did, Deed{r.Action, r.Object.Name, 1, r.At, failed})
		}
		if s, ok := core.Use[*scr.Module](m.k, "scr"); ok {
			if v.Secrets, err = s.ShownTo(ctx, h.Project.ID, h.Person, h.JoinedAt, h.May == helpAlone); err != nil {
				return h, err
			}
		}
	}
	h.Report = &v
	b, _ := json.Marshal(v)
	r, err := m.k.Records.Exec(ctx, `UPDATE col_helper SET ended_at=?, ended_by=?, report=? WHERE id=? AND ended_at=''`, h.EndedAt, by, string(b), h.ID)
	if err != nil {
		return h, err
	}
	m.checkShares(ctx)
	if n, _ := r.RowsAffected(); n == 1 && h.Person != "" {
		n := dsk.Note{Kind: dsk.KindNews, Severity: dsk.Info, Need: "collab.guest", Object: h.Project, Title: "The visit of " + h.Name + " is over", Body: "The project shows what they did."}
		if len(v.Secrets) > 0 {
			n.Severity, n.Body = dsk.Warning, "They could know secrets of the project. Changing those is a good idea."
		}
		m.tell(ctx, h.host, n)
	}
	return h, nil
}
