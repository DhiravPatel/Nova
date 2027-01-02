package iam

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// Access tokens (IAM-12). A token looks like
//
//	nova_<24 letters and digits>_<43 letters, digits, - and _>
//
// The word in front is for programs that search for lost secrets. The first
// part names the token and is no secret; the second has 256 random bits. The
// records hold only a slow, salted hash of it (IAM-R5).
//
// A slow hash at every request would cost more than the request. So the first
// correct use after a start is checked slowly, and from then on a fast
// fingerprint in memory answers. Wrong secrets always take the slow way, which
// has its own short line and a limit for each network, so that they can hold up
// neither sign-ins nor other programs.

const (
	TokenWord   = "nova_"
	tokenID     = 24
	tokenSecret = 43
	tokenLength = len(TokenWord) + tokenID + 1 + tokenSecret
	mostTokens  = 50 // of one person
	mostRights  = 60 // of one token
	tokenKept   = 90 * 24 * time.Hour
	tokenSeen   = 200 // networks remembered for each token
)

var tokenParams = params{16 << 10, 2, 1}

var (
	errToken = fault.New(401, "TOKEN", "This access token does not work.", "It may have ended, or it was revoked. Create a new one in NOVA.")
	// The next two are only said to somebody who has the right secret.
	errTokenPaused  = fault.New(403, "TOKEN-PAUSED", "This access token is paused.", "Somebody has to release it in NOVA.")
	errTokenNetwork = fault.New(403, "TOKEN-NETWORK", "This access token does not work from this network.", "Use it from one of the networks that were chosen for it.")
	errTokenGone    = fault.Spec("IAM-12-E3")
)

// TokenRight is one sentence of a token: this, on this.
type TokenRight struct {
	Permission string     `json:"permission"`
	Scope      core.Scope `json:"scope"`
}

type TokenRightOut struct {
	TokenRight
	Allows string `json:"allows"`
	// Held is false if the person has lost this right, and the token with them.
	Held bool `json:"held"`
}

type TokenOut struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Rights    []TokenRightOut `json:"rights"`
	Networks  []string        `json:"networks"`
	Days      int             `json:"days"`
	CreatedAt string          `json:"createdAt"`
	Until     string          `json:"until"`
	State     string          `json:"state"` // active, paused
	PausedFor string          `json:"pausedFor,omitempty"`
	UsedAt    string          `json:"usedAt,omitempty"`
	UsedFrom  string          `json:"usedFrom,omitempty"`
	UsedBy    string          `json:"usedBy,omitempty"`
	// Unused is set after the time of the setting iam.unused-tokens.
	Unused bool   `json:"unused"`
	MadeBy string `json:"madeBy,omitempty"` // name of the token that made it

	parent string
	person string
}

func (t TokenOut) object() core.Object { return core.Object{Kind: "token", ID: t.ID, Name: t.Name} }

type TokenIn struct {
	Name     string       `json:"name"`
	Rights   []TokenRight `json:"rights"`
	Days     int          `json:"days"`
	Networks []string     `json:"networks"` // empty: anywhere
}

func (i TokenIn) Object() core.Object {
	o := core.Object{Kind: "token", Name: strings.TrimSpace(i.Name)}
	if o.Name == "" {
		o.Name = "a token without a name" // refused behind the question
	}
	return o
}

type TokenNamed struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (i TokenNamed) Object() core.Object { return core.Object{Kind: "token", ID: i.ID, Name: i.Name} }

// TokenMade holds the secret, which leaves the server once.
type TokenMade struct {
	Token  TokenOut `json:"token"`
	Secret string   `json:"secret"`
}

type TokenCheck struct {
	// TooWide are the places of the rights that the person does not hold.
	TooWide []int `json:"tooWide"`
	// Danger says in one sentence what a thief could do.
	Danger string `json:"danger"`
	// Risk is the highest class among the actions that the rights open.
	Risk string `json:"risk"`
	// Name is a free one if the typed one is taken.
	Name string `json:"name,omitempty"`
}

type TokenChoice struct {
	Permission string   `json:"permission"`
	Allows     string   `json:"allows"`
	Risk       string   `json:"risk"`
	Scopes     []string `json:"scopes"` // kinds that fit
}

type TokenPlace struct {
	Scope   core.Scope `json:"scope"`
	Project string     `json:"project,omitempty"` // its name
}

type TokenChoices struct {
	Rights      []TokenChoice `json:"rights"`
	Places      []TokenPlace  `json:"places"`
	LongestDays int           `json:"longestDays"`
	Here        string        `json:"here"` // the network of this browser
}

