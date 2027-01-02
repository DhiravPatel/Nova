package git

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/run"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/worker/git"
)

// Connections with code hosts (GIT-02). The private half of a key is made
// here, lies encrypted in the secret store, and goes to the worker only for the
// length of one call. No answer, event or record holds it.

const (
	deployKey = "deploy-key"
	ownKey    = "personal-key"
	token     = "token"
	app       = "app"

	pending = "pending"
	ready   = "ready"
	removed = "removed"

	hostsMost = 200
)

// Host is a connection.
type Host struct {
	ID      string `json:"id"`
	Host    string `json:"host"`
	Kind    string `json:"kind"`
	State   string `json:"state"`
	Person  string `json:"person"`
	Project string `json:"project,omitempty"`
	spec
	secret string
}

type spec struct {
	// Service is the program of the host: github, gitlab, gitea, bitbucket or "".
	Service string `json:"service"`
	Write   bool   `json:"write"`
	Name    string `json:"name,omitempty"`
	// Address of the repository with which it is tested; a deploy key counts
	// only for its path.
	Address string `json:"address"`
	Path    string `json:"path"`
	User    string `json:"user,omitempty"`
	Public  string `json:"public,omitempty"`
	Print   string `json:"print,omitempty"`
	CA      string `json:"ca,omitempty"`
	Client  string `json:"client,omitempty"`
	Renew   string `json:"renew,omitempty"` // where the second half of an approval is kept
	Ends    string `json:"ends,omitempty"`

	CreatedAt string `json:"createdAt"`
	TestedAt  string `json:"testedAt,omitempty"`
	RemovedAt string `json:"removedAt,omitempty"`
	Branches  int    `json:"branches"`
}

