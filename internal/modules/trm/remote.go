package trm

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/worker/trm"
	"github.com/nova-desktop/nova/internal/worker/trm/remote"
)

// Shells on other machines (TRM-10). The way goes from this server with the
// account of the person; NOVA keeps names, keys and identities.

const (
	connectionsMost = 200
	keysMost        = 50
)

type Connection struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	remote.Target
	UsedAt string `json:"usedAt,omitempty"`
}

func (in Connection) Object() core.Object {
	return core.Object{Kind: "connection", ID: in.ID, Name: in.Name}
}

type RemotesOut struct {
	Connections []Connection `json:"connections"`
	Keys        []remote.Key `json:"keys"`
	// Recent is the key that was used last.
	Recent string `json:"recent,omitempty"`
}

type KeyNameIn struct {
	Name string `json:"name"`
}

func (in KeyNameIn) Object() core.Object { return core.Object{Kind: "ssh-key", Name: in.Name} }

type KeyBringIn struct {
	Name string `json:"name"`
	// Private is the text of the key file. It goes into the secret store and
	// never comes back.
	Private string `json:"private"`
}

func (in KeyBringIn) Object() core.Object { return core.Object{Kind: "ssh-key", Name: in.Name} }

type TrustIn struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	Key  string `json:"key"`
	// Print is the fingerprint that the person has compared.
	Print string `json:"print"`
}

func (in TrustIn) Object() core.Object {
	return core.Object{Kind: "machine", ID: in.Host, Name: in.Host}
}

type ConnectIn struct {
	// ID of a saved connection, or a target.
	ID   string         `json:"id,omitempty"`
	To   *remote.Target `json:"to,omitempty"`
	Cols int            `json:"cols,omitempty"`
	Rows int            `json:"rows,omitempty"`
}

func (in ConnectIn) Object() core.Object { return core.Object{Kind: "connection", ID: in.ID} }

func (m *module) registerRemote() {
	k := m.k
	core.Handle(k, core.Action{Name: "terminal.remotes", Feature: "TRM-10", Risk: core.View}, m.remotes)
	core.Handle(k, core.Action{Name: "terminal.remote.save", Feature: "TRM-10"}, m.saveConnection)
	core.Handle(k, core.Action{Name: "terminal.remote.remove", Feature: "TRM-10"}, m.removeConnection)
	core.Handle(k, core.Action{Name: "terminal.remote.import", Feature: "TRM-10", Risk: core.View}, func(c *core.Ctx, _ struct{}) (trm.ImportOut, error) {
		return core.Call[trm.ImportOut](c, c.Worker(), "term.ssh.import", struct{}{})
	})
	core.Handle(k, core.Action{Name: "terminal.remote.key.make", Feature: "TRM-10"}, m.makeKey)
	core.Handle(k, core.Action{Name: "terminal.remote.key.bring", Feature: "TRM-10"}, m.bringKey)
	core.Handle(k, core.Action{Name: "terminal.remote.key.remove", Feature: "TRM-10", Risk: core.Destroy, Fresh: core.No}, m.removeKey)
	core.Handle(k, core.Action{Name: "terminal.remote.trust", Feature: "TRM-10"}, m.trust)
	core.Handle(k, core.Action{Name: "terminal.remote.open", Feature: "TRM-10"}, m.connect)
}

func (m *module) connections(ctx context.Context, person, id string) ([]Connection, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id,name,body,used_at FROM trm_connections WHERE person=?1 AND (?2='' OR id=?2) ORDER BY name COLLATE NOCASE, id`, person, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Connection{}
	for rows.Next() {
		var x Connection
		var b string
		if err := rows.Scan(&x.ID, &x.Name, &b, &x.UsedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(b), &x.Target); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (m *module) keptKeys(ctx context.Context, person string) ([]remote.Key, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id,name,type,public FROM trm_ssh_keys WHERE person=? ORDER BY name COLLATE NOCASE`, person)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []remote.Key{}
	for rows.Next() {
		var k remote.Key
		if err := rows.Scan(&k.ID, &k.Name, &k.Type, &k.Public); err != nil {
			return nil, err
		}
		k.ID = "kept:" + k.ID
		out = append(out, k)
	}
	return out, rows.Err()
}

func (m *module) remotes(c *core.Ctx, _ struct{}) (out RemotesOut, err error) {
	if out.Connections, err = m.connections(c, c.Person.ID, ""); err != nil {
		return out, err
	}
	if out.Keys, err = m.keptKeys(c, c.Person.ID); err != nil {
		return out, err
	}
	last := ""
	for _, x := range out.Connections {
		if x.UsedAt > last {
			last, out.Recent = x.UsedAt, x.Key
		}
	}
	// Keys of the own folder; without the worker the rest is still of use.
	if l, err := core.Call[trm.KeysOut](c, c.Worker(), "term.ssh.keys", struct{}{}); err == nil {
		out.Keys = append(out.Keys, l.Keys...)
	}
	return out, nil
}

