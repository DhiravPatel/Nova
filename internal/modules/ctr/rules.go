package ctr

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// The choices for the guard lie in tables of this module and not among the
// general settings: changing them is Critical (CTR-27), a setting is not.
type stored struct {
	policy     guard.Policy
	exceptions map[string]Exception // by container
}

// Exception lets one container run although the guard says no. It counts for
// exactly the findings that were looked at: with any other one it ends.
type Exception struct {
	Container string          `json:"container"`
	Name      string          `json:"name"`
	Reason    string          `json:"reason"`
	Findings  []guard.Finding `json:"findings"`
	At        string          `json:"at"`
	By        string          `json:"by"`

	mark string
}

func (s *stored) allows(id, mark string) bool {
	x, ok := s.exceptions[id]
	return ok && x.mark == mark
}

func (m *Module) loadRules(ctx context.Context) error {
	s := stored{policy: guard.Strict(), exceptions: map[string]Exception{}}
	var raw string
	switch err := m.k.DB().QueryRowContext(ctx, `SELECT policy FROM ctr_policy`).Scan(&raw); {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return err
	default:
		if err := json.Unmarshal([]byte(raw), &s.policy); err != nil {
			return err
		}
	}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT container,name,mark,reason,findings,at,person FROM ctr_exception`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var x Exception
		var f string
		if err := rows.Scan(&x.Container, &x.Name, &x.mark, &x.Reason, &f, &x.At, &x.By); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(f), &x.Findings); err != nil {
			return err
		}
		s.exceptions[x.Container] = x
	}
	m.mu.Lock()
	m.rules = s
	m.mu.Unlock()
	return rows.Err()
}

// Folders is offered by the PRJ module as "prj.folders": the folder of each
// project by the name that its containers carry. Until then no container has a
// project folder, and every folder of the server is a foreign one.
type Folders interface {
	Folders(ctx context.Context) map[string]string
}

// Facts are the rules of the guard for containers that other modules create.
func (m *Module) Facts(ctx context.Context) api.Rules { return m.facts(ctx) }

// facts are what only Core knows. The broker needs them for its judgement.
func (m *Module) facts(ctx context.Context) api.Rules {
	m.mu.Lock()
	r := api.Rules{Policy: m.rules.policy, Cloud: m.cloud()}
	m.mu.Unlock()
	r.Production = m.server().Production
	if p, ok := core.Use[Folders](m.k, "prj.folders"); ok {
		r.Folders = p.Folders(ctx)
	}
	// NOVA marks what it makes with the identity of the project. Both names
	// lead to the same folder.
	if w, ok := core.Use[where](m.k, "prj.where"); ok {
		both := map[string]string{}
		for name, dir := range r.Folders {
			if both[name] = dir; dir != "" {
				if o, ok := w.Of(dir); ok && w.Folder(o.Project) == dir {
					both[o.Project] = dir
				}
			}
		}
		r.Folders = both
	}
	return r
}

// rented tells from the maker's name whether this is a machine of a cloud
// provider with a description service that hands out credentials.
func rented() bool {
	for _, f := range []string{"sys_vendor", "board_vendor", "bios_vendor", "chassis_asset_tag"} {
		b, _ := os.ReadFile("/sys/class/dmi/id/" + f)
		s := strings.ToLower(string(b))
		for _, v := range []string{"amazon", "google", "digitalocean", "hetzner", "openstack", "alibaba", "vultr", "linode", "akamai", "oraclecloud", "scaleway", "upcloud", "7783-7084-3265-9085-8269-3286-77"} {
			if strings.Contains(s, v) {
				return true
			}
		}
	}
	return false
}

type guardOut struct {
	Policy     guard.Policy `json:"policy"`
	Rows       []guard.Row  `json:"rows"`
	Exceptions []Exception  `json:"exceptions"`
	// Risky are containers that would not be allowed today.
	Risky []Row `json:"risky"`
}

func (m *Module) guard(c *core.Ctx, _ struct{}) (guardOut, error) {
	out := guardOut{Rows: guard.Rows, Exceptions: []Exception{}, Risky: []Row{}}
	seen := map[string]bool{}
	m.every(func(r *Row) {
		seen[r.ID] = m.may(c, "containers.read", r)
		if refused, _ := guard.Stops(r.Findings, false, true); len(refused) > 0 && m.may(c, "containers.read", r) {
			out.Risky = append(out.Risky, *r)
		}
	})
	m.mu.Lock()
	defer m.mu.Unlock()
	out.Policy = m.rules.policy
	for _, x := range m.rules.exceptions {
		if seen[x.Container] || c.MayAll("containers.read") {
			out.Exceptions = append(out.Exceptions, x)
		}
	}
	slices.SortFunc(out.Exceptions, func(a, b Exception) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(out.Risky, func(a, b Row) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// Violations are containers that the rules would not allow today, for the
// security score. sure is false while an engine does not answer.
func (m *Module) Violations() (names []string, sure bool) {
	_, sure = m.Doors()
	m.every(func(r *Row) {
		if refused, _ := guard.Stops(r.Findings, false, true); len(refused) > 0 {
			names = append(names, r.Name)
		}
	})
	slices.Sort(names)
	return names, sure
}

type GuardIn struct {
	Policy guard.Policy `json:"policy"`
}

func (GuardIn) Object() core.Object {
	return core.Object{Kind: "guard", ID: "guard", Name: "container guard"}
}

var registry = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,250}[a-z0-9])?(:[0-9]{1,5})?(/[a-z0-9]([a-z0-9._/-]{0,100}[a-z0-9])?)?$`)