// HostView is what a person sees.
type HostView struct {
	ID          string `json:"id"`
	Host        string `json:"host"`
	Kind        string `json:"kind"`
	State       string `json:"state"`
	Service     string `json:"service"`
	Write       bool   `json:"write"`
	Name        string `json:"name"`
	Mine        bool   `json:"mine"`
	Project     string `json:"project,omitempty"`
	ProjectName string `json:"projectName,omitempty"`
	Repository  string `json:"repository"`
	Public      string `json:"public,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	OwnCA       bool   `json:"ownCA"`
	Ends        string `json:"ends,omitempty"`
	CreatedAt   string `json:"createdAt"`
	TestedAt    string `json:"testedAt,omitempty"`
	RemovedAt   string `json:"removedAt,omitempty"`
	Branches    int    `json:"branches"`
	// Page is where the public part is pasted, or where the access is taken
	// away; "" if the program of the host is not known.
	Page string `json:"page,omitempty"`
	// For an approval that waits.
	Code  string `json:"code,omitempty"`
	Every int    `json:"everySeconds,omitempty"`
}

type HostBegin struct {
	Where
	Address string `json:"address"`
	Kind    string `json:"kind"`
	Write   bool   `json:"write,omitempty"`
	Service string `json:"service,omitempty"`
	User    string `json:"user,omitempty"`   // of a token
	Secret  string `json:"secret,omitempty"` // a token
	Ends    string `json:"ends,omitempty"`   // the day on which a token ends
	CA      string `json:"ca,omitempty"`
	Client  string `json:"client,omitempty"` // public number of an app at the host
}

type HostID struct {
	ID string `json:"id"`
}

type approval struct {
	code  string
	every time.Duration
	next  time.Time
	ends  time.Time
	shown string
	page  string
}

func notTyped() error {
	return fault.Invalid("access", "Enter a name and a password or token, or choose a connection.")
}

func notFinished() error { return fault.Spec("GIT-02-E2") }

// ---- Pages of the hosts ------------------------------------------------------------

func service(host string) string {
	h := strings.ToLower(host)
	switch {
	case h == "github.com", h == "ssh.github.com", strings.HasPrefix(h, "github."):
		return "github"
	case h == "gitlab.com", strings.HasPrefix(h, "gitlab."), h == "altssh.gitlab.com":
		return "gitlab"
	case h == "bitbucket.org":
		return "bitbucket"
	case h == "codeberg.org", strings.HasPrefix(h, "gitea."), strings.HasPrefix(h, "forgejo."):
		return "gitea"
	}
	return ""
}

var services = []string{"", "github", "gitlab", "gitea", "bitbucket"}

// page is an address at the host: to add an access, or to take it away.
func (h *Host) page() string {
	name := h.Host
	if n, _, err := net.SplitHostPort(name); err == nil && h.Kind != token && h.Kind != app {
		name = n // the port of ssh says nothing about the pages
	}
	at, path, gone := "https://"+name, "/"+strings.Trim(strings.TrimSuffix(h.Path, ".git"), "/"), h.State == removed
	pick := func(add, take string) string {
		if gone {
			return at + take
		}
		return at + add
	}
	switch h.Service + " " + h.Kind {
	case "github " + deployKey:
		return pick(path+"/settings/keys/new", path+"/settings/keys")
	case "github " + ownKey:
		return pick("/settings/ssh/new", "/settings/keys")
	case "github " + token:
		return pick("/settings/personal-access-tokens/new", "/settings/tokens")
	case "github " + app:
		return pick("/settings/applications", "/settings/applications")
	case "gitlab " + deployKey:
		return at + path + "/-/settings/repository"
	case "gitlab " + ownKey:
		return at + "/-/user_settings/ssh_keys"
	case "gitlab " + token:
		return at + "/-/user_settings/personal_access_tokens"
	case "gitlab " + app:
		return at + "/-/user_settings/applications"
	case "gitea " + deployKey:
		return at + path + "/settings/keys"
	case "gitea " + ownKey:
		return at + "/user/settings/keys"
	case "gitea " + token:
		return at + "/user/settings/applications"
	case "bitbucket " + deployKey:
		return at + path + "/admin/access-keys/"
	case "bitbucket " + ownKey:
		return at + "/account/settings/ssh-keys/"
	}
	return ""
}

// ---- Records ------------------------------------------------------------------------

func (m *Module) hosts(ctx context.Context, where string, args ...any) ([]*Host, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, host, kind, state, person, project, secret, spec FROM git_hosts `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Host{}
	for rows.Next() {
		h, text := &Host{}, ""
		if err := rows.Scan(&h.ID, &h.Host, &h.Kind, &h.State, &h.Person, &h.Project, &h.secret, &text); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(text), &h.spec); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (m *Module) save(ctx context.Context, h *Host) error {
	b, err := json.Marshal(h.spec)
	if err != nil {
		return err
	}
	_, err = m.k.Records.Exec(ctx, `INSERT INTO git_hosts VALUES (?,?,?,?,?,?,?,?)
		ON CONFLICT (id) DO UPDATE SET state=excluded.state, project=excluded.project, secret=excluded.secret, spec=excluded.spec`, h.ID, h.Host, h.Kind, h.State, h.Person, h.Project, h.secret, string(b))
	return err
}

func (m *Module) store() (*scr.Module, error) {
	s, ok := core.Use[*scr.Module](m.k, "scr")
	if !ok {
		return nil, fault.Unavailable("secrets")
	}
	return s, nil
}

// lose removes what is kept for a connection.
func (m *Module) lose(ctx context.Context, h *Host) error {
	s, err := m.store()
	if err != nil {
		return err
	}
	for _, id := range []string{h.secret, h.Renew} {
		if id != "" {
			if err := s.Drop(ctx, id); err != nil {
				return err
			}
		}
	}
	h.secret, h.Renew = "", ""
	return nil
}

func (m *Module) forgetHost(ctx context.Context, h *Host) error {
	m.mu.Lock()
	delete(m.open, h.ID)
	m.mu.Unlock()
	if err := m.lose(ctx, h); err != nil {
		return err
	}
	_, err := m.k.Records.Exec(ctx, `DELETE FROM git_hosts WHERE id=?`, h.ID)
	return err
}

// may: a personal connection belongs to its person, also against
// administrators. They may only take it away.
func (m *Module) may(c *core.Ctx, h *Host, permission string) bool {
	if h.Person == c.Person.ID && (h.Project == "" || c.MayIn(permission, h.Project)) {
		return true
	}
	return h.Kind == deployKey && h.Project != "" && c.MayIn(permission, h.Project)
}

func (m *Module) host(c *core.Ctx, id string, remove bool) (*Host, error) {
	l, err := m.hosts(c, `WHERE id=?`, id)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 || !m.may(c, l[0], "git.connect") && (!remove || !c.MayAll("people.manage")) {
		return nil, fault.NotFound()
	}
	c.Target = l[0].object()
	return l[0], nil
}

func (h *Host) object() core.Object {
	return core.Object{Kind: "host-connection", ID: h.ID, Name: h.Host, Project: h.Project}
}

// label is a name in the secret store that no other connection has.
func (h *Host) label(s string) string { return s + "_" + strings.ToUpper(h.tail()) }

func (h *Host) tail() string {
	s := strings.NewReplacer("-", "", "_", "").Replace(h.ID)
	return s[max(0, len(s)-8):]
}

func (m *Module) shown(c *core.Ctx, h *Host) HostView {
	v := HostView{ID: h.ID, Host: h.Host, Kind: h.Kind, State: h.State, Service: h.Service, Write: h.Write, Name: h.Name, Mine: h.Person == c.Person.ID, Project: h.Project,
		Repository: h.Path, Public: h.Public, Fingerprint: h.Print, OwnCA: h.CA != "", Ends: h.Ends, CreatedAt: h.CreatedAt, TestedAt: h.TestedAt, RemovedAt: h.RemovedAt, Branches: h.Branches, Page: h.page()}
	if ps, ok := core.Use[run.Projects](m.k, "run.projects"); ok && h.Project != "" {
		if p, err := ps.ProjectOf(c, h.Project, false); err == nil {
			v.ProjectName = p.Name
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if a := m.open[h.ID]; a != nil && h.State == pending {
		v.Code, v.Page, v.Every = a.shown, a.page, int(a.every/time.Second)
	}
	return v
}

// ---- Actions -----------------------------------------------------------------------

func (m *Module) registerHosts(change func(string, string) core.Action) {
	k := m.k
	connect := func(name string) core.Action {
		a := change(name, "GIT-02")
		a.Permission = "git.connect"
		return a
	}
	core.Handle(k, core.Action{Name: "git.hosts", Feature: "GIT-02", Permission: "git.use", Risk: core.View}, func(c *core.Ctx, _ struct{}) ([]HostView, error) {
		l, err := m.hosts(c, "")
		out := []HostView{}
		for _, h := range l {
			if m.may(c, h, "git.use") || h.State == removed && c.MayAll("people.manage") {
				out = append(out, m.shown(c, h))
			}
		}
		return out, err
	})
	begin := connect("git.hosts.begin")
	begin.Fresh = core.Yes
	core.Handle(k, begin, m.beginHost)
	test := connect("git.hosts.test")
	core.Handle(k, test, func(c *core.Ctx, in HostID) (HostView, error) {
		h, err := m.host(c, in.ID, false)
		if err != nil {
			return HostView{}, err
		}
		if h.State == removed {
			return HostView{}, fault.NotFound()
		}
		if err := m.testHost(c, h); err != nil {
			return HostView{}, err
		}
		return m.shown(c, h), nil
	})
	cancel := connect("git.hosts.cancel")
	core.Handle(k, cancel, func(c *core.Ctx, in HostID) (struct{}, error) {
		h, err := m.host(c, in.ID, false)
		if err == nil && h.State != pending {
			err = fault.NotFound()
		}
		if err != nil {
			return struct{}{}, err
		}
		c.Note("host", h.Host)
		c.Note("kind", h.Kind)
		return struct{}{}, m.forgetHost(c, h)
	})
	remove := connect("git.hosts.remove")
	core.Handle(k, remove, func(c *core.Ctx, in HostID) (HostView, error) {
		h, err := m.host(c, in.ID, true)
		if err == nil && h.State != ready {
			err = fault.NotFound()
		}
		if err != nil {
			return HostView{}, err
		}
		c.Note("host", h.Host)
		c.Note("kind", h.Kind)
		if err := m.end(c, h); err != nil {
			return HostView{}, err
		}
		return m.shown(c, h), nil
	})
	done := connect("git.hosts.done")
	core.Handle(k, done, func(c *core.Ctx, in HostID) (struct{}, error) {
		h, err := m.host(c, in.ID, true)
		if err == nil && h.State != removed {
			err = fault.NotFound()
		}
		if err != nil {
			return struct{}{}, err
		}
		c.Note("host", h.Host)
		return struct{}{}, m.forgetHost(c, h)
	})
	// Personal access ends with the person. Keys of a project stay.
	k.On("person.removed", func(ctx context.Context, e core.Event) {
		id, _ := e.Data["person"].(string)
		if id == "" {
			id = e.Object.ID
		}
		m.endAll(ctx, `WHERE person=? AND (kind<>'deploy-key' OR project='')`, id)
	})
	k.On("project.deleted", func(ctx context.Context, e core.Event) { m.endAll(ctx, `WHERE project=?`, e.Object.ID) })
}

func (m *Module) endAll(ctx context.Context, where, id string) {
	l, err := m.hosts(ctx, where, id)
	for _, h := range l {
		switch h.State {
		case pending:
			err = errors.Join(err, m.forgetHost(ctx, h))
		case ready:
			err = errors.Join(err, m.end(ctx, h))
		}
	}
	if err != nil {
		m.k.Log.Error("ending connections with code hosts", "err", err)
	}
}

// end takes the access away here. It stays on a list until somebody has
// removed it at the host, too.
func (m *Module) end(ctx context.Context, h *Host) error {
	if err := m.lose(ctx, h); err != nil {
		return err
	}
	h.State, h.RemovedAt, h.Client = removed, core.Now(), ""
	return m.save(ctx, h)
}

var clientRule = regexp.MustCompile(`^[A-Za-z0-9._-]{1,200}$`)

func (m *Module) beginHost(c *core.Ctx, in HostBegin) (HostView, error) {
	none := HostView{}
	if !slices.Contains([]string{deployKey, ownKey, token, app}, in.Kind) {
		return none, fault.Invalid("kind", "Choose a deploy key, a personal key, a token or an app.")
	}
	if !slices.Contains(services, in.Service) {
		return none, fault.Invalid("service", "Choose the program of the host from the list.")
	}
	at, err := git.ParseAddress(in.Address)
	if err != nil {
		return none, err
	}
	h := &Host{ID: core.NewID(), Kind: in.Kind, State: pending, Person: c.Person.ID}
	if in.Project != "" || in.Dir != "" {
		p, err := m.place(c, in.Where)
		if err != nil {
			return none, err
		}
		if p.project != nil {
			if !c.MayIn("git.connect", p.project.ID) {
				return none, fault.Forbidden("git.connect")
			}
			h.Project = p.project.ID
		}
	}
	if in.Kind != deployKey {
		h.Project = "" // it belongs to the person and not to the project
	}
	ssh := in.Kind == deployKey || in.Kind == ownKey
	if at, err = in.at(at, ssh); err != nil {
		return none, err
	}
	h.Host = at.Host
	h.spec = spec{Service: in.Service, Write: in.Write, Address: at.URL, Path: at.Path, Name: at.Name, CreatedAt: core.Now()}
	if h.Service == "" {
		h.Service = service(at.Host)
	}
	if in.CA != "" {
		if ssh {
			return none, fault.Invalid("ca", "A key does not need a certificate. Leave this empty.")
		}
		if h.CA, err = authority(in.CA); err != nil {
			return none, err
		}
	}
	all, err := m.hosts(c, `WHERE person=?`, c.Person.ID)
	if err != nil {
		return none, err
	}
	n := 0
	for _, x := range all {
		if x.State == pending && time.Since(core.ParseTime(x.CreatedAt)) > 7*24*time.Hour {
			if err := m.forgetHost(c, x); err != nil {
				return none, err
			}
			continue
		}
		n++
	}
	if n >= hostsMost {
		return none, fault.New(409, "GIT-HOSTS-FULL", "You have 200 connections already.", "Remove some that are not needed any more.")
	}
	c.Target = h.object()
	c.Note("host", h.Host)
	c.Note("kind", h.Kind)
	c.Note("rights", rights(h.Write))

	s, err := m.store()
	if err != nil {
		return none, err
	}
	switch in.Kind {
	case deployKey, ownKey:
		private, public, print, err := newKey("nova-" + h.tail())
		if err != nil {
			return none, err
		}
		h.Public, h.Print = public, print
		if h.secret, err = s.Keep(c, c.Person.ID, "", h.label("GIT_KEY"), "Access to "+h.Host, private); err != nil {
			return none, err
		}
	case token:
		v := strings.TrimSpace(in.Secret)
		if v == "" || len(v) > 4096 || strings.ContainsAny(v, " \t\r\n\x00") {
			return none, fault.Invalid("secret", "Paste the token that the host has shown.")
		}
		if in.Ends != "" {
			if _, err := time.Parse(time.DateOnly, in.Ends); err != nil {
				return none, fault.Invalid("ends", "Enter a day.")
			}
		}
		if h.Ends, h.User = in.Ends, strings.TrimSpace(in.User); h.User == "" {
			// The hosts take any name beside a token, but each has its habit.
			h.User = map[string]string{"gitlab": "oauth2", "bitbucket": "x-token-auth"}[h.Service]
			if h.User == "" {
				h.User = "x-access-token"
			}
		}
		if len(h.User) > 200 || strings.ContainsAny(h.User, "\r\n\x00") {
			return none, fault.Invalid("user", "Use one short line.")
		}
		// It is tried before anything is stored.
		out, err := core.Call[git.TestOut](c, c.Worker(), "git.host-test", git.TestIn{Address: h.Address, Write: h.Write, Access: git.Access{User: h.User, Secret: v, Host: h.Host, CA: h.CA}})
		if err != nil {
			return none, err
		}
		if h.secret, err = s.Keep(c, c.Person.ID, "", h.label("GIT_TOKEN"), "Access to "+h.Host, v); err != nil {
			return none, err
		}
		if err := m.works(c, h, out); err != nil {
			return none, errors.Join(err, m.forgetHost(c, h))
		}
		return m.shown(c, h), nil
	case app:
		if !clientRule.MatchString(in.Client) {
			return none, fault.Invalid("client", "Enter the client ID that the host shows for the application.")
		}
		h.Client, h.User = in.Client, map[string]string{"gitlab": "oauth2"}[h.Service]
		if h.User == "" {
			h.User = "x-access-token"
		}
		o, err := core.Call[git.ApproveOut](c, c.Worker(), "git.host-approve", git.ApproveIn{Host: h.Host, Kind: h.Service, Client: h.Client, Write: h.Write, CA: h.CA})
		if err != nil {
			return none, err
		}
		if o.State != "open" {
			return none, notFinished()
		}
		now := time.Now()
		every := time.Duration(o.Every) * time.Second
		m.mu.Lock()
		m.open[h.ID] = &approval{code: o.Code, shown: o.Shown, page: o.Page, every: every, next: now.Add(every), ends: now.Add(time.Duration(o.Ends) * time.Second)}
		m.mu.Unlock()
	}
	if err := m.save(c, h); err != nil {
		return none, errors.Join(err, m.forgetHost(c, h))
	}
	return m.shown(c, h), nil
}

func rights(write bool) string {
	if write {
		return "read-write"
	}
	return "read"
}

// at turns an address into the form that fits the kind of access.
func (in HostBegin) at(at git.Address, ssh bool) (git.Address, error) {
	switch {
	case ssh && at.Kind != "ssh":
		h := at.Host
		if n, _, err := net.SplitHostPort(h); err == nil {
			h = n
		}
		return git.ParseAddress("git@" + h + ":" + strings.TrimPrefix(at.Path, "/"))
	case !ssh && at.Kind == "ssh":
		h := at.Host
		if n, _, err := net.SplitHostPort(h); err == nil {
			h = n
		}
		return git.ParseAddress("https://" + h + "/" + strings.TrimPrefix(at.Path, "/"))
	}
	return at, nil
}

func newKey(comment string) (private, public, print string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", "", err
	}
	b, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return "", "", "", err
	}
	p, err := ssh.NewPublicKey(pub)
	if err != nil {
		return "", "", "", err
	}
	return string(pem.EncodeToMemory(b)), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(p))) + " " + comment, ssh.FingerprintSHA256(p), nil
}

