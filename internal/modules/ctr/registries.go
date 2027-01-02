package ctr

import (
	"context"
	"database/sql"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/compose"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// Access to registries (CTR-17). The token lies in the secret store. It leaves
// Core only together with one transfer, for the registry it belongs to.

const maxRegistries = 50

var registrySteps = `
CREATE TABLE ctr_registry (id TEXT PRIMARY KEY, address TEXT NOT NULL, user TEXT NOT NULL, project TEXT NOT NULL, secret TEXT NOT NULL, at TEXT NOT NULL, person TEXT NOT NULL, UNIQUE (address, project)) STRICT;
`

// Registry is an access without its token. Project "" is for everybody.
type Registry struct {
	ID      string `json:"id"`
	Address string `json:"address"`
	User    string `json:"user"`
	Project string `json:"project,omitempty"`
	At      string `json:"at"`
	By      string `json:"by"`
	secret  string
}

type registriesOut struct {
	Registries []Registry `json:"registries"`
}

type RegistryIn struct {
	Engine   string `json:"engine"`
	Address  string `json:"address"`
	User     string `json:"user"`
	Password string `json:"password"`
	Project  string `json:"project,omitempty"`
}

func (i RegistryIn) Object() core.Object {
	return core.Object{Kind: "registry", ID: i.Address, Name: i.Address, Project: i.Project}
}

type RegistryRef struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (r RegistryRef) Object() core.Object {
	return core.Object{Kind: "registry", ID: r.ID, Name: r.Name}
}

func (m *Module) registerRegistries() {
	k := m.k
	core.Handle(k, core.Action{Name: "registries.list", Feature: "CTR-17", Risk: core.View, Fresh: core.No}, m.registryList)
	core.Handle(k, core.Action{Name: "registries.connect", Feature: "CTR-17", Secret: true}, m.registryConnect)
	core.Handle(k, core.Action{Name: "registries.found", Feature: "CTR-17", Risk: core.View, Fresh: core.No}, m.signIns)
	core.Handle(k, core.Action{Name: "registries.take", Feature: "CTR-17"}, m.signInTake)
	core.Handle(k, core.Action{Name: "registries.remove", Feature: "CTR-17"}, m.registryRemove)
}

func (m *Module) registries(ctx context.Context) ([]Registry, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id,address,user,project,secret,at,person FROM ctr_registry ORDER BY address,project`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Registry{}
	for rows.Next() {
		var r Registry
		if err := rows.Scan(&r.ID, &r.Address, &r.User, &r.Project, &r.secret, &r.At, &r.By); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (r Registry) object() core.Object {
	return core.Object{Kind: "registry", ID: r.ID, Name: r.Address, Project: r.Project}
}

func (m *Module) registryList(c *core.Ctx, _ struct{}) (out registriesOut, err error) {
	l, err := m.registries(c)
	out.Registries = []Registry{}
	for _, r := range l {
		if sees(c, "images.manage", r.object()) {
			out.Registries = append(out.Registries, r)
		}
	}
	return out, err
}

var addressRule = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]{0,250}[a-z0-9])?(?::[0-9]{1,5})?$`)

// addressOf accepts what people paste.
func addressOf(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://")
	s, _, _ = strings.Cut(s, "/")
	if s == "hub.docker.com" || s == "index.docker.io" || s == "registry-1.docker.io" {
		return "docker.io"
	}
	return s
}

func (m *Module) registryConnect(c *core.Ctx, in RegistryIn) (out Registry, err error) {
	if err := m.usable(in.Engine); err != nil {
		return out, err
	}
	in.Address = addressOf(in.Address)
	if !addressRule.MatchString(in.Address) {
		return out, fault.Invalid("address", "Enter an address such as ghcr.io or registry.example.com:5000.")
	}
	if in.Project != "" && m.projectNames()[in.Project] == "" || !sees(c, "images.manage", in.Object()) {
		return out, fault.NotFound()
	}
	l, err := m.registries(c)
	if err != nil {
		return out, err
	}
	i := slices.IndexFunc(l, func(r Registry) bool { return r.Address == in.Address && r.Project == in.Project })
	if i < 0 && len(l) >= maxRegistries {
		return out, fault.New(409, "CTR-REGISTRIES", "NOVA keeps at most 50 accesses to registries.", "Remove one that is not needed.")
	}
	// An access that does not work is not stored.
	if _, err := core.Call[struct{}](c, c.Broker(), api.OpLogin, api.LoginIn{Engine: in.Engine, Login: api.Login{Registry: in.Address, User: in.User, Password: in.Password}}); err != nil {
		return out, err
	}
	s, err := m.store()
	if err != nil {
		return out, err
	}
	out = Registry{ID: core.NewID(), Address: in.Address, User: in.User, Project: in.Project, At: core.Now(), By: c.Person.Name}
	if i >= 0 {
		out.ID, out.secret = l[i].ID, l[i].secret
	}
	name := "REGISTRY_" + strings.ToUpper(strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '_'
	}, in.Address[:min(len(in.Address), 60)]))
	if out.secret, err = s.Keep(c, c.Person.Name, out.secret, name, "Access to "+in.Address, in.Password); err != nil {
		return out, err
	}
	if err = m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO ctr_registry VALUES (?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET user=excluded.user,secret=excluded.secret,at=excluded.at,person=excluded.person`, out.ID, out.Address, out.User, out.Project, out.secret, out.At, out.By)
		return err
	}); err != nil {
		return out, err
	}
	scope := "everybody"
	if in.Project != "" {
		scope = "project"
	}
	c.Note("registry", out.Address)
	c.Note("scope", scope)
	c.EmitFor("registry.connected", out.object(), core.Data{"registry": out.Address, "scope": scope})
	return out, nil
}

func (m *Module) registryRemove(c *core.Ctx, in RegistryRef) (none struct{}, err error) {
	l, err := m.registries(c)
	if err != nil {
		return none, err
	}
	i := slices.IndexFunc(l, func(r Registry) bool { return r.ID == in.ID && r.Address == in.Name })
	if i < 0 || !sees(c, "images.manage", l[i].object()) {
		return none, fault.NotFound()
	}
	if s, err := m.store(); err != nil {
		return none, err
	} else if err := s.Drop(c, l[i].secret); err != nil {
		return none, err
	}
	return none, m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM ctr_registry WHERE id=?`, in.ID)
		return err
	})
}

// accessFor is the access for an image: that of the project goes before the
// one for everybody. nil if there is none.
func (m *Module) accessFor(ctx context.Context, project, image string) (*api.Login, error) {
	reg, _ := guard.ImageName(image)
	l, err := m.registries(ctx)
	if err != nil {
		return nil, err
	}
	var best *Registry
	for i, r := range l {
		if r.Address == reg && (r.Project == "" && best == nil || r.Project != "" && r.Project == project) {
			best = &l[i]
		}
	}
	if best == nil {
		return nil, nil
	}
	s, err := m.store()
	if err != nil {
		return nil, err
	}
	p, err := s.Kept(ctx, best.secret)
	if err != nil {
		return nil, err
	}
	return &api.Login{Registry: reg, User: best.User, Password: p}, nil
}

func (m *Module) loginsFor(ctx context.Context, project string, s *compose.Stack) (out []api.Login, err error) {
	for _, x := range s.Services {
		if x.Image == "" {
			continue
		}
		l, err := m.accessFor(ctx, project, x.Image)
		if err != nil {
			return nil, err
		}
		if l != nil && !slices.ContainsFunc(out, func(y api.Login) bool { return y.Registry == l.Registry }) {
			out = append(out, *l)
		}
	}
	return out, nil
}