func (m *Module) registerTokens() {
	own := core.Action{Feature: "IAM-12", Permission: core.SignedIn, Risk: core.View}
	act := func(name string, a core.Action) core.Action { a.Name = name; return a }
	// Everybody sees and ends their own tokens, also after they lost the right
	// to make new ones.
	core.Handle(m.k, act("iam.tokens.list", own), m.listTokens)
	core.Handle(m.k, act("iam.tokens.revoke", core.Action{Feature: "IAM-12", Permission: core.SignedIn, Risk: core.Disrupt, Fresh: core.No}), m.revokeToken)
	core.Handle(m.k, act("iam.tokens.release", core.Action{Feature: "IAM-12", Permission: core.SignedIn, Risk: core.Change, Fresh: core.Yes}), m.releaseToken)
	core.Handle(m.k, core.Action{Name: "iam.tokens.choices", Feature: "IAM-12", Risk: core.View}, m.tokenChoices)
	core.Handle(m.k, core.Action{Name: "iam.tokens.check", Feature: "IAM-12", Risk: core.View}, func(c *core.Ctx, in TokenIn) (TokenCheck, error) {
		rights, wide, err := m.tokenRights(c, in.Rights)
		if err != nil {
			return TokenCheck{}, err
		}
		out := TokenCheck{TooWide: wide}
		out.Danger, out.Risk = m.danger(rights)
		if name := strings.TrimSpace(in.Name); name != "" {
			free, err := m.freeTokenName(c, c.Person.ID, name)
			if err != nil {
				return out, err
			}
			if free != name {
				out.Name = free
			}
		}
		return out, nil
	})
	core.Handle(m.k, core.Action{Name: "iam.tokens.create", Feature: "IAM-12", Secret: true}, m.createToken)
	core.Handle(m.k, core.Action{Name: "iam.tokens.replace", Feature: "IAM-12", Secret: true}, m.replaceToken)
}

// neverForTokens are rights that are about a person and not about a task.
var neverForTokens = []string{"server.ownership", "access.elevate"}

// reachable maps each permission that a program can use to the highest risk
// that it opens.
func (m *Module) reachable() map[string]core.Risk {
	out := map[string]core.Risk{}
	for _, a := range m.k.Actions() {
		if a.ForPrograms() && a.Programs != core.Yes && !slices.Contains(neverForTokens, a.Permission) {
			out[a.Permission] = max(out[a.Permission], a.Risk)
		}
	}
	return out
}

var scopeKinds = []string{core.ScopeEverything, core.ScopeProject, core.ScopeEnvironment, core.ScopeFolder, core.ScopeContainer, core.ScopeDatabase, core.ScopeService}

const ownAllows = "Read and change what belongs only to you, such as your settings and sessions"

func allows(permission string) string {
	if permission == core.SignedIn {
		return ownAllows
	}
	return catalog.Permissions[permission].Allows
}

func (m *Module) tokenChoices(c *core.Ctx, _ empty) (out TokenChoices, err error) {
	out = TokenChoices{Rights: []TokenChoice{}, Places: []TokenPlace{}, LongestDays: m.k.Settings.Int("iam.longest-token-life"), Here: network(c.Meta.IP).String()}
	who := lasting(c.Person)
	for p, risk := range m.reachable() {
		if p != core.SignedIn && !m.k.Allowed(who, p) {
			continue
		}
		x := TokenChoice{Permission: p, Allows: allows(p), Risk: risk.String(), Scopes: []string{}}
		for _, k := range scopeKinds {
			if k == core.ScopeEverything || p != core.SignedIn && core.Fits(k, p) {
				x.Scopes = append(x.Scopes, k)
			}
		}
		out.Rights = append(out.Rights, x)
	}
	slices.SortFunc(out.Rights, func(a, b TokenChoice) int { return strings.Compare(a.Permission, b.Permission) })
	projects := map[string]string{}
	add := func(s core.Scope, o core.Object) {
		if len(out.Places) < 1000 && m.k.Visible(who, o) {
			out.Places = append(out.Places, TokenPlace{s, projects[o.Project]})
		}
	}
	if w, ok := core.Use[interface{ All() []core.Object }](m.k, "prj.where"); ok {
		for _, o := range w.All() {
			projects[o.ID] = o.Name
			add(core.Scope{Kind: core.ScopeProject, ID: o.ID, Name: o.Name}, core.Object{Kind: "project", ID: o.ID, Name: o.Name, Project: o.ID})
		}
	}
	for _, x := range []struct{ kind, scope string }{{"app", core.ScopeEnvironment}, {"container", core.ScopeContainer}, {"database", core.ScopeDatabase}, {"service", core.ScopeService}} {
		for _, o := range m.k.Listed(c, x.kind) {
			add(core.Scope{Kind: x.scope, ID: o.ID, Env: o.Env, Name: o.Name}, o)
		}
	}
	return out, nil
}

