package sec

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	worker "github.com/nova-desktop/nova/internal/worker/sec"
)

// Key is one key with its owner (SEC-05). The comment inside a key is only a
// hint, because anyone can write anything into it.
type Key struct {
	secapi.Key
	// Owner is the name that somebody has confirmed in NOVA, or empty.
	Owner  string `json:"owner"`
	Person string `json:"person,omitempty"`
	// Gone: the owner was removed from NOVA.
	Gone  bool   `json:"gone"`
	Since string `json:"since,omitempty"` // since when NOVA knows the owner
	// Uses are the latest sign-ins with it, the last one first.
	Uses []secapi.Use `json:"uses"`
	// Removable: every line of it lies in NOVA's own sections. Another key can
	// only be refused on the whole server.
	Removable bool `json:"removable"`
}

// Gone is a key that was removed and can be put back for 30 days.
type Gone struct {
	ID          string   `json:"id"`
	Fingerprint string   `json:"fingerprint"`
	Kind        string   `json:"kind"`
	Way         string   `json:"way"` // removed or refused
	Accounts    []string `json:"accounts"`
	Owner       string   `json:"owner"`
	At          string   `json:"at"`
	By          string   `json:"by"`
	Until       string   `json:"until"`
}

type Keys struct {
	Keys     []Key    `json:"keys"`
	Unread   []string `json:"unread"` // files that could not be read
	KeysFrom string   `json:"keysFrom,omitempty"`
	Agents   []string `json:"agents"`
	// Since is the beginning of the system's records.
	Since  string     `json:"since"`
	Cut    bool       `json:"cut"`
	Gone   []Gone     `json:"gone"`
	People []Somebody `json:"people"`
	// Accounts that can get a key.
	Accounts []string `json:"accounts"`
	// Account is the person's own.
	Account string `json:"account"`
}

type Somebody struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Account string `json:"account"`
}

const mostUses = 5

func (m *Module) somebodies(ctx context.Context) []Somebody {
	out := []Somebody{}
	p, ok := core.Use[people](m.k, "iam")
	if !ok {
		return out
	}
	l, err := p.People(ctx)
	if err != nil {
		m.k.Log.Warn("the people are not known", "err", err)
		return out
	}
	for _, x := range l {
		out = append(out, Somebody{x.ID, x.Name, x.Account})
	}
	return out
}

