package prm

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/helper/prm/prmapi"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
	"github.com/nova-desktop/nova/internal/ops"
)

type m = map[string]any

const long = "a long and unusual sentence 7"

// accountHelper records what the privileged helper was asked for.
func (x *kit) accountHelper() func() []string {
	var did []string
	ops.Handle(x.Helper, prmapi.OpCreate, func(_ *ops.Call, in prmapi.CreateIn) (prmapi.Created, error) {
		x.mu.Lock()
		defer x.mu.Unlock()
		did = append(did, "create "+in.Name)
		x.fs["etc/passwd"].Data = append(x.fs["etc/passwd"].Data, fmt.Sprintf("%s:x:%d:%d::/home/%s:/bin/bash\n", in.Name, 2000+len(did), 2000+len(did), in.Name)...)
		return prmapi.Created{Home: "/home/" + in.Name}, nil
	})
	ops.Handle(x.Helper, prmapi.OpLock, func(_ *ops.Call, in prmapi.LockIn) (prmapi.Locked, error) {
		x.mu.Lock()
		defer x.mu.Unlock()
		did = append(did, "lock "+in.Account)
		return prmapi.Locked{Locked: true, Until: 30000}, nil
	})
	ops.Handle(x.Helper, prmapi.OpUnlock, func(_ *ops.Call, in prmapi.UnlockIn) (prmapi.Locked, error) {
		x.mu.Lock()
		defer x.mu.Unlock()
		did = append(did, fmt.Sprint("unlock ", in.Account, " ", in.Until))
		return prmapi.Locked{Until: in.Until}, nil
	})
	return func() []string { x.mu.Lock(); defer x.mu.Unlock(); return slices.Clone(did) }
}

func (x *kit) invite(more m) Invited {
	x.T.Helper()
	in := m{"name": "Sam Example", "role": "Developer", "scope": shop, "account": m{"how": "new"}, "hours": 72}
	for k, v := range more {
		in[k] = v
	}
	var out Invited
	x.dana().Confirmed().Do("prm.invite.make", in, in["name"].(string), &out)
	return out
}

// join accepts an invitation with a password and an app.
func (x *kit) join(token, login string, out any) error {
	x.T.Helper()
	nobody := x.nobody()
	var app iam.AppSetup
	raw, err := nobody.Try("prm.invite.app", m{"token": token, "name": "Sam Example", "login": login})
	if err != nil {
		return err
	}
	_ = json.Unmarshal(raw, &app)
	raw, err = nobody.Try("prm.invite.accept", m{"token": token, "name": "Sam Example", "login": login, "password": long, "app": app.ID, "appCode": iamtest.Code(x.T, app.Secret, time.Now())})
	if err == nil && out != nil {
		err = json.Unmarshal(raw, out)
	}
	return err
}

func code(err error) string {
	if err == nil {
		return ""
	}
	f, _ := err.(interface{ Error() string })
	return f.Error()
}