// lasting is the person without raised rights, which are for one task in one
// browser and not for a program that lives for months.
func lasting(p *core.Person) *core.Person {
	q := *p
	q.Grants = slices.DeleteFunc(slices.Clone(p.Grants), func(g core.Grant) bool { return g.Session != "" })
	if q.Grants == nil {
		q.Grants = []core.Grant{}
	}
	return &q
}

func scopeObject(s core.Scope) (core.Object, bool) {
	switch s.Kind {
	case core.ScopeProject:
		return core.Object{Kind: "project", ID: s.ID}, s.ID != core.AnyProject
	case core.ScopeEnvironment:
		return core.Object{Kind: "app", ID: s.ID, Env: s.Env}, true
	case core.ScopeFolder:
		return core.Object{Kind: "tree", ID: s.ID}, strings.HasPrefix(s.ID, "/") && s.ID != "/"
	case core.ScopeContainer, core.ScopeDatabase, core.ScopeService:
		return core.Object{Kind: s.Kind, ID: s.ID}, true
	}
	return core.Object{}, false
}

// tokenRights checks the form of each right, gives its scope the name that the
// server knows, and lists those that the person does not hold.
func (m *Module) tokenRights(c *core.Ctx, in []TokenRight) (out []TokenRight, tooWide []int, err error) {
	tooWide, out = []int{}, []TokenRight{}
	if len(in) > mostRights {
		return nil, nil, fault.Invalid("rights", "A token has at most 60 rights. Make two tokens for two jobs.")
	}
	can, who := m.reachable(), lasting(c.Person)
	for i, r := range in {
		bad := func(text string) error { return fault.Invalid("rights", text).With("right", i) }
		if _, ok := can[r.Permission]; !ok {
			return nil, nil, bad("Programs cannot use this right.")
		}
		if r.Scope.Kind == core.ScopeEverything {
			if r.Scope.ID != "" || r.Scope.Env != "" {
				return nil, nil, bad("Choose what this right is for.")
			}
			r.Scope.Name = ""
			if r.Permission != core.SignedIn && !m.k.Everywhere(who, r.Permission) {
				tooWide = append(tooWide, i)
			}
			out = append(out, r)
			continue
		}
		o, ok := scopeObject(r.Scope)
		if !ok || r.Scope.ID == "" || r.Scope.Kind != core.ScopeEnvironment && r.Scope.Env != "" || r.Permission == core.SignedIn || !core.Fits(r.Scope.Kind, r.Permission) {
			return nil, nil, bad("This right cannot be limited in this way.")
		}
		places, ok := m.k.Places(c, who, o)
		if !ok || len(places) == 0 || !slices.ContainsFunc(places, func(p core.Object) bool { return m.k.Visible(who, p) }) {
			return nil, nil, bad("This does not exist, or you do not have access to it.")
		}
		if r.Scope.Env != "" && !slices.ContainsFunc(m.k.Listed(c, "app"), func(a core.Object) bool { return a.ID == r.Scope.ID && a.Env == r.Scope.Env }) {
			return nil, nil, bad("This environment does not exist.")
		}
		switch r.Scope.Kind {
		case core.ScopeFolder:
			// A link would lead to another place than the one that was chosen.
			if places[0].ID != r.Scope.ID {
				return nil, nil, bad("This folder is a link. Choose the folder that it leads to.")
			}
			r.Scope.Name = r.Scope.ID
		case core.ScopeContainer, core.ScopeDatabase, core.ScopeService:
			r.Scope.ID, r.Scope.Name = places[0].ID, places[0].Name
		default:
			r.Scope.Name = places[0].Name
		}
		if slices.ContainsFunc(places, func(p core.Object) bool { p.Env = r.Scope.Env; return !m.k.MayAt(who, r.Permission, p) }) {
			tooWide = append(tooWide, i)
		}
		out = append(out, r)
	}
	return out, tooWide, nil
}

func scopeText(s core.Scope) string {
	switch s.Kind {
	case core.ScopeEverything:
		return "on the whole server"
	case core.ScopeEnvironment:
		if s.Env != "" {
			return "for “" + s.Name + "” (" + s.Env + ")"
		}
		return "for “" + s.Name + "”"
	}
	return "in the " + s.Kind + " “" + s.Name + "”"
}

// danger is the sentence that is read before a token is made.
func (m *Module) danger(l []TokenRight) (sentence, risk string) {
	if len(l) == 0 {
		return "This token can do nothing yet.", core.View.String()
	}
	can, top := m.reachable(), core.View
	var parts []string
	for _, r := range l {
		top = max(top, can[r.Permission])
		if len(parts) < 4 {
			a := allows(r.Permission)
			parts = append(parts, strings.ToLower(a[:1])+a[1:]+" "+scopeText(r.Scope))
		}
	}
	sentence = "Whoever finds this token can: " + strings.Join(parts, "; ")
	if n := len(l) - len(parts); n > 0 {
		sentence += fmt.Sprintf("; and %d more", n)
	}
	sentence += "."
	switch {
	case top >= core.Critical:
		sentence += " That can be enough to take over or lock out the whole server."
	case top >= core.Destroy:
		sentence += " That includes deleting for good."
	}
	return sentence, top.String()
}

