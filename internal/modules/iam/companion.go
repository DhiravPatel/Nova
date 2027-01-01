package iam

import (
	"crypto/rand"
	"crypto/subtle"
	"math/big"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// Signing in the command-line companion through the browser (API-02).
//
//	companion  begin  sends the digest of a secret that it keeps, gets a code
//	person     look   types the code in the browser and sees who is waiting
//	person     allow  makes an ordinary access token for it
//	companion  take   proves with its secret that it is the one, gets the token
//
// The code alone is worth nothing: it only lets a signed-in person say yes.
// The person types it, so that nobody can be led to this question by a link.
// Everything waits in memory; a restart of NOVA means starting again.

const (
	pairLife    = 10 * time.Minute
	mostPairs   = 200
	pairsOfNet  = 10
	pairLetters = "BCDFGHJKLMNPQRSTVWXZ" // no vowels: no words, nothing to mix up with digits
	// Without the right to create tokens the sign-in of a companion ends like
	// one of a browser.
	companionDay = 1
)

type pair struct {
	code, device, agent string
	proof               []byte
	net                 string
	ip                  string
	ends                time.Duration // of the clock that never jumps
	refused, busy       bool
	made                *TokenMade
}

type CompanionIn struct {
	// Proof is the SHA-256 of the secret that the companion keeps.
	Proof  []byte `json:"proof"`
	Device string `json:"device"`
}

type CompanionCode struct {
	Code    string `json:"code"`
	Seconds int    `json:"seconds"`
	// Path is the page on which the code is typed.
	Path string `json:"path"`
}

type CompanionAsk struct {
	Code   string `json:"code"`
	Device string `json:"device"`
	IP     string `json:"ip"`
	Agent  string `json:"agent"`
	// Here is true if it waits in the network from which the person looks.
	Here bool `json:"here"`
	// Days is the longest time that the person can give.
	Days int `json:"days"`
}

type CompanionAllow struct {
	Code string `json:"code"`
	// May: all, whatever the person may do; look, only reading.
	May  string `json:"may"`
	Days int    `json:"days"`
}

type CompanionTake struct {
	Code   string `json:"code"`
	Secret string `json:"secret"`
}

type CompanionOut struct {
	State string `json:"state"` // waiting, refused, done
	Token string `json:"token,omitempty"`
	Name  string `json:"name,omitempty"`
	Until string `json:"until,omitempty"`
}

var errPair = fault.New(404, "IAM-COMPANION-GONE", "Nobody is waiting with this code.", "Codes work for ten minutes. Start “nova sign-in” again and type the new code.")

func (m *Module) registerCompanion() {
	pub := func(name string, secret bool) core.Action {
		return core.Action{Name: name, Feature: "API-02", Permission: core.Public, Risk: core.View, Finish: true, Secret: secret}
	}
	own := func(name string, r core.Risk, fresh core.Tri) core.Action {
		return core.Action{Name: name, Feature: "API-02", Permission: core.SignedIn, Risk: r, Fresh: fresh, Programs: core.No}
	}
	core.Handle(m.k, pub("iam.companion.begin", false), m.beginPair)
	core.Handle(m.k, pub("iam.companion.take", true), m.takePair)
	core.Handle(m.k, own("iam.companion.look", core.View, core.No), m.lookPair)
	core.Handle(m.k, own("iam.companion.allow", core.Change, core.Yes), m.allowPair)
	core.Handle(m.k, own("iam.companion.refuse", core.Change, core.No), func(c *core.Ctx, in struct {
		Code string `json:"code"`
	}) (empty, error) {
		m.pmu.Lock()
		defer m.pmu.Unlock()
		p := m.pairOf(in.Code)
		if p == nil || p.made != nil || p.busy {
			return empty{}, errPair
		}
		p.refused = true
		c.Target = core.Object{Kind: "token", Name: p.device}
		return empty{}, nil
	})
}

// pairOf finds an open one. The caller holds pmu.
func (m *Module) pairOf(code string) *pair {
	now := m.tick()
	m.pairs = slices.DeleteFunc(m.pairs, func(p *pair) bool { return p.ends <= now })
	code = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(code))
	for _, p := range m.pairs {
		if p.code == code {
			return p
		}
	}
	return nil
}

func pairCode() string {
	var b strings.Builder
	for range 8 {
		n, _ := rand.Int(rand.Reader, big.NewInt(int64(len(pairLetters)))) // never fails
		b.WriteByte(pairLetters[n.Int64()])
	}
	return b.String()
}

func computerName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "another computer", nil
	}
	if utf8.RuneCountInString(s) > 40 || !printable(s) {
		return "", fault.Invalid("device", "The name of the computer has at most 40 characters.")
	}
	return s, nil
}

