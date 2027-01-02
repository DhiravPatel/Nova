// Package iam proves who is at the keyboard, keeps that proof fresh and ends
// it when it should end.
package iam

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/seal"
)

// Module is what other modules of Core may use: core.Use[*iam.Module](k, "iam").
type Module struct {
	k     *core.Kernel
	box   *seal.Box
	hash  *hasher
	guard *guard
	keys  *challenges
	start time.Time
	base  int64 // of the steady clock, see clock.go

	// Clocks, replaced in tests. now can jump, tick only moves forward.
	now  func() time.Time
	tick func() time.Duration

	adding pendingKeys

	together sync.Mutex  // one change of the limits at a time
	batch    atomic.Bool // several settings change as one

	parts []pausable // what stops in an emergency, see emergency.go

	// Access tokens, see tokens.go.
	slow    *hasher
	tries   tries
	tmu     sync.Mutex
	proving map[string]chan struct{}
	proven  map[string][]byte        // fast fingerprints of secrets that were right
	stray   map[string]time.Duration // right secrets from wrong networks

	// Companions that wait for a person, see companion.go.
	pmu   sync.Mutex
	pairs []*pair
}

const (
	manage    = "people.manage"
	emergency = "access.emergency"
	policy    = "access.policy"
)

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := register(k)
	return err
}

func register(k *core.Kernel) (*Module, error) {
	if err := k.Migrate("IAM", steps); err != nil {
		return nil, err
	}
	box, err := loadBox(k)
	if err != nil {
		return nil, err
	}
	m := &Module{k: k, box: box, hash: newHasher(), slow: newHasher(), start: time.Now(), now: time.Now, proven: map[string][]byte{}, proving: map[string]chan struct{}{}, stray: map[string]time.Duration{}}
	m.tick = func() time.Duration { return time.Since(m.start) }
	m.guard = newGuard(func() time.Duration { return m.tick() }, func() pace { return paces[k.Settings.String("iam.sign-in-delay")] })
	m.keys = newChallenges(func() time.Duration { return m.tick() })
	if err := m.defineSettings(k); err != nil {
		return nil, err
	}
	k.IDs = m
	k.Provide("iam", m)
	k.EventsNeed("IAM", manage)

	m.registerSignIn()
	m.registerConfirm()
	m.registerMethods()
	m.registerSessions()
	m.registerLock()
	m.registerLimits()
	m.registerBlocks()
	m.registerTokens()
	m.registerCompanion()
	m.registerEmergency()
	m.registerNews()
	m.registerMove()
	m.registerRecover()
	registerDev(m)

	k.OnStart(func(ctx context.Context) error {
		if err := m.startClock(ctx); err != nil {
			return err
		}
		m.sweep(ctx)
		k.Every(30*time.Second, m.sweep)
		return nil
	})
	return m, nil
}

// loadBox reads the master key. Tests have none and get one of their own.
func loadBox(k *core.Kernel) (*seal.Box, error) {
	box, err := seal.Load(k.Dirs.MasterKey(), "iam.totp")
	if errors.Is(err, os.ErrNotExist) && k.Dirs.Dev {
		return seal.New(random(seal.KeySize), "iam.totp")
	}
	return box, err
}