func tokenName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if n := utf8.RuneCountInString(s); n < 1 || n > 60 || !printable(s) {
		return "", fault.Invalid("name", "Enter a name of 1 to 60 characters that says what uses it.")
	}
	return s, nil
}

func (m *Module) freeTokenName(ctx context.Context, person, name string) (string, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT name FROM iam_token WHERE person = ? AND state <> 'ended'`, person)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	taken := map[string]bool{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return "", err
		}
		taken[n] = true
	}
	free := name
	for i := 2; taken[free]; i++ {
		end := fmt.Sprintf(" %d", i)
		r := []rune(name)
		free = string(r[:min(len(r), 60-len(end))]) + end
	}
	return free, rows.Err()
}

func tokenNetworks(l []string) ([]string, error) {
	out := []string{}
	if len(l) > 50 {
		return nil, fault.Invalid("networks", "At most 50 networks are possible.")
	}
	for _, x := range l {
		x = strings.TrimSpace(x)
		p, err := netip.ParsePrefix(x)
		if err != nil {
			a, err := netip.ParseAddr(x)
			if err != nil || a.Zone() != "" {
				return nil, fault.Invalid("networks", "“"+clip(x, 50)+"” is not a network. Write it like 203.0.113.0/24.")
			}
			p = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
		}
		if s := p.Masked().String(); !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (m *Module) createToken(c *core.Ctx, in TokenIn) (out TokenMade, err error) {
	t := TokenOut{person: c.Person.ID}
	if t.Name, err = tokenName(in.Name); err != nil {
		return out, err
	}
	longest := m.k.Settings.Int("iam.longest-token-life")
	if in.Days < 1 || in.Days > longest {
		return out, fault.Invalid("days", fmt.Sprintf("A token lives for 1 to %d days.", longest)).With("most", longest)
	}
	t.Days = in.Days
	if t.Networks, err = tokenNetworks(in.Networks); err != nil {
		return out, err
	}
	if len(in.Rights) == 0 {
		return out, fault.Invalid("rights", "Choose at least one right.")
	}
	rights, wide, err := m.tokenRights(c, in.Rights)
	if err != nil {
		return out, err
	}
	if len(wide) > 0 {
		return out, fault.Spec("IAM-12-E1").WithStatus(403).With("field", "rights").With("tooWide", wide)
	}
	return m.makeToken(c, t, rights, "")
}

// makeToken stores a token and returns its secret, the only time. old is
// ended in the same step, with everything that it has made.
func (m *Module) makeToken(c *core.Ctx, t TokenOut, rights []TokenRight, old string) (out TokenMade, err error) {
	id, secret := core.NewID(), newToken()
	salt := random(saltLen)
	var hash string
	p := tokenParams
	if err := m.slow.do(c, func() { hash = p.text([]byte(secret), salt) }); err != nil {
		return out, err
	}
	rb, _ := json.Marshal(rights)
	nb, _ := json.Marshal(t.Networks)
	now := m.now()
	until := now.Add(time.Duration(t.Days) * 24 * time.Hour)
	if c.Person.Program != nil {
		// A token that makes a token gives it no more time than it has itself.
		t.parent = c.Person.Program.ID
		var end string
		if err := m.k.DB().QueryRowContext(c, `SELECT until FROM iam_token WHERE id = ?`, t.parent).Scan(&end); err != nil {
			return out, err
		}
		if x := core.ParseTime(end); x.Before(until) {
			until = x
		}
	}
	var ended []goneToken
	err = m.k.Tx(c, func(tx *sql.Tx) (err error) {
		ended = nil
		if old != "" {
			// Whoever had the old secret may have made further tokens with it.
			if ended, err = m.endIn(tx, `id = ?`, "replaced", c.Person.ID, old); err != nil {
				return err
			}
		}
		var n, same int
		if err := tx.QueryRow(`SELECT count(*), coalesce(sum(name = ?), 0) FROM iam_token WHERE person = ? AND state <> 'ended'`, t.Name, c.Person.ID).Scan(&n, &same); err != nil {
			return err
		}
		if same > 0 {
			return fault.Spec("IAM-12-E2").With("field", "name")
		}
		if n >= mostTokens {
			return fault.New(409, "IAM-TOO-MANY-TOKENS", "You already have fifty access tokens.", "Revoke one that is not used any more.")
		}
		_, err = tx.Exec(`INSERT INTO iam_token (id,person,name,hash,rights,networks,parent,days,created_at,until) VALUES (?,?,?,?,?,?,?,?,?,?)`,
			id, c.Person.ID, t.Name, hash, string(rb), string(nb), t.parent, t.Days, core.FormatTime(now), core.FormatTime(until))
		return err
	})
	if f := fault.From(err); err != nil && f.Code == "IAM-12-E2" {
		if free, ferr := m.freeTokenName(c, c.Person.ID, t.Name); ferr == nil {
			err = f.With("suggested", free)
		}
	}
	if err != nil {
		return out, err
	}
	m.tokensEnded(context.WithoutCancel(c), ended, "replaced", c.Person.Name)
	if len(ended) > 1 {
		c.Note("andMade", len(ended)-1)
	}
	l, err := m.tokensOf(c, c.Person, `id = ?`, id)
	if err != nil || len(l) != 1 {
		return out, errors.Join(err, errTokenGone)
	}
	out = TokenMade{Token: l[0], Secret: TokenWord + id + "_" + secret}
	c.Target = out.Token.object()
	c.Note("rights", rights)
	c.Note("days", t.Days)
	c.Note("until", core.FormatTime(until))
	c.Note("networks", t.Networks)
	m.tell(c.Person, "token.created", c.Target, core.Data{"rights": rights, "until": core.FormatTime(until), "by": c.Person.Name})
	return out, nil
}

func (m *Module) replaceToken(c *core.Ctx, in TokenNamed) (out TokenMade, err error) {
	l, err := m.tokensOf(c, c.Person, `id = ? AND person = ?`, in.ID, c.Person.ID)
	if err != nil {
		return out, err
	}
	if len(l) != 1 || l[0].Name != in.Name {
		return out, fault.NotFound()
	}
	t := l[0]
	rights := make([]TokenRight, 0, len(t.Rights))
	for _, r := range t.Rights {
		rights = append(rights, r.TokenRight)
	}
	// The new one is as good as one that is made now: only with rights that the
	// person still has.
	rights, wide, err := m.tokenRights(c, rights)
	if err != nil {
		return out, err
	}
	if len(wide) > 0 {
		return out, fault.Spec("IAM-12-E1").WithStatus(403).With("field", "rights").With("tooWide", wide)
	}
	t.Days = min(t.Days, m.k.Settings.Int("iam.longest-token-life"))
	t.parent = ""
	if out, err = m.makeToken(c, t, rights, in.ID); err == nil {
		c.Note("replaces", in.ID)
	}
	return out, err
}

// tokenOver closes what a token has open at this moment.
func (m *Module) tokenOver(id string) {
	m.tmu.Lock()
	delete(m.proven, id)
	m.tmu.Unlock()
	m.k.EndSession(id)
}

// tokensOf reads tokens. The rights are compared with those of the person.
func (m *Module) tokensOf(ctx context.Context, p *core.Person, where string, args ...any) ([]TokenOut, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, person, name, rights, networks, parent, coalesce((SELECT name FROM iam_token x WHERE x.id = t.parent), ''), days, created_at, until, state, paused_why, used_at, used_ip, used_by
	  FROM iam_token t WHERE state <> 'ended' AND until > ? AND `+where+` ORDER BY created_at DESC, id`, append([]any{core.FormatTime(m.now())}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TokenOut{}
	stale := m.now().Add(-time.Duration(m.k.Settings.Int("iam.unused-tokens")) * 24 * time.Hour)
	var who *core.Person
	if p != nil {
		who = lasting(p)
	}
	for rows.Next() {
		var t TokenOut
		var rights, nets string
		if err := rows.Scan(&t.ID, &t.person, &t.Name, &rights, &nets, &t.parent, &t.MadeBy, &t.Days, &t.CreatedAt, &t.Until, &t.State, &t.PausedFor, &t.UsedAt, &t.UsedFrom, &t.UsedBy); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(rights), &t.Rights), json.Unmarshal([]byte(nets), &t.Networks)); err != nil {
			return nil, err
		}
		for i := range t.Rights {
			r := &t.Rights[i]
			r.Allows = allows(r.Permission)
			r.Held = r.Permission == core.SignedIn || who == nil || m.holds(ctx, who, r.TokenRight)
		}
		last := t.UsedAt
		if last == "" {
			last = t.CreatedAt
		}
		t.Unused = core.ParseTime(last).Before(stale)
		out = append(out, t)
	}
	return out, rows.Err()
}