// authority accepts certificates and nothing else, above all no private key.
func authority(s string) (string, error) {
	bad := fault.Invalid("ca", "Paste the certificate of the authority. It begins with “-----BEGIN CERTIFICATE-----”.")
	if len(s) > 64<<10 {
		return "", bad
	}
	var out strings.Builder
	for rest := []byte(strings.TrimSpace(s)); len(rest) > 0; {
		b, more := pem.Decode(rest)
		if b == nil || b.Type != "CERTIFICATE" {
			return "", bad
		}
		if _, err := x509.ParseCertificate(b.Bytes); err != nil {
			return "", bad
		}
		out.Write(pem.EncodeToMemory(&pem.Block{Type: b.Type, Bytes: b.Bytes}))
		rest = []byte(strings.TrimSpace(string(more)))
	}
	if out.Len() == 0 {
		return "", bad
	}
	return out.String(), nil
}

// testHost asks the host, and for an app first whether it was approved.
func (m *Module) testHost(c *core.Ctx, h *Host) error {
	if h.Kind == app && h.State == pending {
		if waits, err := m.approved(c, h); waits || err != nil {
			return err
		}
	}
	a, err := m.opened(c, h)
	if err != nil {
		return err
	}
	out, err := core.Call[git.TestOut](c, c.Worker(), "git.host-test", git.TestIn{Address: h.Address, Write: h.Write, Access: a})
	if err != nil {
		f := fault.From(err)
		if p := h.page(); p != "" {
			f = f.With("page", p)
		}
		return f
	}
	return m.works(c, h, out)
}

