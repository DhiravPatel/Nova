package aud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// reachable is the part of the table in prm that concerns this module; prm
// cannot be used here, because its modules use this one.
func reachable(k *coretest.Kit) {
	t := map[string]core.Reach{}
	for _, a := range []string{"audit.list", "audit.get", "audit.choices", "audit.history", "audit.filters", "audit.filters.save", "audit.about"} {
		t[a] = core.Reach{Mode: core.ReachItself}
	}
	t["audit.mine"], t["audit.filters.remove"] = core.Reach{Mode: core.ReachOwn}, core.Reach{Mode: core.ReachOwn}
	k.Reaches(t)
}

// town is a server with two projects. Everything of the second has "zebra" in
// it, so that a trace of it can be found.
func town(t testing.TB) *kit {
	x := start(t, keyed(t))
	reachable(x.Kit)
	locate := func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
		p, _, _ := strings.Cut(o.ID, "-")
		if p != "shop" && p != "zebra" {
			return nil, false
		}
		o.Project = p
		return []core.Object{o}, true
	}
	x.Locate("project", locate)
	x.Locate("container", locate)
	write := func(person string, o core.Object, action string, d core.Data) {
		p := core.Person{ID: person, Name: person, Grants: []core.Grant{{Role: "Owner", Scope: core.Scope{Kind: core.ScopeEverything}}}}
		c := x.System(t.Context(), action, "CTR-04")
		c.Person, c.Target = &p, o
		c.Action.Risk = core.Disrupt
		c.Meta.IP = addr("203.0.113.77")
		if err := errors.Join(c.Record("intent", d), c.Record("done", d)); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"shop", "zebra"} {
		write("robin", core.Object{Kind: "project", ID: p, Name: p, Project: p}, "projects.edit", core.Data{"name": "zebra was here", "count": 3})
		write("kim-"+p, core.Object{Kind: "container", ID: p + "-web", Name: p + "-web"}, "containers.restart", core.Data{"containers": []string{"zebra-db"}, "reason": "slow"})
	}
	write("robin", core.Object{Kind: "server", ID: "server", Name: "zebra-server"}, "settings.server.set", nil)
	write("robin", core.Object{Kind: "container", ID: "gone-web", Name: "zebra-old"}, "containers.remove", nil)
	return x
}

func addr(s string) netip.Addr { return netip.MustParseAddr(s) }

func (x *kit) part(role, project string) coretest.Caller {
	return x.Person(core.Person{ID: role + "-" + project, Name: "Part", Grants: []core.Grant{{ID: "g", Role: role, Scope: core.Scope{Kind: core.ScopeProject, ID: project}}}})
}

func TestAUD02_T04_OnlyWithinTheRight(t *testing.T) {
	x := town(t)
	c := x.part("Administrator", "shop")
	var l ListOut
	c.Do("audit.list", ListIn{}, "", &l)
	if got := names(l); !slices.Equal(got, []string{"shop-web:done", "shop:done"}) {
		t.Error(got)
	}
	all := func(v any) string { b, _ := json.Marshal(v); return string(b) }
	for _, e := range l.Entries {
		if s := all(e); strings.Contains(s, "zebra") || strings.Contains(s, "203.") || e.Session != "" {
			t.Error(s)
		}
	}
	if d := string(l.Entries[0].Detail); !strings.Contains(d, "slow") {
		t.Error("the reason is missing", d)
	}
	// Words of hidden facts are not found, so nobody can find out by trying.
	for _, in := range []ListIn{{Text: "zebra"}, {Text: "203.0"}, {Object: "zebra-web"}, {Kind: "container", Object: "gone-web"}, {Kind: "server"}, {Person: "kim-zebra"}} {
		var l ListOut
		if c.Do("audit.list", in, "", &l); len(l.Entries) != 0 {
			t.Errorf("%+v: %v", in, names(l))
		}
	}
	c.Refused("audit.list", ListIn{Address: "203.0.113.77"}, "", "INVALID")
	id := x.list(ListIn{Object: "zebra-web"}).Entries[0].ID
	c.Refused("audit.get", map[string]string{"id": id}, "", "NOT-FOUND")
	var one struct {
		Steps []core.AuditEntry `json:"steps"`
	}
	c.Do("audit.get", map[string]string{"id": l.Entries[0].ID}, "", &one)
	if s := all(one); len(one.Steps) != 2 || strings.Contains(s, "zebra") || strings.Contains(s, "203.") {
		t.Error(s)
	}
	var ch ChoicesOut
	c.Do("audit.choices", struct{}{}, "", &ch)
	if s := all(ch.People); strings.Contains(s, "zebra") || !strings.Contains(s, "robin") {
		t.Error(s)
	}
	// Everything except one project.
	most := x.Person(core.Person{ID: "most", Name: "Most", Grants: []core.Grant{{Role: "Administrator", Scope: core.Scope{Kind: core.ScopeEverything}, Except: []core.Scope{{Kind: core.ScopeProject, ID: "zebra"}}}}})
	most.Do("audit.list", ListIn{}, "", &l)
	if got := names(l); slices.Contains(got, "zebra:done") || slices.Contains(got, "zebra-web:done") || !slices.Contains(got, "shop:done") {
		t.Error(got)
	}
	x.part("Developer", "shop").Refused("audit.list", ListIn{}, "", "NO-PERMISSION")
	for _, a := range []string{"audit.state", "audit.rules"} {
		c.Refused(a, struct{}{}, "", "NO-PERMISSION")
	}
}