func checkPolicy(p *guard.Policy) error {
	if !slices.Contains([]string{"strict", "normal", "own"}, p.Others) {
		return fault.Invalid("others", "Choose strict, normal or own rules.")
	}
	if !slices.Contains([]string{"ask", "allow"}, p.Admins) {
		return fault.Invalid("admins", "Choose asking with a reason, or allowing.")
	}
	if p.Others != "own" || p.Own == nil {
		p.Own = []string{}
	}
	for _, o := range p.Own {
		if !slices.ContainsFunc(guard.Rows, func(r guard.Row) bool { return r.Loose && string(r.Rule) == o }) {
			return fault.Invalid("own", "This rule cannot be relaxed.")
		}
	}
	if p.Registries == nil {
		p.Registries = []string{}
	}
	if len(p.Registries) > 100 {
		return fault.Invalid("registries", "Enter at most 100 addresses.")
	}
	for i, r := range p.Registries {
		if p.Registries[i] = strings.ToLower(strings.TrimSpace(r)); !registry.MatchString(p.Registries[i]) {
			return fault.Invalid("registries", "Enter addresses such as docker.io or registry.example.com.")
		}
	}
	return nil
}

func (m *Module) setGuard(c *core.Ctx, in GuardIn) (guardOut, error) {
	if err := checkPolicy(&in.Policy); err != nil {
		return guardOut{}, err
	}
	m.mu.Lock()
	c.Note("before", m.rules.policy)
	m.mu.Unlock()
	c.Note("after", in.Policy)
	b, err := json.Marshal(in.Policy)
	if err != nil {
		return guardOut{}, err
	}
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO ctr_policy VALUES (1,?,?,?) ON CONFLICT(one) DO UPDATE SET policy=excluded.policy, at=excluded.at, person=excluded.person`, string(b), core.Now(), c.Person.Name)
		return err
	})
	if err != nil {
		return guardOut{}, err
	}
	return m.changedRules(c)
}

func (m *Module) changedRules(c *core.Ctx) (guardOut, error) {
	if err := m.loadRules(c); err != nil {
		return guardOut{}, err
	}
	m.refresh()
	return m.guard(c, struct{}{})
}

type AllowIn struct {
	api.Ref
	Reason string `json:"reason"`
	// Mark is what the person has looked at. If the container differs
	// meanwhile, nothing is allowed.
	Mark string `json:"mark"`
}

func (i AllowIn) Object() core.Object {
	return core.Object{Kind: "container", ID: i.ID, Name: i.Name}
}

func reasonOf(s string) (string, error) {
	s = strings.TrimSpace(s)
	if n := len([]rune(s)); n < 5 || n > 300 {
		return "", fault.Invalid("reason", "Enter a reason of 5 to 300 characters.")
	}
	return s, nil
}

func (m *Module) allow(c *core.Ctx, in AllowIn) (guardOut, error) {
	reason, err := reasonOf(in.Reason)
	if err != nil {
		return guardOut{}, err
	}
	// Asked again now, not taken from the list.
	out, err := core.Call[api.ListOut](c, c.Broker(), api.OpList, api.ListIn{Engine: in.Engine, IDs: []string{in.ID}, Rules: m.facts(c)})
	if err != nil {
		return guardOut{}, err
	}
	if len(out.Containers) != 1 {
		return guardOut{}, m.vanished(c, in.Ref)
	}
	x := out.Containers[0]
	if x.Name != in.Name || x.Mark != in.Mark {
		return guardOut{}, fault.New(409, "CTR-CHANGED", "This container has changed since you looked at it.", "Look at its rights again.")
	}
	if slices.ContainsFunc(x.Findings, func(f guard.Finding) bool { return f.Rule == guard.Unknown }) {
		return guardOut{}, fault.New(403, "CTR-GUARD-UNKNOWN", "This container has a setting that NOVA does not know.", "It cannot be allowed until a newer NOVA knows what the setting does.")
	}
	l := slices.DeleteFunc(slices.Clone(x.Findings), func(f guard.Finding) bool { return f.Others != guard.Refused })
	b, err := json.Marshal(l)
	if err != nil {
		return guardOut{}, err
	}
	c.Note("reason", reason)
	c.Note("findings", brief(l))
	err = m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO ctr_exception VALUES (?,?,?,?,?,?,?) ON CONFLICT(container) DO UPDATE SET name=excluded.name, mark=excluded.mark, reason=excluded.reason, findings=excluded.findings, at=excluded.at, person=excluded.person`,
			in.ID, x.Name, x.Mark, reason, string(b), core.Now(), c.Person.Name)
		return err
	})
	if err != nil {
		return guardOut{}, err
	}
	return m.changedRules(c)
}

func brief(l []guard.Finding) []string {
	out := []string{}
	for _, f := range l {
		out = append(out, string(f.Rule)+" "+f.Setting+" "+f.Value)
	}
	return out
}

type withdrawIn struct {
	Container string `json:"container"`
}

func (m *Module) withdraw(c *core.Ctx, in withdrawIn) (guardOut, error) {
	m.mu.Lock()
	x, ok := m.rules.exceptions[in.Container]
	m.mu.Unlock()
	if !ok {
		return guardOut{}, fault.NotFound()
	}
	c.Note("container", x.Name)
	err := m.k.Tx(c, func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM ctr_exception WHERE container=?`, in.Container)
		return err
	})
	if err != nil {
		return guardOut{}, err
	}
	return m.changedRules(c)
}