func (m *module) saveConnection(c *core.Ctx, in Connection) (Connection, error) {
	if strings.TrimSpace(in.Name) == "" {
		return in, fault.Invalid("name", "Give the connection a name.")
	}
	if err := checkName(in.Name); err != nil {
		return in, err
	}
	if err := in.Target.Check(); err != nil {
		return in, err
	}
	if _, err := m.kept(c, in.Target, false); err != nil {
		return in, err
	}
	body, err := json.Marshal(in.Target)
	if err != nil {
		return in, err
	}
	if in.ID == "" {
		in.ID = core.NewID()
	}
	c.Note("target", in.User+"@"+in.Host)
	return in, m.k.Tx(c, func(tx *sql.Tx) error {
		var n int
		var owner string
		if err := tx.QueryRow(`SELECT count(*) FROM trm_connections WHERE person=? AND id<>?`, c.Person.ID, in.ID).Scan(&n); err != nil {
			return err
		}
		if n >= connectionsMost {
			return fault.New(409, "TRM-CONNECTIONS", "You have 200 saved connections, which is the limit.", "Delete one that you no longer need.")
		}
		if err := tx.QueryRow(`SELECT person FROM trm_connections WHERE id=?`, in.ID).Scan(&owner); err == nil && owner != c.Person.ID {
			return fault.NotFound()
		}
		_, err := tx.Exec(`INSERT INTO trm_connections VALUES (?,?,?,?,?) ON CONFLICT (id) DO UPDATE SET name=excluded.name, body=excluded.body`, in.ID, c.Person.ID, in.Name, string(body), in.UsedAt)
		return err
	})
}

// removeConnection returns what was removed; saving it again is the way back.
func (m *module) removeConnection(c *core.Ctx, in EndIn) (Connection, error) {
	l, err := m.connections(c, c.Person.ID, in.ID)
	if err != nil {
		return Connection{}, err
	}
	if in.ID == "" || len(l) == 0 {
		return Connection{}, fault.NotFound()
	}
	c.Note("target", l[0].User+"@"+l[0].Host)
	_, err = m.k.Records.Exec(c, `DELETE FROM trm_connections WHERE id=? AND person=?`, in.ID, c.Person.ID)
	return l[0], err
}

// kept collects the private keys for a target, or only looks whether they
// belong to this person.
func (m *module) kept(c *core.Ctx, t remote.Target, values bool) (remote.Kept, error) {
	out := remote.Kept{}
	hops := []remote.Hop{t.Hop}
	if t.Via != nil {
		hops = append(hops, *t.Via)
	}
	for _, h := range hops {
		id, ok := strings.CutPrefix(h.Key, "kept:")
		if !ok {
			continue
		}
		var secret string
		err := m.k.DB().QueryRowContext(c, `SELECT secret FROM trm_ssh_keys WHERE id=? AND person=?`, id, c.Person.ID).Scan(&secret)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fault.Invalid("key", "This key no longer exists. Choose another one.")
		}
		if err != nil {
			return nil, err
		}
		if !values {
			continue
		}
		s, ok := core.Use[*scr.Module](m.k, "scr")
		if !ok {
			return nil, fault.Unavailable("The secret store")
		}
		if out[id], err = s.Kept(c, secret); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (m *module) makeKey(c *core.Ctx, in KeyNameIn) (remote.Key, error) {
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return remote.Key{}, err
	}
	b, err := ssh.MarshalPrivateKey(private, "")
	if err != nil {
		return remote.Key{}, err
	}
	p, err := ssh.NewPublicKey(pub)
	if err != nil {
		return remote.Key{}, err
	}
	return m.keepKey(c, in.Name, p, string(pem.EncodeToMemory(b)))
}

func (m *module) bringKey(c *core.Ctx, in KeyBringIn) (remote.Key, error) {
	if len(in.Private) > 64<<10 {
		return remote.Key{}, fault.Invalid("private", "This is not a private key.")
	}
	s, err := ssh.ParsePrivateKey([]byte(strings.TrimSpace(in.Private) + "\n"))
	var locked *ssh.PassphraseMissingError
	if errors.As(err, &locked) {
		return remote.Key{}, fault.Invalid("private", "This key has a password of its own. Put it into your key folder instead, then the terminal asks for the password.")
	}
	if err != nil {
		return remote.Key{}, fault.Invalid("private", "This is not a private key.")
	}
	return m.keepKey(c, in.Name, s.PublicKey(), strings.TrimSpace(in.Private)+"\n")
}

