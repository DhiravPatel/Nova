package prm

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

func (x *kit) wish(person string) *core.Ctx {
	x.T.Helper()
	c, err := x.ForPerson(context.Background(), person, "projects.members.set", "PRJ-07")
	if err != nil {
		x.T.Fatal(err)
	}
	return c
}

func names(l []Member) string {
	s := ""
	for _, x := range l {
		s += x.Name + ":" + x.Role + " "
	}
	return s
}

func TestPRJ07_T01_T02_T06_Members(t *testing.T) {
	x := newKit(t)
	o := core.Object{Kind: "project", ID: "a", Name: "shop", Project: "a"}
	sam := x.add("Sam", false)
	boss := x.wish(x.owner)
	sees := func() bool {
		p, err := x.m.iam.Person(context.Background(), sam)
		if err != nil {
			t.Fatal(err)
		}
		return x.Visible(p, o)
	}
	if sees() {
		t.Fatal("Sam sees the project before")
	}
	_, err := x.m.SetMember(boss, o, sam, "Developer", time.Time{}, false)
	if f := fault.From(err); f == nil || f.Code != "PRJ-07-E1" || !strings.HasPrefix(f.Message, "Sam has no account") {
		t.Fatal(err)
	}
	if s, err := x.m.SetMember(boss, o, "SAM", "Developer", time.Time{}, true); err != nil || s.Before != "" || !sees() {
		t.Fatal(s, err)
	}
	x.hears(sam, "shared “shop” with you")
	if s, err := x.m.SetMember(boss, o, sam, "Viewer", time.Time{}, false); err != nil || s.Before != "Developer" {
		t.Fatal(s, err)
	}
	l, err := x.m.Members(boss, "a")
	if err != nil || !strings.Contains(names(l), "Sam:Viewer") || strings.Contains(names(l), "Sam:Developer") {
		t.Fatal(names(l), err)
	}
	if l, _ := x.m.Members(boss, "b"); strings.Contains(names(l), "Sam") {
		t.Error("the right of one project shows in another", names(l))
	}
	// Somebody with this one right only: no list of everybody, and nothing can
	// be passed on that they do not hold.
	leo := x.add("Leo", false, role("Viewer", shop), core.Grant{Permission: "projects.members", Scope: shop})
	c := x.wish(leo)
	if l, err := x.m.Candidates(c, "a"); err != nil || len(l) != 0 {
		t.Error("learns who else is here", names(l), err)
	}
	if _, err := x.m.SetMember(c, o, sam, "Developer", time.Time{}, true); fault.From(err).Code != "PRM-03-E2" {
		t.Error("gave more than they have", err)
	}
	if _, err := x.m.SetMember(c, o, leo, "Viewer", time.Time{}, true); fault.From(err).Code != "PRM-SELF" {
		t.Error(err)
	}
	for _, r := range []string{"Owner", "Administrator", "", "viewer"} {
		if _, err := x.m.SetMember(boss, o, sam, r, time.Time{}, true); fault.From(err).Status != 422 {
			t.Error(r, err)
		}
	}
	if _, err := x.m.EndMember(c, o, x.owner); err == nil {
		t.Error("an Owner was removed from below")
	}
	if s, err := x.m.EndMember(boss, o, sam); err != nil || s.Before != "Viewer" || sees() {
		t.Error(s, err)
	}
	if _, err := x.m.EndMember(boss, o, sam); fault.From(err).Status != 404 {
		t.Error(err)
	}
}
