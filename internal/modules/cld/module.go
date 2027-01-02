// Package cld is the module for the cloud provider link (CLD): what the
// machine reveals about itself (CLD-01), the firewall of the provider beside
// the own one (CLD-03), and the way in when the network is gone (CLD-10).
//
// Core has no contact with the network. The sender asks the description
// service and the provider (see the package cloud). The access data of a
// provider lie in Secrets only.
package cld

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
	"github.com/nova-desktop/nova/internal/modules/cld/cloud"
	"github.com/nova-desktop/nova/internal/modules/mon"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/modules/sec"
	"github.com/nova-desktop/nova/internal/rpc"
)

const setAsk = "cld.ask-the-machine-s-description"

// facts are old after a day; a machine can get another size after a stop.
const factsFor = 24 * time.Hour

type empty struct{}

var server = core.Object{Kind: "server", ID: "server", Name: "server"}

// inside is what this module needs from the Security Center.
type inside interface {
	InsideOf(c *core.Ctx) (sec.Inside, error)
	CameIn(c *core.Ctx, after time.Time) (bool, error)
}

// secrets is where access data lie.
type secrets interface {
	Keep(ctx context.Context, person, id, name, note, value string) (string, error)
	Kept(ctx context.Context, id string) (string, error)
	Drop(ctx context.Context, id string) error
}

// Hardware is how the machine calls itself.
type Hardware struct{ Vendor, Product, Tag, Bios string }

type Module struct {
	k    *core.Kernel
	now  func() time.Time
	dial rpc.Dialer
	hard func() Hardware
	// Providers of other modules, replaced by tests.
	walls func() (inside, bool)
	store func() (secrets, bool)

	asking sync.Mutex // one question to the description service at a time

	mu     sync.Mutex
	facts  *facts
	wall   *cloud.Wall // the last look at the provider
	wallAt time.Time
}

// facts are what the description service said, and when.
type facts struct {
	Self cloud.Self `json:"self"`
	At   time.Time  `json:"at"`
	Boot string     `json:"boot"`
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := register(k)
	return err
}

func register(k *core.Kernel) (*Module, error) {
	m := &Module{k: k, now: time.Now, dial: rpc.Unix(sender.Socket(k.Dirs)), hard: hardware}
	m.walls = func() (inside, bool) { s, ok := core.Use[*sec.Module](k, "sec"); return s, ok }
	m.store = func() (secrets, bool) { s, ok := core.Use[*scr.Module](k, "scr"); return s, ok }
	err := errors.Join(
		k.Migrate("CLD", steps),
		k.Setting(core.SettingDef{Key: setAsk, Kind: core.Bool, Default: true, Permission: "server.settings"}),
	)
	if err != nil {
		return nil, err
	}
	k.EventsNeed("CLD", "cloud.read")
	m.machine()
	m.linking()
	m.doors()
	m.rescue()
	k.Provide("cld", m)
	k.Provide("cld.machine", mon.CloudLink(m))
	k.OnStart(func(ctx context.Context) error {
		m.load(ctx)
		if k.Dirs.Dev {
			return nil // a computer for development has no provider
		}
		k.Go(m.fresh)
		k.Every(time.Hour, m.fresh)
		k.Every(5*time.Second, m.expire)
		k.Every(24*time.Hour, m.remind)
		return nil
	})
	return m, nil
}

// call asks the sender.
func call[Out any](ctx context.Context, m *Module, op string, in any) (out Out, err error) {
	b, err := json.Marshal(in)
	if err != nil {
		return out, err
	}
	r, err := rpc.Do(ctx, m.dial, rpc.Request{Op: op, Params: b})
	if err == nil {
		err = json.Unmarshal(r, &out)
	}
	if f := new(fault.Fault); err != nil && ctx.Err() == nil && !errors.As(err, &f) {
		err = fault.Unavailable("The sender")
	}
	return out, err
}

// hardware reads what the firmware says. Everybody on the server can read it.
func hardware() Hardware {
	read := func(f string) string {
		b, _ := os.ReadFile("/sys/class/dmi/id/" + f)
		return strings.TrimSpace(strings.ToValidUTF8(string(b), ""))
	}
	return Hardware{Vendor: read("sys_vendor"), Product: read("product_name"), Tag: read("chassis_asset_tag"), Bios: read("bios_version")}
}

// Hyper-V and Azure have the same maker, and only Azure this number.
const azureTag = "7783-7084-3265-9085-8269-3286-77"

// providerOf recognises the provider; empty for an unknown one.
func providerOf(h Hardware) string {
	v, p := strings.ToLower(h.Vendor), strings.ToLower(h.Product)
	switch {
	case strings.Contains(v, "amazon ec2"), strings.Contains(strings.ToLower(h.Bios), "amazon"):
		return cloud.AWS
	case v == "google" && strings.Contains(p, "google compute engine"):
		return cloud.Google
	case strings.Contains(v, "microsoft corporation") && h.Tag == azureTag:
		return cloud.Azure
	case v == "hetzner":
		return cloud.Hetzner
	case v == "digitalocean":
		return cloud.Ocean
	}
	return ""
}

var steps = []string{`
CREATE TABLE cld_state (key TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT;
-- The link to the provider. The access data lie in Secrets under this id.
CREATE TABLE cld_link (
  one INTEGER PRIMARY KEY CHECK (one = 1),
  provider TEXT NOT NULL, region TEXT NOT NULL, server TEXT NOT NULL, secret TEXT NOT NULL,
  at TEXT NOT NULL, by_name TEXT NOT NULL
) STRICT;
-- Changes of the firewall of the provider with the rules before and after (CLD-03).
CREATE TABLE cld_change (
  id TEXT PRIMARY KEY, at TEXT NOT NULL, person TEXT NOT NULL, name TEXT NOT NULL, reason TEXT NOT NULL,
  grp TEXT NOT NULL, group_name TEXT NOT NULL, door TEXT NOT NULL,
  before TEXT NOT NULL, after TEXT NOT NULL,
  until TEXT NOT NULL,             -- it returns then unless somebody confirms; '' for never
  ends TEXT NOT NULL,              -- a door for a time closes then; '' for no end
  state TEXT NOT NULL CHECK (state IN ('sending','waiting','done','returned','ended','broken')),
  trouble TEXT NOT NULL DEFAULT ''
) STRICT;
CREATE INDEX cld_change_at ON cld_change(at);
-- When somebody has tried the way in for emergencies (CLD-10).
CREATE TABLE cld_tried (at TEXT PRIMARY KEY, provider TEXT NOT NULL, name TEXT NOT NULL, worked INTEGER NOT NULL) STRICT;
`}

func (m *Module) state(ctx context.Context, key string) string {
	var v string
	_ = m.k.DB().QueryRowContext(ctx, `SELECT value FROM cld_state WHERE key=?`, key).Scan(&v)
	return v
}

func (m *Module) setState(ctx context.Context, key, value string) error {
	_, err := m.k.Records.Exec(ctx, `INSERT INTO cld_state VALUES (?,?) ON CONFLICT DO UPDATE SET value=excluded.value`, key, value)
	return err
}
