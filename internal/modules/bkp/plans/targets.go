package plans

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/carry"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/scr"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/vault"
)

const targetsMax = 10

// Rating answers four questions with yes, no or unknown: do copies there
// survive the loss of this machine, the loss of the provider's account, a
// mistake of an administrator, an attack with full rights on this server?
type Rating struct {
	Machine  string `json:"machine"`
	Provider string `json:"provider"`
	Mistake  string `json:"mistake"`
	Attack   string `json:"attack"`
	Same     string `json:"same,omitempty"` // name of the provider that has both
}

var providers = []struct{ name, here, there string }{ // maker of the machine, end of the address
	{"Amazon", "amazon", "amazonaws.com"}, {"Hetzner", "hetzner", "your-objectstorage.com"}, {"Hetzner", "hetzner", "your-storagebox.de"}, {"DigitalOcean", "digitalocean", "digitaloceanspaces.com"},
	{"Google", "google", "googleapis.com"}, {"Vultr", "vultr", "vultrobjects.com"}, {"Linode", "linode", "linodeobjects.com"}, {"Akamai", "akamai", "linodeobjects.com"}, {"Scaleway", "scaleway", "scw.cloud"},
	{"OVH", "ovh", "ovh.net"}, {"OVH", "ovh", "ovh.us"}, {"Oracle", "oracle", "oraclecloud.com"}, {"Contabo", "contabo", "contabostorage.com"},
}

func maker() string {
	b, _ := os.ReadFile("/sys/class/dmi/id/sys_vendor") // absent on other systems
	return strings.ToLower(strings.TrimSpace(string(b)))
}

func rate(p carry.Place, l *carry.Look, here string) Rating {
	r := Rating{Machine: "yes", Provider: "yes", Mistake: "yes", Attack: "yes"}
	host := p.Host
	if u, err := url.Parse(p.Endpoint); err == nil && p.Kind == carry.S3 {
		host = u.Hostname()
	}
	known := false
	for _, x := range providers {
		if there := host == x.there || strings.HasSuffix(host, "."+x.there); there {
			known = true
			if here != "" && strings.Contains(here, x.here) {
				r.Provider, r.Same = "no", x.name
			}
		}
	}
	if !known || here == "" {
		r.Provider = "unknown"
	}
	if p.Kind == carry.Folder {
		// A share lies elsewhere, a disk does not; NOVA cannot always tell.
		r.Machine, r.Provider = "unknown", "unknown"
		if l != nil && l.SameDisk {
			r.Machine, r.Provider = "no", "no"
		}
	}
	if l == nil {
		r.Mistake, r.Attack = "unknown", "unknown"
	} else if l.Deletes && l.Lock != "on" {
		r.Mistake, r.Attack = "no", "no"
	}
	return r
}

// PlaceIn describes a target with its access data.
type PlaceIn struct {
	Target string      `json:"target,omitempty"` // to change one; access data that are empty stay
	Name   string      `json:"name"`
	Place  carry.Place `json:"place"`
	// Expires: the days after which the storage deletes by itself.
	Expires int `json:"expires,omitempty"`
	// Anyway accepts a target on the disk of the system as an additional one.
	Anyway bool `json:"anyway,omitempty"`
}

func (in PlaceIn) Object() core.Object {
	return core.Object{Kind: "backup-target", ID: in.Target, Name: in.Name}
}

type TargetIn struct {
	Target string `json:"target"`
	Name   string `json:"name"`
}

func (in TargetIn) Object() core.Object {
	return core.Object{Kind: "backup-target", ID: in.Target, Name: in.Name}
}

// LookOut is what a visit has shown.
type LookOut struct {
	carry.Look
	Rating Rating `json:"rating"`
	// Foreign copies that no key of this server opens.
	Foreign int `json:"foreign"`
}

// hidden are the parts of a place that never leave Core again.
type hidden struct {
	SecretKey  string `json:"secretKey,omitempty"`
	Password   string `json:"password,omitempty"`
	PrivateKey string `json:"privateKey,omitempty"`
}

func split(p carry.Place) (carry.Place, hidden) {
	h := hidden{p.SecretKey, p.Password, p.PrivateKey}
	p.SecretKey, p.Password, p.PrivateKey = "", "", ""
	return p, h
}

func join(p carry.Place, h hidden) carry.Place {
	p.SecretKey, p.Password, p.PrivateKey = h.SecretKey, h.Password, h.PrivateKey
	return p
}

