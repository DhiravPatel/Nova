package plans

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

const long = 5 * time.Minute

func (m *Module) actions() {
	k := m.k
	read := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: "backups.read", Risk: core.View, Timeout: time.Minute}
	}
	k.Locate("backup-plan", func(ctx context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
		p, err := m.plan(ctx, o.ID)
		if err != nil {
			return nil, false
		}
		return m.places(ctx, m.sources(ctx, p)), true
	})
	core.Handle(k, read("backups.overview", "BKP-12"), m.overview)
	core.Handle(k, read("backups.copies", "BKP-12"), m.list)
	core.Handle(k, read("backups.tests", "BKP-11"), func(c *core.Ctx, in PlanRef) ([]Test, error) {
		return m.tests(c, `WHERE plan=? ORDER BY at DESC LIMIT 50`, in.Plan)
	})

	manage := func(name, feature string, r core.Risk) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: "backups.manage", Risk: r, Timeout: time.Minute}
	}
	core.Handle(k, manage("backups.size", "BKP-01", core.View), m.size)
	core.Handle(k, manage("backups.estimate", "BKP-01", core.View), m.estimate)
	core.Handle(k, manage("backups.plan.set", "BKP-01", core.Change), m.setPlan)
	core.Handle(k, manage("backups.plan.remove", "BKP-01", core.Change), m.removePlan)
	core.Handle(k, manage("backups.plan.back", "BKP-01", core.Change), m.putPlanBack)
	core.Handle(k, manage("backups.keep.look", "BKP-06", core.View), m.keepLook)
	core.Handle(k, manage("backups.keep", "BKP-06", core.Destroy), m.setKeep)
	core.Handle(k, manage("backups.copy.protect", "BKP-06", core.Change), m.protect)
	core.Handle(k, manage("backups.copy.remove", "BKP-06", core.Destroy), m.removeCopy)
	core.Handle(k, manage("backups.test", "BKP-11", core.Change), m.testNow)

	core.Handle(k, core.Action{Name: "backups.run", Feature: "BKP-05", Permission: "backups.run", Risk: core.Change}, m.runNow)

	targets := func(name, feature string, r core.Risk) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: "backups.targets", Risk: r, Timeout: long}
	}
	core.Handle(k, targets("backups.target.look", "BKP-02", core.Change), m.look)
	core.Handle(k, targets("backups.target.set", "BKP-02", core.Critical), m.setTarget)
	core.Handle(k, targets("backups.target.remove", "BKP-02", core.Critical), m.removeTarget)
	words := targets("backups.key.make", "BKP-04", core.Critical)
	words.Secret = true // the words are shown once and kept nowhere else
	core.Handle(k, words, m.makeKey)
	core.Handle(k, targets("backups.key.confirm", "BKP-04", core.Change), m.confirm)
	core.Handle(k, targets("backups.key.enter", "BKP-04", core.Critical), m.enter)

	// Everybody with an account sees earlier states of the own files; what
	// belongs to others needs the right to restore (see mayPart).
	core.Handle(k, read("backups.browse", "BKP-07"), m.browse)
	core.Handle(k, read("backups.view", "BKP-07"), m.peek)
	core.Handle(k, read("backups.history", "BKP-07"), m.history)
	back := func(name, feature string) core.Action {
		return core.Action{Name: name, Feature: feature, Permission: "backups.restore", Risk: core.Critical}
	}
	core.Handle(k, back("backups.restore.files", "BKP-07"), m.restoreFiles)
	core.Handle(k, back("backups.restore.project", "BKP-09"), m.restoreProject)
}

type ListIn struct {
	Plan    string `json:"plan,omitempty"`
	Project string `json:"project,omitempty"`
	Copy    string `json:"copy,omitempty"` // only this one
	Limit   int    `json:"limit,omitempty"`
	Before  string `json:"before,omitempty"` // time of the last one of the page before
}

type ListOut struct {
	Copies []*Copy `json:"copies"`
	More   bool    `json:"more"`
	// Fates by the identity of the copy, if a plan was asked for.
	Fates map[string]Fate `json:"fates"`
}

func (m *Module) list(c *core.Ctx, in ListIn) (ListOut, error) {
	out := ListOut{Copies: []*Copy{}, Fates: map[string]Fate{}}
	if in.Limit < 1 || in.Limit > 500 {
		in.Limit = 100
	}
	if in.Before == "" {
		in.Before = "9"
	}
	l, err := m.copies(c, `WHERE c.state<>'removed' AND c.at<?1 AND (?2='' OR c.plan=?2) AND (?5='' OR c.id=?5)
AND (?3='' OR EXISTS (SELECT 1 FROM json_each(c.body,'$.parts') p WHERE json_extract(p.value,'$.kind')='project' AND json_extract(p.value,'$.id')=?3 AND json_extract(p.value,'$.error') IS NULL))
ORDER BY c.at DESC LIMIT ?4`, in.Before, in.Plan, in.Project, in.Limit+1, in.Copy)
	if err != nil {
		return out, err
	}
	if out.More = len(l) > in.Limit; out.More {
		l = l[:in.Limit]
	}
	for _, x := range l {
		x.Parts = m.visible(c, x.Parts)
		if len(x.Parts) > 0 || (x.State == running || x.Error != nil) && c.MayAll("backups.read") {
			out.Copies = append(out.Copies, x)
		}
	}
	if in.Plan == "" {
		return out, nil
	}
	p, err := m.plan(c, in.Plan)
	if err != nil {
		return out, err
	}
	f, err := m.fatesOf(c, p, p.Keep)
	if !c.MayAll("backups.read") {
		f = slices.DeleteFunc(f, func(x Fate) bool { return !slices.ContainsFunc(out.Copies, func(q *Copy) bool { return q.ID == x.ID }) })
	}
	for _, x := range f {
		out.Fates[x.ID] = x
	}
	return out, err
}