func (m *Module) keys(c *core.Ctx) (out Keys, err error) {
	l, err := core.Call[secapi.Keys](c, c.Helper(), secapi.OpKeys, struct{}{})
	if err != nil {
		return out, err
	}
	m.noteUses(c, l.Uses)
	uses, err := m.uses(c)
	if err != nil {
		return out, err
	}
	by := map[string][]secapi.Use{}
	for _, u := range uses {
		if len(by[u.Fingerprint]) < mostUses {
			by[u.Fingerprint] = append(by[u.Fingerprint], u)
		}
	}
	type known struct {
		person, owner, at, line string
		gone                    bool
	}
	owners := map[string]known{}
	rows, err := m.k.DB().QueryContext(c, `SELECT fingerprint, person, owner, at, line, gone FROM sec_key`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var f string
		var k known
		if err := rows.Scan(&f, &k.person, &k.owner, &k.at, &k.line, &k.gone); err != nil {
			return out, err
		}
		owners[f] = k
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	out = Keys{Keys: make([]Key, 0, len(l.Keys)), Unread: append([]string{}, l.Unread...), KeysFrom: l.KeysFrom, Agents: append([]string{}, l.Agents...),
		Since: core.FormatTime(l.Since), Cut: l.Cut, People: m.somebodies(c), Accounts: []string{}, Account: c.Person.Account}
	for _, k := range l.Keys {
		o := owners[k.Fingerprint]
		x := Key{Key: k, Owner: o.owner, Person: o.person, Gone: o.gone, Since: o.at, Uses: append([]secapi.Use{}, by[k.Fingerprint]...), Removable: o.line != "" && len(k.Places) > 0}
		for _, p := range k.Places {
			x.Removable = x.Removable && p.Own
		}
		out.Keys = append(out.Keys, x)
	}
	if out.Gone, err = m.gone(c); err != nil {
		return out, err
	}
	s, err := core.Call[secapi.SSH](c, c.Helper(), secapi.OpSSH, struct{}{})
	if err != nil {
		return out, err
	}
	for _, a := range s.Accounts {
		out.Accounts = append(out.Accounts, a.Name)
	}
	return out, nil
}

func (m *Module) gone(ctx context.Context) ([]Gone, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, fingerprint, kind, way, places, owner, at, by_name FROM sec_gone WHERE at > ? ORDER BY at DESC LIMIT 200`, core.FormatTime(m.now().AddDate(0, 0, -30)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Gone{}
	for rows.Next() {
		var g Gone
		var places string
		if err := rows.Scan(&g.ID, &g.Fingerprint, &g.Kind, &g.Way, &places, &g.Owner, &g.At, &g.By); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(places), &g.Accounts); err != nil {
			return nil, err
		}
		g.Until = core.FormatTime(core.ParseTime(g.At).AddDate(0, 0, 30))
		out = append(out, g)
	}
	return out, rows.Err()
}

// KeyIn is a new key for an account.
type KeyIn struct {
	Account string `json:"account"`
	Key     string `json:"key"`
	// Person is an identity of NOVA; Owner is the name of a machine or of
	// somebody who does not use NOVA. One of them is required.
	Person string         `json:"person"`
	Owner  string         `json:"owner"`
	From   []netip.Prefix `json:"from"`
	Until  *time.Time     `json:"until,omitempty"`
	Tunnel bool           `json:"tunnel"`
}

func sshAccount(name string) core.Object {
	if name == "" {
		return sshObject
	}
	return core.Object{Kind: "account", ID: name, Name: name}
}

func (in KeyIn) Object() core.Object { return sshAccount(in.Account) }

type OwnerIn struct {
	Fingerprint string `json:"fingerprint"`
	Person      string `json:"person"`
	Owner       string `json:"owner"`
}

func (in OwnerIn) Object() core.Object {
	return core.Object{Kind: "ssh-key", ID: in.Fingerprint, Name: in.Fingerprint}
}

// RemoveIn takes a key away: from one account, or refused on the whole server
// if no account is named.
type RemoveIn struct {
	Fingerprint string `json:"fingerprint"`
	Account     string `json:"account"`
	Minutes     int    `json:"minutes,omitempty"`
}

func (in RemoveIn) Object() core.Object { return sshAccount(in.Account) }

type goneIn struct {
	ID string `json:"id"`
}

func (goneIn) Object() core.Object { return sshObject }

type Removed struct {
	// Waiting is set if the SSH server had to learn about the list of refused
	// keys, which has to be confirmed like its other settings.
	Waiting *Waiting `json:"waiting,omitempty"`
}

var ownerForm = regexp.MustCompile(`^[\pL\pN][\pL\pN .,_@()'’-]{0,79}$`)

// owner finds the name for an owner.
func (m *Module) owner(c *core.Ctx, person, name string) (string, error) {
	if person != "" {
		for _, p := range m.somebodies(c) {
			if p.ID == person {
				return p.Name, nil
			}
		}
		return "", fault.Invalid("person", "This person is not in NOVA.")
	}
	if name = strings.TrimSpace(name); !ownerForm.MatchString(name) {
		return "", fault.Invalid("owner", "Name the person or the machine that owns this key, with letters, digits and spaces.")
	}
	return name, nil
}

// comment is the name as the line in the file has it.
func comment(name string) string {
	s := strings.Map(func(r rune) rune {
		if ownerForm.MatchString("a" + string(r)) {
			return r
		}
		return '-'
	}, name)
	if s = strings.TrimLeft(s, " .,_@()'’-"); s == "" {
		return "key"
	}
	if r := []rune(s); len(r) > 80 {
		return string(r[:80])
	}
	return s
}

// limits of a key, to put it back as it was.
type limits struct {
	From   []netip.Prefix `json:"from"`
	Until  *time.Time     `json:"until,omitempty"`
	Tunnel bool           `json:"tunnel"`
}

// written is what NOVA keeps of a key it has written, per account.
type written struct {
	Key    string            `json:"key"`
	Limits map[string]limits `json:"limits"`
}

func (m *Module) writtenKey(ctx context.Context, f string) (w written) {
	var s string
	_ = m.k.DB().QueryRowContext(ctx, `SELECT line FROM sec_key WHERE fingerprint = ?`, f).Scan(&s)
	_ = json.Unmarshal([]byte(s), &w)
	if w.Limits == nil {
		w.Limits = map[string]limits{}
	}
	return w
}

func (m *Module) noteKey(ctx context.Context, by, f, person, owner string, w written) error {
	line := ""
	if w.Key != "" {
		b, err := json.Marshal(w)
		if err != nil {
			return err
		}
		line = string(b)
	}
	_, err := m.k.Records.Exec(ctx, `INSERT INTO sec_key (fingerprint,person,owner,line,at,by_name) VALUES (?,?,?,?,?,?) ON CONFLICT DO UPDATE SET
		person = excluded.person, owner = excluded.owner, line = excluded.line, gone = 0, by_name = excluded.by_name`, f, person, owner, line, core.FormatTime(m.now()), by)
	return err
}

func (m *Module) addKey(c *core.Ctx, in KeyIn) (secapi.KeyAdded, error) {
	var none secapi.KeyAdded
	name, err := m.owner(c, in.Person, in.Owner)
	if err != nil {
		return none, err
	}
	if err := networks("from", in.From); err != nil {
		return none, err
	}
	l := limits{From: append([]netip.Prefix{}, in.From...), Until: in.Until, Tunnel: in.Tunnel}
	out, err := m.writeKey(c, in.Account, in.Key, name, l)
	if err != nil {
		return none, err
	}
	w := m.writtenKey(c, out.Fingerprint)
	w.Key, w.Limits[in.Account] = pure(in.Key), l
	_, by := personOf(c)
	if err := m.noteKey(context.WithoutCancel(c), by, out.Fingerprint, in.Person, name, w); err != nil {
		return none, err
	}
	return out, nil
}

// writeKey has the helper write one line and announces it.
func (m *Module) writeKey(c *core.Ctx, account, key, owner string, l limits) (secapi.KeyAdded, error) {
	out, err := core.Call[secapi.KeyAdded](c, c.Helper(), secapi.OpKeyAdd, secapi.KeyAdd{Account: account, Key: key, Owner: comment(owner), From: l.From, Until: l.Until, Tunnel: l.Tunnel})
	if err != nil {
		return out, err
	}
	c.Note("fingerprint", out.Fingerprint)
	c.Note("owner", owner)
	c.Note("account", account)
	c.Note("onlyTunnel", l.Tunnel)
	m.keyChanged(c, out.Fingerprint, owner, account, "added")
	return out, nil
}

func (m *Module) keyChanged(c *core.Ctx, f, owner, account, what string) {
	c.EmitFor("ssh.key-changed", core.Object{Kind: "ssh-key", ID: f, Name: f}, core.Data{"fingerprint": f, "owner": owner, "account": account, "change": what})
}

// pure is the key without its comment.
func pure(s string) string {
	f := strings.Fields(s)
	if len(f) < 2 {
		return ""
	}
	return f[0] + " " + f[1]
}

func (m *Module) ownerOf(ctx context.Context, f string) (person, owner string) {
	_ = m.k.DB().QueryRowContext(ctx, `SELECT person, owner FROM sec_key WHERE fingerprint = ?`, f).Scan(&person, &owner)
	return person, owner
}

var printForm = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)

func (m *Module) removeKey(c *core.Ctx, in RemoveIn) (out Removed, err error) {
	if !printForm.MatchString(in.Fingerprint) {
		return out, fault.Invalid("fingerprint", "This is not the fingerprint of a key.")
	}
	if in.Minutes < 0 || in.Minutes > 10 {
		return out, fault.Invalid("minutes", "Choose a time from 1 to 10 minutes.")
	}
	l, err := core.Call[secapi.Keys](c, c.Helper(), secapi.OpKeys, struct{}{})
	if err != nil {
		return out, err
	}
	i := slices.IndexFunc(l.Keys, func(k secapi.Key) bool { return k.Fingerprint == in.Fingerprint })
	if i < 0 {
		return out, fault.NotFound()
	}
	k := l.Keys[i]
	person, owner := m.ownerOf(c, in.Fingerprint)
	c.Note("fingerprint", in.Fingerprint)
	c.Note("owner", owner)
	g := struct {
		way, line string
		limits    map[string]limits
		accounts  []string
	}{way: "refused", limits: map[string]limits{}, accounts: []string{}}
	if in.Account != "" {
		w := m.writtenKey(c, in.Fingerprint)
		if w.Key == "" {
			return out, fault.New(409, "SEC-KEY-NOT-OURS", "NOVA has not written this key, so it does not change its line.", "Refuse the key on the whole server instead.")
		}
		c.Note("account", in.Account)
		if _, err := core.Call[struct{}](c, c.Helper(), secapi.OpKeyDrop, secapi.KeyDrop{Account: in.Account, Fingerprint: in.Fingerprint}); err != nil {
			return out, err
		}
		g.way, g.line, g.accounts = "removed", w.Key, []string{in.Account}
		g.limits[in.Account] = w.Limits[in.Account]
	} else {
		for _, p := range k.Places {
			if !slices.Contains(g.accounts, p.Account) {
				g.accounts = append(g.accounts, p.Account)
			}
		}
		c.Note("accounts", g.accounts)
		r, err := core.Call[secapi.Refused](c, c.Helper(), secapi.OpRefuse, secapi.Refuse{Fingerprint: in.Fingerprint, On: true, Minutes: m.minutes(in.Minutes)})
		if err != nil {
			m.askChanges(context.WithoutCancel(c))
			return out, err
		}
		if r.Waiting != nil {
			w, err := m.sshBegun(c, *r.Waiting, "a key is refused")
			if err != nil {
				return out, err
			}
			out.Waiting = &w
		}
	}
	places, _ := json.Marshal(g.accounts)
	lim, _ := json.Marshal(g.limits)
	_, by := personOf(c)
	_, err = m.k.Records.Exec(context.WithoutCancel(c), `INSERT INTO sec_gone VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		core.NewID(), in.Fingerprint, k.Kind, g.way, string(places), g.line, string(lim), person, owner, core.FormatTime(m.now()), by)
	for _, a := range g.accounts {
		m.keyChanged(c, in.Fingerprint, owner, a, g.way)
	}
	return out, err
}

func (m *Module) putBack(c *core.Ctx, in goneIn) (empty, error) {
	var f, way, places, line, lim, person, owner string
	err := m.k.DB().QueryRowContext(c, `SELECT fingerprint, way, places, line, limits, person, owner FROM sec_gone WHERE id = ? AND at > ?`, in.ID, core.FormatTime(m.now().AddDate(0, 0, -30))).
		Scan(&f, &way, &places, &line, &lim, &person, &owner)
	if err != nil {
		return empty{}, fault.NotFound()
	}
	var accounts []string
	var l map[string]limits
	if err := json.Unmarshal([]byte(places), &accounts); err != nil {
		return empty{}, err
	}
	if err := json.Unmarshal([]byte(lim), &l); err != nil {
		return empty{}, err
	}
	c.Note("fingerprint", f)
	c.Note("owner", owner)
	c.Note("accounts", accounts)
	if way == "refused" {
		if _, err := core.Call[secapi.Refused](c, c.Helper(), secapi.OpRefuse, secapi.Refuse{Fingerprint: f}); err != nil && fault.From(err).Status != 404 {
			return empty{}, err
		}
		for _, a := range accounts {
			m.keyChanged(c, f, owner, a, "allowed")
		}
	} else {
		for _, a := range accounts {
			x := l[a]
			if x.From == nil {
				x.From = []netip.Prefix{}
			}
			if _, err := m.writeKey(c, a, line, owner, x); err != nil {
				return empty{}, err
			}
			w := m.writtenKey(c, f)
			w.Key, w.Limits[a] = line, x
			_, by := personOf(c)
			if err := m.noteKey(context.WithoutCancel(c), by, f, person, owner, w); err != nil {
				return empty{}, err
			}
		}
	}
	_, err = m.k.Records.Exec(context.WithoutCancel(c), `DELETE FROM sec_gone WHERE id = ?`, in.ID)
	return empty{}, err
}

// OwnKey is a key of a person on one account, or on the whole server.
type OwnKey struct {
	Fingerprint string   `json:"fingerprint"`
	Accounts    []string `json:"accounts"`
}

// KeysOf lists the keys that belong to a person, for the page of the person
// and for their removal (PRM-09).
func (m *Module) KeysOf(ctx context.Context, person string) ([]OwnKey, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT fingerprint FROM sec_key WHERE person = ? AND person <> ''`, person)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	mine := map[string]bool{}
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			return nil, err
		}
		mine[f] = true
	}
	out := []OwnKey{}
	if err := rows.Err(); err != nil || len(mine) == 0 {
		return out, err
	}
	c, cancel := m.system(ctx, "security.keys.list", "SEC-05")
	defer cancel()
	l, err := core.Call[secapi.Keys](c, c.Helper(), secapi.OpKeys, struct{}{})
	if err != nil {
		return nil, err
	}
	for _, k := range l.Keys {
		if !mine[k.Fingerprint] || k.Refused {
			continue
		}
		x := OwnKey{Fingerprint: k.Fingerprint, Accounts: []string{}}
		for _, p := range k.Places {
			if !slices.Contains(x.Accounts, p.Account) {
				x.Accounts = append(x.Accounts, p.Account)
			}
		}
		out = append(out, x)
	}
	return out, nil
}