func (m *Module) defineSettings(k *core.Kernel) error {
	limits := m.limitsChanged
	day := 24 * 60
	return errors.Join(
		k.Setting(core.SettingDef{Key: "iam.second-factor", Kind: core.Choice, Default: "public", Options: []string{"public", "everywhere"}}),
		k.Setting(core.SettingDef{Key: "iam.idle-limit-in-a-tunnel", Kind: core.Int, Default: 12 * 60, Min: 5, Max: 30 * day, Unit: "min", Permission: policy, Changed: limits}),
		k.Setting(core.SettingDef{Key: "iam.idle-limit-on-a-public-address", Kind: core.Int, Default: 2 * 60, Min: 5, Max: 7 * day, Unit: "min", Permission: policy, Changed: limits}),
		k.Setting(core.SettingDef{Key: "iam.absolute-limit-in-a-tunnel", Kind: core.Int, Default: 30 * 24, Min: 1, Max: 90 * 24, Unit: "h", Permission: policy, Changed: limits}),
		k.Setting(core.SettingDef{Key: "iam.absolute-limit-on-a-public-address", Kind: core.Int, Default: 7 * 24, Min: 1, Max: 30 * 24, Unit: "h", Permission: policy, Changed: limits}),
		k.Setting(core.SettingDef{Key: limitsByRole, Kind: core.Text, Default: "", Max: 500, Module: "IAM", Permission: policy, Changed: limits,
			Name: "Session limits by role", Meaning: "Exceptions for roles, each with the time without activity and the latest end, for example “Viewer 7d 90d; Administrator 30min 12h”.",
			Check: func(v any) error { _, err := parseRoleLimits(v.(string)); return err }}),
		k.Setting(core.SettingDef{Key: displayDays, Kind: core.Int, Default: 90, Min: 1, Max: 90, Unit: "d", Module: "IAM", Permission: policy, Changed: limits,
			Name: "Life of a display", Meaning: "A browser that only shows things, for example on a wall, is signed out after this time. It is never locked and never idle."}),
		k.Setting(core.SettingDef{Key: lockAfter, Kind: core.Int, Default: 15, Min: 0, Max: 480, Unit: "min", Personal: true}),
		k.Setting(core.SettingDef{Key: lockShows, Kind: core.Choice, Default: "clock", Options: []string{"nothing", "clock", "alerts"}, Personal: true, Module: "IAM",
			Name: "On the lock screen", Meaning: "What can be seen while the screen is locked. Names of projects are never shown."}),
		k.Setting(core.SettingDef{Key: newsWhen, Kind: core.Choice, Default: "device", Options: []string{"device", "device-and-place"}, Personal: true, Module: "IAM",
			Name: "Tell me about", Meaning: "When you get a notice about a sign-in to your account: at every new device, or only at a new device in a network where you have not been before."}),
		k.Setting(core.SettingDef{Key: lockMost, Kind: core.Int, Default: 0, Min: 0, Max: 480, Unit: "min", Module: "IAM", Permission: policy,
			Name: "Lock the screen at the latest after", Meaning: "Nobody can choose a longer time without activity than this. 0 leaves it to each person."}),
		k.Setting(core.SettingDef{Key: "iam.validity-of-an-identity-check", Kind: core.Int, Default: 5, Min: 0, Max: 15, Unit: "min"}),
		k.Setting(core.SettingDef{Key: "iam.shortest-password", Kind: core.Int, Default: 12, Min: 8, Max: 64}),
		k.Setting(core.SettingDef{Key: "iam.leaked-passwords", Kind: core.Bool, Default: true}),
		k.Setting(core.SettingDef{Key: "iam.sign-in-delay", Kind: core.Choice, Default: "normal", Options: []string{"gentle", "normal", "strict"}}),
		k.Setting(core.SettingDef{Key: "iam.longest-token-life", Kind: core.Int, Default: 365, Min: 1, Max: 365, Unit: "d"}),
		k.Setting(core.SettingDef{Key: "iam.unused-tokens", Kind: core.Int, Default: 60, Min: 7, Max: 365, Unit: "d"}),
		k.Setting(core.SettingDef{Key: "iam.block-time", Kind: core.Int, Default: 60, Min: 10, Max: day, Unit: "min", Module: "IAM",
			Name: "Block time", Meaning: "How long a network that keeps guessing is refused. Known browsers and the tunnel are never refused."}),
		k.Setting(core.SettingDef{Key: "iam.never-block", Kind: core.Text, Default: "10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, fc00::/7", Max: 2000, Module: "IAM",
			Name: "Never block", Meaning: "Networks that are slowed down but never blocked, separated by commas.",
			Check: func(v any) error { _, err := parseNetworks(v.(string)); return err }}),
	)
}

// Server is what the pages show about this server.
type Server struct {
	Name       string `json:"name"`
	Label      string `json:"label"`
	Colour     string `json:"colour"`
	Production bool   `json:"production"`
	LowMemory  bool   `json:"lowMemory"`
	Version    string `json:"version"`
	Mode       string `json:"mode"`
	// From the SET module: the zone of the server, and the modules that are
	// switched off or only show things (SET-06, SET-07).
	Zone     string   `json:"zone,omitempty"`
	Off      []string `json:"off,omitempty"`
	ViewOnly []string `json:"viewOnly,omitempty"`
}

// Server asks the SET module, which provides "server.look" as a
// func() core.Data with name, label, colour, production and lowMemory. Until
// then the name of the machine is used.
func (m *Module) Server(meta core.Meta) Server {
	s := Server{Version: m.k.Version, Mode: mode(meta)}
	if look, ok := core.Use[func() core.Data](m.k, "server.look"); ok {
		if b, err := json.Marshal(look()); err == nil {
			_ = json.Unmarshal(b, &s)
			s.Version, s.Mode = m.k.Version, mode(meta)
		}
	}
	if s.Name == "" {
		s.Name, _ = os.Hostname()
	}
	if s.Name == "" {
		s.Name = "server"
	}
	return s
}

// Public tells whether a request may have come over an open network. It only
// says no if the address, the caller and the name are all local.
func Public(meta core.Meta) bool {
	return meta.Public || !meta.IP.IsValid() || !meta.IP.Unmap().IsLoopback() || !localHost(HostOf(meta))
}

// Safe tells whether secrets may be typed: encrypted, or inside the machine.
func Safe(meta core.Meta) bool { return meta.TLS || !Public(meta) }

func mode(meta core.Meta) string {
	if Public(meta) {
		return "public"
	}
	return "tunnel"
}