var (
	nameRule   = regexp.MustCompile(`^[^\p{Cc}"“”]{1,60}$`)
	prefixRule = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]*[a-z0-9])?(/[a-z0-9]([a-z0-9._-]*[a-z0-9])?)*$`)
)

func check(in *PlaceIn) error {
	in.Name = strings.TrimSpace(in.Name)
	if !nameRule.MatchString(in.Name) {
		return fault.Invalid("name", "Enter a name with up to 60 characters.")
	}
	p := &in.Place
	if p.Prefix != "" && (len(p.Prefix) > 200 || !prefixRule.MatchString(p.Prefix) || strings.Contains(p.Prefix, "..")) {
		return fault.Invalid("prefix", "Use small letters, digits, dots, hyphens and “/” between folders.")
	}
	if in.Expires != 0 && (in.Expires < 14 || in.Expires > 36500) {
		return fault.Invalid("expires", "Enter at least 14 days, or nothing if the storage deletes nothing by itself.")
	}
	switch p.Kind {
	case carry.S3:
		u, err := url.Parse(p.Endpoint)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || strings.Trim(u.Path, "/") != "" {
			return fault.Invalid("endpoint", "Enter the address of the storage, beginning with https:// and without a folder.")
		}
		if p.Bucket == "" {
			return fault.Invalid("bucket", "Enter the name of the bucket.")
		}
		if p.AccessKey == "" {
			return fault.Invalid("accessKey", "Enter the access key.")
		}
	case carry.SFTP:
		if p.Host == "" || strings.ContainsAny(p.Host, " /@\r\n") {
			return fault.Invalid("host", "Enter the name of the server.")
		}
		if p.Port == 0 {
			p.Port = 22
		}
		if p.Port < 1 || p.Port > 65535 {
			return fault.Invalid("port", "Enter a port from 1 to 65535.")
		}
		if p.User == "" {
			return fault.Invalid("user", "Enter the name for the sign-in.")
		}
	case carry.Folder:
		if !strings.HasPrefix(p.Folder, "/") {
			return fault.Invalid("folder", "Enter the whole path of the folder, for example /mnt/backup.")
		}
	default:
		return fault.Invalid("kind", "Choose object storage, SFTP, or a folder.")
	}
	return nil
}

// complete fills in access data that a person did not enter again. They stay
// only with the same address: otherwise somebody could have them sent elsewhere.
func (m *Module) complete(ctx context.Context, in *PlaceIn) (*Target, error) {
	if in.Target == "" {
		return nil, nil
	}
	t, err := m.target(ctx, in.Target)
	if err != nil {
		return nil, err
	}
	p, h := split(in.Place)
	if in.Place.Kind == carry.Folder && p.Folder == t.Place.Folder {
		in.Place.Mark = t.Place.Mark
	}
	if h == (hidden{}) && p.Kind == t.Place.Kind && p.Endpoint == t.Place.Endpoint && p.Host == t.Place.Host && p.Port == t.Place.Port && p.User == t.Place.User && p.AccessKey == t.Place.AccessKey {
		if in.Place, err = m.whole(ctx, t); err != nil {
			return nil, err
		}
		in.Place.Prefix, in.Place.Bucket, in.Place.Region, in.Place.Folder, in.Place.OwnNetwork = p.Prefix, p.Bucket, p.Region, p.Folder, p.OwnNetwork
		if p.HostKey != "" {
			in.Place.HostKey = p.HostKey
		}
	}
	return t, nil
}

// whole is the place of a target with its access data.
func (m *Module) whole(ctx context.Context, t *Target) (carry.Place, error) {
	if t.secret == "" {
		return t.Place, nil
	}
	s, err := m.secrets()
	if err != nil {
		return carry.Place{}, err
	}
	v, err := s.Kept(ctx, t.secret)
	if err != nil {
		return carry.Place{}, err
	}
	var h hidden
	if err := json.Unmarshal([]byte(v), &h); err != nil {
		return carry.Place{}, err
	}
	return join(t.Place, h), nil
}

func (m *Module) secrets() (*scr.Module, error) {
	s, ok := core.Use[*scr.Module](m.k, "scr")
	if !ok {
		return nil, fault.Unavailable("The store for secrets")
	}
	return s, nil
}

// way chooses who brings the objects: the helper to folders, the sender to the
// outside.
func (m *Module) way(kind string) carry.Open {
	if kind != carry.Folder {
		return carry.Sender(m.k.Dirs)
	}
	return func(ctx context.Context, op string, in carry.In) (*rpc.Call, error) {
		c := m.k.System(ctx, "backups.carry", "BKP-02")
		return core.Open(c, c.Helper(), op, in)
	}
}

// store opens a target.
func (m *Module) store(ctx context.Context, t *Target) (vault.Store, error) {
	p, err := m.whole(ctx, t)
	if err != nil {
		return nil, err
	}
	return cached{m.reach(p), m.cache() + "/" + t.ID}, nil
}

func (m *Module) look(c *core.Ctx, in PlaceIn) (LookOut, error) {
	out := LookOut{}
	if err := check(&in); err != nil {
		return out, err
	}
	if _, err := m.complete(c, &in); err != nil {
		return out, err
	}
	l, err := m.visit(c, in.Place)
	if err != nil {
		return out, err
	}
	out.Look, out.Rating = l, rate(in.Place, &l, m.maker)
	if in.Place.Kind == carry.SFTP && in.Place.HostKey == "" {
		return out, nil // nothing but the key of the server was asked for
	}
	out.Foreign, err = m.foreign(c, m.reach(in.Place))
	return out, err
}

// foreign counts the keys at a target that this server does not have.
func (m *Module) foreign(ctx context.Context, s vault.Store) (n int, err error) {
	own, err := m.keys(ctx)
	if err != nil {
		return 0, err
	}
	err = s.List(ctx, "keys/", func(o vault.Object) error {
		if !slices.ContainsFunc(own, func(k *Key) bool { return vault.KeyName(k.ID) == o.Name }) {
			n++
		}
		return nil
	})
	return n, err
}

func (m *Module) setTarget(c *core.Ctx, in PlaceIn) (*Target, error) {
	if err := check(&in); err != nil {
		return nil, err
	}
	old, err := m.complete(c, &in)
	if err != nil {
		return nil, err
	}
	if in.Place.Kind == carry.SFTP && in.Place.HostKey == "" {
		return nil, fault.New(409, "BKP-HOST-KEY", "The other server has to be recognised first.", "Look at the target and compare its key.")
	}
	all, err := m.targets(c, ``)
	if err != nil {
		return nil, err
	}
	for _, t := range all {
		if strings.EqualFold(t.Name, in.Name) && t.ID != in.Target {
			return nil, fault.New(409, "BKP-NAME", "There is already a target with this name.", "Choose another name.")
		}
	}
	if old == nil && len(all) >= targetsMax {
		return nil, fault.New(409, "BKP-TARGETS", "A server can have up to 10 targets.", "Disconnect one that you do not need.")
	}
	l, err := m.visit(c, in.Place)
	if err != nil {
		return nil, err
	}
	if l.SameDisk && !in.Anyway {
		return nil, fault.Spec("BKP-02-E2")
	}
	t := &Target{ID: core.NewID(), person: c.Person.ID, AddedAt: core.Now()}
	if old != nil {
		t = old
	}
	if l.Mark != "" {
		in.Place.Mark = l.Mark // from now on only this disk is accepted
	}
	if l.Region != "" {
		in.Place.Region = l.Region
	}
	place, h := split(in.Place)
	moved := old != nil && where(old.Place) != where(place)
	if moved {
		// Its copies are still at the old place: a new target begins empty.
		if held, err := m.copies(c, `JOIN bkp_held x ON x.copy=c.id WHERE x.target=? AND x.state='there' LIMIT 1`, old.ID); err != nil {
			return nil, err
		} else if len(held) > 0 {
			return nil, fault.New(409, "BKP-MOVED", "There are copies at this target, so its place cannot be changed.", "Add the new place as another target.")
		}
	}
	t.Name, t.Place, t.Expires, t.Look, t.LookAt, t.Error, t.ErrorAt = in.Name, place, in.Expires, &l, core.Now(), nil, ""
	t.Rating = rate(place, &l, m.maker)
	if h != (hidden{}) {
		s, err := m.secrets()
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(h) //nolint:gosec // it goes sealed into the store or only into a checksum
		if t.secret, err = s.Keep(c, c.Person.ID, t.secret, "BACKUP_TARGET_"+strings.ToUpper(t.ID), "Access to the backup target “"+t.Name+"”", string(b)); err != nil {
			return nil, err
		}
	}
	if err := m.saveTarget(c, t); err != nil {
		return nil, err
	}
	// All keys lie at every target: with the words, a new server can read them.
	if err := m.placeKeys(c, t); err != nil {
		m.k.Log.Warn("the key was not stored at a new target; the next copy does it", "err", err)
	}
	c.Target = t.object()
	c.Note("kind", place.Kind)
	c.Note("place", where(place))
	c.Note("deletes", l.Deletes)
	c.Note("rating", t.Rating)
	if old == nil {
		m.k.Emit("backup.target-added", t.object(), core.Data{"kind": place.Kind, "place": where(place), "rating": t.Rating})
	}
	return m.countTarget(c, t)
}

// where names a place for people, without access data.
func where(p carry.Place) string {
	s := ""
	switch p.Kind {
	case carry.S3:
		s = strings.TrimSuffix(p.Endpoint, "/") + "/" + p.Bucket
	case carry.SFTP:
		s = p.User + "@" + p.Host
	default:
		s = p.Folder
	}
	if p.Prefix != "" {
		s += "/" + p.Prefix
	}
	return s
}

func (m *Module) countTarget(ctx context.Context, t *Target) (*Target, error) {
	if err := m.idx.Read().QueryRowContext(ctx, `SELECT coalesce(sum(size),0) FROM packs WHERE target GLOB ?||':*'`, t.ID).Scan(&t.Bytes); err != nil {
		return nil, err
	}
	return t, m.k.DB().QueryRowContext(ctx, `SELECT count(*) FROM bkp_held WHERE target=? AND state='there'`, t.ID).Scan(&t.Copies)
}

// removeTarget disconnects; the copies remain there.
func (m *Module) removeTarget(c *core.Ctx, in TargetIn) (struct{}, error) {
	none := struct{}{}
	t, err := m.target(c, in.Target)
	if err != nil {
		return none, err
	}
	if t.Name != in.Name {
		return none, fault.New(409, "CONFIRM", "The name does not fit.", "Enter the name of the target.").With("object", t.Name)
	}
	l, err := m.plans(c, ``)
	if err != nil {
		return none, err
	}
	for _, p := range l {
		if len(p.Targets) == 1 && p.Targets[0] == t.ID {
			return none, fault.New(409, "BKP-ONLY-TARGET", "The plan “"+p.Name+"” has no other target.", "Choose another target for this plan first, or delete the plan.")
		}
	}
	for _, p := range l {
		if i := slices.Index(p.Targets, t.ID); i >= 0 {
			p.Targets = slices.Delete(p.Targets, i, i+1)
			if err := m.savePlan(c, p); err != nil {
				return none, err
			}
		}
	}
	c.Target = t.object()
	c.Note("place", where(t.Place))
	if err := errors.Join(
		m.exec(c, `DELETE FROM bkp_held WHERE target=?`, t.ID),
		m.exec(c, `DELETE FROM bkp_targets WHERE id=?`, t.ID)); err != nil {
		return none, err
	}
	keys, err := m.keys(c)
	for _, k := range keys {
		err = errors.Join(err, m.index(t, k.ID).drop(c))
	}
	if s, e := m.secrets(); e == nil && t.secret != "" {
		err = errors.Join(err, s.Drop(c, t.secret))
	}
	return none, errors.Join(err, os.RemoveAll(m.cache()+"/"+t.ID), m.sweep(c))
}

func (m *Module) exec(ctx context.Context, q string, args ...any) error {
	_, err := m.k.Records.Exec(ctx, q, args...)
	return err
}

// sweep forgets copies that no target holds any more.
func (m *Module) sweep(ctx context.Context) error {
	return m.exec(ctx, `UPDATE bkp_copies SET state='removed' WHERE state IN ('complete','tested') AND NOT EXISTS (SELECT 1 FROM bkp_held WHERE copy=id AND state IN ('there','kept'))`)
}

// failedAt remembers what went wrong at a target.
func (m *Module) failedAt(ctx context.Context, t *Target, err error) {
	t.Error, t.ErrorAt = fault.From(explain(err)), core.FormatTime(m.now())
	if e := m.saveTarget(ctx, t); e != nil {
		m.k.Log.Warn("the state of a target was not recorded", "err", e)
	}
}

func (m *Module) index(t *Target, key string) index { return index{m.idx, t.ID + ":" + key} }

// vaultOf opens a target for writing with a key. span is how long new copies
// stay: packs that the storage deletes earlier are not relied on.
func (m *Module) vaultOf(ctx context.Context, t *Target, key string, span time.Duration) (*vault.Target, error) {
	s, err := m.store(ctx, t)
	if err != nil {
		return nil, err
	}
	x, err := m.learned(ctx, t, key, s)
	if err != nil {
		return nil, err
	}
	v := &vault.Target{Store: s, Index: x}
	if t.Expires > 0 {
		now := m.now()
		v.Fresh = func(at time.Time) bool { return at.AddDate(0, 0, t.Expires).After(now.Add(span).AddDate(0, 0, 2)) }
	}
	return v, nil
}

// explain turns the errors of the vault into sentences.
func explain(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, vault.ErrDamaged), errors.Is(err, vault.ErrAbsent):
		return fault.Spec("BKP-07-E2")
	case errors.Is(err, vault.ErrKey):
		return fault.New(422, "BKP-WORDS", "These words do not open the copies.", "Check them, and the password if there is one.")
	case errors.Is(err, vault.ErrWords):
		return fault.New(422, "BKP-WORDS", "These twelve words do not belong together.", "Check them for a mistake.")
	case errors.Is(err, vault.ErrFormat):
		return fault.New(409, "BKP-NEWER", "These copies were written by a newer version of NOVA.", "Update NOVA first.")
	}
	return err
}