func TestPRM01_T01_T11_Invite(t *testing.T) {
	x := newKit(t)
	did := x.accountHelper()
	i := x.invite(nil)
	if len(i.Token) != 43 || i.Invitation.Account.Name != "sam" || i.Invitation.Scope.Name != "shop" {
		t.Fatalf("%+v", i)
	}
	// Nothing exists before it is accepted, and the records do not know the link.
	if len(did()) > 0 || x.text(`SELECT count(*) FROM iam_identity`) != "2" {
		t.Error(did())
	}
	if x.text(`SELECT count(*) FROM prm_invitation WHERE instr(hex(token), hex(?)) > 0 OR token = ?`, i.Token, i.Token) != "0" {
		t.Error("the link is stored")
	}
	nobody := x.nobody()
	var o InviteOut
	nobody.Do("prm.invite.open", m{"token": i.Token}, &o)
	if o.By != "Dana" || o.Role != "Developer" || o.ProjectName != "shop" || o.Login != "sam" || len(o.Permissions) == 0 {
		t.Fatalf("%+v", o)
	}
	// T05: the inviter hears about it, once.
	nobody.Do("prm.invite.open", m{"token": i.Token}, nil)
	if n := x.notes(x.owner); strings.Count(n, "was opened") != 1 {
		t.Error(n)
	}
	var out AcceptOut
	if err := x.join(i.Token, "sam", &out); err != nil {
		t.Fatal(err)
	}
	if out.Account != "sam" || len(out.RecoveryCodes) == 0 || !slices.Equal(did(), []string{"create sam"}) {
		t.Fatalf("%+v %v", out, did())
	}
	id := x.text(`SELECT id FROM iam_identity WHERE login = 'sam'`)
	p, err := x.m.iam.Person(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if !x.MayIn(p, "projects.edit", "a") || x.MayIn(p, "projects.read", "b") || x.Everywhere(p, "projects.read") {
		t.Error("the access is not exactly what was wished", p.Grants)
	}
	// T11: the inviter, the role, the scope and the moment are recorded.
	if d := x.record("prm.invite.accept", "done"); !strings.Contains(d, `"inviter":"Dana"`) || !strings.Contains(d, "Developer") || !strings.Contains(d, `"shop"`) {
		t.Error(d)
	}
	// Single use, with the same answer as for a link that never was.
	if err := x.join(i.Token, "sam2", nil); !strings.Contains(code(err), "PRM-01-E1") {
		t.Error(err)
	}
	x.dana().Refused("prm.invite.withdraw", m{"id": i.Invitation.ID, "name": "Sam Example"}, "", "PRM-INVITE-OVER")
}

func TestPRM01_T02_LinksThatDoNotWork(t *testing.T) {
	x := newKit(t)
	nobody := x.nobody()
	open := func(token string) string {
		t.Helper()
		f := nobody.Refused("prm.invite.open", m{"token": token}, "PRM-01-E1")
		return f.Message + f.Next
	}
	unknown := open(strings.Repeat("a", 43))
	i := x.invite(nil)
	x.dana().Do("prm.invite.withdraw", m{"id": i.Invitation.ID, "name": "Sam Example"}, "", nil) // T10
	late := x.invite(m{"name": "Lee", "hours": 1})
	declined := x.invite(m{"name": "Max"})
	nobody.Do("prm.invite.decline", m{"token": declined.Token}, nil)
	x.forward(61 * time.Minute)
	for _, s := range []string{open(i.Token), open(late.Token), open(declined.Token), open(""), open("%")} {
		if s != unknown {
			t.Error(s)
		}
	}
	x.m.sweep(t.Context())
	var l Invitations
	x.dana().Do("prm.invites.list", m{}, "", &l)
	states := map[string]string{}
	for _, i := range l.Invitations {
		states[i.Name] = i.State
	}
	if states["Sam Example"] != "withdrawn" || states["Lee"] != "expired" || states["Max"] != "declined" {
		t.Error(states)
	}
	// The expired one can be sent again, with a new link.
	var again Invited
	x.dana().Confirmed().Do("prm.invite.again", m{"id": late.Invitation.ID, "name": "Lee"}, "Lee", &again)
	open(late.Token)
	nobody.Do("prm.invite.open", m{"token": again.Token}, nil)
}

func TestPRM01_T03_NameTaken(t *testing.T) {
	x := newKit(t)
	x.accountHelper()
	in := m{"name": "Kim Two", "role": "Viewer", "scope": shop, "account": m{"how": "new", "name": "kim"}, "hours": 1}
	f := x.dana().Confirmed().Refused("prm.invite.make", in, "Kim Two", "PRM-01-E2")
	if f.Data["suggested"] != "kim2" {
		t.Error(f.Data)
	}
	if i := x.invite(m{"name": "Kim Two"}); i.Invitation.Account.Name != "kim2" {
		t.Error(i.Invitation.Account)
	}
	// Taken since: the nearest free name is used when it is accepted.
	i := x.invite(m{"name": "Sam Example"})
	x.fs["etc/passwd"].Data = append(x.fs["etc/passwd"].Data, "sam:x:1900:1900::/home/sam:/bin/bash\n"...)
	var out AcceptOut
	if err := x.join(i.Token, "sam", &out); err != nil || out.Account != "sam2" {
		t.Error(out, err)
	}
}

func TestPRM01_T06_TwiceIsOnce(t *testing.T) {
	x := newKit(t)
	a := x.invite(m{"email": "Sam@Example.com"})
	b := x.invite(m{"email": "sam@example.com", "role": "Viewer"})
	if !b.Extended || a.Invitation.ID != b.Invitation.ID || x.text(`SELECT count(*) FROM prm_invitation`) != "1" {
		t.Error(a, b)
	}
	x.nobody().Refused("prm.invite.open", m{"token": a.Token}, "PRM-01-E1")
}

func TestPRM01_T07_T08_Unfitting(t *testing.T) {
	x := newKit(t)
	good := func() m {
		return m{"name": "Sam", "role": "Developer", "scope": shop, "account": m{"how": "none"}, "hours": 1}
	}
	for _, c := range []struct {
		field string
		v     any
		code  string
	}{
		{"name", "a\nb", "INVALID"}, {"email", "no address", "INVALID"}, {"email", "Sam <a@b.c>", "INVALID"},
		{"role", "Owner", "PRM-OWNER-HANDOVER"}, {"role", "Root", "INVALID"}, {"role", "", "INVALID"}, {"scope", m{"kind": "project", "id": "zz"}, "INVALID"}, {"scope", m{"kind": "planet"}, "INVALID"},
		{"hours", 0, "INVALID"}, {"hours", 337, "INVALID"}, {"account", m{"how": "steal"}, "INVALID"}, {"account", m{"how": "new", "name": "nova-core"}, "INVALID"},
		{"account", m{"how": "new", "name": "a;id"}, "INVALID"}, {"account", m{"how": "existing", "name": "root"}, "PRM-02-E2"}, {"account", m{"how": "existing", "name": "robin"}, "PRM-02-E3"},
		{"account", m{"how": "existing", "name": "tester"}, "PRM-02-E1"}, {"accessUntil", "2020-01-01T00:00:00Z", "PRM-06-E1"},
	} {
		in := good()
		in[c.field] = c.v
		name := "Sam"
		if c.field == "name" {
			name = strings.TrimSpace(c.v.(string))
		}
		x.dana().Confirmed().Refused("prm.invite.make", in, name, c.code)
	}
	// T08, and nobody gives what they do not hold (PRM-R3).
	x.kim().Confirmed().Refused("prm.invite.make", good(), "Sam", "NO-PERMISSION")
	// Without the confirmation and without the fresh check nothing happens.
	x.dana().Refused("prm.invite.make", good(), "", "CONFIRM")
}

func TestPRM01_T09_Limit(t *testing.T) {
	x := newKit(t)
	for i := range 50 {
		x.invite(m{"name": fmt.Sprint("Person ", i), "account": m{"how": "none"}})
	}
	x.dana().Confirmed().Refused("prm.invite.make", m{"name": "One more", "role": "Viewer", "scope": shop, "account": m{"how": "none"}, "hours": 1}, "One more", "PRM-INVITES-FULL")
}

// The rights of the inviter are checked again when the link is used (PRM-R3).
func TestPRM01_InviterLostTheRight(t *testing.T) {
	x := newKit(t)
	did := x.accountHelper()
	ada := x.add("Ada", true, role("Administrator", everything))
	var i Invited
	x.in(ada, "Ada").Confirmed().Do("prm.invite.make", m{"name": "Sam", "role": "Administrator", "scope": everything, "account": m{"how": "new"}, "hours": 5}, "Sam", &i)
	grant := x.text(`SELECT id FROM iam_right WHERE person = ?`, ada)
	x.dana().Confirmed().Do("prm.access.end", m{"person": ada, "name": "Ada", "access": grant}, "Ada", nil)
	x.nobody().Refused("prm.invite.open", m{"token": i.Token}, "PRM-INVITE-VOID")
	if err := x.join(i.Token, "sam", nil); !strings.Contains(code(err), "PRM-INVITE-VOID") {
		t.Error(err)
	}
	if len(did()) > 0 {
		t.Error("an account was made", did())
	}
}

func TestPRM03_T01_T09_GiveAndReplace(t *testing.T) {
	x := newKit(t)
	first := x.text(`SELECT id FROM iam_right WHERE person = ?`, x.dev)
	var look LookOut
	x.dana().Do("prm.access.look", m{"person": x.dev, "role": "Viewer", "scope": shop, "replaces": first}, "", &look)
	if len(look.Gains) > 0 || !slices.ContainsFunc(look.Loses, func(p Permission) bool { return p.Name == "projects.edit" }) || look.Outside != "blog" {
		t.Errorf("%+v", look)
	}
	kim := x.kim()
	kim.Do("prm.person.get", m{}, "", nil)
	var a Access
	x.dana().Confirmed().Do("prm.access.give", m{"person": x.dev, "name": "Kim", "role": "Viewer", "scope": shop, "replaces": first, "reason": "smaller part"}, "Kim", &a)
	p, _ := x.m.iam.Person(t.Context(), x.dev)
	if x.MayIn(p, "projects.edit", "a") || !x.MayIn(p, "projects.read", "a") || x.MayIn(p, "projects.read", "b") {
		t.Error(p.Grants)
	}
	// PRM-R6: the person reads who did it.
	x.hears(x.dev, "Dana changed your access")
	// T10
	if d := x.record("prm.access.give", "done"); !strings.Contains(d, `"before":"Developer"`) || !strings.Contains(d, `"after":"Viewer"`) || !strings.Contains(d, "smaller part") {
		t.Error(d)
	}
	// T09: the earlier role stands in the history and can be given again.
	var page PersonOut
	x.dana().Do("prm.person.get", m{"person": x.dev}, "", &page)
	if len(page.History) != 1 || page.History[0].Role != "Developer" || page.History[0].EndedBy != "Dana" || page.History[0].EndedWhy != "replaced" {
		t.Errorf("%+v", page.History)
	}
}

func TestPRM03_T02_T03_T07_Refusals(t *testing.T) {
	x := newKit(t)
	own := x.text(`SELECT id FROM iam_right WHERE person = ?`, x.owner)
	ada := x.add("Ada", true, role("Administrator", everything))
	adm := func() coretest.Caller { return x.in(ada, "Ada").Confirmed() }
	give := func(person, name, role string) m {
		return m{"person": person, "name": name, "role": role, "scope": everything}
	}
	// An Administrator cannot touch the Owner, nor give more than they hold.
	adm().Refused("prm.access.end", m{"person": x.owner, "name": "Dana", "access": own}, "Dana", "PRM-03-E2")
	adm().Refused("prm.access.give", give(x.dev, "Kim", "Owner"), "Kim", "PRM-OWNER-HANDOVER")
	adm().Refused("prm.access.give", m{"person": x.dev, "name": "Kim", "permission": "packages.upgrade", "scope": everything}, "Kim", "PRM-03-E2")
	// Nobody changes themselves.
	adm().Refused("prm.access.give", give(ada, "Ada", "Viewer"), "Ada", "PRM-SELF")
	// T07
	x.kim().Confirmed().Refused("prm.access.give", give(ada, "Ada", "Viewer"), "Ada", "NO-PERMISSION")
	// T06
	for _, in := range []m{give(x.dev, "Kim", "Boss"), {"person": x.dev, "name": "Kim", "scope": everything}, {"person": x.dev, "name": "Kim", "role": "Viewer", "permission": "files.read", "scope": everything},
		{"person": x.dev, "name": "Kim", "role": "Administrator", "scope": shop}, {"person": x.dev, "name": "Kim", "permission": "server.power", "scope": shop}} {
		x.dana().Confirmed().Refused("prm.access.give", in, "Kim", "INVALID")
	}
	// T02, and the database says the same (PRM-R4).
	if _, err := x.Records.Exec(t.Context(), `UPDATE iam_right SET ended_at = 'x' WHERE id = ?`, own); err == nil {
		t.Error("the database lets the last Owner go")
	}
	other := x.add("Olga", true, role("Owner", everything))
	x.in(other, "Olga").Confirmed().Do("prm.access.end", m{"person": x.owner, "name": "Dana", "access": own}, "Dana", nil)
	// Now Olga is the last one. Raised or not, nobody can remove her.
	x.in(ada, "Ada").Confirmed().Refused("prm.person.suspend", m{"person": other, "name": "Olga"}, "Olga", "PRM-03-E2")
	if _, err := x.m.iam.Suspend(t.Context(), other); !strings.Contains(code(err), "PRM-03-E1") {
		t.Error(err)
	}
}

func TestPRM05_T03_T06_Scopes(t *testing.T) {
	x := newKit(t)
	var l []ScopeOut
	x.dana().Do("prm.scopes.list", m{"kind": "project"}, "", &l)
	if len(l) != 2 || l[0].Scope.Name != "shop" || !slices.Equal(l[0].Includes, []Count{{"database", 1}, {"secret", 1}}) {
		t.Errorf("%+v", l)
	}
	x.world.mu.Lock()
	x.world.list = append(x.world.list, core.Object{Kind: "project", ID: "c", Name: "empty", Project: "c"})
	x.world.mu.Unlock()
	var a Access
	// T03: an empty part can be saved for later.
	var look LookOut
	x.dana().Do("prm.access.look", m{"role": "Viewer", "scope": m{"kind": "project", "id": "c"}}, "", &look)
	if !look.Empty {
		t.Error("not marked as empty")
	}
	x.dana().Confirmed().Do("prm.access.give", m{"person": x.dev, "name": "Kim", "role": "Viewer", "scope": shop}, "Kim", &a)
	var ch Changed[scopeBefore]
	x.dana().Do("prm.access.scope", m{"person": x.dev, "name": "Kim", "access": a.ID, "scope": blog}, "", &ch)
	if ch.Before.Scope.ID != "a" || ch.Access.Scope.ID != "b" {
		t.Errorf("%+v", ch)
	}
	// T10
	if d := x.record("prm.access.scope", "done"); !strings.Contains(d, `"a"`) || !strings.Contains(d, `"b"`) {
		t.Error(d)
	}
	// The way back, and never to the whole server without a confirmation.
	x.dana().Do("prm.access.scope", m{"person": x.dev, "name": "Kim", "access": a.ID, "scope": shop}, "", nil)
	x.dana().Refused("prm.access.scope", m{"person": x.dev, "name": "Kim", "access": a.ID, "scope": everything}, "", "PRM-WIDER")
	for _, s := range []m{{"kind": "label", "id": "x"}, {"kind": "project"}, {"kind": "project", "id": "*"}, {"kind": "everything", "id": "a"}, {"kind": "database", "id": "none"}} {
		x.dana().Refused("prm.access.scope", m{"person": x.dev, "name": "Kim", "access": a.ID, "scope": s}, "", "INVALID")
	}
	x.dana().Refused("prm.access.scope", m{"person": x.dev, "name": "Kim", "access": a.ID, "scope": shop, "except": []m{{"kind": "database", "id": "gone"}}}, "", "INVALID")
	// An exception wins over the project that contains it.
	x.dana().Do("prm.access.scope", m{"person": x.dev, "name": "Kim", "access": a.ID, "scope": shop, "except": []m{{"kind": "database", "id": "db-a"}}}, "", &ch)
	who := &core.Person{ID: "v", State: "active", Grants: []core.Grant{{Role: "Developer", Scope: ch.Access.Scope, Except: ch.Access.Except}}}
	if d := x.Decide(who, "databases.query", core.Object{Kind: "database", ID: "db-a"}); d.Allowed || d.Rule != core.RuleExcept {
		t.Errorf("%+v", d)
	}
	// Developers cannot limit anybody. T07
	x.kim().Refused("prm.access.scope", m{"person": x.owner, "name": "Dana", "access": "x", "scope": shop}, "", "NO-PERMISSION")
}

// A Guest sees one project (chapter 7.1), always with an end (PRM-06).
func TestPRM05_Guest(t *testing.T) {
	x := newKit(t)
	x.dana().Confirmed().Refused("prm.access.give", m{"person": x.dev, "name": "Kim", "role": "Guest", "scope": everything}, "Kim", "PRM-GUEST-SCOPE")
	var a Access
	x.dana().Confirmed().Do("prm.access.give", m{"person": x.dev, "name": "Kim", "role": "Guest", "scope": shop}, "Kim", &a)
	if left := time.Until(core.ParseTime(a.Until)); left < 6*24*time.Hour || left > 7*24*time.Hour+time.Minute {
		t.Error(a.Until)
	}
	x.dana().Refused("prm.access.until", m{"person": x.dev, "name": "Kim", "access": a.ID}, "", "INVALID")
	if _, err := x.Records.Exec(t.Context(), `INSERT INTO iam_right (id,person,role,scope,since,until,giver) VALUES ('g',?,'Guest','everything','x','2030-01-01T00:00:00.000Z','x')`, x.dev); err == nil {
		t.Error("the database lets a Guest see everything")
	}
}

// What the update to scopes does with the rights of before: nobody sees more
// than they saw, and what cannot be known is shown to the Administrators.
func TestPRM05_Upgrade(t *testing.T) {
	x := newKit(t)
	two, none, guest, lost := x.add("Two", false, role("Developer", everything)), x.add("None", false, role("Viewer", everything)), "", ""
	// Guests of before stand on the whole server, which the database refuses now.
	if _, err := x.Records.Exec(t.Context(), `DROP TRIGGER iam_right_guest`); err != nil {
		t.Fatal(err)
	}
	soon := time.Now().Add(72 * time.Hour)
	guest, lost = x.add("Guest", false, core.Grant{Role: "Guest", Scope: everything, Until: soon}), x.add("Lost", false, core.Grant{Role: "Guest", Scope: everything, Until: soon})
	x.world.mine = map[string][]string{two: {"a"}, guest: {"b"}, x.owner: {"a"}}
	if _, err := x.Records.Exec(t.Context(), `DELETE FROM prm_done`); err != nil {
		t.Fatal(err)
	}
	for range 2 { // the second start changes nothing
		if err := x.m.upgrade(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	sees := func(id, project string) bool {
		p, err := x.m.iam.Person(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		return x.MayIn(p, "projects.read", project)
	}
	for _, c := range []struct {
		name, id string
		a, b     bool
	}{{"with a project", two, true, false}, {"without", none, true, true}, {"guest", guest, false, true}, {"guest without", lost, false, false}, {"owner", x.owner, true, true}} {
		if sees(c.id, "a") != c.a || sees(c.id, "b") != c.b {
			t.Error(c.name, sees(c.id, "a"), sees(c.id, "b"))
		}
	}
	p, _ := x.m.iam.Person(t.Context(), two)
	if !x.Everywhere(p, "metrics.read") || !x.Everywhere(p, "projects.create") || !slices.Equal(p.Roles, []string{"Developer"}) {
		t.Error("something beside the projects is gone", p.Grants)
	}
	if n := x.text(`SELECT count(*) FROM iam_right WHERE person = ? AND ended_at = '' AND reason = '' AND giver = 'test'`, two); n != "3" {
		t.Error("the giver of before is not kept", n)
	}
	// The audit log names each of them.
	l, err := x.Audit.Query(t.Context(), `WHERE action = 'prm.upgrade'`)
	if err != nil {
		t.Fatal(err)
	}
	said := map[string]string{}
	for _, e := range l {
		said[e.Object.Name] += string(e.Detail)
	}
	if !strings.Contains(said["Two"], `"shop"`) || strings.Contains(said["Two"], "review") || !strings.Contains(said["None"], "no-projects") || !strings.Contains(said["Lost"], `"guest"`) || said["Dana"] != "" || strings.Count(said["Two"], "before") != 1 {
		t.Error(said)
	}
	// The Administrators see what they have to look at, and only they.
	review := func() map[string]string {
		var people []Person
		x.dana().Do("prm.people.list", m{}, "", &people)
		out := map[string]string{}
		for _, p := range people {
			for _, a := range p.Access {
				if a.Review != "" {
					out[p.Name] = a.Review
				}
			}
		}
		return out
	}
	if r := review(); r["None"] != "no-projects" || r["Lost"] != "guest" || r["Two"] != "" || r["Guest"] != "" {
		t.Error(r)
	}
	id := x.text(`SELECT id FROM iam_right WHERE person = ? AND ended_at = ''`, none)
	var page PersonOut
	x.in(none, "None").Do("prm.person.get", m{}, "", &page)
	if page.Person.Access[0].Review != "" {
		t.Error("the person sees the sign for Administrators")
	}
	x.in(none, "None").Refused("prm.access.keep", m{"person": none, "name": "None", "access": id}, "", "NO-PERMISSION")
	x.dana().Do("prm.access.keep", m{"person": none, "name": "None", "access": id}, "", nil)
	if r := review(); r["None"] != "" || r["Lost"] == "" {
		t.Error(r)
	}
}

func TestPRM06_T01_T10_Expiry(t *testing.T) {
	x := newKit(t)
	x.accountHelper()
	if _, err := x.m.iam.LinkAccount(t.Context(), x.dev, "kim", nil); err != nil {
		t.Fatal(err)
	}
	id := x.text(`SELECT id FROM iam_right WHERE person = ?`, x.dev)
	// T02
	f := x.dana().Refused("prm.access.until", m{"person": x.dev, "name": "Kim", "access": id, "until": "2020-01-01T00:00:00Z"}, "", "PRM-06-E1")
	if f.Data["suggested"] == nil {
		t.Error(f.Data)
	}
	// T05: the moment is exact, whatever the time zone.
	end := time.Now().Add(72 * time.Hour).In(time.FixedZone("x", 7200)).Truncate(time.Second)
	var ch Changed[untilBefore]
	x.dana().Do("prm.access.until", m{"person": x.dev, "name": "Kim", "access": id, "until": end.Format(time.RFC3339)}, "", &ch)
	if !core.ParseTime(ch.Access.Until).Equal(end) || ch.Before.Until != "" {
		t.Errorf("%+v", ch)
	}
	// Both sides are reminded one day before, once.
	x.forward(49 * time.Hour)
	x.m.sweep(t.Context())
	x.m.sweep(t.Context())
	if a, b := x.notes(x.dev), x.notes(x.owner); strings.Count(a, "Your access ends within a day") != 1 || strings.Count(b, "The access of Kim ends within a day") != 1 {
		t.Error(a, "\n", b)
	}
	x.forward(24 * time.Hour)
	x.m.sweep(t.Context())
	if s := x.text(`SELECT ended_why FROM iam_right WHERE id = ?`, id); s != "expired" {
		t.Error(s)
	}
	// Nothing is left, so the identity is suspended and its account locked.
	if s := x.text(`SELECT state FROM iam_identity WHERE id = ?`, x.dev); s != "suspended" {
		t.Error(s)
	}
	if s := x.text(`SELECT until FROM prm_lock WHERE account = 'kim'`); s != "30000" {
		t.Error(s)
	}
	if d := x.record("prm.access.expire", "done"); !strings.Contains(d, "Developer") {
		t.Error(d)
	}
	if d := x.record("prm.person.suspend", "done"); !strings.Contains(d, "no right is left") {
		t.Error(d)
	}
	// T09: access can be given again after the end.
	x.dana().Confirmed().Refused("prm.person.back", m{"person": x.dev, "name": "Kim"}, "Kim", "PRM-NO-ACCESS-LEFT")
	x.dana().Confirmed().Do("prm.access.give", m{"person": x.dev, "name": "Kim", "role": "Viewer", "scope": shop}, "Kim", nil)
	x.dana().Confirmed().Do("prm.person.back", m{"person": x.dev, "name": "Kim"}, "Kim", nil)
	if x.text(`SELECT count(*) FROM prm_lock`) != "0" || x.text(`SELECT state FROM iam_identity WHERE id = ?`, x.dev) != "active" {
		t.Error("the person did not return")
	}
}

// T04: a right that ended while the server was off is refused before anything
// has been swept.
func TestPRM06_T04_NoGapAfterAStart(t *testing.T) {
	x := newKit(t)
	id := x.add("Sam", false, core.Grant{Role: "Administrator", Scope: everything, Until: time.Now().Add(-time.Second)})
	if x.text(`SELECT ended_at FROM iam_right WHERE person = ?`, id) != "" {
		t.Skip("swept already")
	}
	x.in(id, "Sam").Refused("prm.people.list", m{}, "", "NO-PERMISSION")
}

// A right never lasts longer than the one of its giver.
func TestPRM06_NotLongerThanTheGiver(t *testing.T) {
	x := newKit(t)
	end := time.Now().Add(5 * time.Hour).UTC().Truncate(time.Millisecond)
	ada := x.add("Ada", true, core.Grant{Role: "Administrator", Scope: everything, Until: end})
	var a Access
	x.in(ada, "Ada").Confirmed().Do("prm.access.give", m{"person": x.dev, "name": "Kim", "role": "Viewer", "scope": shop}, "Kim", &a)
	if !core.ParseTime(a.Until).Equal(end) {
		t.Error(a.Until, end)
	}
}

func TestPRM07_T01_T09_Request(t *testing.T) {
	x := newKit(t)
	sam := x.add("Sam", false, role("Viewer", shop))
	s := func() coretest.Caller { return x.in(sam, "Sam") }
	ask := m{"permission": "databases.write", "object": m{"kind": "database", "id": "db-a"}, "hours": 24, "reason": "An order has the wrong address.", "back": "#/databases"}
	var r Request
	s().Do("prm.request.make", ask, "", &r)
	if r.State != "open" || r.Object.Name != "orders" || r.Object.ProjectName != "shop" || !r.Mine || r.MayAnswer {
		t.Fatalf("%+v", r)
	}
	// T03
	if f := s().Refused("prm.request.make", ask, "", "PRM-07-E2"); f.Data["request"] != r.ID {
		t.Error(f.Data)
	}
	if n := x.notes(x.owner); !strings.Contains(n, "Sam asks for access") {
		t.Error(n)
	}
	var l Requests
	x.dana().Do("prm.requests.list", m{}, "", &l)
	if len(l.Requests) != 1 || !l.Requests[0].MayAnswer || l.Requests[0].Strong {
		t.Fatalf("%+v", l)
	}
	if c := l.Requests[0].Covers; c == nil || c.Kind != "database" || c.ID != "db-a" {
		t.Errorf("a yes covers %+v", c)
	}
	// More than was asked for needs the confirmation.
	x.dana().Refused("prm.request.answer", m{"id": r.ID, "decision": "grant", "hours": 48}, "", "PRM-NEEDS-CONFIRMATION")
	x.dana().Refused("prm.request.answer", m{"id": r.ID, "decision": "grant", "scope": shop}, "", "PRM-NEEDS-CONFIRMATION")
	x.dana().Refused("prm.request.answer", m{"id": r.ID, "decision": "grant", "hours": 0}, "", "PRM-NEEDS-CONFIRMATION")
	// Others can neither see nor answer it.
	x.kim().Refused("prm.request.answer", m{"id": r.ID, "decision": "grant"}, "", "NO-PERMISSION")
	x.kim().Refused("prm.request.withdraw", m{"id": r.ID}, "", "NOT-FOUND")
	x.dana().Do("prm.request.answer", m{"id": r.ID, "decision": "grant", "hours": 2, "note": "only today"}, "", &r)
	p, _ := x.m.iam.Person(t.Context(), sam)
	if !x.May(p, "databases.write", "db-a") || x.May(p, "databases.write", "db-b") || x.May(p, "databases.structure", "db-a") {
		t.Error(p.Grants)
	}
	if left := time.Until(core.ParseTime(r.Until)); left > 2*time.Hour || left < time.Hour {
		t.Error(r.Until)
	}
	if n := x.notes(sam); !strings.Contains(n, "Dana approved your request") {
		t.Error(n)
	}
	// T09
	if d := x.record("prm.request.answer", "done"); !strings.Contains(d, "An order has the wrong address") || !strings.Contains(d, "only today") || !strings.Contains(d, "granted") {
		t.Error(d)
	}
	x.dana().Refused("prm.request.answer", m{"id": r.ID, "decision": "decline"}, "", "PRM-REQUEST-OVER")
}

func (x *kit) May(p *core.Person, permission, database string) bool {
	return x.Decide(p, permission, core.Object{Kind: "database", ID: database}).Allowed
}

func TestPRM07_T04_T07_Limits(t *testing.T) {
	x := newKit(t)
	ada := x.add("Ada", true, role("Administrator", everything))
	a := func() coretest.Caller { return x.in(ada, "Ada") }
	why := "I need this for the update."
	// T04: nobody answers themselves, also not as an Administrator.
	var r Request
	a().Do("prm.request.make", m{"permission": "packages.upgrade", "hours": 1, "reason": why}, "", &r)
	a().Refused("prm.request.answer", m{"id": r.ID, "decision": "grant"}, "", "PRM-SELF")
	a().Confirmed().Refused("prm.request.grant", m{"id": r.ID, "name": "Ada"}, "Ada", "PRM-SELF")
	// Only administrators hold it, so a small click is not enough.
	x.dana().Refused("prm.request.answer", m{"id": r.ID, "decision": "grant"}, "", "PRM-NEEDS-CONFIRMATION")
	x.dana().Confirmed().Do("prm.request.grant", m{"id": r.ID, "name": "Ada"}, "Ada", nil)
	// T06
	for _, in := range []m{{"permission": "nothing", "hours": 1, "reason": why}, {"permission": "server.ownership", "hours": 1, "reason": why}, {"permission": "files.read", "hours": 721, "reason": why},
		{"permission": "files.read", "hours": 1, "reason": "short"}, {"permission": "files.read", "hours": 1, "reason": strings.Repeat("a", 501)}, {"permission": "files.read", "hours": 1, "reason": why, "back": "https://example.com"}} {
		x.kim().Refused("prm.request.make", in, "", "INVALID")
	}
	x.kim().Refused("prm.request.make", m{"permission": "files.read", "hours": 1, "reason": why}, "", "PRM-HAVE-ALREADY")
	// What one cannot see cannot be asked about, and it does not show.
	sam := x.add("Sam", false, role("Viewer", shop))
	for _, id := range []string{"db-b", "none"} {
		x.in(sam, "Sam").Refused("prm.request.make", m{"permission": "databases.query", "object": m{"kind": "database", "id": id}, "hours": 1, "reason": why}, "", "NOT-FOUND")
	}
	// T07
	for _, p := range contents("Administrator", "")[:10] {
		x.in(sam, "Sam").Do("prm.request.make", m{"permission": p.Name, "hours": 1, "reason": why}, "", nil)
	}
	x.in(sam, "Sam").Refused("prm.request.make", m{"permission": "terminal.use", "hours": 1, "reason": why}, "", "PRM-REQUESTS-FULL")
}

func TestPRM07_T02_T05_T08_Closing(t *testing.T) {
	x := newKit(t)
	sam := x.add("Sam", false, role("Viewer", blog), role("Viewer", shop))
	s := func() coretest.Caller { return x.in(sam, "Sam") }
	make := func(p string) (r Request) {
		s().Do("prm.request.make", m{"permission": p, "object": m{"kind": "project", "id": "b"}, "hours": 1, "reason": "to change something"}, "", &r)
		return r
	}
	// T08
	r := make("projects.edit")
	s().Do("prm.request.withdraw", m{"id": r.ID}, "", &r)
	if r.State != "withdrawn" {
		t.Error(r.State)
	}
	r = make("projects.edit")
	s().Do("prm.request.remind", m{"id": r.ID}, "", nil)
	s().Refused("prm.request.remind", m{"id": r.ID}, "", "PRM-REMINDED")
	// T05: the project is deleted.
	x.world.drop("b")
	x.m.sweep(t.Context())
	if x.text(`SELECT state FROM prm_request WHERE id = ?`, r.ID) != "expired" || !strings.Contains(x.notes(sam), "does not exist any more") {
		t.Error(x.notes(sam))
	}
	// T02: nobody can approve. The request waits.
	var l Requests
	x.dana().Do("prm.requests.list", m{}, "", &l)
	if l.Approvers != 0 {
		t.Error(l.Approvers)
	}
}

func TestPRM08_T01_T10_Raise(t *testing.T) {
	x := newKit(t)
	// Somebody who may raise their rights and holds little otherwise.
	sam := x.add("Sam", true, role("Viewer", shop), core.Grant{Permission: "access.elevate", Scope: everything})
	s := x.in(sam, "Sam")
	s.Refused("prm.people.list", m{}, "", "NO-PERMISSION")
	start := func(minutes int, reason, code string) {
		t.Helper()
		x.in(sam, "Sam").Confirmed().Refused("prm.raise.start", m{"minutes": minutes, "reason": reason}, "administrator rights", code)
	}
	x.in(sam, "Sam").Refused("prm.raise.start", m{"minutes": 10, "reason": "to look"}, "administrator rights", "IDENTITY")
	start(4, "", "INVALID") // T06
	start(61, "", "INVALID")
	start(10, strings.Repeat("a", 501), "INVALID")
	x.kim().Confirmed().Refused("prm.raise.start", m{"minutes": 10, "reason": ""}, "administrator rights", "NO-PERMISSION") // T07
	weak := x.add("Weak", false, core.Grant{Permission: "access.elevate", Scope: everything})
	x.in(weak, "Weak").Confirmed().Refused("prm.raise.start", m{"minutes": 10, "reason": ""}, "administrator rights", "PRM-RAISE-WEAK")
	var r Raised
	x.in(sam, "Sam").Confirmed().Do("prm.raise.start", m{"minutes": 10, "reason": "a full disk"}, "administrator rights", &r)
	s.Do("prm.people.list", m{}, "", nil)
	// T04: another browser of the same person has nothing of it.
	other, err := x.m.iam.PersonIn(t.Context(), sam, "session-of-another-browser")
	if err != nil || x.Everywhere(other, "people.manage") {
		t.Error("another browser is raised as well", err)
	}
	// Raised rights are not passed on: only what Sam holds without them.
	x.in(sam, "Sam").Confirmed().Refused("prm.access.give", m{"person": x.dev, "name": "Kim", "role": "Developer", "scope": shop}, "Kim", "PRM-03-E2")
	// T10: every action stands under the reason.
	if d := x.record("prm.access.give", "failed"); !strings.Contains(d, r.ID) || !strings.Contains(d, "a full disk") {
		t.Error(d)
	}
	if n := x.notes(x.owner); !strings.Contains(n, "Sam works with raised rights") {
		t.Error(n)
	}
	// T09
	s.Do("prm.raise.end", m{}, "", nil)
	s.Refused("prm.people.list", m{}, "", "NO-PERMISSION")
	s.Do("prm.raise.end", m{}, "", nil) // twice is once
}

// T08 and T03: raised rights end to the second, also in an open stream, and
// what has begun is finished.
func TestPRM08_T08_EndsToTheSecond(t *testing.T) {
	x := newKit(t)
	sam := x.add("Sam", true, role("Viewer", shop))
	end := time.Now().Add(700 * time.Millisecond)
	err := x.Tx(t.Context(), func(tx *sql.Tx) error {
		_, err := x.m.iam.Give(tx, sam, iam.Right{Grant: core.Grant{Role: "Administrator", Scope: everything, Until: end, Session: "session-" + sam, By: "Sam"}})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	s := x.in(sam, "Sam")
	s.Do("prm.people.list", m{}, "", nil)
	time.Sleep(time.Until(end) + 5*time.Millisecond)
	s.Refused("prm.people.list", m{}, "", "NO-PERMISSION")
	x.m.sweep(context.Background())
	if d := x.record("prm.raise.expire", "done"); d == "" {
		t.Error("the end is not recorded")
	}
	if x.text(`SELECT state FROM iam_identity WHERE id = ?`, sam) != "active" {
		t.Error("the end of raised rights suspends")
	}
}

func TestPRM09_T01_T11_SuspendAndRemove(t *testing.T) {
	x := newKit(t)
	did := x.accountHelper()
	if _, err := x.m.iam.LinkAccount(t.Context(), x.dev, "kim", nil); err != nil {
		t.Fatal(err)
	}
	x.world.owner["a"], x.world.owner["b"] = x.dev, x.dev
	var look LeaveLook
	x.dana().Do("prm.leave.look", m{"person": x.dev}, "", &look)
	if len(look.Projects) != 2 || look.Access != 1 || len(look.Secrets) != 2 || look.Account != "kim" {
		t.Errorf("%+v", look)
	}
	kim := x.kim()
	var out Left
	x.dana().Confirmed().Do("prm.person.suspend", m{"person": x.dev, "name": "Kim", "reason": "holiday"}, "Kim", &out)
	if !out.Locked || !slices.Equal(did(), []string{"lock kim"}) {
		t.Errorf("%+v %v", out, did())
	}
	if _, err := kim.Try("projects.list", m{}, ""); err == nil {
		t.Error("a suspended person still works")
	}
	// T06, T10: the same grants apply again.
	x.dana().Confirmed().Do("prm.person.back", m{"person": x.dev, "name": "Kim"}, "Kim", nil)
	if did()[1] != "unlock kim 30000" {
		t.Error(did())
	}
	// T02: work is not lost without a word.
	sam := x.add("Sam", false, role("Viewer", shop))
	remove := m{"person": x.dev, "name": "Kim", "programs": "leave"}
	x.dana().Confirmed().Refused("prm.person.remove", remove, "Kim", "PRM-09-E1")
	remove["to"] = sam
	var gone Gone
	if _, err := x.Records.Exec(t.Context(), `INSERT INTO prm_request (id, person, permission, object, hours, reason, action, back, at) VALUES ('open', ?, 'files.write', '{}', 1, 'before leaving', '', '', ?)`, x.dev, core.Now()); err != nil {
		t.Fatal(err)
	}
	x.dana().Confirmed().Do("prm.person.remove", remove, "Kim", &gone)
	if s := x.text(`SELECT state FROM prm_request WHERE id = 'open'`); s != "withdrawn" {
		t.Error("a request of somebody who left is", s)
	}
	if len(gone.HandedOver) != 2 || gone.Secrets != 2 || !gone.Locked || x.world.owner["a"] != sam {
		t.Errorf("%+v", gone)
	}
	p, _ := x.m.iam.Person(t.Context(), sam)
	if !x.MayIn(p, "projects.edit", "a") || !x.MayIn(p, "projects.edit", "b") {
		t.Error("the new person cannot work on what they took over", p.Grants)
	}
	if s := x.text(`SELECT state || ' ' || (SELECT count(*) FROM iam_right WHERE person = iam_identity.id AND ended_at = '') FROM iam_identity WHERE id = ?`, x.dev); s != "removed 0" {
		t.Error(s)
	}
	if d := x.record("prm.person.remove", "done"); !strings.Contains(d, "handedOver") || !strings.Contains(d, `"Sam"`) { // T11
		t.Error(d)
	}
	x.dana().Confirmed().Refused("prm.person.back", m{"person": x.dev, "name": "Kim"}, "Kim", "NOT-FOUND")
	x.in(sam, "Sam").Confirmed().Refused("prm.person.remove", m{"person": x.owner, "name": "Dana", "programs": "leave"}, "Dana", "NO-PERMISSION") // T08
	x.dana().Confirmed().Refused("prm.person.suspend", m{"person": x.owner, "name": "Dana"}, "Dana", "PRM-SELF")
	x.dana().Confirmed().Refused("prm.person.suspend", m{"person": sam, "name": "Sam", "programs": "kill"}, "Sam", "INVALID") // T07
}

func TestPRM10_T01_T07_Why(t *testing.T) {
	x := newKit(t)
	sam := x.add("Sam", false, role("Developer", shop))
	why := func(c coretest.Caller, in m) (d Decision) {
		t.Helper()
		c.Do("prm.why", in, "", &d)
		return d
	}
	b := m{"kind": "database", "id": "db-b"}
	d := why(x.dana(), m{"person": sam, "permission": "databases.query", "object": b})
	if d.Allowed || d.Rule != "outside" || d.Access == nil || d.Access.Scope.Name != "shop" || d.Place.ProjectName != "blog" || !slices.Contains(d.Givers, "Dana") {
		t.Errorf("%+v", d)
	}
	d = why(x.dana(), m{"person": sam, "permission": "databases.query", "object": m{"kind": "database", "id": "db-a"}})
	if !d.Allowed || d.Rule != "grant" || d.Access.Role != "Developer" {
		t.Errorf("%+v", d)
	}
	if d = why(x.dana(), m{"person": sam, "permission": "server.power"}); d.Rule != "no-grant" {
		t.Errorf("%+v", d)
	}
	// T04: what the asker cannot see is not named, and does not show whether it
	// exists.
	s := x.in(sam, "Sam")
	one, two := why(s, m{"permission": "databases.query", "object": b}), why(s, m{"permission": "databases.query", "object": m{"kind": "database", "id": "none"}})
	j1, _ := json.Marshal(one)
	j2, _ := json.Marshal(two)
	if string(j1) != string(j2) || strings.Contains(string(j1), "posts") || strings.Contains(string(j1), "blog") {
		t.Error(string(j1), string(j2))
	}
	// T06: others only for those who manage people.
	s.Refused("prm.why", m{"person": x.owner, "permission": "files.read"}, "", "NOT-FOUND")
	s.Refused("prm.why", m{"permission": "files.fly"}, "", "INVALID")
	// A right that has ended says so.
	id := x.text(`SELECT id FROM iam_right WHERE person = ?`, sam)
	x.dana().Confirmed().Do("prm.access.end", m{"person": sam, "name": "Sam", "access": id}, "Sam", nil)
	if d = why(x.dana(), m{"person": sam, "permission": "databases.query", "object": m{"kind": "database", "id": "db-a"}}); d.Rule != "ended" || d.Access == nil {
		t.Errorf("%+v", d)
	}
}

func TestPRM13_T01_T10_Ownership(t *testing.T) {
	x := newKit(t)
	server := x.m.iam.Server(core.Meta{}).Name
	ada, weak := x.add("Ada", true, role("Administrator", everything)), x.add("Weak", false, role("Viewer", shop))
	offer := func(id, name, how, role string) m { return m{"person": id, "name": name, "how": how, "role": role} }
	x.dana().Confirmed().Refused("prm.ownership.offer", offer(weak, "Weak", "add", ""), "Weak", "PRM-13-E2") // T03
	x.dana().Confirmed().Refused("prm.ownership.offer", offer(ada, "Ada", "steal", ""), "Ada", "INVALID")    // T06
	x.dana().Confirmed().Refused("prm.ownership.offer", offer(ada, "Ada", "replace", "Developer"), "Ada", "INVALID")
	x.in(ada, "Ada").Confirmed().Refused("prm.ownership.offer", offer(weak, "Weak", "add", ""), "Weak", "NO-PERMISSION") // T07
	var o Offer
	x.dana().Confirmed().Do("prm.ownership.offer", offer(ada, "Ada", "replace", "Viewer"), "Ada", &o)
	// Nothing has changed until the other side accepts, and only they can.
	x.dana().Confirmed().Refused("prm.ownership.accept", m{"id": o.ID, "server": server}, server, "NOT-FOUND")
	x.in(weak, "Weak").Confirmed().Refused("prm.ownership.accept", m{"id": o.ID, "server": server}, server, "NOT-FOUND")
	x.in(ada, "Ada").Confirmed().Refused("prm.ownership.accept", m{"id": o.ID, "server": "other"}, "other", "INVALID")
	x.in(ada, "Ada").Confirmed().Do("prm.ownership.accept", m{"id": o.ID, "server": server}, server, &o)
	if s := x.text(`SELECT group_concat(id) FROM iam_owner`); s != ada {
		t.Error("the Owner is", s)
	}
	if s := x.text(`SELECT group_concat(role) FROM iam_right WHERE person = ? AND ended_at = ''`, x.owner); s != "Viewer" {
		t.Error(s)
	}
	if s := x.text(`SELECT ended_why FROM iam_right WHERE person = ? AND ended_at <> ''`, x.owner); s != "handover" {
		t.Error(s)
	}
	if d := x.record("prm.ownership.accept", "done"); !strings.Contains(d, "Dana") || !strings.Contains(d, "Ada") { // T10
		t.Error(d)
	}
	// T09: the new Owner hands it back; the former one wants nothing in return.
	x.in(ada, "Ada").Confirmed().Do("prm.ownership.offer", offer(x.owner, "Dana", "replace", ""), "Dana", &o)
	x.dana().Confirmed().Do("prm.ownership.accept", m{"id": o.ID, "server": server}, server, nil)
	if x.text(`SELECT group_concat(id) FROM iam_owner`) != x.owner || x.text(`SELECT state FROM iam_identity WHERE id = ?`, ada) != "suspended" {
		t.Error("it was not handed back completely")
	}
}

func TestPRM13_T02_NoAnswer(t *testing.T) {
	x := newKit(t)
	ada := x.add("Ada", true, role("Administrator", everything))
	var o Offer
	x.dana().Confirmed().Do("prm.ownership.offer", m{"person": ada, "name": "Ada", "how": "add"}, "Ada", &o)
	x.forward(73 * time.Hour)
	server := x.m.iam.Server(core.Meta{}).Name
	x.in(ada, "Ada").Confirmed().Refused("prm.ownership.accept", m{"id": o.ID, "server": server}, server, "PRM-13-E1")
	x.m.sweep(t.Context())
	if x.text(`SELECT state FROM prm_offer`) != "expired" || !strings.Contains(x.notes(x.owner), "not accepted") {
		t.Error(x.notes(x.owner))
	}
}
