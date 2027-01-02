package iam

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
	"github.com/nova-desktop/nova/internal/rpc"
)

const faraway = "203.0.113.7"

type projectIn struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (p projectIn) Object() core.Object {
	return core.Object{Kind: "project", ID: p.ID, Name: p.Name}
}

// tokenKit has two projects and actions on them, and an Owner with a passkey.
func tokenKit(t *testing.T) (x *kit, b *iamtest.Browser, d *iamtest.Device) {
	t.Helper()
	x = newKitWith(t, t.TempDir(), func(k *core.Kernel) {
		k.Locate("project", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
			if o.ID != "shop" && o.ID != "blog" {
				return nil, false
			}
			return []core.Object{{Kind: "project", ID: o.ID, Name: strings.ToUpper(o.ID), Project: o.ID}}, true
		})
		ok := func(*core.Ctx, projectIn) (string, error) { return "done", nil }
		reach := map[string]core.Reach{"jobs.list": {Mode: core.ReachOwn}, "jobs.get": {Mode: core.ReachOwn}, "me.get": {Mode: core.ReachOwn}}
		for n, a := range map[string]core.Action{
			"tst.look":   {Feature: "PRJ-08", Permission: "projects.read", Risk: core.View},
			"tst.run":    {Feature: "PRJ-08", Permission: "projects.run", Risk: core.Change},
			"tst.delete": {Feature: "PRJ-12", Permission: "projects.delete", Risk: core.Critical},
			"tst.shell":  {Feature: "TRM-01", Permission: "terminal.use", Risk: core.Change},
		} {
			a.Name = n
			core.Handle(k, a, ok)
			reach[n] = core.Reach{Mode: core.ReachAt, At: []string{"project:id"}}
		}
		core.Stream(k, core.Action{Name: "tst.follow", Feature: "PRJ-08", Permission: "projects.read", Risk: core.View}, func(c *core.Ctx, _ projectIn, s *rpc.Stream) error {
			_ = s.Send("open")
			<-c.Done()
			return c.Err()
		})
		reach["tst.follow"] = core.Reach{Mode: core.ReachAt, At: []string{"project:id"}}
		for _, a := range k.Actions() {
			if _, ok := reach[a.Name]; !ok {
				reach[a.Name] = core.Reach{Mode: core.ReachOwn}
			}
		}
		k.Reaches(reach)
	})
	x.person("dana", "Owner")
	b = iamtest.Tunnel(x.Kernel)
	x.password(b, "dana")
	d = x.key(b, func(a string) { x.confirmPassword(b, a) })
	return x, b, d
}

func on(permission, project string) TokenRight {
	if project == "" {
		return TokenRight{permission, core.Scope{Kind: core.ScopeEverything}}
	}
	return TokenRight{permission, core.Scope{Kind: core.ScopeProject, ID: project}}
}

func (x *kit) token(b *iamtest.Browser, d *iamtest.Device, in TokenIn) TokenMade {
	x.t.Helper()
	if in.Days == 0 {
		in.Days = 90
	}
	x.confirmKey(b, d, "iam.tokens.create")
	var out TokenMade
	b.Do(x.t, "iam.tokens.create", in, &out, in.Name)
	return out
}