func (m *Module) holds(ctx context.Context, p *core.Person, r TokenRight) bool {
	if r.Scope.Kind == core.ScopeEverything {
		return m.k.Everywhere(p, r.Permission)
	}
	o, ok := scopeObject(r.Scope)
	if !ok {
		return false
	}
	places, ok := m.k.Places(ctx, p, o)
	return ok && slices.ContainsFunc(places, func(x core.Object) bool { x.Env = r.Scope.Env; return m.k.MayAt(p, r.Permission, x) })
}

type TokensIn struct {
	Person string `json:"person,omitempty"` // empty: one's own
}

func (m *Module) listTokens(c *core.Ctx, in TokensIn) ([]TokenOut, error) {
	p, err := m.whose(c, in.Person, false)
	if err != nil {
		return nil, err
	}
	if p.ID == c.Person.ID && c.Person.Program != nil {
		// The list compares with the person and not with the asking program.
		if p, err = m.Person(c, p.ID); err != nil {
			return nil, err
		}
	}
	return m.tokensOf(c, p, `person = ?`, p.ID)
}

type TokenRevoke struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Person string `json:"person,omitempty"` // empty: one's own
}

func (i TokenRevoke) Object() core.Object { return core.Object{Kind: "token", ID: i.ID, Name: i.Name} }