func TestAUD02_Filters(t *testing.T) {
	x := town(t)
	for name, c := range map[string]struct {
		in   ListIn
		want int
	}{
		"address":          {ListIn{Address: "203.0.113.77"}, 6},
		"part of it":       {ListIn{Address: "203.0."}, 6},
		"another":          {ListIn{Address: "203.0.114.1"}, 0},
		"kind":             {ListIn{Kind: "container"}, 3},
		"kind and object":  {ListIn{Kind: "container", Object: "shop-web"}, 1},
		"words in details": {ListIn{Text: "was here"}, 2},
	} {
		if l := x.list(c.in); len(l.Entries) != c.want {
			t.Errorf("%s: %v", name, names(l))
		}
	}
	// A shortened address is found by the full one.
	if _, err := x.Audit.Shorten(t.Context(), core.FormatTime(time.Now().Add(time.Hour)), core.AddressShort); err != nil {
		t.Fatal(err)
	}
	if l := x.list(ListIn{Address: "203.0.113.200"}); len(l.Entries) != 6 || l.Entries[0].IP != "203.0.113.0/24" {
		t.Error(names(l))
	}
	for _, bad := range []string{"%", "1 OR 1=1", strings.Repeat("1", 65)} {
		x.As("Owner").Refused("audit.list", ListIn{Address: bad}, "", "INVALID")
	}
}

func TestAUD02_T02_BeforeTheKeptTime(t *testing.T) {
	x := start(t, keyed(t))
	for i := range 6 {
		x.As("Developer").Do("t.trash", thing{fmt.Sprint(i)}, "", nil)
	}
	l := x.list(ListIn{From: "2020-01-01T00:00:00Z"})
	if l.Notice != nil || l.RemovedTo != "" {
		t.Errorf("%+v", l)
	}
	x.m.now = func() time.Time { return time.Now().Add(366 * day) }
	x.m.daily(t.Context())
	l = x.list(ListIn{From: "2020-01-01T00:00:00Z"})
	if l.Notice == nil || l.Notice.Code != "AUD-02-E1" || !strings.HasPrefix(l.Notice.Message, "Entries before ") || l.RemovedTo == "" {
		t.Errorf("%+v", l)
	}
}

