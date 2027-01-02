// Package sec is the SEC module of Core: the Security Center.
//
// It holds the firewall (SEC-02), the look from outside (SEC-03), the SSH
// server (SEC-04), its keys (SEC-05) and blocked attackers (SEC-06). Core
// decides who may do something, keeps the records and explains. Every change is
// made by the Privileged Helper, which examines every value again.
//
// For the other features of the module: AddCheck registers a check whose
// findings the security score collects with Checks (see checks.go). For other
// modules: core.Use[sec.Doors](k, "sec.doors") (see doors.go).
package sec

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/modules/alr"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	setAfter  = "sec.block-after"
	setLength = "sec.length-of-a-block"
	// The same waiting time counts for everything that could lock people out.
	setMinutes = "svc.time-to-confirm-vital-changes"

	patient = 40 * time.Second
)

type empty struct{}

type Module struct {
	k   *core.Kernel
	now func() time.Time

	asking sync.Mutex // one question about waiting changes at a time

	mu       sync.Mutex
	changes  []Waiting
	checks   []Check
	wall     *secapi.Firewall // the last look at the doors
	wallAt   time.Time
	wallMine int64 // grows with every change, so that an old look is not kept
	stale    bool  // something has changed since the last look

	guard guard

	visiting     sync.Mutex     // one look at the sign-ins at a time
	visitTrouble string         // under mu
	refused      map[string]int // under mu: failures at the sign-in of NOVA, by origin
	weighing     sync.Mutex     // one comparison of the software at a time
	scoring      sync.Mutex     // one run of all checks at a time
	scoreAgain   bool           // under mu: something has happened that the checks look at
	weakAgain    bool           // under mu: packages have changed
	// Replaced by tests.
	read func(name string) ([]byte, error)
	dial rpc.Dialer // to the sender
}

// people is what this module needs from the sign-in (IAM).
type people interface {
	Known(ctx context.Context) ([]netip.Addr, error)
	NeverBlocked() []netip.Prefix
	People(ctx context.Context) ([]iam.PersonInfo, error)
}

// Register adds the module to Core.
func Register(k *core.Kernel) error {
	_, err := register(k)
	return err
}

func register(k *core.Kernel) (*Module, error) {
	m := &Module{k: k, now: time.Now, refused: map[string]int{}, read: readFile, dial: rpc.Unix(sender.Socket(k.Dirs))}
	m.guard.init()
	err := errors.Join(
		k.Migrate("SEC", steps),
		k.Setting(core.SettingDef{Key: setAfter, Kind: core.Int, Default: 10, Min: 3, Max: 50, Unit: "failures", Permission: "security.block"}),
		k.Setting(core.SettingDef{Key: setLevel, Kind: core.Choice, Default: levelPersonal, Options: []string{levelPersonal, levelPublic, levelStrict}, Permission: "security.harden", Changed: func(ctx context.Context) {
			if err := m.compare(ctx); err != nil {
				k.Log.Warn("the security score was not calculated again", "err", err)
			}
		}}),
		k.Setting(core.SettingDef{Key: setLength, Kind: core.Int, Default: 60, Min: 10, Max: 30 * 24 * 60, Unit: "minutes", Permission: "security.block"}),
	)
	if err != nil {
		return nil, err
	}
	k.EventsNeed("SEC", "security.read")
	m.registerChanges()
	m.registerFirewall()
	m.registerConsent()
	m.registerOutside()
	m.registerSSH()
	m.registerKeys()
	m.registerBlocks()
	m.registerAccounts()
	m.registerIdentity()
	m.registerSignins()
	m.registerWeak()
	m.registerSecrets()
	m.registerScore()
	m.otherChecks()
	m.ownChecks()
	k.Provide("sec", m)
	k.Provide("sec.doors", Doors(doors{m}))
	m.listen()
	k.OnStart(func(ctx context.Context) error {
		if err := m.loadGuard(ctx); err != nil {
			return err
		}
		if a, ok := core.Use[*alr.Module](k, "alerts"); ok {
			a.AddSource([]string{ruleDoor}, m.openDoors)
			a.AddSource([]string{ruleAttack}, m.underAttack)
		}
		if k.Dirs.Dev {
			return nil // a computer for development is not protected by NOVA
		}
		m.run()
		return nil
	})
	return m, nil
}