func TestIAM12_T01_OneJob(t *testing.T) {
	x, b, d := tokenKit(t)
	in := TokenIn{Name: "Build", Rights: []TokenRight{on("projects.run", "shop")}, Days: 90}
	// Critical: the name has to be typed and the person has to be there.
	b.Refused(t, "CONFIRM", "iam.tokens.create", in)
	b.Refused(t, "IDENTITY", "iam.tokens.create", in, "Build")
	made := x.token(b, d, in)
	if !isToken(made.Secret) || !strings.HasPrefix(made.Secret, "nova_") || made.Token.Rights[0].Scope.Name != "SHOP" || !made.Token.Rights[0].Held {
		t.Fatalf("%+v", made)
	}
	p := iamtest.Program(x.Kernel, made.Secret, faraway)
	p.Do(t, "tst.run", projectIn{"shop", "SHOP"}, nil)
	// Nothing else: another project, another right, the same project to look at.
	p.Refused(t, "NOT-FOUND", "tst.run", projectIn{"blog", "BLOG"})
	p.Refused(t, "NO-PERMISSION", "tst.look", projectIn{"shop", "SHOP"})
	p.Refused(t, "NO-PERMISSION", "iam.sessions.list", nil)
	p.Refused(t, "NO-PERMISSION", "iam.tokens.create", in, "Build")
	p.Refused(t, "NOT-FOR-PROGRAMS", "tst.shell", projectIn{"shop", "SHOP"})
	var me MeOut
	p.Do(t, "me.get", nil, &me)
	if me.Program == nil || me.Program.Name != "Build" || !slices.Equal(me.Permissions, []string{"projects.run"}) {
		t.Errorf("%+v", me)
	}
	// It ends by itself.
	x.pass(90*24*time.Hour + time.Second)
	p.Refused(t, "TOKEN", "tst.run", projectIn{"shop", "SHOP"})
}

// The secret is shown once, and the records know only a slow hash.
func TestIAM12_OnlyAHash(t *testing.T) {
	x, b, d := tokenKit(t)
	made := x.token(b, d, TokenIn{Name: "Build", Rights: []TokenRight{on("projects.run", "shop")}})
	secret := made.Secret[len(made.Secret)-tokenSecret:]
	x.PlantValue("access token", secret)
	p := iamtest.Program(x.Kernel, made.Secret, faraway)
	p.Do(t, "tst.run", projectIn{"shop", "SHOP"}, nil)
	if h := x.one(`SELECT hash FROM iam_token`); !strings.HasPrefix(h, "$argon2id$") {
		t.Error(h)
	}
	raw, _ := b.Try("iam.tokens.list", TokensIn{})
	if strings.Contains(string(raw), secret) || strings.Contains(string(raw), "argon") {
		t.Error("the list shows the secret")
	}
	x.NoLeaks()
}

func TestIAM12_T02_MoreThanThePerson(t *testing.T) {
	x, _, _ := tokenKit(t)
	id := x.person("lee", "Viewer")
	if err := x.exec(`UPDATE iam_right SET ended_at = ?, ended_why = 'replaced' WHERE person = ?`, core.Now(), id); err != nil {
		t.Fatal(err)
	}
	if err := x.exec(`INSERT INTO iam_right (id,person,role,scope,target,since,giver) VALUES ('r1',?,'Developer','project','shop',?,'test')`, id, core.Now()); err != nil {
		t.Fatal(err)
	}
	b := iamtest.Tunnel(x.Kernel)
	x.password(b, "lee")
	d := x.key(b, func(a string) { x.confirmPassword(b, a) })
	in := TokenIn{Name: "Wide", Days: 90, Rights: []TokenRight{on("projects.run", "shop"), on("projects.run", ""), on("projects.delete", "")}}
	x.confirmKey(b, d, "iam.tokens.create")
	f := b.Refused(t, "IAM-12-E1", "iam.tokens.create", in, "Wide")
	if f.Message != "You cannot give a token more rights than you have." || fmt.Sprint(f.Data["tooWide"]) != "[1 2]" {
		t.Errorf("%+v", f)
	}
	var c TokenCheck
	b.Do(t, "iam.tokens.check", in, &c)
	if !slices.Equal(c.TooWide, []int{1, 2}) || !strings.Contains(c.Danger, "start and stop projects") || !strings.Contains(c.Danger, "“SHOP”") {
		t.Errorf("%+v", c)
	}
	// What the person cannot see does not exist for their token either.
	b.Refused(t, "INVALID", "iam.tokens.check", TokenIn{Rights: []TokenRight{on("projects.run", "blog")}})
}