func TestAUD02_StoredFilters(t *testing.T) {
	x := town(t)
	o, part := x.As("Owner"), x.part("Administrator", "shop")
	type list struct{ Filters []Filter }
	var f Filter
	o.Do("audit.filters.save", FilterIn{Name: " Restarts ", Shared: true, Chosen: Chosen{Text: "restart", Time: "week", Form: "table"}}, "", &f)
	if f.ID == "" || f.Name != "Restarts" {
		t.Fatalf("%+v", f)
	}
	var l list
	if x.As("Administrator").Do("audit.filters", struct{}{}, "", &l); len(l.Filters) != 1 || l.Filters[0].Mine || l.Filters[0].Chosen.Form != "table" {
		t.Errorf("%+v", l)
	}
	// Who sees a part neither sees shared ones nor shares.
	if part.Do("audit.filters", struct{}{}, "", &l); len(l.Filters) != 0 {
		t.Errorf("%+v", l)
	}
	part.Refused("audit.filters.save", FilterIn{Name: "x", Shared: true}, "", "NO-PERMISSION")
	part.Do("audit.filters.save", FilterIn{Name: "x"}, "", nil)
	x.As("Administrator").Refused("audit.filters.save", FilterIn{ID: f.ID, Name: "x"}, "", "NOT-FOUND")
	x.As("Administrator").Refused("audit.filters.remove", FilterRef{ID: f.ID}, "", "NOT-FOUND")
	for _, bad := range []FilterIn{{}, {Name: strings.Repeat("x", 61)}, {Name: "x", Chosen: Chosen{Form: "pie"}}, {Name: "x", Chosen: Chosen{Result: "x"}}, {Name: "x", Chosen: Chosen{Time: "year"}}, {Name: "x", Chosen: Chosen{From: "x"}}} {
		o.Refused("audit.filters.save", bad, "", "INVALID")
	}
	o.Refused("audit.filters.save", FilterIn{Name: "x", Chosen: Chosen{Text: "password=hunter2hunter2"}}, "", "AUD-FILTER-SECRET")
	o.Do("audit.filters.remove", FilterRef{ID: f.ID}, "", nil)
	if o.Do("audit.filters", struct{}{}, "", &l); len(l.Filters) != 0 {
		t.Errorf("%+v", l)
	}
}

func TestAUD02_Elevation(t *testing.T) {
	x := town(t)
	p := x.Person(core.Person{ID: "r", Name: "R", Grants: []core.Grant{{ID: "e1", Role: "Owner", Scope: core.Scope{Kind: core.ScopeEverything}, Session: "session-r", Until: time.Now().Add(time.Hour), Reason: "repair"}}})
	p.Do("t.trash", thing{"a"}, "", nil)
	p.Do("t.trash", thing{"b"}, "", nil)
	l := x.list(ListIn{Raised: "e1"})
	if len(l.Entries) != 2 || l.Entries[0].Raised != "e1" || l.Entries[0].RaisedFor != "repair" {
		t.Errorf("%+v", l.Entries)
	}
}

func TestAUD03_History(t *testing.T) {
	x := town(t)
	x.Provide("history.container", Knower(func(_ context.Context, id string) (Known, bool) {
		return Known{IDs: []string{"old-identity"}, Names: []string{"shop-web"}, Within: []core.Object{{Kind: "project", ID: "shop"}}, Born: time.Now().Add(-1000 * time.Hour)}, id == "shop-web"
	}))
	at := core.FormatTime(time.Now().Add(-time.Hour))
	x.Provide("history.events", Happenings(func(_ context.Context, kind string, ids []string, project, _, _ string, _ int) ([]Happening, error) {
		if kind != "container" || !slices.Contains(ids, "shop-web") {
			return nil, nil
		}
		o := core.Object{Kind: "container", ID: "shop-web", Name: "shop-web", Project: "shop"}
		return []Happening{{At: core.Now(), Name: "container.updated", Object: o, Need: "containers.read"}, {At: at, Name: "container.updated", Object: o, Need: "containers.read"}, {At: at, Name: "container.state-changed", Object: o},
			{At: at, Name: "container.removed", Object: o, By: "Robin"}, {At: at, Name: "container.removed", Object: o, Need: "people.manage"}}, nil
	}))
	if err := x.Audit.System(t.Context(), "containers.change", "CTR-10", core.Object{Kind: "container", ID: "old-identity", Name: "shop-web-before"}, core.Data{"ip": "203.0.113.5", "other": "zebra"}); err != nil {
		t.Fatal(err)
	}
	dev := x.part("Developer", "shop")
	var h HistoryOut
	dev.Do("audit.history", HistoryIn{Kind: "container", ID: "shop-web"}, "", &h)
	raw, _ := json.Marshal(h)
	if len(h.Entries) != 2 || !slices.Equal(h.Names, []string{"shop-web-before", "shop-web"}) || strings.Contains(string(raw), "203.") || strings.Contains(string(raw), "zebra") {
		t.Errorf("%s", raw)
	}
	if len(h.Events) != 3 || h.Events[0].Elsewhere || !h.Events[1].Elsewhere || h.Events[2].Elsewhere {
		t.Errorf("%+v", h.Events)
	}
	if h.Notice == nil || h.Notice.Code != "AUD-03-E1" || h.Since != at {
		t.Errorf("%+v %s", h.Notice, h.Since)
	}
	// What lies outside does not exist.
	for _, in := range []HistoryIn{{Kind: "container", ID: "zebra-web"}, {Kind: "project", ID: "zebra"}, {Kind: "container", ID: "gone-web"}, {Kind: "server", ID: "server"}, {Kind: "person", ID: "robin"}, {Kind: "setting", ID: "x"}} {
		dev.Refused("audit.history", in, "", "NOT-FOUND")
	}
	// A project with its parts, and a removed thing for who sees everything.
	dev.Do("audit.history", HistoryIn{Kind: "project", ID: "shop"}, "", &h)
	if len(h.Entries) != 1 || h.Notice == nil || h.Notice.Code != "AUD-NOT-SEEN" {
		t.Errorf("%+v", h)
	}
	x.As("Owner").Do("audit.history", HistoryIn{Kind: "container", ID: "gone-web"}, "", &h)
	if len(h.Entries) != 1 || h.Entries[0].IP == "" {
		t.Errorf("%+v", h)
	}
	for _, bad := range []HistoryIn{{}, {Kind: "project"}, {Kind: "project", ID: "shop", Show: "nothing"}} {
		dev.Refused("audit.history", bad, "", "INVALID")
	}
}

