package iam

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
)

// What the Security Center learns about sessions, and what it does not.
func TestSEC07_SignInsTellWhoButNothingThatOpensASession(t *testing.T) {
	x := newKit(t)
	id := x.person("dana", "Owner")
	before := x.m.now().Add(-time.Second)
	b := iamtest.Tunnel(x.Kernel)
	if out := x.password(b, "dana"); !out.Done {
		t.Fatal("not signed in")
	}
	l, err := x.m.SignIns(context.Background(), before, 10)
	if err != nil || len(l) != 1 {
		t.Fatalf("%+v, %v", l, err)
	}
	if s := l[0]; s.Person != id || s.Name != "Dana" || !s.Tunnel || s.Method == "" || s.Ended != "" {
		t.Errorf("%+v", s)
	}
	j, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(j), l[0].Ref) || b.Token == "" || strings.Contains(string(j)+l[0].Ref, b.Token) {
		t.Error("a list of sign-ins holds the session itself")
	}
	began, err := x.m.SessionBegan(context.Background(), l[0].Ref)
	if err != nil || began.Before(before) || began.After(x.m.now().Add(time.Second)) {
		t.Error(began, err)
	}
	// An unknown session is no proof of anything.
	if _, err := x.m.SessionBegan(context.Background(), "nobody"); err == nil {
		t.Error("an unknown session has a beginning")
	}
	if l, err = x.m.SignIns(context.Background(), x.m.now().Add(time.Hour), 10); err != nil || l == nil || len(l) != 0 {
		t.Errorf("%+v, %v", l, err)
	}
}