func (m *Module) fatesOf(c *core.Ctx, p *Plan, k Keep) ([]Fate, error) {
	l, err := m.copies(c, `WHERE c.plan=? AND c.state IN ('complete','tested','damaged')`, p.ID)
	return fates(l, k, m.now()), err
}

type KeepIn struct {
	Plan string `json:"plan"`
	Name string `json:"name,omitempty"`
	Keep Keep   `json:"keep"`
}

func (in KeepIn) Object() core.Object {
	return core.Object{Kind: "backup-plan", ID: in.Plan, Name: in.Name}
}

type KeepOut struct {
	Fates []Fate `json:"fates"`
	// Less are copies that stay by the present rule and would go by the new one.
	Less []string `json:"less"`
}

// keepLook shows what a rule would do before it is saved (BKP-06).
func (m *Module) keepLook(c *core.Ctx, in KeepIn) (KeepOut, error) {
	out := KeepOut{Fates: []Fate{}, Less: []string{}}
	if err := in.Keep.check(); err != nil {
		return out, err
	}
	p, err := m.plan(c, in.Plan)
	if err != nil {
		return out, err
	}
	now, err := m.fatesOf(c, p, p.Keep)
	if err != nil {
		return out, err
	}
	stays := map[string]bool{}
	for _, f := range now {
		stays[f.ID] = f.Stays
	}
	if out.Fates, err = m.fatesOf(c, p, in.Keep); err != nil {
		return out, err
	}
	for _, f := range out.Fates {
		if stays[f.ID] && !f.Stays {
			out.Less = append(out.Less, f.ID)
		}
	}
	return out, nil
}

// setKeep is the way for rules that let present copies go.
func (m *Module) setKeep(c *core.Ctx, in KeepIn) (*Plan, error) {
	p, err := m.plan(c, in.Plan)
	if err != nil {
		return nil, err
	}
	if in.Name != p.Name {
		return nil, fault.Invalid("name", "The plan has another name.").With("object", p.Name)
	}
	o, err := m.keepLook(c, in)
	if err != nil {
		return nil, err
	}
	c.Note("before", p.Keep)
	c.Note("after", in.Keep)
	c.Note("copies", len(o.Less))
	c.Target = p.object()
	p.Keep = in.Keep
	all, err := m.plans(c, ``)
	if err != nil {
		return nil, err
	}
	if err := m.checkPlan(c, p, all); err != nil {
		return nil, err
	}
	return p, m.savePlan(c, p) // the next run removes what goes
}

type ProtectIn struct {
	// Copy, or Plan for all copies that NOVA has protected after an attack.
	Copy string `json:"copy,omitempty"`
	Plan string `json:"plan,omitempty"`
	On   bool   `json:"on"`
	Why  string `json:"why,omitempty"`
}

func (in ProtectIn) Object() core.Object {
	if in.Plan != "" {
		return core.Object{Kind: "backup-plan", ID: in.Plan}
	}
	return core.Object{Kind: "backup-copy", ID: in.Copy}
}

// protect keeps a copy beyond every rule, or gives it back to them.
func (m *Module) protect(c *core.Ctx, in ProtectIn) (struct{}, error) {
	none := struct{}{}
	if in.Why = strings.TrimSpace(in.Why); len(in.Why) > 200 {
		return none, fault.Invalid("why", "Use up to 200 characters.")
	}
	if in.Plan != "" {
		p, err := m.plan(c, in.Plan)
		if err != nil {
			return none, err
		}
		c.Target = p.object()
		l, err := m.copies(c, `WHERE c.plan=? AND c.state IN ('complete','tested','damaged')`, p.ID)
		for _, x := range l {
			if x.Protect != attackWhy && x.Unusual == "" {
				continue
			}
			if x.Protect == attackWhy {
				x.Protect = ""
			}
			x.Seen = true // somebody has looked at it and says that all is well
			err = errors.Join(err, m.saveCopy(c, x))
		}
		m.watchAll(c)
		return none, err
	}
	x, err := m.copyOf(c, in.Copy)
	if err != nil {
		return none, err
	}
	c.Target = x.object()
	if x.Protect = ""; in.On {
		if x.Protect = in.Why; in.Why == "" {
			x.Protect = "person"
		}
	}
	c.Note("on", in.On)
	return none, m.saveCopy(c, x)
}

type CopyRef struct {
	Copy string `json:"copy"`
	Name string `json:"name"` // the moment, as it is confirmed
}

func (in CopyRef) Object() core.Object {
	return core.Object{Kind: "backup-copy", ID: in.Copy, Name: in.Name}
}

func (m *Module) removeCopy(c *core.Ctx, in CopyRef) (*Copy, error) {
	x, err := m.namedCopy(c, in.Copy, in.Name)
	if err != nil {
		return nil, err
	}
	if x.State == running {
		return nil, fault.New(409, "BUSY", "This copy is being made right now.", "Stop the backup first.")
	}
	if x.Protect != "" {
		return nil, fault.New(409, "BKP-PROTECTED", "This copy is protected.", "End the protection first, if it is no longer needed.")
	}
	if m.using(x.ID) {
		return nil, fault.New(409, "BUSY", "Somebody is reading this copy right now.", "Try again when that is finished.")
	}
	if err := m.takeAway(c, x); err != nil {
		return nil, err
	}
	m.watchAll(c)
	if x.State != removed {
		f := fault.Spec("BKP-06-E1")
		f.Message = "A target does not allow deleting yet."
		return x, f
	}
	return x, nil
}