func TestAUD03_LooksAndRefusals(t *testing.T) {
	x := start(t, keyed(t))
	x.Locate("file", func(_ context.Context, _ *core.Person, o core.Object) ([]core.Object, bool) {
		return []core.Object{o}, true
	})
	x.As("Developer").Do("t.reveal", thing{"a"}, "", nil)
	x.As("Developer").Do("t.trash", thing{"a"}, "", nil)
	x.As("Viewer").Refused("t.trash", thing{"a"}, "", "NO-PERMISSION")
	count := func(role, show string) int {
		var h HistoryOut
		x.As(role).Do("audit.history", HistoryIn{Kind: "file", ID: "/srv/a", Show: show}, "", &h)
		return len(h.Entries)
	}
	if got := []int{count("Developer", ""), count("Developer", "all"), count("Owner", "changes"), count("Owner", "all")}; !slices.Equal(got, []int{1, 2, 2, 3}) {
		t.Error(got)
	}
	x.As("Guest").Refused("audit.history", HistoryIn{Kind: "file", ID: "/srv/a"}, "", "NOT-FOUND")
}

// The history of a thing begins with the action that made it, although its
// identity was not known when that began.
func TestAUD03_BeginsWithItsMaking(t *testing.T) {
	x := start(t, keyed(t))
	dev := x.As("Developer")
	dev.Do("t.make", fresh{"new"}, "", nil)
	dev.Do("t.make", fresh{"other"}, "", nil)
	dev.Do("t.trash", thing{"new"}, "", nil)
	var h HistoryOut
	x.As("Owner").Do("audit.history", HistoryIn{Kind: "file", ID: "/srv/new"}, "", &h)
	for _, l := range [][]Entry{h.Entries, x.list(ListIn{Kind: "file", Object: "/srv/new"}).Entries} {
		if len(l) != 2 || l[0].Action != "t.trash" || l[1].Action != "t.make" || l[1].Object.ID != "/srv/new" || l[1].Result != Done || l[1].At == l[1].EndedAt && l[1].TookMs != 0 {
			t.Errorf("%+v", l)
		}
	}
	if l := x.list(ListIn{}).Entries; len(l) != 3 || l[1].Object.ID != "/srv/other" {
		t.Errorf("%+v", l)
	}
}