func (m *Module) beginPair(c *core.Ctx, in CompanionIn) (out CompanionCode, err error) {
	if !Safe(c.Meta) {
		return out, fault.New(403, "IAM-UNSAFE", "A companion cannot sign in over a connection that is not encrypted.", "Use the address with https, or the SSH tunnel.")
	}
	if len(in.Proof) != 32 {
		return out, fault.Invalid("proof", "The proof of the companion has the wrong form.")
	}
	device, err := computerName(in.Device)
	if err != nil {
		return out, err
	}
	net := network(c.Meta.IP).String()
	m.pmu.Lock()
	defer m.pmu.Unlock()
	m.pairOf("") // drops old ones
	n := 0
	for _, p := range m.pairs {
		if p.net == net {
			n++
		}
	}
	if n >= pairsOfNet || len(m.pairs) >= mostPairs {
		return out, fault.New(429, "TOO-MANY", "Too many companions are waiting already.", "Wait ten minutes and try again.")
	}
	code := pairCode()
	for slices.ContainsFunc(m.pairs, func(p *pair) bool { return p.code == code }) {
		code = pairCode()
	}
	m.pairs = append(m.pairs, &pair{code: code, device: device, agent: clip(c.Meta.Agent, 100), proof: in.Proof, net: net, ip: c.Meta.IP.Unmap().String(), ends: m.tick() + pairLife})
	return CompanionCode{Code: code[:4] + "-" + code[4:], Seconds: int(pairLife.Seconds()), Path: "/#/account?tab=tokens&open=companion"}, nil
}

func (m *Module) takePair(c *core.Ctx, in CompanionTake) (out CompanionOut, err error) {
	m.pmu.Lock()
	defer m.pmu.Unlock()
	p := m.pairOf(in.Code)
	if p == nil || subtle.ConstantTimeCompare(digest(in.Secret), p.proof) != 1 {
		return out, errPair
	}
	switch {
	case p.refused:
		out.State = "refused"
	case p.made == nil:
		return CompanionOut{State: "waiting"}, nil
	default:
		out = CompanionOut{State: "done", Token: p.made.Secret, Name: p.made.Token.Name, Until: p.made.Token.Until}
	}
	m.pairs = slices.DeleteFunc(m.pairs, func(x *pair) bool { return x == p })
	return out, nil
}

func (m *Module) pairDays(c *core.Ctx) int {
	if !c.Can("tokens.manage") {
		return companionDay
	}
	return m.k.Settings.Int("iam.longest-token-life")
}

func (m *Module) lookPair(c *core.Ctx, in struct {
	Code string `json:"code"`
}) (out CompanionAsk, err error) {
	m.pmu.Lock()
	defer m.pmu.Unlock()
	p := m.pairOf(in.Code)
	if p == nil || p.made != nil || p.refused {
		return out, errPair
	}
	return CompanionAsk{Code: p.code[:4] + "-" + p.code[4:], Device: p.device, IP: p.ip, Agent: p.agent, Here: p.net == network(c.Meta.IP).String(), Days: m.pairDays(c)}, nil
}

func (m *Module) allowPair(c *core.Ctx, in CompanionAllow) (out TokenOut, err error) {
	if in.May != "all" && in.May != "look" {
		return out, fault.Invalid("may", "Choose whether it may do everything that you may do, or only look.")
	}
	if most := m.pairDays(c); in.Days < 1 || in.Days > most {
		return out, fault.Invalid("days", "Choose a shorter time.").With("most", most)
	}
	m.pmu.Lock()
	p := m.pairOf(in.Code)
	if p == nil || p.made != nil || p.refused || p.busy {
		m.pmu.Unlock()
		return out, errPair
	}
	p.busy = true // the token is made once
	m.pmu.Unlock()
	defer func() {
		m.pmu.Lock()
		p.busy = false
		m.pmu.Unlock()
	}()
	rights := m.companionRights(c, in.May == "look")
	if len(rights) == 0 {
		return out, fault.New(409, "IAM-COMPANION-NOTHING", "You have no rights that a program could use.", "Ask an administrator for access.")
	}
	name, err := m.freeTokenName(c, c.Person.ID, "Companion on "+p.device)
	if err != nil {
		return out, err
	}
	made, err := m.makeToken(c, TokenOut{person: c.Person.ID, Name: name, Days: in.Days, Networks: []string{}}, rights, "")
	if err != nil {
		return out, err
	}
	m.pmu.Lock()
	p.made = &made
	m.pmu.Unlock()
	return made.Token, nil
}

// companionRights are the rights that the person has now, each only where
// they have it. The right to make further tokens is left out, so that a
// companion that is lost leaves nothing behind when its token is revoked.
func (m *Module) companionRights(c *core.Ctx, look bool) []TokenRight {
	who := lasting(c.Person)
	var projects []core.Object
	if w, ok := core.Use[interface{ All() []core.Object }](m.k, "prj.where"); ok {
		projects = w.All()
	}
	var out []TokenRight
	for p, risk := range m.reachable() {
		if p == "tokens.manage" || look && risk > core.View {
			continue
		}
		if p == core.SignedIn || m.k.Everywhere(who, p) {
			out = append(out, TokenRight{Permission: p, Scope: core.Scope{Kind: core.ScopeEverything}})
			continue
		}
		if !core.Fits(core.ScopeProject, p) {
			continue
		}
		for _, o := range projects {
			if m.k.MayAt(who, p, core.Object{Kind: "project", ID: o.ID, Name: o.Name, Project: o.ID}) {
				out = append(out, TokenRight{Permission: p, Scope: core.Scope{Kind: core.ScopeProject, ID: o.ID, Name: o.Name}})
			}
		}
	}
	slices.SortFunc(out, func(a, b TokenRight) int {
		return strings.Compare(a.Permission+" "+a.Scope.ID, b.Permission+" "+b.Scope.ID)
	})
	return out
}
