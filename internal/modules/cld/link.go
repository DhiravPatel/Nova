package cld

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"regexp"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/cld/cloud"
)

// Link is the access to the provider without its secrets. It serves the
// firewall only (CLD-03).
type Link struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Region   string `json:"region"`
	Server   string `json:"server"`
	At       string `json:"at"`
	By       string `json:"by"`
	secret   string
}

// LinkIn carries the access data once, on their way to Secrets.
type LinkIn struct {
	Provider string `json:"provider"`
	Token    string `json:"token,omitempty"`
	Key      string `json:"key,omitempty"`
	Secret   string `json:"secret,omitempty"`
	Region   string `json:"region,omitempty"`
	Server   string `json:"server,omitempty"` // empty: as the machine says
}

// Object also names a provider that NOVA does not know, so that the answer is
// what is wrong with it and not a question about nothing.
func (in LinkIn) Object() core.Object {
	return core.Object{Kind: "cloud", ID: in.Provider, Name: cmp.Or(names[in.Provider], in.Provider)}
}

type linkedOut struct {
	Link *Link `json:"link"`
	// Rights is the text that the person places at the provider, and Lines
	// explain it. Steps name where to go (CLD-R2).
	Provider string  `json:"provider"`
	Name     string  `json:"name"`
	Region   string  `json:"region"`
	Server   string  `json:"server"`
	Rights   string  `json:"rights"`
	Lines    []Right `json:"lines"`
	// Wide: this provider has no narrower access than one for a whole project.
	Wide bool `json:"wide"`
}

// Right is one line of what the access has to be allowed.
type Right struct {
	Name string `json:"name"`
	// For is what it is needed for: read, change, own or identity.
	For string `json:"for"`
}

// rights are the lines for Amazon. The others know rights only for a project.
var rights = []Right{
	{"ec2:DescribeInstances", "read"}, {"ec2:DescribeSecurityGroups", "read"}, {"ec2:DescribeNetworkInterfaces", "read"}, {"ec2:DescribeNetworkAcls", "read"},
	{"ec2:AuthorizeSecurityGroupIngress", "change"}, {"ec2:RevokeSecurityGroupIngress", "change"},
	{"ec2:CreateSecurityGroup", "own"}, {"ec2:DeleteSecurityGroup", "own"}, {"ec2:ModifyInstanceAttribute", "own"},
	{"ec2:ModifyInstanceMetadataOptions", "identity"},
}

var (
	plainRegion = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)
	plainServer = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
)

// policy is the text for Amazon. Reading cannot be limited to one machine
// there; changing is limited to the region of this one.
func policy(region, server string) string {
	if !plainRegion.MatchString(region) {
		region = "*"
	}
	if !plainServer.MatchString(server) {
		server = "*"
	}
	read, groups, self := []string{}, []string{}, []string{}
	for _, r := range rights {
		switch {
		case r.For == "read":
			read = append(read, r.Name)
		case r.Name == "ec2:ModifyInstanceAttribute" || r.For == "identity":
			self = append(self, r.Name)
		default:
			groups = append(groups, r.Name)
		}
	}
	type part struct {
		Effect   string   `json:"Effect"`
		Action   []string `json:"Action"`
		Resource any      `json:"Resource"`
	}
	group := "arn:aws:ec2:" + region + ":*:security-group/*"
	b, _ := json.MarshalIndent(map[string]any{"Version": "2012-10-17", "Statement": []part{
		{"Allow", read, "*"},
		{"Allow", groups, []string{group, "arn:aws:ec2:" + region + ":*:vpc/*"}},
		{"Allow", self, []string{"arn:aws:ec2:" + region + ":*:instance/" + server, group}},
	}}, "", "  ")
	return string(b)
}

func (m *Module) link(ctx context.Context) (*Link, error) {
	var l Link
	err := m.k.DB().QueryRowContext(ctx, `SELECT provider, region, server, secret, at, by_name FROM cld_link`).Scan(&l.Provider, &l.Region, &l.Server, &l.secret, &l.At, &l.By)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	l.Name = names[l.Provider]
	return &l, nil
}

// hidden is what lies in Secrets.
type hidden struct {
	Token  string `json:"token,omitempty"`
	Key    string `json:"key,omitempty"`
	Secret string `json:"secret,omitempty"`
}

var notLinked = fault.New(409, "CLD-NOT-LINKED", "NOVA has no access to the provider.", "Change the rule in the console of the provider, or link the account.")