func (m *Module) approved(c *core.Ctx, h *Host) (waits bool, err error) {
	m.mu.Lock()
	var a approval
	x := m.open[h.ID]
	if x != nil {
		a = *x
		if time.Now().After(x.next) {
			x.next = time.Now().Add(x.every)
		}
	}
	m.mu.Unlock()
	if x == nil || time.Now().After(a.ends) { // also after a restart
		return false, errors.Join(notFinished(), m.forgetHost(c, h))
	}
	if time.Now().Before(a.next) {
		return true, nil
	}
	o, err := core.Call[git.ApproveOut](c, c.Worker(), "git.host-approve", git.ApproveIn{Host: h.Host, Kind: h.Service, Client: h.Client, CA: h.CA, Code: a.code})
	if err != nil {
		return false, err
	}
	switch o.State {
	case "waiting":
		return true, nil
	case "slower":
		m.mu.Lock()
		if x := m.open[h.ID]; x != nil {
			x.every += 5 * time.Second
			x.next = time.Now().Add(x.every)
		}
		m.mu.Unlock()
		return true, nil
	case "done":
		m.mu.Lock()
		delete(m.open, h.ID)
		m.mu.Unlock()
		if err := m.keepToken(c, h, o); err != nil {
			return false, errors.Join(err, m.forgetHost(c, h))
		}
		return false, nil
	}
	if err := m.forgetHost(c, h); err != nil {
		return false, err
	}
	return false, notFinished()
}