func (m *Module) revokeToken(c *core.Ctx, in TokenRevoke) (empty, error) {
	p, err := m.whose(c, in.Person, true)
	if err != nil {
		return empty{}, err
	}
	l, err := m.tokensOf(c, nil, `id = ? AND person = ?`, in.ID, p.ID)
	if err != nil {
		return empty{}, err
	}
	if len(l) != 1 || l[0].Name != in.Name {
		return empty{}, fault.NotFound()
	}
	if p.ID != c.Person.ID {
		c.Note("person", p.Name)
	}
	n, err := m.endTokens(c, `id = ?`, "revoked", c.Person.ID, c.Person.Name, in.ID)
	if err == nil && n > 1 {
		c.Note("andMade", n-1)
	}
	return empty{}, err
}

type goneToken struct{ id, name, person string }

// endIn ends tokens and everything that they have made themselves.
func (m *Module) endIn(tx *sql.Tx, where, why, by string, args ...any) (list []goneToken, err error) {
	//nolint:gosec // where is a constant of the callers, the values are arguments
	rows, err := tx.Query(`WITH RECURSIVE t(id) AS (SELECT id FROM iam_token WHERE state <> 'ended' AND `+where+` UNION SELECT x.id FROM iam_token x JOIN t ON x.parent = t.id)
	  SELECT i.id, i.name, i.person FROM iam_token i JOIN t ON t.id = i.id WHERE i.state <> 'ended'`, args...)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var g goneToken
		if err := rows.Scan(&g.id, &g.name, &g.person); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, g)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	for _, g := range list {
		if _, err := tx.Exec(`UPDATE iam_token SET state = 'ended', hash = '', paused_why = '', ended_at = ?, ended_why = ?, ended_by = ? WHERE id = ? AND state <> 'ended'`, core.FormatTime(m.now()), why, by, g.id); err != nil {
			return nil, err
		}
	}
	return list, nil
}

// endTokens does that and tells the people.
func (m *Module) endTokens(ctx context.Context, where, why, by, byName string, args ...any) (int, error) {
	var list []goneToken
	ctx = context.WithoutCancel(ctx)
	err := m.k.Tx(ctx, func(tx *sql.Tx) (err error) {
		list, err = m.endIn(tx, where, why, by, args...)
		return err
	})
	if err != nil {
		return 0, err
	}
	m.tokensEnded(ctx, list, why, byName)
	return len(list), nil
}

// tokensEnded closes what ended tokens have open and tells their people.
func (m *Module) tokensEnded(ctx context.Context, list []goneToken, why, byName string) {
	for _, g := range list {
		m.tokenOver(g.id)
		p, _ := m.Person(ctx, g.person)
		m.tell(p, "token.revoked", core.Object{Kind: "token", ID: g.id, Name: g.name}, core.Data{"reason": why, "by": byName})
	}
}

// releaseToken lets a paused token work again. What an emergency has paused
// needs the right for emergencies (IAM-17); a program that ignored the limits
// is released by its own person.
func (m *Module) releaseToken(c *core.Ctx, in TokenRevoke) (empty, error) {
	if c.Person.Program != nil {
		return empty{}, fault.Forbidden(emergency)
	}
	var name, person, why string
	err := m.k.DB().QueryRowContext(c, `SELECT name, person, paused_why FROM iam_token WHERE id = ? AND state = 'paused'`, in.ID).Scan(&name, &person, &why)
	if errNoRows(err) || err == nil && (name != in.Name || person != c.Person.ID && !c.MayAll(emergency)) {
		return empty{}, fault.NotFound()
	}
	if err != nil {
		return empty{}, err
	}
	if why == "emergency" && !c.MayAll(emergency) {
		return empty{}, fault.Forbidden(emergency)
	}
	_, err = m.k.Records.Exec(c, `UPDATE iam_token SET state = 'active', paused_why = '', paused_at = '' WHERE id = ? AND state = 'paused'`, in.ID)
	c.Note("pausedFor", why)
	return empty{}, err
}