// Pages of a long history come once each and end.
func TestAUD03_Pages(t *testing.T) {
	x := start(t, keyed(t))
	o := core.Object{Kind: "service", ID: "web.service", Name: "web"}
	for i := range 260 {
		if err := x.Audit.System(t.Context(), "services.restart", "SVC-02", o, core.Data{"n": i}); err != nil {
			t.Fatal(err)
		}
	}
	seen, before := map[string]bool{}, int64(0)
	for range 5 {
		var h HistoryOut
		x.As("Owner").Do("audit.history", HistoryIn{Kind: "service", ID: o.ID, Before: before}, "", &h)
		for _, e := range h.Entries {
			if seen[e.ID] {
				t.Fatal("twice")
			}
			seen[e.ID] = true
		}
		if before = h.Next; before == 0 {
			break
		}
	}
	if len(seen) != 260 || before != 0 {
		t.Error(len(seen), before)
	}
}

func TestAUD06_Rules(t *testing.T) {
	x := town(t)
	o := x.As("Owner").Confirmed()
	o.Do("notifications.list", struct{}{}, "", nil) // has a desktop
	var r RulesOut
	o.Do("audit.rules", struct{}{}, "", &r)
	if r.KeepDays != 365 || r.Addresses != AddressesShortened || r.MinDays != 30 || r.PerDay <= 0 || r.Bytes < 200 || r.Entries == 0 {
		t.Errorf("%+v", r)
	}
	set := func(days int, addresses string) RulesIn { return RulesIn{days, addresses, "srv"} }
	// T06, T05: only the Owner, only fitting values.
	x.As("Administrator").Confirmed().Refused("audit.rules.set", set(400, AddressesFull), "srv", "NO-PERMISSION")
	for _, in := range []RulesIn{set(29, AddressesFull), set(3651, AddressesFull), set(365, "half"), set(365, "")} {
		o.Refused("audit.rules.set", in, "srv", "INVALID")
	}
	o.Do("audit.rules.set", set(400, AddressesFull), "srv", nil)
	news := func() (n int) {
		var l struct{ Items []dsk.Notification }
		o.Do("notifications.list", struct{}{}, "", &l)
		for _, i := range l.Items {
			if i.Title == "The audit log is kept for a shorter time." {
				n++
			}
		}
		return n
	}
	if news() != 0 {
		t.Error("a longer time is no news")
	}
	o.Confirmed().Do("audit.rules.set", set(90, AddressesNone), "srv", &r) // a confirmation counts once
	if r.KeepDays != 90 || news() != 1 {
		t.Errorf("%+v, %d", r, news())
	}
	// Old and new rule stand in the log.
	e := x.list(ListIn{Text: "audit.rules.set", Result: Done}).Entries[0]
	if s := string(e.Detail); !strings.Contains(s, `"keepDays":400`) || !strings.Contains(s, `"keepDays":90`) {
		t.Error(s)
	}
	// No addresses from now on, and in the night none in old entries.
	if err := x.m.shorten(t.Context()); err != nil {
		t.Fatal(err)
	}
	l := x.list(ListIn{Limit: 500})
	for _, e := range l.Entries {
		if e.IP != "" {
			t.Errorf("%+v", e)
		}
	}
	if c, err := x.m.check(t.Context(), nil); err != nil || !c.OK {
		t.Errorf("%+v %v", c, err)
	}
}

// A policy about keeping wins (AUD-06-E1), whichever page is used.
func TestAUD06_T02_AnotherRuleDemandsMore(t *testing.T) {
	x := town(t)
	x.Provide("audit.minimum", Minimum(func(context.Context) (int, string) { return 180, "Payments" }))
	f := x.As("Owner").Confirmed().Refused("audit.rules.set", RulesIn{90, AddressesFull, "srv"}, "srv", "AUD-06-E1")
	if f.Message != "A policy demands at least 180 days." {
		t.Error(f)
	}
	if _, err := x.Settings.Set(t.Context(), "", "", keyKeep, 90); fault.From(err).Code != "AUD-06-E1" {
		t.Error(err)
	}
	if x.Settings.Int(keyKeep) != 365 || x.Settings.String(keyAddresses) != AddressesShortened {
		t.Error("a value was changed")
	}
}

// Old addresses are shortened by themselves, younger ones stay.
func TestAUD06_ShortenedAfterThirtyDays(t *testing.T) {
	x := town(t)
	x.m.daily(t.Context())
	if l := x.list(ListIn{}); l.Entries[0].IP != "203.0.113.77" {
		t.Error(l.Entries[0].IP)
	}
	x.m.now = func() time.Time { return time.Now().Add(31 * day) }
	x.m.daily(t.Context())
	l := x.list(ListIn{Object: "shop-web"})
	if l.Entries[0].IP != "203.0.113.0/24" {
		t.Error(l.Entries[0].IP)
	}
	if c, err := x.m.check(t.Context(), nil); err != nil || !c.OK {
		t.Errorf("%+v %v", c, err)
	}
}