func (m *Module) keepToken(ctx context.Context, h *Host, o git.ApproveOut) error {
	s, err := m.store()
	if err != nil {
		return err
	}
	if h.secret, err = s.Keep(ctx, h.Person, h.secret, h.label("GIT_APP_TOKEN"), "Access to "+h.Host, o.Token); err != nil {
		return err
	}
	h.Ends = ""
	if o.Renew != "" {
		if h.Renew, err = s.Keep(ctx, h.Person, h.Renew, h.label("GIT_APP_RENEWAL"), "Access to "+h.Host, o.Renew); err != nil {
			return err
		}
	}
	if o.Expires > 0 {
		h.Ends = time.Now().Add(time.Duration(o.Expires) * time.Second).UTC().Format(time.RFC3339)
	}
	return m.save(ctx, h)
}

// opened reads the access of a connection, renewed if its time is over.
func (m *Module) opened(c *core.Ctx, h *Host) (git.Access, error) {
	s, err := m.store()
	if err != nil {
		return git.Access{}, err
	}
	if t := core.ParseTime(h.Ends); h.Kind == app && h.Renew != "" && !t.IsZero() && time.Until(t) < 2*time.Minute {
		r, err := s.Kept(c, h.Renew)
		if err != nil {
			return git.Access{}, err
		}
		o, err := core.Call[git.ApproveOut](c, c.Worker(), "git.host-approve", git.ApproveIn{Host: h.Host, Kind: h.Service, Client: h.Client, CA: h.CA, Renew: r})
		if err != nil {
			return git.Access{}, err
		}
		if o.State != "done" {
			return git.Access{}, notFinished()
		}
		if err := m.keepToken(c, h, o); err != nil {
			return git.Access{}, err
		}
	}
	v, err := s.Kept(c, h.secret)
	if err != nil {
		return git.Access{}, err
	}
	if h.Kind == deployKey || h.Kind == ownKey {
		return git.Access{Key: v, Host: h.Host}, nil
	}
	return git.Access{User: h.User, Secret: v, Host: h.Host, CA: h.CA}, nil
}