// PauseToken stops a token until somebody releases it (API-05).
func (m *Module) PauseToken(ctx context.Context, id, why string) (person, name string, err error) {
	r, err := m.k.Records.Exec(ctx, `UPDATE iam_token SET state = 'paused', paused_why = ?, paused_at = ? WHERE id = ? AND state = 'active'`, why, core.FormatTime(m.now()), id)
	if err != nil {
		return "", "", err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return "", "", fault.NotFound()
	}
	m.k.EndSession(id)
	err = m.k.DB().QueryRowContext(ctx, `SELECT person, name FROM iam_token WHERE id = ?`, id).Scan(&person, &name)
	return person, name, err
}

func isToken(s string) bool {
	return len(s) == tokenLength && strings.HasPrefix(s, TokenWord) && s[len(TokenWord)+tokenID] == '_'
}

// authenticateToken is Authenticate for a program.
func (m *Module) authenticateToken(ctx context.Context, token string, meta core.Meta) (*core.Session, *core.Person, error) {
	if !isToken(token) {
		return nil, nil, errToken
	}
	if !Safe(meta) {
		return nil, nil, fault.New(403, "IAM-UNSAFE", "This address is not encrypted, so NOVA does not accept an access token here.", "Use the address with https, or the SSH tunnel.")
	}
	id, secret := token[len(TokenWord):len(TokenWord)+tokenID], token[len(TokenWord)+tokenID+1:]
	var t TokenOut
	var hash, rights, nets string
	p, err := scanPerson(m.k.DB().QueryRowContext(ctx, `SELECT `+personColumns+`, t.id, t.name, t.hash, t.rights, t.networks, t.until, t.state, t.paused_why, t.used_at, t.used_ip
	  FROM iam_token t JOIN iam_identity i ON i.id = t.person WHERE t.id = ? AND t.state <> 'ended'`, id),
		&t.ID, &t.Name, &hash, &rights, &nets, &t.Until, &t.State, &t.PausedFor, &t.UsedAt, &t.UsedFrom)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, errToken
	}
	if err != nil {
		return nil, nil, err
	}
	now := m.now()
	if p.State != "active" || !now.Before(core.ParseTime(t.Until)) {
		return nil, nil, errToken
	}
	if ok, err := m.proves(ctx, id, secret, hash, network(meta.IP)); err != nil || !ok {
		return nil, nil, errors.Join(err, errToken)
	}
	if t.State == "paused" {
		m.missed(ctx, id, now)
		return nil, nil, errTokenPaused.With("for", t.PausedFor)
	}
	var list []TokenRight
	if err := errors.Join(json.Unmarshal([]byte(rights), &list), json.Unmarshal([]byte(nets), &t.Networks)); err != nil {
		return nil, nil, err
	}
	if len(t.Networks) > 0 && !slices.ContainsFunc(t.Networks, func(s string) bool {
		x, err := netip.ParsePrefix(s)
		return err == nil && x.Contains(meta.IP.Unmap())
	}) {
		m.strayed(ctx, t, meta)
		return nil, nil, errTokenNetwork
	}
	q := p.Person
	q.Program, q.Limit = &core.Program{ID: t.ID, Name: t.Name}, make([]core.Grant, 0, len(list))
	for _, r := range list {
		q.Limit = append(q.Limit, core.Grant{ID: t.ID, Permission: r.Permission, Scope: r.Scope, Until: core.ParseTime(t.Until), By: p.Name})
	}
	m.used(ctx, &p.Person, t, meta, now)
	return &core.Session{ID: t.ID, PersonID: p.ID, Program: true}, &q, nil
}