// run begins the regular work.
func (m *Module) run() {
	m.k.Go(func(ctx context.Context) {
		m.askChanges(ctx)
		m.watch(ctx)
		m.lookAtDoors(ctx)
	})
	m.k.Every(watchEvery, m.watch)
	m.k.Every(5*time.Second, func(ctx context.Context) {
		if m.waiting() {
			m.askChanges(ctx)
		}
	})
	m.k.Every(20*time.Second, func(ctx context.Context) {
		if m.outdated() {
			m.lookAtDoors(ctx)
		}
	})
	m.k.Every(time.Minute, m.tidy)
	m.k.Every(5*time.Minute, m.lookAtDoors)
	m.k.Every(6*time.Hour, m.clean)
	m.k.Go(func(ctx context.Context) {
		m.guardIdentity(ctx)
		m.readVisits(ctx)
		m.noteFull(ctx)
	})
	m.k.Every(5*time.Minute, m.guardIdentity)
	m.k.Every(visitsEvery, m.readVisits)
	m.k.Every(gapsEvery, m.lookForGaps)
	m.k.Every(time.Hour, m.noteFull)
	m.k.Every(5*time.Minute, m.daily)
	m.k.Every(time.Minute, m.rescore)
	m.k.Every(time.Hour, m.weekly)
}

// system is a context for work that NOVA does by itself.
func (m *Module) system(ctx context.Context, action, feature string) (*core.Ctx, context.CancelFunc) {
	ctx, cancel := context.WithTimeout(ctx, patient)
	return m.k.System(ctx, action, feature), cancel
}

func (m *Module) minutes(n int) int {
	if n == 0 {
		if _, ok := m.k.Settings.Def(setMinutes); ok {
			return m.k.Settings.Int(setMinutes)
		}
		return 2
	}
	return n
}

// mine is the address of the person, unless they come through the tunnel. Then
// the helper knows it from the open SSH connections.
func mine(c *core.Ctx) []netip.Addr {
	if c.Meta.IP.IsValid() && !c.Meta.IP.Unmap().IsLoopback() {
		return []netip.Addr{c.Meta.IP.Unmap()}
	}
	return []netip.Addr{}
}

func personOf(c *core.Ctx) (id, name string) {
	if c.Person != nil {
		return c.Person.ID, c.Person.Name
	}
	return "", ""
}

// clean removes records that are over.
func (m *Module) clean(ctx context.Context) {
	month, year := core.FormatTime(m.now().AddDate(0, 0, -30)), core.FormatTime(m.now().AddDate(-1, 0, 0))
	for _, x := range [][2]string{
		{`DELETE FROM sec_gone WHERE at < ?`, month},
		{`DELETE FROM sec_block WHERE until < ?`, month},
		{`DELETE FROM sec_spared WHERE at < ?`, month},
		{`DELETE FROM sec_change WHERE at < ? AND state <> 'waiting'`, year},
		{`DELETE FROM sec_use WHERE last < ?`, year},
		{`DELETE FROM sec_visit WHERE last < ?`, year},
		{`DELETE FROM sec_gap WHERE stop < ?`, year},
		{`DELETE FROM sec_account WHERE at < ? AND back <> ''`, year},
		{`DELETE FROM sec_beat WHERE at < ?`, month},
		{`DELETE FROM sec_aside WHERE until < ?`, month},
		{`DELETE FROM sec_tried WHERE day < ?`, year},
	} {
		if _, err := m.k.Records.Exec(ctx, x[0], x[1]); err != nil {
			m.k.Log.Error("old records of the Security Center were not removed", "err", err)
			return
		}
	}
}