// works is the end of a successful test.
func (m *Module) works(c *core.Ctx, h *Host, out git.TestOut) error {
	first := h.State == pending
	h.State, h.TestedAt, h.Branches = ready, core.Now(), out.Branches
	if err := m.save(c, h); err != nil {
		return err
	}
	c.Note("host", h.Host)
	c.Note("kind", h.Kind)
	c.Note("rights", rights(h.Write))
	if !first {
		return nil
	}
	m.lead(c, h)
	follow.Tell(c, "git.host-connected", h.object(), core.Data{"host": h.Host, "kind": h.Kind, "scope": rights(h.Write)})
	return nil
}

// lead gives the project the address that fits its new access, if it has the
// same repository by another way.
func (m *Module) lead(c *core.Ctx, h *Host) {
	if h.Project == "" {
		return
	}
	p, err := m.place(c, Where{Project: h.Project})
	if err != nil {
		return
	}
	now, err := core.Call[git.AddressOf](c, c.Worker(), "git.address-of", p.ref)
	if err != nil || now.Address == nil || now.Address.URL == h.Address || bare(now.Address.Host) != bare(h.Host) || !samePath(now.Address.Path, h.Path) {
		return
	}
	if _, err := core.Call[git.Address](c, c.Worker(), "git.connect", git.RemoteIn{Ref: p.ref, Address: h.Address}); err != nil {
		m.k.Log.Warn("the address of a repository was not changed", "err", err)
		return
	}
	c.Note("address", h.Address)
}