func TestAUD06_T03_AboutAPerson(t *testing.T) {
	x := town(t)
	if err := x.Audit.System(t.Context(), "prm.access.give", "PRM-03", core.Object{Kind: "person", ID: "robin", Name: "Robin"}, nil); err != nil {
		t.Fatal(err)
	}
	me := x.Person(core.Person{ID: "robin", Name: "robin", Grants: []core.Grant{}})
	var r Report
	me.Do("audit.about", AboutIn{}, "", &r)
	if r.Actions != 8 || r.About != 1 || len(r.Addresses) != 1 || r.Addresses[0].IP != "203.0.113.77" || r.Rule.KeepDays != 365 {
		t.Errorf("%+v", r)
	}
	var l ListOut
	me.Do("audit.mine", ListIn{Person: "kim-shop"}, "", &l) // the own ones, whatever is asked
	if len(l.Entries) != 4 || l.Entries[0].Person != "robin" || l.Entries[0].IP == "" {
		t.Errorf("%+v", names(l))
	}
	me.Refused("audit.about", AboutIn{Person: "kim-shop"}, "", "NOT-FOUND")
	x.As("Administrator").Do("audit.about", AboutIn{Person: "kim-shop"}, "", &r)
	if r.Name != "kim-shop" || r.Actions != 2 {
		t.Errorf("%+v", r)
	}
	x.As("Administrator").Refused("audit.about", AboutIn{Person: "nobody"}, "", "NOT-FOUND")
}

// One million entries within one second (AUD-02-T07), the history of a thing
// within half a second (AUD-03-T06). The full length only with NOVA_MEASURE=1.
func TestAUD02_T07_Large(t *testing.T) {
	n := 20_000
	if os.Getenv("NOVA_MEASURE") == "1" {
		n = 1_000_000
	}
	x := town(t)
	_, err := x.Records.Exec(t.Context(), `DROP TRIGGER audit_chain; INSERT INTO audit (id,phase,at,person,person_name,session,ip,action,feature,risk,object_kind,object_id,object_name,project,detail,prev,hash)
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < `+fmt.Sprint(n)+`)
		SELECT 'x'||i, 'done', '`+core.Now()+`', 'p'||(i%20), 'Person '||(i%20), 's', '198.51.100.7', 'files.trash', 'FIL-08', 'Change', 'file', '/srv/p'||(i%50)||'/file-'||i, 'file-'||i, 'p'||(i%50), '{"count":3}', '', '' FROM n`)
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		who  coretest.Caller
		act  string
		in   any
		most time.Duration
	}{
		"newest":         {x.As("Owner"), "audit.list", ListIn{}, time.Second},
		"person":         {x.As("Owner"), "audit.list", ListIn{Person: "p3"}, time.Second},
		"rare word":      {x.As("Owner"), "audit.list", ListIn{Text: "file-17."}, time.Second},
		"object":         {x.As("Owner"), "audit.list", ListIn{Kind: "file", Object: "/srv/p7/file-7"}, time.Second},
		"part":           {x.part("Administrator", "p4"), "audit.list", ListIn{}, time.Second},
		"part, no hit":   {x.part("Administrator", "shop"), "audit.list", ListIn{}, time.Second},
		"history":        {x.As("Owner"), "audit.history", HistoryIn{Kind: "project", ID: "p4"}, time.Second / 2},
		"history, small": {x.part("Developer", "shop"), "audit.history", HistoryIn{Kind: "project", ID: "shop"}, time.Second / 2},
		"rules":          {x.As("Owner"), "audit.rules", struct{}{}, time.Second},
		"choices":        {x.part("Administrator", "p4"), "audit.choices", struct{}{}, time.Second},
	} {
		at := time.Now()
		c.who.Do(c.act, c.in, "", nil)
		d := time.Since(at)
		t.Logf("%s: %v", name, d)
		if d > c.most {
			t.Errorf("%s: %v", name, d)
		}
	}
}