func TestIAM12_T03_NameTaken(t *testing.T) {
	x, b, d := tokenKit(t)
	in := TokenIn{Name: "Build", Rights: []TokenRight{on("projects.run", "shop")}, Days: 1}
	x.token(b, d, in)
	x.confirmKey(b, d, "iam.tokens.create")
	f := b.Refused(t, "IAM-12-E2", "iam.tokens.create", in, "Build")
	if f.Message != "You already have a token with this name." || f.Data["suggested"] != "Build 2" {
		t.Errorf("%+v", f)
	}
}

func TestIAM12_T04_ReplaceWithTheSameRights(t *testing.T) {
	x, b, d := tokenKit(t)
	old := x.token(b, d, TokenIn{Name: "Build", Rights: []TokenRight{on("projects.run", "shop")}, Networks: []string{"203.0.113.0/24"}, Days: 30})
	x.confirmKey(b, d, "iam.tokens.replace")
	var made TokenMade
	b.Do(t, "iam.tokens.replace", TokenNamed{old.Token.ID, "Build"}, &made, "Build")
	if made.Token.Name != "Build" || made.Token.Days != 30 || len(made.Token.Networks) != 1 || made.Secret == old.Secret {
		t.Errorf("%+v", made.Token)
	}
	iamtest.Program(x.Kernel, old.Secret, faraway).Refused(t, "TOKEN", "tst.run", projectIn{"shop", "SHOP"})
	iamtest.Program(x.Kernel, made.Secret, faraway).Do(t, "tst.run", projectIn{"shop", "SHOP"}, nil)
}

// A token that is replaced after a leak takes the tokens with it that it made.
func TestIAM12_ReplaceEndsWhatItMade(t *testing.T) {
	x, b, d := tokenKit(t)
	old := x.token(b, d, TokenIn{Name: "Build", Rights: []TokenRight{on("projects.run", "shop"), on("tokens.manage", "")}})
	child := x.token(b, d, TokenIn{Name: "Child", Rights: []TokenRight{on("projects.run", "shop")}})
	grand := x.token(b, d, TokenIn{Name: "Grandchild", Rights: []TokenRight{on("projects.run", "shop")}})
	// A token never changes its maker, so the records are made this way here.
	for _, q := range []string{`DROP TRIGGER iam_token_fixed`, `UPDATE iam_token SET parent = '` + old.Token.ID + `' WHERE id = '` + child.Token.ID + `'`, `UPDATE iam_token SET parent = '` + child.Token.ID + `' WHERE id = '` + grand.Token.ID + `'`} {
		if err := x.exec(q); err != nil {
			t.Fatal(err)
		}
	}
	p := iamtest.Program(x.Kernel, grand.Secret, faraway)
	p.Do(t, "tst.run", projectIn{"shop", "SHOP"}, nil)
	x.confirmKey(b, d, "iam.tokens.replace")
	var made TokenMade
	b.Do(t, "iam.tokens.replace", TokenNamed{old.Token.ID, "Build"}, &made, "Build")
	for _, s := range []string{old.Secret, child.Secret, grand.Secret} {
		iamtest.Program(x.Kernel, s, faraway).Refused(t, "TOKEN", "tst.run", projectIn{"shop", "SHOP"})
	}
	iamtest.Program(x.Kernel, made.Secret, faraway).Do(t, "tst.run", projectIn{"shop", "SHOP"}, nil)
}