func bare(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		return strings.ToLower(h)
	}
	return strings.ToLower(host)
}

func samePath(a, b string) bool {
	f := func(s string) string { return strings.ToLower(strings.TrimSuffix(strings.Trim(s, "/"), ".git")) }
	return f(a) == f(b)
}

// ---- Use ----------------------------------------------------------------------------

// access finds what opens the host of a repository: what the person has typed,
// the key of the project, or a connection of the person. Nothing is found if
// the account has its own way, as in a terminal.
func (m *Module) access(c *core.Ctx, p place, typed git.Access, write bool) (git.Access, error) {
	if !typed.Typed() {
		return git.Access{}, notTyped()
	}
	if typed.Secret != "" {
		return typed, nil
	}
	var n int
	if err := m.k.DB().QueryRowContext(c, `SELECT count(*) FROM git_hosts WHERE state='ready'`).Scan(&n); err != nil || n == 0 {
		return typed, err
	}
	now, err := core.Call[git.AddressOf](c, c.Worker(), "git.address-of", p.ref)
	if err != nil || now.Address == nil {
		return typed, err
	}
	project := ""
	if p.project != nil {
		project = p.project.ID
	}
	return m.accessTo(c, project, now.Address.URL, typed, write)
}

func (m *Module) accessTo(c *core.Ctx, project, address string, typed git.Access, write bool) (git.Access, error) {
	if !typed.Typed() {
		return git.Access{}, notTyped()
	}
	if typed.Secret != "" {
		return typed, nil
	}
	h, err := m.fits(c, c.Person, project, address, write)
	if h == nil || err != nil {
		return typed, err
	}
	a, err := m.opened(c, h)
	if err != nil {
		return typed, fault.From(err).With("connection", h.ID)
	}
	return a, nil
}