var steps = []string{`
-- Changes of the firewall and of SSH with the state before and after (SEC-02, SEC-04).
CREATE TABLE sec_change (
  id TEXT PRIMARY KEY,             -- the same as at the safety timer
  kind TEXT NOT NULL CHECK (kind IN ('firewall','ssh')),
  at TEXT NOT NULL, person TEXT NOT NULL, name TEXT NOT NULL, reason TEXT NOT NULL,
  before TEXT NOT NULL, after TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('waiting','confirmed','returned','broken'))
) STRICT;
CREATE INDEX sec_change_at ON sec_change(kind, at);
-- Who a key belongs to (SEC-05). line is the public key, if NOVA has written it.
CREATE TABLE sec_key (
  fingerprint TEXT PRIMARY KEY, person TEXT NOT NULL DEFAULT '', owner TEXT NOT NULL,
  line TEXT NOT NULL DEFAULT '', at TEXT NOT NULL, by_name TEXT NOT NULL, gone INTEGER NOT NULL DEFAULT 0
) STRICT;
-- Keys that were removed, to put them back for 30 days.
CREATE TABLE sec_gone (
  id TEXT PRIMARY KEY, fingerprint TEXT NOT NULL, kind TEXT NOT NULL, way TEXT NOT NULL CHECK (way IN ('removed','refused')),
  places TEXT NOT NULL, line TEXT NOT NULL, limits TEXT NOT NULL, person TEXT NOT NULL, owner TEXT NOT NULL, at TEXT NOT NULL, by_name TEXT NOT NULL
) STRICT;
-- Sign-ins over SSH, kept longer than the records of the system.
CREATE TABLE sec_use (
  account TEXT NOT NULL, method TEXT NOT NULL, fingerprint TEXT NOT NULL, origin TEXT NOT NULL,
  count INTEGER NOT NULL, first TEXT NOT NULL, last TEXT NOT NULL,
  PRIMARY KEY (account, method, fingerprint, origin)
) STRICT;
-- Blocked origins (SEC-06). A row stays 30 days after its end, for the next length.
CREATE TABLE sec_block (
  net TEXT PRIMARY KEY, service TEXT NOT NULL, at TEXT NOT NULL, until TEXT NOT NULL, times INTEGER NOT NULL,
  by_name TEXT NOT NULL, reason TEXT NOT NULL, failures INTEGER NOT NULL, accounts INTEGER NOT NULL
) STRICT;
CREATE INDEX sec_block_until ON sec_block(until);
CREATE TABLE sec_spared (
  net TEXT PRIMARY KEY, service TEXT NOT NULL, at TEXT NOT NULL, failures INTEGER NOT NULL, accounts INTEGER NOT NULL, why TEXT NOT NULL
) STRICT;
CREATE TABLE sec_never (net TEXT PRIMARY KEY, note TEXT NOT NULL, at TEXT NOT NULL, by_name TEXT NOT NULL) STRICT;
-- Small states: what is watched, the mark of the records, the last look from outside.
CREATE TABLE sec_state (key TEXT PRIMARY KEY, value TEXT NOT NULL) STRICT;
`, `
-- Accounts that were closed or taken out of a group here (SEC-12). back is
-- when that was taken back.
CREATE TABLE sec_account (
  id TEXT PRIMARY KEY, at TEXT NOT NULL, account TEXT NOT NULL, what TEXT NOT NULL CHECK (what IN ('locked','group')),
  grp TEXT NOT NULL, note TEXT NOT NULL, until INTEGER NOT NULL, by_name TEXT NOT NULL, back TEXT NOT NULL
) STRICT;
-- Who has asked the identity service of the provider (SEC-17).
CREATE TABLE sec_asker (who TEXT PRIMARY KEY, since TEXT NOT NULL) STRICT;
-- Sign-ins; equal ones shortly after each other are one row (SEC-07).
CREATE TABLE sec_visit (
  id TEXT PRIMARY KEY, kind TEXT NOT NULL CHECK (kind IN ('nova','ssh','console','raise')), ref TEXT NOT NULL,
  account TEXT NOT NULL, person TEXT NOT NULL, origin TEXT NOT NULL, net TEXT NOT NULL, method TEXT NOT NULL, fingerprint TEXT NOT NULL,
  as_account TEXT NOT NULL, program TEXT NOT NULL, device TEXT NOT NULL,
  at TEXT NOT NULL, last TEXT NOT NULL, ended TEXT NOT NULL, count INTEGER NOT NULL, failed INTEGER NOT NULL,
  marks TEXT NOT NULL, answer TEXT NOT NULL CHECK (answer IN ('','asked','mine','other'))
) STRICT;
CREATE INDEX sec_visit_last ON sec_visit(last);
CREATE INDEX sec_visit_account ON sec_visit(account, kind, last);
CREATE INDEX sec_visit_ref ON sec_visit(ref);
-- Failures as numbers, by day and origin.
CREATE TABLE sec_tried (day TEXT NOT NULL, service TEXT NOT NULL, origin TEXT NOT NULL, count INTEGER NOT NULL, PRIMARY KEY (day, service, origin)) STRICT;
-- Ten minutes in which the system has certainly written something, and times
-- for which that is gone.
CREATE TABLE sec_beat (at TEXT PRIMARY KEY) STRICT;
CREATE TABLE sec_gap (start TEXT PRIMARY KEY, stop TEXT NOT NULL, beginning INTEGER NOT NULL) STRICT;
-- Notices of the distribution about installed software (SEC-08).
CREATE TABLE sec_weak (id TEXT PRIMARY KEY, modified TEXT NOT NULL, detail TEXT NOT NULL, at TEXT NOT NULL) STRICT;
-- Exceptions with a reason and an end: weakness, secret or point.
CREATE TABLE sec_aside (
  kind TEXT NOT NULL, key TEXT NOT NULL, until TEXT NOT NULL, reason TEXT NOT NULL, by_name TEXT NOT NULL, at TEXT NOT NULL,
  PRIMARY KEY (kind, key)
) STRICT;
-- Files with secrets that others can read, without the values (SEC-10). mode
-- are the rights before NOVA closed it.
CREATE TABLE sec_find (
  id TEXT NOT NULL, account TEXT NOT NULL, path TEXT NOT NULL, place TEXT NOT NULL, project TEXT NOT NULL, kinds TEXT NOT NULL, line INTEGER NOT NULL,
  who TEXT NOT NULL, grp TEXT NOT NULL, url TEXT NOT NULL, example INTEGER NOT NULL, asked INTEGER NOT NULL, first TEXT NOT NULL, last TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('open','closed')), mode TEXT NOT NULL, closed_at TEXT NOT NULL, by_nova INTEGER NOT NULL, still INTEGER NOT NULL,
  PRIMARY KEY (id, account)
) STRICT;
-- Results of the security score (SEC-01).
CREATE TABLE sec_score (
  at TEXT PRIMARY KEY, score INTEGER NOT NULL, complete INTEGER NOT NULL, level TEXT NOT NULL, open TEXT NOT NULL, why TEXT NOT NULL
) STRICT;
`, `
-- What somebody has agreed to beforehand: close-new, a port that has just
-- opened is closed by itself (PRV-08).
CREATE TABLE sec_consent (what TEXT PRIMARY KEY, person TEXT NOT NULL, name TEXT NOT NULL, at TEXT NOT NULL) STRICT;
`, `
-- The file belongs to another account than the one that has searched.
ALTER TABLE sec_find ADD COLUMN other INTEGER NOT NULL DEFAULT 0;
`}

func (m *Module) state(ctx context.Context, key string) string {
	var v string
	_ = m.k.DB().QueryRowContext(ctx, `SELECT value FROM sec_state WHERE key = ?`, key).Scan(&v)
	return v
}

func (m *Module) setState(ctx context.Context, key, value string) error {
	_, err := m.k.Records.Exec(ctx, `INSERT INTO sec_state VALUES (?,?) ON CONFLICT DO UPDATE SET value = excluded.value`, key, value)
	return err
}
