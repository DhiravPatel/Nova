package prm

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/mail"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-webauthn/webauthn/protocol"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/prm/prmapi"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

// An invitation says what should happen. Nothing exists before it is accepted:
// no identity and no Linux account (PRM-01).

const mostInvitations = 50

// newAccount is as strict as the helper, which decides in the end.
var newAccount = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,30}$`)

var (
	// errLink is one answer for every link that does not work, so that nobody
	// learns whether it ever did.
	errLink   = fault.Spec("PRM-01-E1").WithStatus(410)
	errVoid   = fault.New(409, "PRM-INVITE-VOID", "Whoever invited you may no longer give this access.", "Ask for a new invitation.")
	errLogin  = fault.New(409, "PRM-LOGIN-TAKEN", "Somebody else already uses this user name.", "Choose another one.").With("field", "login")
	errUnsafe = fault.New(403, "INS-UNSAFE", "This address is not encrypted, so nobody can join here.", "Open NOVA through the SSH tunnel.")
)

type AccountIn struct {
	How  string `json:"how"`
	Name string `json:"name,omitempty"`
}

type Invitation struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Email       string       `json:"email,omitempty"`
	By          string       `json:"by"`
	Role        string       `json:"role"`
	Scope       core.Scope   `json:"scope"`
	Except      []core.Scope `json:"except"`
	AccessUntil string       `json:"accessUntil,omitempty"`
	Account     AccountIn    `json:"account"`
	CreatedAt   string       `json:"createdAt"`
	Until       string       `json:"until"`
	OpenedAt    string       `json:"openedAt,omitempty"`
	State       string       `json:"state"`
	Person      string       `json:"person,omitempty"`

	giver string
	token []byte
}

func (i *Invitation) object() core.Object {
	return core.Object{Kind: "invitation", ID: i.ID, Name: i.Name}
}

func (i *Invitation) late(now time.Time) bool { return !now.Before(core.ParseTime(i.Until)) }

type InviteIn struct {
	Name        string       `json:"name"`
	Email       string       `json:"email,omitempty"`
	Role        string       `json:"role"`
	Scope       core.Scope   `json:"scope"`
	Except      []core.Scope `json:"except,omitempty"`
	AccessUntil string       `json:"accessUntil,omitempty"`
	Account     AccountIn    `json:"account"`
	Hours       int          `json:"hours"`
}

func (i InviteIn) Object() core.Object {
	return core.Object{Kind: "invitation", Name: strings.TrimSpace(i.Name)}
}

type InvitationIn struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Hours int    `json:"hours,omitempty"`
}

func (i InvitationIn) Object() core.Object {
	return core.Object{Kind: "invitation", ID: i.ID, Name: i.Name}
}

type Invited struct {
	Invitation Invitation `json:"invitation"`
	Token      string     `json:"token"`
	Extended   bool       `json:"extended"`
	Tunnel     bool       `json:"tunnel"`
}

type Standard struct {
	Role  string `json:"role"`
	Hours int    `json:"hours"`
}

type Invitations struct {
	Invitations []Invitation `json:"invitations"`
	Tunnel      bool         `json:"tunnel"`
	Mail        bool         `json:"mail"`
	Standard    Standard     `json:"standard"`
}

const inviteColumns = `id, name, email, role, scope, except_for, access_until, how, account, created_at, until, opened_at, state, by_id, by_name, person, token`

type query interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func invitations(ctx context.Context, q query, tail string, args ...any) ([]Invitation, error) {
	rows, err := q.QueryContext(ctx, `SELECT `+inviteColumns+` FROM prm_invitation `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Invitation{}
	for rows.Next() {
		i := Invitation{Except: []core.Scope{}}
		var scope, except string
		if err := rows.Scan(&i.ID, &i.Name, &i.Email, &i.Role, &scope, &except, &i.AccessUntil, &i.Account.How, &i.Account.Name, &i.CreatedAt, &i.Until, &i.OpenedAt, &i.State, &i.giver, &i.By, &i.Person, &i.token); err != nil {
			return nil, err
		}
		if err := errors.Join(json.Unmarshal([]byte(scope), &i.Scope), json.Unmarshal([]byte(except), &i.Except)); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func (m *Module) registerInvites() {
	core.Handle(m.k, core.Action{Name: "prm.invites.list", Feature: "PRM-01", Risk: core.View}, m.invites)
	core.Handle(m.k, core.Action{Name: "prm.invite.make", Feature: "PRM-01", Secret: true}, m.invite)
	core.Handle(m.k, core.Action{Name: "prm.invite.again", Feature: "PRM-01", Secret: true}, m.inviteAgain)
	core.Handle(m.k, core.Action{Name: "prm.invite.withdraw", Feature: "PRM-01", Risk: core.Change}, m.inviteWithdraw)
	// The kernel records nothing here, because strangers could fill the audit
	// log. Whoever holds a link is recorded below.
	act := func(name string) core.Action {
		return core.Action{Name: name, Feature: "PRM-01", Permission: core.Public, Risk: core.View, Finish: true}
	}
	core.Handle(m.k, act("prm.invite.open"), m.inviteOpen)
	core.Handle(m.k, act("prm.invite.passkey"), m.inviteKey)
	core.Handle(m.k, act("prm.invite.app"), m.inviteApp)
	core.Handle(m.k, act("prm.invite.accept"), m.inviteAccept)
	core.Handle(m.k, act("prm.invite.decline"), m.inviteDecline)
}

func (m *Module) tunnel(meta core.Meta) bool { return m.iam.Server(meta).Mode == "tunnel" }

func (m *Module) invites(c *core.Ctx, _ struct{}) (out Invitations, err error) {
	if out.Invitations, err = invitations(c, m.k.DB(), `ORDER BY state <> 'open', created_at DESC, id LIMIT 200`); err != nil {
		return out, err
	}
	for i := range out.Invitations {
		if x := &out.Invitations[i]; x.State == "open" && x.late(m.now()) {
			x.State = "expired"
		}
	}
	out.Tunnel = m.tunnel(c.Meta)
	out.Standard = Standard{m.k.Settings.String(setRole), m.k.Settings.Int(setLife)}
	return out, nil
}

func newToken() (string, []byte) {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // never fails
	s := base64.RawURLEncoding.EncodeToString(b)
	h := sha256.Sum256([]byte(s))
	return s, h[:]
}

// free finds a name for a Linux account that nobody has.
func (m *Module) free(want string) (string, error) {
	all, err := m.sys.All()
	if err != nil {
		return "", err
	}
	taken := func(n string) bool {
		return slices.ContainsFunc(all, func(a accounts.Account) bool { return a.Name == n })
	}
	for i := range 1000 {
		n := want
		if i > 0 {
			end := strconv.Itoa(i + 1)
			n = want[:min(len(want), 30-len(end))] + end
		}
		if !taken(n) {
			return n, nil
		}
	}
	return "", errors.New("no free name for an account")
}

// slug makes the name of an account out of the name of a person.
func slug(name string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(name), " ")
	first, _, _ = strings.Cut(first, "@")
	s := strings.Trim(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return -1
	}, strings.ToLower(first)), "-0123456789")
	if s = s[:min(len(s), 28)]; !newAccount.MatchString(s) || strings.HasPrefix(s, "nova") {
		return "person"
	}
	return s
}

// login suggests a user name.
func login(i Invitation) string {
	if i.Email != "" {
		return i.Email
	}
	return slug(i.Name)
}

func (m *Module) inviteAccount(c *core.Ctx, in AccountIn, name, role string) (AccountIn, error) {
	switch in.How {
	case "none":
		return AccountIn{How: in.How}, nil
	case "new":
		want := in.Name
		if want == "" {
			var err error
			want, err = m.free(slug(name))
			return AccountIn{How: in.How, Name: want}, err
		}
		if !newAccount.MatchString(want) || strings.HasPrefix(want, "nova") {
			return in, fault.Invalid("account", "Use small letters, digits, dashes and underscores, and begin with a letter.")
		}
		n, err := m.free(want)
		if err == nil && n != want {
			err = fault.Spec("PRM-01-E2").WithStatus(409).With("field", "account").With("suggested", n)
		}
		return AccountIn{How: in.How, Name: want}, err
	case "existing":
		a, err := m.Check(c, in.Name)
		if err != nil {
			return in, err
		}
		return AccountIn{How: in.How, Name: a.Name}, m.usable(c, a, role)
	}
	return in, fault.Invalid("account", "Choose what happens with the Linux account.")
}

// usable refuses an account that somebody else has, or that is stronger than
// the role.
func (m *Module) usable(ctx context.Context, a Account, role string) error {
	who, err := m.iam.AccountUser(ctx, m.k.DB(), a.Name, "")
	switch {
	case err != nil:
		return err
	case who != "":
		return iam.AccountTaken(who)
	case len(a.FullControl) > 0 && role != "Administrator":
		return fault.Spec("PRM-02-E1").With("field", "account")
	}
	return nil
}

func email(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" {
		return "", nil
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || len(s) > 200 {
		return "", fault.Invalid("email", "This is not an email address.")
	}
	return s, nil
}

func (m *Module) invite(c *core.Ctx, in InviteIn) (out Invited, err error) {
	i := Invitation{ID: core.NewID(), By: c.Person.Name, giver: c.Person.ID, State: "open", CreatedAt: core.FormatTime(m.now()), Except: []core.Scope{}}
	if i.Name, err = iam.TidyName(in.Name); err != nil {
		return out, err
	}
	if i.Email, err = email(in.Email); err != nil {
		return out, err
	}
	if in.Hours < 1 || in.Hours > 336 {
		return out, fault.Invalid("hours", "An invitation works for 1 hour to 14 days.")
	}
	until, err := m.end(in.AccessUntil, "accessUntil")
	if err != nil {
		return out, err
	}
	if in.Role == "" {
		return out, fault.Invalid("role", "Choose a role.")
	}
	g, err := m.wish(c, in.Role, "", in.Scope, in.Except, until)
	if err != nil {
		return out, err
	}
	if _, err := m.given(c, g); err != nil {
		return out, err
	}
	i.Role, i.Scope, i.Except, i.AccessUntil = g.Role, g.Scope, append(i.Except, g.Except...), stamp(g.Until)
	if i.Account, err = m.inviteAccount(c, in.Account, i.Name, i.Role); err != nil {
		return out, err
	}
	i.Until = core.FormatTime(m.now().Add(time.Duration(in.Hours) * time.Hour))
	out.Token, i.token = newToken()
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		open, err := invitations(c, tx, `WHERE state = 'open' ORDER BY created_at`)
		if err != nil {
			return err
		}
		// The same person is invited once: the new wish takes the place of the
		// earlier one, whose link stops.
		at := slices.IndexFunc(open, func(x Invitation) bool {
			return i.Email != "" && x.Email == i.Email || i.Email == "" && x.Email == "" && strings.EqualFold(x.Name, i.Name)
		})
		if out.Extended = at >= 0; out.Extended {
			i.ID = open[at].ID
		} else if len(open) >= mostInvitations {
			return fault.New(409, "PRM-INVITES-FULL", "There are already 50 open invitations.", "Withdraw one that is not needed any more.").With("most", mostInvitations)
		}
		return store(tx, i)
	})
	if err != nil {
		return out, err
	}
	m.invited(c, i)
	out.Invitation, out.Tunnel = i, m.tunnel(c.Meta)
	return out, nil
}

func store(tx *sql.Tx, i Invitation) error {
	scope, _ := json.Marshal(i.Scope)
	except, _ := json.Marshal(i.Except)
	_, err := tx.Exec(`INSERT INTO prm_invitation (`+inviteColumns+`) VALUES (?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,'',?12,?13,?14,'',?15)
	  ON CONFLICT(id) DO UPDATE SET name=?2, email=?3, role=?4, scope=?5, except_for=?6, access_until=?7, how=?8, account=?9, created_at=?10, until=?11, opened_at='', ended_at='', state=?12, by_id=?13, by_name=?14, token=?15`,
		i.ID, i.Name, i.Email, i.Role, string(scope), string(except), i.AccessUntil, i.Account.How, i.Account.Name, i.CreatedAt, i.Until, i.State, i.giver, i.By, i.token)
	return err
}

func (m *Module) invited(c *core.Ctx, i Invitation) {
	c.Target = i.object()
	c.Note("role", i.Role)
	c.Note("scope", i.Scope)
	c.Note("until", i.Until)
	c.Note("account", i.Account)
	c.Emit("person.invited", core.Data{"role": i.Role, "scope": i.Scope, "until": i.Until})
}

func (m *Module) invitation(ctx context.Context, id, name string) (Invitation, error) {
	l, err := invitations(ctx, m.k.DB(), `WHERE id = ?`, id)
	if err != nil {
		return Invitation{}, err
	}
	if len(l) != 1 || l[0].Name != name {
		return Invitation{}, fault.NotFound()
	}
	return l[0], nil
}

// inviteAgain makes a new link for what was wished before. Whoever does it
// answers for it, so their rights are checked.
func (m *Module) inviteAgain(c *core.Ctx, in InvitationIn) (out Invited, err error) {
	i, err := m.invitation(c, in.ID, in.Name)
	if err != nil {
		return out, err
	}
	if i.State != "open" && i.State != "expired" {
		return out, fault.New(409, "PRM-INVITE-OVER", "This invitation is over.", "Invite the person anew.")
	}
	if in.Hours == 0 {
		in.Hours = m.k.Settings.Int(setLife)
	}
	if in.Hours < 1 || in.Hours > 336 {
		return out, fault.Invalid("hours", "An invitation works for 1 hour to 14 days.")
	}
	until, err := m.end(i.AccessUntil, "accessUntil")
	if err != nil {
		return out, err
	}
	g, err := m.wish(c, i.Role, "", i.Scope, i.Except, until)
	if err != nil {
		return out, err
	}
	if _, err := m.given(c, g); err != nil {
		return out, err
	}
	i.State, i.By, i.giver, i.OpenedAt, i.CreatedAt = "open", c.Person.Name, c.Person.ID, "", core.FormatTime(m.now())
	i.Until = core.FormatTime(m.now().Add(time.Duration(in.Hours) * time.Hour))
	out.Token, i.token = newToken()
	if err := m.k.Tx(c, func(tx *sql.Tx) error { return store(tx, i) }); err != nil {
		return out, err
	}
	m.invited(c, i)
	out.Invitation, out.Extended, out.Tunnel = i, true, m.tunnel(c.Meta)
	return out, nil
}

// over closes an open invitation inside a step.
func over(tx *sql.Tx, i Invitation, state string, now time.Time) (bool, error) {
	r, err := tx.Exec(`UPDATE prm_invitation SET state = ?, token = NULL, ended_at = ? WHERE id = ? AND state = 'open' AND token = ?`, state, core.FormatTime(now), i.ID, i.token)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}

func (m *Module) inviteWithdraw(c *core.Ctx, in InvitationIn) (Invitation, error) {
	i, err := m.invitation(c, in.ID, in.Name)
	if err != nil {
		return i, err
	}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		ok, err := over(tx, i, "withdrawn", m.now())
		if err == nil && !ok {
			err = fault.New(409, "PRM-INVITE-OVER", "This invitation is over.", "Look at the list again.")
		}
		return err
	})
	if err != nil {
		return i, err
	}
	i.State = "withdrawn"
	c.Emit("person.invited", core.Data{"role": i.Role, "scope": i.Scope, "until": "", "change": i.State})
	m.settle(c, "invite:"+i.ID, c.Person.Name)
	return i, nil
}

// Before the sign-in.

type TokenIn struct {
	Token string `json:"token"`
}

// linked finds the invitation behind a link. The link holds 256 random bits, so
// it cannot be guessed, and the records hold only its hash.
func (m *Module) linked(c *core.Ctx, token string) (Invitation, error) {
	if !iam.Safe(c.Meta) {
		return Invitation{}, errUnsafe
	}
	if len(token) != 43 {
		return Invitation{}, errLink
	}
	h := sha256.Sum256([]byte(token))
	l, err := invitations(c, m.k.DB(), `WHERE token = ? AND state = 'open'`, h[:])
	if err != nil {
		return Invitation{}, err
	}
	if len(l) != 1 || l[0].late(m.now()) || l[0].AccessUntil != "" && !m.now().Before(core.ParseTime(l[0].AccessUntil)) {
		return Invitation{}, errLink
	}
	return l[0], nil
}

// still checks again what the inviter may give, because their own rights can
// have changed since.
func (m *Module) still(ctx context.Context, i Invitation) (core.Grant, error) {
	giver, err := m.iam.Person(ctx, i.giver)
	if err != nil {
		return core.Grant{}, errVoid
	}
	g, ok := m.fit(ctx, giver, core.Grant{Role: i.Role, Scope: i.Scope, Except: i.Except, Until: core.ParseTime(i.AccessUntil)})
	if !ok || !m.k.Everywhere(giver, manage) {
		return g, errVoid
	}
	return g, nil
}

type InviteOut struct {
	By          string       `json:"by"`
	ServerName  string       `json:"serverName"`
	Name        string       `json:"name"`
	Login       string       `json:"login"`
	Role        string       `json:"role"`
	Scope       core.Scope   `json:"scope"`
	ProjectName string       `json:"projectName,omitempty"`
	Permissions []Permission `json:"permissions"`
	AccessUntil string       `json:"accessUntil,omitempty"`
	Until       string       `json:"until"`
	Account     AccountIn    `json:"account"`
	Passkeys    bool         `json:"passkeys"`
	Shortest    int          `json:"shortest"`
}

func (m *Module) inviteOpen(c *core.Ctx, in TokenIn) (out InviteOut, err error) {
	i, err := m.linked(c, in.Token)
	if err != nil {
		return out, err
	}
	g, err := m.still(c, i)
	if err != nil {
		return out, err
	}
	out = InviteOut{By: i.By, ServerName: m.iam.Server(c.Meta).Name, Name: i.Name, Login: login(i), Role: i.Role, Scope: i.Scope, Permissions: contents(i.Role, ""),
		AccessUntil: stamp(g.Until), Until: i.Until, Account: i.Account, Passkeys: iam.PasskeysPossible(c.Meta), Shortest: m.k.Settings.Int("iam.shortest-password")}
	if o, ok := object(i.Scope); ok && i.Scope.Kind != core.ScopeFolder {
		if l, ok := m.k.Places(c, nil, o); ok && len(l) > 0 {
			out.Scope.Name = l[0].Name
			if j := slices.IndexFunc(m.projects(), func(p core.Object) bool { return p.ID == l[0].Project }); j >= 0 {
				out.ProjectName = m.projects()[j].Name
			}
		}
	}
	if i.OpenedAt != "" {
		return out, nil
	}
	r, err := m.k.Records.Exec(c, `UPDATE prm_invitation SET opened_at = ? WHERE id = ? AND token = ? AND opened_at = ''`, core.FormatTime(m.now()), i.ID, i.token)
	if err != nil {
		return out, err
	}
	if n, _ := r.RowsAffected(); n == 1 {
		m.tell(c, i.giver, dsk.Note{Cause: "invite:" + i.ID, Kind: dsk.KindNews, Severity: dsk.Info, Object: i.object(),
			Title: "The invitation for " + i.Name + " was opened.", Body: "If that was not the right person, withdraw it.",
			Actions: []dsk.NoteAction{{Label: "Withdraw invitation", Action: "prm.invite.withdraw", Input: InvitationIn{ID: i.ID, Name: i.Name}}}})
	}
	return out, nil
}

type JoinIn struct {
	Token string `json:"token"`
	Name  string `json:"name"`
	Login string `json:"login"`
}

type JoinKey struct {
	Flow    string                                       `json:"flow"`
	Passkey *protocol.PublicKeyCredentialCreationOptions `json:"passkey"`
}

// joining checks the link and both names.
func (m *Module) joining(c *core.Ctx, in JoinIn) (i Invitation, name, user string, err error) {
	if i, err = m.linked(c, in.Token); err != nil {
		return i, "", "", err
	}
	if name, err = iam.TidyName(in.Name); err != nil {
		return i, "", "", err
	}
	if user, err = iam.TidyLogin(in.Login); err != nil {
		return i, "", "", err
	}
	taken, err := m.iam.LoginTaken(c, m.k.DB(), user)
	if err == nil && taken {
		err = errLogin
	}
	return i, name, user, err
}

func flowOf(i Invitation) string { return "invitation " + string(i.token) }

func (m *Module) inviteKey(c *core.Ctx, in JoinIn) (out JoinKey, err error) {
	i, name, user, err := m.joining(c, in)
	if err != nil {
		return out, err
	}
	out.Flow, out.Passkey, err = m.iam.BeginKey(c, flowOf(i), user, name, iam.NewHandle(), nil)
	return out, err
}

// pendingApps keeps secrets of apps that are being set up. Only somebody with a
// link gets here.
type pendingApps struct {
	mu sync.Mutex
	m  map[string]pendingApp
}

type pendingApp struct {
	owner  string
	secret []byte
	at     time.Time // with the clock that nobody can set
}

const appLife = 30 * time.Minute

func (m *Module) inviteApp(c *core.Ctx, in JoinIn) (out iam.AppSetup, err error) {
	i, _, user, err := m.joining(c, in)
	if err != nil {
		return out, err
	}
	secret, out, err := m.iam.NewAppSecret(c.Meta, user)
	if err != nil {
		return out, err
	}
	out.ID, out.ExpiresAt = core.NewID(), core.FormatTime(m.now().Add(appLife))
	m.apps.mu.Lock()
	defer m.apps.mu.Unlock()
	if m.apps.m == nil {
		m.apps.m = map[string]pendingApp{}
	}
	mine := 0
	for k, v := range m.apps.m {
		if time.Since(v.at) > appLife {
			delete(m.apps.m, k)
		} else if v.owner == flowOf(i) {
			mine++
		}
	}
	if mine >= 10 {
		return iam.AppSetup{}, fault.New(429, "INS-TOO-MANY-STARTED", "The set-up was started too often.", "Wait half an hour, or ask for a new invitation.")
	}
	m.apps.m[out.ID] = pendingApp{flowOf(i), secret, time.Now()}
	return out, nil
}

type AcceptIn struct {
	JoinIn
	// Either a passkey, with a password for emergencies if wanted ...
	Flow    string          `json:"flow,omitempty"`
	Passkey json.RawMessage `json:"passkey,omitempty"`
	// ... or a password with an app.
	Password string `json:"password,omitempty"`
	App      string `json:"app,omitempty"`
	AppCode  string `json:"appCode,omitempty"`
}

type AcceptOut struct {
	RecoveryCodes []string `json:"recoveryCodes"`
	Account       string   `json:"account"`
	Password      bool     `json:"password"`
}

// method proves the way in which the new person will sign in.
func (m *Module) method(c *core.Ctx, i Invitation, in AcceptIn, o *iam.NewOwner) (name string, err error) {
	if in.Password != "" {
		if err := m.iam.CheckPassword(in.Password, m.iam.Server(c.Meta).Name, o.Login, o.Name, i.Account.Name); err != nil {
			return "", err
		}
	}
	if len(in.Passkey) == 0 {
		if in.Password == "" {
			return "", fault.Invalid("password", "Enter a password, or use a passkey.")
		}
		m.apps.mu.Lock()
		a, ok := m.apps.m[in.App]
		m.apps.mu.Unlock()
		if !ok || a.owner != flowOf(i) || time.Since(a.at) > appLife {
			return "", fault.Spec("IAM-03-E2")
		}
		if o.Step, err = m.iam.CheckNewApp(a.secret, in.AppCode); err != nil {
			return "", err
		}
		o.Secret, o.Handle = a.secret, iam.NewHandle()
	}
	// Slow work before the last check of the device, because its answer can be
	// used once only.
	if o.Codes, err = m.iam.NewCodes(c); err != nil {
		return "", err
	}
	if in.Password != "" {
		if o.Hash, err = m.iam.HashPassword(c, in.Password); err != nil {
			return "", err
		}
	}
	if len(in.Passkey) == 0 {
		return "app", nil
	}
	if o.Key, err = m.iam.FinishKey(c, flowOf(i), in.Flow, "First passkey", in.Passkey); err != nil {
		return "", err
	}
	o.Handle = o.Key.Handle
	return "passkey", nil
}

func (m *Module) inviteAccept(c *core.Ctx, in AcceptIn) (out AcceptOut, err error) {
	c.Action.Risk = core.Critical // for the audit log
	// One at a time: an account is made on the way, and only one can win.
	m.accept.Lock()
	defer m.accept.Unlock()
	i, name, user, err := m.joining(c, in.JoinIn)
	if err != nil {
		return out, err
	}
	g, err := m.still(c, i)
	if err != nil {
		return out, err
	}
	o := iam.NewOwner{Name: name, Login: user, Grants: []iam.Right{{Grant: g, GivenBy: i.giver}}}
	method, err := m.method(c, i, in, &o)
	if err != nil {
		return out, err
	}
	c.Target = i.object()
	facts := core.Data{"name": name, "role": i.Role, "scope": i.Scope, "inviter": i.By, "method": method, "account": i.Account}
	if err := c.Record("intent", facts); err != nil {
		return out, fault.New(503, "AUDIT", "NOVA cannot write its audit log, so this action was not carried out.", "Ask the person who invited you.")
	}
	made, err := m.joinAccount(c, i, &o)
	if err == nil {
		err = m.k.Tx(c, func(tx *sql.Tx) error {
			if taken, err := m.iam.LoginTaken(c, tx, user); err != nil || taken {
				return errors.Join(err, errLogin)
			}
			who, err := m.iam.AccountUser(c, tx, o.Account, "")
			if err != nil {
				return err
			}
			if o.Account != "" && who != "" {
				return iam.AccountTaken(who)
			}
			if o.Person, err = m.iam.StoreOwner(tx, o); err != nil {
				return err
			}
			// Whoever is stored first wins: the link is gone for the second.
			r, err := tx.Exec(`UPDATE prm_invitation SET state = 'accepted', token = NULL, ended_at = ?, person = ? WHERE id = ? AND state = 'open' AND token = ?`, core.FormatTime(m.now()), o.Person, i.ID, i.token)
			if err != nil {
				return err
			}
			if n, err := r.RowsAffected(); err != nil || n != 1 {
				return errors.Join(err, errLink)
			}
			return nil
		})
	}
	if err != nil {
		if made {
			// The account stays, because nothing is deleted, but it is closed.
			if lerr := m.lock(m.k.System(c, "prm.invite.accept", "PRM-01"), o.Account, i.ID); lerr != nil {
				m.k.Log.Error("a new account could not be locked again", "account", o.Account, "err", lerr)
			}
		}
		_ = c.Record("failed", core.Data{"error": fault.From(err).Code})
		return out, err
	}
	m.apps.mu.Lock()
	delete(m.apps.m, in.App)
	m.apps.mu.Unlock()
	p, err := m.iam.SignInOwner(c, o.Person, "invitation")
	if p != nil {
		c.Person = p
	}
	facts["person"], facts["account"], facts["fullControl"] = o.Person, o.Account, o.Full
	if rerr := c.Record("done", facts); rerr != nil {
		m.k.Log.Error("an accepted invitation could not be recorded", "err", rerr)
	}
	m.k.Emit("person.joined", person(o.Person, name), core.Data{"person": o.Person, "account": o.Account, "by": i.By})
	m.settle(c, "invite:"+i.ID, "")
	m.tell(c, i.giver, dsk.Note{Kind: dsk.KindNews, Severity: dsk.Success, Object: person(o.Person, name), Title: name + " has accepted your invitation."})
	if err != nil {
		// The person exists. Only the first session is missing.
		return out, fault.Spec("INS-05-E4")
	}
	return AcceptOut{RecoveryCodes: o.Codes.Plain, Account: o.Account, Password: o.Hash != ""}, nil
}

// joinAccount makes or checks the Linux account of a new person.
func (m *Module) joinAccount(c *core.Ctx, i Invitation, o *iam.NewOwner) (made bool, err error) {
	name := i.Account.Name
	if i.Account.How == "none" || i.Account.How == "new" && m.k.Dirs.Dev && m.sys == accounts.Here() {
		return false, nil // in development no account can be made
	}
	s := m.k.System(c, "prm.invite.accept", "PRM-01")
	if i.Account.How == "new" {
		// The name can have been taken since; then the nearest free one is used.
		if name, err = m.free(name); err != nil {
			return false, err
		}
		if _, err := core.Call[prmapi.Created](s, s.Helper(), prmapi.OpCreate, prmapi.CreateIn{Name: name, Full: strings.NewReplacer(":", " ", ",", " ", "=", " ").Replace(o.Name)}); err != nil {
			return false, err
		}
		made, o.Account = true, name
	}
	a, err := m.Check(s, name)
	if err != nil {
		return made, err
	}
	o.Account, o.Full = a.Name, a.FullControl
	return made, m.usable(c, a, i.Role)
}

func (m *Module) inviteDecline(c *core.Ctx, in TokenIn) (struct{}, error) {
	i, err := m.linked(c, in.Token)
	if err != nil {
		return struct{}{}, err
	}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		ok, err := over(tx, i, "declined", m.now())
		if err == nil && !ok {
			err = errLink
		}
		return err
	})
	if err != nil {
		return struct{}{}, err
	}
	c.Target = i.object()
	_ = c.Record("done", core.Data{"inviter": i.By})
	m.k.Emit("person.invited", i.object(), core.Data{"role": i.Role, "scope": i.Scope, "until": "", "change": "declined"})
	m.settle(c, "invite:"+i.ID, "")
	m.tell(c, i.giver, dsk.Note{Kind: dsk.KindNews, Severity: dsk.Info, Object: i.object(), Title: "The invitation for " + i.Name + " was declined.", Body: "Somebody else may have received the link."})
	return struct{}{}, nil
}