// fits chooses the narrowest connection for a repository.
func (m *Module) fits(ctx context.Context, person *core.Person, project, address string, write bool) (*Host, error) {
	at, err := git.ParseAddress(address)
	if err != nil {
		return nil, nil //nolint:nilnil,nilerr // git itself says what is wrong with it
	}
	l, err := m.hosts(ctx, `WHERE host=? AND state='ready'`, at.Host)
	if err != nil {
		return nil, err
	}
	var best *Host
	rank := 0
	for _, h := range l {
		key := h.Kind == deployKey || h.Kind == ownKey
		if key != (at.Kind == "ssh") || write && !h.Write {
			continue
		}
		r := 0
		switch {
		case h.Kind == deployKey && samePath(h.Path, at.Path) && h.Project != "" && h.Project == project:
			r = 4
		case h.Kind == deployKey && samePath(h.Path, at.Path) && h.Project == "" && person != nil && h.Person == person.ID:
			r = 3
		case h.Kind != deployKey && person != nil && h.Person == person.ID && samePath(h.Path, at.Path):
			r = 2
		case h.Kind != deployKey && person != nil && h.Person == person.ID:
			r = 1
		}
		if r > rank {
			best, rank = h, r
		}
	}
	if rank == 3 && project != "" { // it was made before the project was there
		best.Project = project
		if err := m.save(ctx, best); err != nil {
			return nil, err
		}
	}
	return best, nil
}

// Opener is the access of a project to its repository, for releases that
// nobody starts by hand. Only keys that belong to the project count: personal
// access never works without its person.
func (m *Module) Opener(ctx context.Context, project string) (host, key string, ok bool) {
	l, err := m.hosts(ctx, `WHERE project=? AND kind='deploy-key' AND state='ready'`, project)
	if err != nil || len(l) == 0 {
		return "", "", false
	}
	s, err := m.store()
	if err != nil {
		return "", "", false
	}
	h := l[len(l)-1]
	v, err := s.Kept(ctx, h.secret)
	if err != nil {
		m.k.Log.Warn("the key of a project cannot be used", "project", project, "err", err)
		return "", "", false
	}
	return h.Host, v, true
}

// KeyAge is a key for a code host, for the list of the Security Center.
type KeyAge struct {
	ID, Host, Kind, Person, Project, Print, CreatedAt string
	Write                                             bool
}

// Keys lists all keys that were made here, with their age.
func (m *Module) Keys(ctx context.Context) ([]KeyAge, error) {
	l, err := m.hosts(ctx, `WHERE state='ready'`)
	out := []KeyAge{}
	for _, h := range l {
		if h.Print != "" {
			out = append(out, KeyAge{h.ID, h.Host, h.Kind, h.Person, h.Project, h.Print, h.CreatedAt, h.Write})
		}
	}
	return out, err
}
