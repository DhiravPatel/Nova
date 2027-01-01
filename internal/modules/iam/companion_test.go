package iam

import (
	"crypto/sha256"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
)

type pairing struct {
	x      *kit
	c      *iamtest.Browser
	code   string
	secret string
}

func (x *kit) companion(device string) *pairing {
	x.t.Helper()
	p := &pairing{x: x, c: iamtest.Tunnel(x.Kernel), secret: newToken()}
	h := sha256.Sum256([]byte(p.secret))
	var out CompanionCode
	p.c.Do(x.t, "iam.companion.begin", CompanionIn{Proof: h[:], Device: device}, &out)
	p.code = out.Code
	return p
}

func (p *pairing) take() (out CompanionOut) {
	p.x.t.Helper()
	p.c.Do(p.x.t, "iam.companion.take", CompanionTake{p.code, p.secret}, &out)
	return out
}

func TestAPI02_SignInThroughTheBrowser(t *testing.T) {
	x, b, d := tokenKit(t)
	p := x.companion("laptop")
	if s := p.take(); s.State != "waiting" || s.Token != "" {
		t.Fatalf("%+v", s)
	}
	var ask CompanionAsk
	b.Do(t, "iam.companion.look", map[string]string{"code": strings.ToLower(strings.ReplaceAll(p.code, "-", " "))}, &ask)
	if ask.Device != "laptop" || ask.Code != p.code || !ask.Here || ask.Days != 365 {
		t.Errorf("%+v", ask)
	}
	x.pass(6 * time.Minute) // the identity check of the sign-in is over
	allow := CompanionAllow{Code: p.code, May: "all", Days: 30}
	b.Refused(t, "IDENTITY", "iam.companion.allow", allow)
	x.confirmKey(b, d, "iam.companion.allow")
	var made TokenOut
	b.Do(t, "iam.companion.allow", allow, &made)
	if made.Name != "Companion on laptop" {
		t.Errorf("%+v", made)
	}
	// Somebody who only read the code gets nothing.
	p.c.Refused(t, "IAM-COMPANION-GONE", "iam.companion.take", CompanionTake{p.code, newToken()})
	got := p.take()
	if got.State != "done" || !isToken(got.Token) {
		t.Fatalf("%+v", got.State)
	}
	p.c.Refused(t, "IAM-COMPANION-GONE", "iam.companion.take", CompanionTake{p.code, p.secret})
	prog := iamtest.Program(x.Kernel, got.Token, faraway)
	prog.Do(t, "tst.run", projectIn{"shop", "SHOP"}, nil)
	prog.Do(t, "iam.sessions.list", nil, nil)
	// It never makes further tokens.
	prog.Refused(t, "NO-PERMISSION", "iam.tokens.create", TokenIn{Name: "More", Days: 1}, "More")
	for _, e := range x.entries("iam.companion.allow", "") {
		if strings.Contains(string(e.Detail), got.Token) {
			t.Error("the token is in the audit log")
		}
	}
}

func TestAPI02_OnlyLook(t *testing.T) {
	x, b, d := tokenKit(t)
	p := x.companion("")
	x.confirmKey(b, d, "iam.companion.allow")
	b.Do(t, "iam.companion.allow", CompanionAllow{p.code, "look", 1}, nil)
	got := p.take()
	prog := iamtest.Program(x.Kernel, got.Token, faraway)
	prog.Do(t, "tst.look", projectIn{"shop", "SHOP"}, nil)
	prog.Refused(t, "NO-PERMISSION", "tst.run", projectIn{"shop", "SHOP"})
	if got.Name != "Companion on another computer" {
		t.Error(got.Name)
	}
}

func TestAPI02_RefusedLateAndStrange(t *testing.T) {
	x, b, d := tokenKit(t)
	p := x.companion("laptop")
	b.Do(t, "iam.companion.refuse", map[string]string{"code": p.code}, nil)
	x.confirmKey(b, d, "iam.companion.allow")
	b.Refused(t, "IAM-COMPANION-GONE", "iam.companion.allow", CompanionAllow{p.code, "all", 1})
	if s := p.take(); s.State != "refused" {
		t.Errorf("%+v", s)
	}
	p = x.companion("laptop")
	for _, in := range []CompanionAllow{{p.code, "everything", 1}, {p.code, "all", 0}, {p.code, "all", 366}} {
		b.Refused(t, "INVALID", "iam.companion.allow", in)
	}
	p.c.Refused(t, "INVALID", "iam.companion.begin", CompanionIn{Proof: []byte("short")})
	h := sha256.Sum256(nil)
	p.c.Refused(t, "INVALID", "iam.companion.begin", CompanionIn{Proof: h[:], Device: "a\x1b[2J"})
	x.pass(11 * time.Minute)
	b.Refused(t, "IAM-COMPANION-GONE", "iam.companion.look", map[string]string{"code": p.code})
	for range pairsOfNet {
		x.companion("laptop")
	}
	p.c.Refused(t, "TOO-MANY", "iam.companion.begin", CompanionIn{Proof: h[:]})
}

// Somebody who may not create tokens signs a companion in for one day.
func TestAPI02_WithoutTheRightToCreateTokens(t *testing.T) {
	x, _, _ := tokenKit(t)
	x.person("vera", "Viewer")
	b := iamtest.Tunnel(x.Kernel)
	x.password(b, "vera")
	d := x.key(b, func(a string) { x.confirmPassword(b, a) })
	p := x.companion("laptop")
	x.confirmKey(b, d, "iam.companion.allow")
	b.Refused(t, "INVALID", "iam.companion.allow", CompanionAllow{p.code, "all", 2})
	b.Do(t, "iam.companion.allow", CompanionAllow{p.code, "all", 1}, nil)
	prog := iamtest.Program(x.Kernel, p.take().Token, faraway)
	prog.Do(t, "tst.look", projectIn{"shop", "SHOP"}, nil)
	prog.Refused(t, "NO-PERMISSION", "tst.run", projectIn{"shop", "SHOP"})
}