// HostOf is the address in the browser without its port.
func HostOf(meta core.Meta) string {
	h := meta.Host
	if x, _, err := net.SplitHostPort(h); err == nil {
		h = x
	}
	return strings.ToLower(strings.Trim(h, "[]"))
}

func localHost(h string) bool {
	if h == "localhost" {
		return true
	}
	a, err := netip.ParseAddr(h)
	return err == nil && a.IsLoopback()
}

var errUnsafe = fault.New(403, "IAM-UNSAFE", "This address is not encrypted, so NOVA does not accept a sign-in here.", "Open NOVA through the SSH tunnel.")

func digest(token string) []byte { h := sha256.Sum256([]byte(token)); return h[:] }

// newToken has 256 random bits.
func newToken() string { return base64.RawURLEncoding.EncodeToString(random(32)) }

// person is an identity with everything that decides about it.
type person struct {
	core.Person
	login  string
	handle []byte
	why    []string // reasons for full control
}

type query interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

const personColumns = `i.id, i.login, i.name, i.state, i.account, i.full_control, i.handle,
  coalesce((SELECT json_group_array(json_array(id, role, permission, scope, target, env, label, json(except_for), since, until, session, giver, reason))
    FROM iam_right WHERE person = i.id AND ended_at = ''), '[]')`

// scanPerson reads somebody with the rights that count without a session. A
// rule that cannot be read makes the whole person unreadable: nothing is
// permitted on a guess.
func scanPerson(row interface{ Scan(...any) error }, more ...any) (*person, error) {
	return scanPersonIn(row, new(string), more...)
}

// scanPersonIn adds the raised rights of the session whose identity is in
// session after the scan.
func scanPersonIn(row interface{ Scan(...any) error }, session *string, more ...any) (*person, error) {
	var p person
	var full, rights string
	if err := row.Scan(append([]any{&p.ID, &p.login, &p.Name, &p.State, &p.Account, &full, &p.handle, &rights}, more...)...); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(full), &p.why); err != nil {
		return nil, err
	}
	p.FullControl = len(p.why) > 0
	all, err := readGrants([]byte(rights))
	if err != nil {
		return nil, err
	}
	p.setGrants(slices.DeleteFunc(all, func(g core.Grant) bool { return g.Session != "" && g.Session != *session }))
	return &p, nil
}

func (m *Module) person(ctx context.Context, q query, where string, arg any) (*person, error) {
	return scanPerson(q.QueryRowContext(ctx, `SELECT `+personColumns+` FROM iam_identity i WHERE `+where, arg))
}

// PersonIn is Person with the raised rights of one session.
func (m *Module) PersonIn(ctx context.Context, id, session string) (*core.Person, error) {
	if len(session) == tokenID {
		var ok bool
		err := m.k.DB().QueryRowContext(ctx, `SELECT state = 'active' AND until > ? FROM iam_token WHERE id = ?`, core.FormatTime(m.now()), session).Scan(&ok)
		if err != nil && !errNoRows(err) {
			return nil, err
		}
		if err == nil && !ok {
			return nil, fault.NotFound()
		}
	}
	p, err := scanPersonIn(m.k.DB().QueryRowContext(ctx, `SELECT `+personColumns+` FROM iam_identity i WHERE i.id = ?`, id), &session)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fault.NotFound()
	}
	if err != nil {
		return nil, err
	}
	return &p.Person, nil
}

// Person implements core.Identities.
func (m *Module) Person(ctx context.Context, id string) (*core.Person, error) {
	p, err := m.person(ctx, m.k.DB(), "i.id = ?", id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fault.NotFound()
	}
	if err != nil {
		return nil, err
	}
	return &p.Person, nil
}

// HasOwner tells whether the server belongs to somebody.
func (m *Module) HasOwner(ctx context.Context) (bool, error) {
	var n int
	err := m.k.DB().QueryRowContext(ctx, `SELECT count(*) FROM iam_owner`).Scan(&n)
	return n > 0, err
}

// rank orders roles; a smaller number is stronger. Full control through the
// account counts like an Administrator.
func rank(p *core.Person) int { return Rank(p) }

// Rank is the strength of a person: 0 for an Owner, 1 for an Administrator.
func Rank(p *core.Person) int {
	r := len(catalog.Roles)
	for _, x := range p.Roles {
		if i := slices.Index(catalog.Roles, x); i >= 0 {
			r = min(r, i)
		}
	}
	if p.FullControl {
		r = min(r, 1)
	}
	return r
}

// tell announces an event about a person to those who manage people, and to
// the person if they are not one of them.
func (m *Module) tell(p *core.Person, name string, o core.Object, d core.Data) {
	m.k.Emit(name, o, d)
	if p != nil && !m.k.Everywhere(p, manage) {
		m.k.EmitTo(p.ID, name, o, d)
	}
}

func personObject(p *core.Person) core.Object {
	return core.Object{Kind: "person", ID: p.ID, Name: p.Name}
}