// RemoveKey is the same as in the Security Center, for an action that is
// itself critical with a fresh identity.
func (m *Module) RemoveKey(c *core.Ctx, in RemoveIn) (Removed, error) {
	if !c.MayAll("security.keys") {
		return Removed{}, fault.Forbidden("security.keys")
	}
	if c.Action.Risk < core.Critical || c.Action.Fresh != core.Yes {
		return Removed{}, fault.New(500, "SEC-WEAK-ACTION", "This action may not change keys.", "Change them in the Security Center.")
	}
	return m.removeKey(c, in)
}

func (m *Module) registerKeys() {
	core.Handle(m.k, core.Action{Name: "security.keys.list", Feature: "SEC-05", Permission: "security.read", Risk: core.View}, func(c *core.Ctx, _ empty) (Keys, error) { return m.keys(c) })
	core.Handle(m.k, core.Action{Name: "security.keys.add", Feature: "SEC-05"}, m.addKey)
	core.Handle(m.k, core.Action{Name: "security.keys.remove", Feature: "SEC-05", Timeout: 2 * time.Minute}, m.removeKey)
	core.Handle(m.k, core.Action{Name: "security.keys.back", Feature: "SEC-05", Timeout: time.Minute}, m.putBack)
	core.Handle(m.k, core.Action{Name: "security.keys.fetch", Feature: "SEC-05", Risk: core.View}, func(c *core.Ctx, in worker.HostIn) ([]worker.HostKey, error) {
		return core.Call[[]worker.HostKey](c, c.Worker(), worker.OpHostKeys, in)
	})
	// A name on a key changes nothing on the server.
	core.Handle(m.k, core.Action{Name: "security.keys.owner", Feature: "SEC-05", Risk: core.Change}, func(c *core.Ctx, in OwnerIn) (empty, error) {
		if !printForm.MatchString(in.Fingerprint) {
			return empty{}, fault.Invalid("fingerprint", "This is not the fingerprint of a key.")
		}
		name, err := m.owner(c, in.Person, in.Owner)
		if err != nil {
			return empty{}, err
		}
		c.Note("owner", name)
		_, by := personOf(c)
		return empty{}, m.noteKey(c, by, in.Fingerprint, in.Person, name, m.writtenKey(c, in.Fingerprint))
	})
}

// listen follows what other modules announce.
func (m *Module) listen() {
	m.k.On("person.removed", func(ctx context.Context, e core.Event) {
		id, _ := e.Data["person"].(string)
		if id == "" {
			id = e.Object.ID
		}
		if err := m.k.Tx(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE sec_key SET gone = 1 WHERE person = ? AND person <> ''`, id)
			return err
		}); err != nil {
			m.k.Log.Error("the keys of a removed person were not marked", "err", err)
		}
	})
	m.k.On("session.refused", m.refusedSignIn)
	for _, n := range []string{"port.opened", "port.exposed"} {
		m.k.On(n, func(context.Context, core.Event) { m.forgetLook() })
	}
}