// access joins the link with its secrets for one question.
func (m *Module) access(ctx context.Context) (cloud.Access, error) {
	l, err := m.link(ctx)
	if err != nil {
		return cloud.Access{}, err
	}
	if l == nil {
		return cloud.Access{}, notLinked
	}
	s, ok := m.store()
	if !ok {
		return cloud.Access{}, fault.Unavailable("The store for secrets")
	}
	v, err := s.Kept(ctx, l.secret)
	if err != nil {
		return cloud.Access{}, err
	}
	var h hidden
	if json.Unmarshal([]byte(v), &h) != nil {
		return cloud.Access{}, fault.New(500, "CLD-DAMAGED", "The stored access to the provider cannot be read.", "Link the account again.")
	}
	return cloud.Access{Provider: l.Provider, Region: l.Region, Server: l.Server, Token: h.Token, Key: h.Key, Secret: h.Secret}, nil
}

func (m *Module) linking() {
	core.Handle(m.k, core.Action{Name: "cloud.link.get", Feature: "CLD-03", Permission: "cloud.read", Risk: core.View}, func(c *core.Ctx, _ empty) (linkedOut, error) {
		l, err := m.link(c)
		if err != nil {
			return linkedOut{}, err
		}
		f, _ := m.Facts()
		out := linkedOut{Link: l, Provider: f.Provider, Name: f.Name, Region: f.Region, Server: f.ID, Lines: []Right{}}
		if f.Provider == cloud.AWS {
			out.Rights, out.Lines = policy(f.Region, f.ID), rights
		}
		out.Wide = f.Provider == cloud.Hetzner
		return out, nil
	})
	core.Handle(m.k, core.Action{Name: "cloud.link.set", Feature: "CLD-03", Permission: "cloud.link", Secret: true, Programs: core.No, Timeout: time.Minute}, m.setLink)
	core.Handle(m.k, core.Action{Name: "cloud.link.remove", Feature: "CLD-03", Permission: "cloud.link", Risk: core.Change, Fresh: core.Yes}, func(c *core.Ctx, _ empty) (empty, error) {
		l, err := m.link(c)
		if err != nil {
			return empty{}, err
		}
		if l == nil {
			return empty{}, fault.NotFound()
		}
		if m.pending(c) {
			return empty{}, busy
		}
		c.Note("provider", l.Name)
		if s, ok := m.store(); ok {
			if err := s.Drop(c, l.secret); err != nil {
				return empty{}, err
			}
		}
		_, err = m.k.Records.Exec(c, `DELETE FROM cld_link`)
		m.forget()
		return empty{}, err
	})
}

func (m *Module) setLink(c *core.Ctx, in LinkIn) (Link, error) {
	f, ok := m.Facts()
	if ok && in.Provider != f.Provider {
		return Link{}, fault.Invalid("provider", "This server does not run at this provider.")
	}
	// The machine knows its own number. A wrong one would change the doors of
	// another server.
	if ok && in.Server != "" && in.Server != f.ID {
		return Link{}, fault.Invalid("server", "This is the number of another server.")
	}
	if in.Server == "" {
		in.Server = f.ID
	}
	if in.Region == "" {
		in.Region = f.Region
	}
	x := cloud.Access{Provider: in.Provider, Token: in.Token, Key: in.Key, Secret: in.Secret, Region: in.Region, Server: in.Server}
	if in.Provider != cloud.AWS {
		x.Region = ""
	}
	if err := x.Check(); err != nil {
		return Link{}, err
	}
	if m.pending(c) {
		return Link{}, busy
	}
	s, ok := m.store()
	if !ok {
		return Link{}, fault.Unavailable("The store for secrets")
	}
	// It is only kept if it works.
	w, err := call[cloud.Wall](c, m, cloud.OpWall, x)
	if err != nil {
		return Link{}, err
	}
	old, err := m.link(c)
	if err != nil {
		return Link{}, err
	}
	b, err := json.Marshal(hidden{x.Token, x.Key, x.Secret}) //nolint:gosec // goes sealed into the store for secrets
	if err != nil {
		return Link{}, err
	}
	id := ""
	if old != nil {
		id = old.secret
	}
	if id, err = s.Keep(c, c.Person.ID, id, "CLOUD_ACCESS", "Access to the firewall at "+names[x.Provider], string(b)); err != nil {
		return Link{}, err
	}
	l := Link{Provider: x.Provider, Name: names[x.Provider], Region: x.Region, Server: x.Server, At: core.Now(), By: c.Person.Name}
	c.Note("provider", l.Name)
	c.Note("server", l.Server)
	if _, err := m.k.Records.Exec(c, `INSERT INTO cld_link VALUES (1,?,?,?,?,?,?) ON CONFLICT DO UPDATE SET provider=excluded.provider, region=excluded.region, server=excluded.server, secret=excluded.secret, at=excluded.at, by_name=excluded.by_name`,
		l.Provider, l.Region, l.Server, id, l.At, l.By); err != nil {
		if old == nil {
			err = errors.Join(err, s.Drop(context.WithoutCancel(c), id))
		}
		return Link{}, err
	}
	m.saw(w)
	return l, nil
}
