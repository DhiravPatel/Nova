package col

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/modules/prm"
)

// people takes the sessions from the kit and everybody else from IAM.
type people struct {
	core.Identities
	m *iam.Module
}

func (p people) Person(ctx context.Context, id string) (*core.Person, error) {
	if x, err := p.m.Person(ctx, id); err == nil {
		return x, nil
	}
	return p.Identities.Person(ctx, id)
}

func TestCOL07_T01_T03_T08_Helper(t *testing.T) {
	var ids *iam.Module
	b := newBench(t, func(k *core.Kernel) error {
		base := k.IDs
		err := iam.Register(k)
		ids, _ = core.Use[*iam.Module](k, "iam")
		k.IDs = people{base, ids}
		return err
	}, prm.Register)
	boss := b.who("ada", "Administrator")
	dev := b.who("sam", "Developer", "a")
	in := func(more obj) obj {
		o := obj{"project": "a", "name": "Gus Guest", "may": "see", "minutes": 120}
		for k, v := range more {
			o[k] = v
		}
		return o
	}
	dev.Confirmed().Refused("helper.invite", in(nil), "Gus Guest", "NO-PERMISSION")
	boss.Refused("helper.invite", in(nil), "Gus Guest", "IDENTITY")
	boss.Confirmed().Refused("helper.invite", in(nil), "", "CONFIRM")
	for _, x := range []obj{{"may": "everything"}, {"minutes": 14}, {"minutes": 1441}, {"account": "root"}} {
		boss.Confirmed().Refused("helper.invite", in(x), "Gus Guest", "INVALID")
	}
	boss.Confirmed().Refused("helper.invite", in(obj{"project": "nothing"}), "Gus Guest", "NOT-FOUND")
	var out HelperOut
	boss.Confirmed().Do("helper.invite", in(nil), "Gus Guest", &out)
	if out.Token == "" || out.Helper.State != "invited" {
		t.Fatalf("%+v", out)
	}
	ctx := context.Background()
	rows, err := b.Audit.Query(ctx, `WHERE action = 'helper.invite'`)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if strings.Contains(string(r.Detail), out.Token) {
			t.Error("the link stands in the audit log")
		}
	}
	// Gus accepts; PRM tests the way itself.
	gus := core.NewID()
	until := core.ParseTime(out.Helper.Until)
	if err := b.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO iam_identity (id,login,name,state,account,handle,created_at) VALUES (?,'gus','Gus Guest','active','',?,'now')`, gus, iam.NewHandle()); err != nil {
			return err
		}
		if _, err := ids.Give(tx, gus, iam.Right{Grant: core.Grant{Role: "Guest", Scope: core.Scope{Kind: core.ScopeProject, ID: "a"}, Until: until, By: "Ada"}}); err != nil {
			return err
		}
		_, err := tx.Exec(`UPDATE prm_invitation SET state='accepted', token=NULL, person=?`, gus)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	b.m.visits(ctx)
	if n := b.notes("ada"); !strings.Contains(n, "Gus Guest has joined as a guest") {
		t.Errorf("%q", n)
	}
	var l []Helper
	boss.Do("helper.list", obj{}, "", &l)
	if len(l) != 1 || l[0].State != "here" || l[0].Person != gus {
		t.Fatalf("%+v", l)
	}
	if p, _ := b.IDs.Person(ctx, gus); !guest(p) || !b.Visible(p, things["project a"]) || b.Visible(p, things["project b"]) {
		t.Error("wrong rights of a guest")
	}
	// Something they did, and the end.
	c, err := b.ForPerson(ctx, gus, "previews.open", "PRV-01")
	if err != nil {
		t.Fatal(err)
	}
	c.Target = things["project a"]
	if err := c.Record("done", nil); err != nil {
		t.Fatal(err)
	}
	boss.Refused("helper.end", obj{"id": l[0].ID, "project": "b"}, "", "NOT-FOUND")
	var h Helper
	boss.Do("helper.end", obj{"id": l[0].ID, "project": "a"}, "", &h)
	if h.State != "over" || h.Report == nil || len(h.Report.Did) != 1 || h.Report.Did[0].Action != "previews.open" {
		t.Errorf("%+v %+v", h, h.Report)
	}
	if p, _ := b.IDs.Person(ctx, gus); p != nil && b.Visible(p, things["project a"]) {
		t.Error("the guest still sees the project")
	}
	// Open invitations are withdrawn, and the switch of the server counts.
	boss.Confirmed().Do("helper.invite", in(obj{"name": "Second"}), "Second", &out)
	boss.Do("helper.end", obj{"id": out.Helper.ID, "project": "a"}, "", &h)
	n := 0
	if _ = b.DB().QueryRow(`SELECT count(*) FROM prm_invitation WHERE state='open'`).Scan(&n); n != 0 {
		t.Error("the link still works")
	}
	if _, err := b.Settings.Set(ctx, "ada", "", setHelpers, false); err != nil {
		t.Fatal(err)
	}
	boss.Confirmed().Refused("helper.invite", in(nil), "Gus Guest", "COL-HELPERS-OFF")
}