func TestIAM12_T05_ShrinksWithThePerson(t *testing.T) {
	x, _, _ := tokenKit(t)
	id := x.person("lee", "Developer")
	b := iamtest.Tunnel(x.Kernel)
	x.password(b, "lee")
	d := x.key(b, func(a string) { x.confirmPassword(b, a) })
	made := x.token(b, d, TokenIn{Name: "Build", Rights: []TokenRight{on("projects.run", "shop"), on("projects.read", "shop")}})
	p := iamtest.Program(x.Kernel, made.Secret, faraway)
	p.Do(t, "tst.run", projectIn{"shop", "SHOP"}, nil)
	if err := x.exec(`UPDATE iam_right SET ended_at = ?, ended_why = 'removed' WHERE person = ?`, core.Now(), id); err != nil {
		t.Fatal(err)
	}
	if err := x.exec(`INSERT INTO iam_right (id,person,role,scope,since,giver) VALUES ('r1',?,'Viewer','everything',?,'test')`, id, core.Now()); err != nil {
		t.Fatal(err)
	}
	p.Refused(t, "NO-PERMISSION", "tst.run", projectIn{"shop", "SHOP"})
	p.Do(t, "tst.look", projectIn{"shop", "SHOP"}, nil)
	var l []TokenOut
	b.Do(t, "iam.tokens.list", TokensIn{}, &l)
	for _, r := range l[0].Rights {
		if r.Held != (r.Permission == "projects.read") {
			t.Errorf("%+v", r)
		}
	}
	// A suspended person has no tokens.
	if _, err := x.m.Suspend(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	p.Refused(t, "TOKEN", "tst.look", projectIn{"shop", "SHOP"})
}

func TestIAM12_T06_Unused(t *testing.T) {
	x, b, d := tokenKit(t)
	made := x.token(b, d, TokenIn{Name: "Build", Rights: []TokenRight{on("projects.run", "shop")}})
	unused := func() bool {
		var l []TokenOut
		b.Do(t, "iam.tokens.list", TokensIn{}, &l)
		return l[0].Unused
	}
	if unused() {
		t.Error("a new token is not unused")
	}
	if err := x.exec(`UPDATE iam_token SET used_at = ?`, core.FormatTime(time.Now().Add(-61*24*time.Hour))); err != nil {
		t.Fatal(err)
	}
	if !unused() {
		t.Error("after 61 days it is")
	}
	b.Do(t, "iam.tokens.revoke", TokenRevoke{ID: made.Token.ID, Name: "Build"}, nil, "Build")
}

func TestIAM12_T07_UnfittingValues(t *testing.T) {
	x, b, d := tokenKit(t)
	good := TokenIn{Name: "Build", Rights: []TokenRight{on("projects.run", "shop")}, Days: 90}
	for what, change := range map[string]func(*TokenIn){
		"no name":          func(i *TokenIn) { i.Name = " " },
		"a long name":      func(i *TokenIn) { i.Name = strings.Repeat("a", 61) },
		"a turned name":    func(i *TokenIn) { i.Name = "a\u202eb" },
		"no rights":        func(i *TokenIn) { i.Rights = nil },
		"an unknown right": func(i *TokenIn) { i.Rights = []TokenRight{on("projects.fly", "")} },
		"ownership":        func(i *TokenIn) { i.Rights = []TokenRight{on("server.ownership", "")} },
		"a shell":          func(i *TokenIn) { i.Rights = []TokenRight{on("terminal.use", "")} },
		"raising":          func(i *TokenIn) { i.Rights = []TokenRight{on("access.elevate", "")} },
		"no such project":  func(i *TokenIn) { i.Rights = []TokenRight{on("projects.run", "gone")} },
		"any project":      func(i *TokenIn) { i.Rights = []TokenRight{on("projects.run", "*")} },
		"no kind":          func(i *TokenIn) { i.Rights = []TokenRight{{"projects.run", core.Scope{}}} },
		"all with a name":  func(i *TokenIn) { i.Rights = []TokenRight{{"projects.run", core.Scope{Kind: "everything", ID: "x"}}} },
		"no days":          func(i *TokenIn) { i.Days = 0 },
		"too many days":    func(i *TokenIn) { i.Days = 366 },
		"no network":       func(i *TokenIn) { i.Networks = []string{"home"} },
	} {
		in := good
		change(&in)
		x.confirmKey(b, d, "iam.tokens.create")
		if _, err := b.Try("iam.tokens.create", in, in.Object().Name); err == nil || fault.From(err).Code != "INVALID" {
			t.Errorf("%s: %v", what, err)
		}
	}
	if x.one(`SELECT count(*) FROM iam_token`) != "0" {
		t.Error("something was stored")
	}
}

func TestIAM12_T08_Operator(t *testing.T) {
	x, _, _ := tokenKit(t)
	x.person("max", "Operator")
	b := iamtest.Tunnel(x.Kernel)
	x.password(b, "max")
	b.Refused(t, "NO-PERMISSION", "iam.tokens.create", TokenIn{Name: "a", Rights: []TokenRight{on("projects.run", "shop")}, Days: 1}, "a")
	b.Do(t, "iam.tokens.list", TokensIn{}, nil)
}

func TestIAM12_T09_Fast(t *testing.T) {
	x, b, d := tokenKit(t)
	small := tokenParams
	tokenParams = params{16 << 10, 2, 1}
	t.Cleanup(func() { tokenParams = small })
	made := x.token(b, d, TokenIn{Name: "Build", Rights: []TokenRight{on("projects.run", "shop")}})
	meta := iamtest.Program(x.Kernel, made.Secret, faraway).Meta
	var took []time.Duration
	for range 101 {
		at := time.Now()
		if _, _, err := x.m.Authenticate(t.Context(), made.Secret, meta); err != nil {
			t.Fatal(err)
		}
		took = append(took, time.Since(at))
	}
	slices.Sort(took)
	if took[95] > 5*time.Millisecond {
		t.Errorf("95 of 100 took %v", took[95])
	}
	if x.one(`SELECT used_ip FROM iam_token`) != faraway || x.one(`SELECT used_at FROM iam_token`) == "" {
		t.Error("the last use is not noted")
	}
}

func TestIAM12_T10_RevokeAtOnce(t *testing.T) {
	x, b, d := tokenKit(t)
	made := x.token(b, d, TokenIn{Name: "Build", Rights: []TokenRight{on("projects.read", "shop")}})
	p := iamtest.Program(x.Kernel, made.Secret, faraway)
	// An open stream of the token ends as well.
	over := make(chan error, 1)
	w, _ := json.Marshal(projectIn{"shop", "SHOP"})
	call := x.stream(core.Wish{Token: made.Secret, Action: "tst.follow", Input: w, Meta: p.Meta})
	if _, err := call.Recv(); err != nil {
		t.Fatal(err)
	}
	go func() { _, err := call.Recv(); over <- err }()
	b.Refused(t, "CONFIRM", "iam.tokens.revoke", TokenRevoke{ID: made.Token.ID, Name: "Build"})
	b.Refused(t, "NOT-FOUND", "iam.tokens.revoke", TokenRevoke{ID: made.Token.ID, Name: "Other"}, "Other")
	b.Do(t, "iam.tokens.revoke", TokenRevoke{ID: made.Token.ID, Name: "Build"}, nil, "Build")
	select {
	case <-over:
	case <-time.After(5 * time.Second):
		t.Error("the stream goes on")
	}
	p.Refused(t, "TOKEN", "tst.look", projectIn{"shop", "SHOP"})
	if x.one(`SELECT count(*) FROM iam_token WHERE hash <> ''`) != "0" {
		t.Error("the hash is still there")
	}
	// The name is free again.
	x.token(b, d, TokenIn{Name: "Build", Rights: []TokenRight{on("projects.read", "shop")}})
}

func (x *kit) entries(action, phase string) []core.AuditEntry {
	x.t.Helper()
	l, err := x.Audit.Query(context.Background(), `WHERE action = ? AND phase = ? ORDER BY seq`, action, phase)
	if err != nil {
		x.t.Fatal(err)
	}
	return l
}

func TestIAM12_T11_T14_Record(t *testing.T) {
	x, b, d := tokenKit(t)
	made := x.token(b, d, TokenIn{Name: "Build", Rights: []TokenRight{on("projects.run", "shop")}})
	l := x.entries("iam.tokens.create", "done")
	if len(l) != 1 || l[0].PersonName != "Dana" || l[0].Object.Name != "Build" || !strings.Contains(string(l[0].Detail), "projects.run") || !strings.Contains(string(l[0].Detail), `"days":90`) {
		t.Errorf("%+v", l)
	}
	for _, ip := range []string{faraway, faraway, "198.51.100.4"} {
		iamtest.Program(x.Kernel, made.Secret, ip).Do(t, "tst.run", projectIn{"shop", "SHOP"}, nil)
	}
	if n := len(x.entries("iam.token.network", "done")); n != 2 {
		t.Errorf("%d new networks are recorded", n)
	}
	l = x.entries("tst.run", "done")
	if len(l) != 3 || l[0].PersonName != "Dana" || !strings.Contains(string(l[0].Detail), `"program":"Build"`) || l[0].Session != made.Token.ID {
		t.Errorf("%+v", l)
	}
	iamtest.Program(x.Kernel, made.Secret, faraway).Refused(t, "NOT-FOUND", "tst.run", projectIn{"blog", "BLOG"})
	if l = x.entries("tst.run", "refused"); len(l) != 1 || !strings.Contains(string(l[0].Detail), `"program":"Build"`) {
		t.Errorf("%+v", l)
	}
}

func TestIAM12_Networks(t *testing.T) {
	x, b, d := tokenKit(t)
	made := x.token(b, d, TokenIn{Name: "Build", Rights: []TokenRight{on("projects.run", "shop")}, Networks: []string{"203.0.113.0/24", "2001:db8::1"}})
	iamtest.Program(x.Kernel, made.Secret, faraway).Do(t, "tst.run", projectIn{"shop", "SHOP"}, nil)
	iamtest.Program(x.Kernel, made.Secret, "2001:db8::1").Do(t, "tst.run", projectIn{"shop", "SHOP"}, nil)
	for range 3 {
		iamtest.Program(x.Kernel, made.Secret, "198.51.100.4").Refused(t, "TOKEN-NETWORK", "tst.run", projectIn{"shop", "SHOP"})
	}
	if n := len(x.entries("iam.token.strayed", "done")); n != 1 {
		t.Error("the stolen token is recorded", n, "times")
	}
	p := iamtest.Program(x.Kernel, made.Secret, faraway)
	p.Meta.TLS = false
	p.Refused(t, "IAM-UNSAFE", "tst.run", projectIn{"shop", "SHOP"})
}

// Neither stands in for the other: a cookie is no token and a token no cookie.
func TestIAM12_HostileValues(t *testing.T) {
	x, b, d := tokenKit(t)
	made := x.token(b, d, TokenIn{Name: "Build", Rights: []TokenRight{on("projects.run", "shop"), on(core.SignedIn, "")}})
	in := projectIn{"shop", "SHOP"}
	as := func(token string) *iamtest.Browser { return iamtest.Program(x.Kernel, token, faraway) }
	as(b.Token).Refused(t, "TOKEN", "tst.run", in)
	as("").Refused(t, "TOKEN", "tst.run", in)
	as("nova_"+strings.Repeat("a", tokenID)+"_"+strings.Repeat("a", tokenSecret)).Refused(t, "TOKEN", "tst.run", in)
	c := iamtest.Tunnel(x.Kernel)
	c.Token = made.Secret
	c.Refused(t, "SIGNED-OUT", "tst.run", in)
	// Ways to sign in are out of reach, also with the right for one's own things.
	for _, a := range []string{"iam.password.set", "iam.passkey.begin", "iam.app.begin", "iam.recovery.create", "iam.confirm", "iam.password.remove"} {
		as(made.Secret).Refused(t, "NOT-FOR-PROGRAMS", a, nil)
	}
	as(made.Secret).Refused(t, "NOT-FOR-PROGRAMS", "iam.password.sign-in", PasswordIn{Login: "dana", Password: secretWord})
	// Guessing is slowed down, and the real program goes on.
	p := as(made.Secret)
	p.Do(t, "tst.run", in, nil)
	wrong := made.Secret[:len(made.Secret)-1] + "x"
	if wrong == made.Secret {
		wrong = made.Secret[:len(made.Secret)-1] + "y"
	}
	for range triesAtOnce - 1 { // the first use of the real one took one
		as(wrong).Refused(t, "TOKEN", "tst.run", in)
	}
	as(wrong).Refused(t, "TOO-MANY", "tst.run", in)
	p.Do(t, "tst.run", in, nil)
}

// A token that may make tokens gives neither more rights nor more time, and
// what it made ends with it.
func TestIAM12_TokensOfATokens(t *testing.T) {
	x, b, d := tokenKit(t)
	top := x.token(b, d, TokenIn{Name: "Top", Rights: []TokenRight{on("tokens.manage", ""), on("projects.run", "shop")}, Days: 2})
	p := iamtest.Program(x.Kernel, top.Secret, faraway)
	p.Refused(t, "IAM-12-E1", "iam.tokens.create", TokenIn{Name: "Low", Rights: []TokenRight{on("projects.run", "blog")}, Days: 1}, "Low")
	p.Refused(t, "IAM-12-E1", "iam.tokens.create", TokenIn{Name: "Low", Rights: []TokenRight{on("projects.run", "")}, Days: 1}, "Low")
	var low TokenMade
	p.Do(t, "iam.tokens.create", TokenIn{Name: "Low", Rights: []TokenRight{on("projects.run", "shop")}, Days: 300}, &low, "Low")
	if low.Token.Until > top.Token.Until || low.Token.MadeBy != "Top" {
		t.Errorf("%+v", low.Token)
	}
	q := iamtest.Program(x.Kernel, low.Secret, faraway)
	q.Do(t, "tst.run", projectIn{"shop", "SHOP"}, nil)
	b.Do(t, "iam.tokens.revoke", TokenRevoke{ID: top.Token.ID, Name: "Top"}, nil, "Top")
	q.Refused(t, "TOKEN", "tst.run", projectIn{"shop", "SHOP"})
}

// IAM-05: the check at the creation counts, but the name is still asked for.
func TestIAM05_CriticalByToken(t *testing.T) {
	x, b, d := tokenKit(t)
	made := x.token(b, d, TokenIn{Name: "Clean", Rights: []TokenRight{on("projects.delete", "shop")}})
	p := iamtest.Program(x.Kernel, made.Secret, faraway)
	p.Refused(t, "CONFIRM", "tst.delete", projectIn{"shop", "SHOP"})
	p.Do(t, "tst.delete", projectIn{"shop", "SHOP"}, nil, "SHOP")
}

func TestAPI05_MarksOfPrograms(t *testing.T) {
	x, b, d := tokenKit(t)
	made := x.token(b, d, TokenIn{Name: "Build", Rights: []TokenRight{on("projects.run", "shop"), on("projects.run", "blog")}})
	meta := iamtest.Program(x.Kernel, made.Secret, faraway).Meta
	send := func(mark, project string) error {
		in, _ := json.Marshal(projectIn{project, strings.ToUpper(project)})
		_, err := x.Kernel.Do(t.Context(), core.Wish{Token: made.Secret, Action: "tst.run", Input: in, Idem: mark, Meta: meta})
		return err
	}
	for range 3 {
		if err := send("m1", "shop"); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(x.entries("tst.run", "done")); n != 1 {
		t.Error("it was done", n, "times")
	}
	if err := send("m1", "blog"); err == nil || fault.From(err).Code != "API-05-E2" {
		t.Error(err)
	}
	// Cut off in the middle: nobody knows, so it is not done again.
	if _, err := x.Volatile.Exec(t.Context(), `UPDATE marks SET done = 0, answer = ''`); err != nil {
		t.Fatal(err)
	}
	if err := send("m1", "shop"); err == nil || fault.From(err).Code != "MARK-UNKNOWN" {
		t.Error(err)
	}
	// After a day the mark is free.
	if _, err := x.Volatile.Exec(t.Context(), `UPDATE marks SET at = ?`, core.FormatTime(time.Now().Add(-25*time.Hour))); err != nil {
		t.Fatal(err)
	}
	if err := send("m1", "shop"); err != nil {
		t.Error(err)
	}
}