// proves compares the secret. See the beginning of this file.
func (m *Module) proves(ctx context.Context, id, secret, hash string, from netip.Prefix) (bool, error) {
	sum := digest(secret)
	known := func() bool {
		m.tmu.Lock()
		defer m.tmu.Unlock()
		k := m.proven[id]
		return k != nil && subtle.ConstantTimeCompare(k, sum) == 1
	}
	if known() {
		return true, nil
	}
	// A program that begins with many requests at once is checked slowly once.
	m.tmu.Lock()
	line := m.proving[id]
	if line == nil {
		line = make(chan struct{}, 1)
		if len(m.proving) > 1000 {
			clear(m.proving)
		}
		m.proving[id] = line
	}
	m.tmu.Unlock()
	select {
	case line <- struct{}{}:
		defer func() { <-line }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	if known() {
		return true, nil
	}
	if !m.tries.allow(id+" "+from.String(), m.tick()) {
		return false, fault.New(429, "TOO-MANY", "Too many requests with a wrong access token.", "Check the token and wait a minute.").With("wait", 60)
	}
	p, salt, key, err := parseHash(hash)
	if err != nil {
		return false, err
	}
	ok := false
	if err := m.slow.do(ctx, func() { ok = subtle.ConstantTimeCompare(p.key([]byte(secret), salt), key) == 1 }); err != nil || !ok {
		return false, err
	}
	m.tmu.Lock()
	m.proven[id] = sum
	m.tmu.Unlock()
	return true, nil
}

// used notes the last use at most once a minute, and every new network in the
// audit log.
func (m *Module) used(ctx context.Context, p *core.Person, t TokenOut, meta core.Meta, now time.Time) {
	ip := ipText(meta.IP)
	if t.UsedFrom == ip && now.Sub(core.ParseTime(t.UsedAt)).Abs() < time.Minute {
		return
	}
	ctx = context.WithoutCancel(ctx)
	net := network(meta.IP).String()
	by := "A program"
	if strings.HasPrefix(meta.Agent, core.Companion) {
		by = "The companion"
	}
	fresh := false
	err := m.k.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE iam_token SET used_at = ?, used_ip = ?, used_by = ? WHERE id = ? AND state <> 'ended'`, core.FormatTime(now), ip, by, t.ID); err != nil {
			return err
		}
		r, err := tx.Exec(`INSERT INTO iam_token_network SELECT ?1, ?2, ?3 WHERE (SELECT count(*) FROM iam_token_network WHERE token = ?1) < ?4 ON CONFLICT DO NOTHING`, t.ID, net, core.FormatTime(now), tokenSeen)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		fresh = n == 1
		return err
	})
	if err != nil {
		m.k.Log.Warn("the use of an access token could not be stored", "err", err)
		return
	}
	if fresh {
		if err := m.k.Audit.System(ctx, "iam.token.network", "IAM-12", t.object(), core.Data{"network": net, "person": p.Name, "mode": mode(meta)}); err != nil {
			m.k.Log.Error("the use of an access token could not be recorded", "err", err)
		}
	}
}

// strayed records a right secret from a wrong network, which means that
// somebody else has it. Once an hour for each network is enough.
func (m *Module) strayed(ctx context.Context, t TokenOut, meta core.Meta) {
	net := network(meta.IP).String()
	m.tmu.Lock()
	key := t.ID + " " + net
	last, seen := m.stray[key]
	now := m.tick()
	if len(m.stray) > 1000 {
		clear(m.stray)
	}
	m.stray[key] = now
	m.tmu.Unlock()
	if seen && now-last < time.Hour {
		return
	}
	if err := m.k.Audit.System(context.WithoutCancel(ctx), "iam.token.strayed", "IAM-12", t.object(), core.Data{"network": net, "mode": mode(meta)}); err != nil {
		m.k.Log.Error("the misuse of an access token could not be recorded", "err", err)
	}
}

// sweepTokens ends tokens whose time is over and forgets old ones.
func (m *Module) sweepTokens(ctx context.Context, now time.Time) {
	// Looking first keeps the disk quiet: this runs all day.
	var n int
	old := core.FormatTime(now.Add(-tokenKept))
	if m.k.DB().QueryRowContext(ctx, `SELECT count(*) FROM iam_token WHERE state <> 'ended' AND until <= ? OR state = 'ended' AND ended_at < ?`, core.FormatTime(now), old).Scan(&n) != nil || n == 0 {
		return
	}
	if _, err := m.endTokens(ctx, `until <= ?`, "expired", "", "", core.FormatTime(now)); err != nil {
		m.k.Log.Warn("access tokens could not be ended", "err", err)
	}
	if _, err := m.k.Records.Exec(ctx, `DELETE FROM iam_token WHERE state = 'ended' AND ended_at < ?`, old); err != nil {
		m.k.Log.Warn("old access tokens could not be removed", "err", err)
	}
}

// tokensGone closes the tokens that the database has ended together with a
// person.
func (m *Module) tokensGone(ctx context.Context, p *core.Person, person, why string) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, name FROM iam_token WHERE person = ? AND ended_why = 'person'`, person)
	if err != nil {
		m.k.Log.Warn("the tokens of a person could not be read", "err", err)
		return
	}
	var l []core.Object
	for rows.Next() {
		o := core.Object{Kind: "token"}
		if rows.Scan(&o.ID, &o.Name) == nil {
			l = append(l, o)
		}
	}
	rows.Close()
	for _, o := range l {
		m.tokenOver(o.ID)
		if _, err := m.k.Records.Exec(ctx, `UPDATE iam_token SET ended_why = ? WHERE id = ?`, why, o.ID); err != nil {
			m.k.Log.Warn("the end of a token could not be noted", "err", err)
		}
		m.tell(p, "token.revoked", o, core.Data{"reason": why})
	}
}