func (m *module) keepKey(c *core.Ctx, name string, pub ssh.PublicKey, private string) (remote.Key, error) {
	none := remote.Key{}
	if strings.TrimSpace(name) == "" {
		return none, fault.Invalid("name", "Give the key a name.")
	}
	if err := checkName(name); err != nil {
		return none, err
	}
	l, err := m.keptKeys(c, c.Person.ID)
	if err != nil {
		return none, err
	}
	if len(l) >= keysMost {
		return none, fault.New(409, "TRM-KEYS", "You have 50 keys in the secret store, which is the limit.", "Delete one that you no longer need.")
	}
	s, ok := core.Use[*scr.Module](m.k, "scr")
	if !ok {
		return none, fault.Unavailable("The secret store")
	}
	id := core.NewID()
	secret, err := s.Keep(c, c.Person.ID, "", "SSH_KEY_"+strings.ToUpper(id), "Key “"+name+"” of "+c.Person.Name+" for other machines", private)
	if err != nil {
		return none, err
	}
	k := remote.Key{ID: "kept:" + id, Name: name, Type: pub.Type(), Public: remote.PublicLine(pub, name)}
	c.Note("fingerprint", ssh.FingerprintSHA256(pub))
	if _, err := m.k.Records.Exec(c, `INSERT INTO trm_ssh_keys VALUES (?,?,?,?,?,?,?)`, id, c.Person.ID, name, k.Type, k.Public, secret, core.Now()); err != nil {
		return none, errors.Join(err, s.Drop(c, secret))
	}
	return k, nil
}

func (m *module) removeKey(c *core.Ctx, in EndIn) (struct{}, error) {
	id := strings.TrimPrefix(in.ID, "kept:")
	l, err := m.connections(c, c.Person.ID, "")
	if err != nil {
		return struct{}{}, err
	}
	for _, x := range l {
		if x.Key == "kept:"+id || x.Via != nil && x.Via.Key == "kept:"+id {
			return struct{}{}, fault.New(409, "TRM-KEY-USED", "The connection “"+x.Name+"” uses this key.", "Choose another key there first.")
		}
	}
	var secret string
	err = m.k.DB().QueryRowContext(c, `SELECT secret FROM trm_ssh_keys WHERE id=? AND person=?`, id, c.Person.ID).Scan(&secret)
	if errors.Is(err, sql.ErrNoRows) {
		return struct{}{}, fault.NotFound()
	}
	if err != nil {
		return struct{}{}, err
	}
	if s, ok := core.Use[*scr.Module](m.k, "scr"); ok {
		if err := s.Drop(c, secret); err != nil {
			return struct{}{}, err
		}
	}
	_, err = m.k.Records.Exec(c, `DELETE FROM trm_ssh_keys WHERE id=?`, id)
	return struct{}{}, err
}

func (m *module) trust(c *core.Ctx, in TrustIn) (struct{}, error) {
	raw, err := base64.StdEncoding.DecodeString(in.Key)
	if err != nil {
		return struct{}{}, fault.Invalid("key", "This is not a key.")
	}
	k, err := ssh.ParsePublicKey(raw)
	if err != nil {
		return struct{}{}, fault.Invalid("key", "This is not a key.")
	}
	if p := ssh.FingerprintSHA256(k); strings.TrimRight(strings.TrimSpace(in.Print), "=") != p {
		return struct{}{}, fault.Invalid("print", "This is not the fingerprint that the machine shows now. Do not connect before you know why.")
	}
	c.Note("target", in.Host)
	c.Note("fingerprint", ssh.FingerprintSHA256(k))
	return core.Call[struct{}](c, c.Worker(), "term.ssh.trust", trm.TrustIn{Host: in.Host, Port: in.Port, Key: in.Key})
}

func (m *module) connect(c *core.Ctx, in ConnectIn) (trm.OpenOut, error) {
	none := trm.OpenOut{}
	x := Connection{}
	switch {
	case in.ID != "":
		l, err := m.connections(c, c.Person.ID, in.ID)
		if err != nil {
			return none, err
		}
		if len(l) == 0 {
			return none, fault.NotFound()
		}
		x = l[0]
	case in.To != nil:
		x.Target = *in.To
	default:
		return none, fault.Invalid("to", "Choose a connection.")
	}
	if err := x.Target.Check(); err != nil {
		return none, err
	}
	c.Note("target", x.User+"@"+x.Host)
	kept, err := m.kept(c, x.Target, true)
	if err != nil {
		return none, err
	}
	i, err := m.start(c, trm.OpenIn{Cols: in.Cols, Rows: in.Rows, Name: x.Name, Ssh: &trm.SshIn{Target: x.Target, Kept: kept, Name: x.Name}})
	if err != nil {
		return none, err
	}
	if x.ID != "" {
		_, _ = m.k.Records.Exec(c, `UPDATE trm_connections SET used_at=? WHERE id=?`, core.Now(), x.ID)
	}
	m.k.EmitTo(c.Person.ID, "terminal.remote-opened", object(i.Info), core.Data{"target": x.Host, "user": x.User, "account": i.Account, "by": c.Person.Name})
	return i, nil
}
