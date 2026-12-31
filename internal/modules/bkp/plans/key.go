package plans

import (
	"context"
	"encoding/base64"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/vault"
)

// tryAgain is how often a person is asked to open a copy with the kept words.
const tryAgain = 182 * 24 * time.Hour

// Key of the copies, as it is shown.
type Key struct {
	ID          string `json:"id"`
	Password    bool   `json:"password"`
	CreatedAt   string `json:"createdAt"`
	ConfirmedAt string `json:"confirmedAt,omitempty"`
	TriedAt     string `json:"triedAt,omitempty"`
	RetiredAt   string `json:"retiredAt,omitempty"` // only for reading older copies
	Why         string `json:"why,omitempty"`       // entered, changed
	Copies      int    `json:"copies"`
	Try         bool   `json:"try"` // it is time to try the words again
	// Ask are the numbers of the words that have to be entered as proof.
	Ask []int `json:"ask,omitempty"`

	secret, words string
	object        []byte
}

func (m *Module) keys(ctx context.Context) ([]*Key, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id, secret, words, object, password, created_at, confirmed_at, tried_at, retired_at, why, (SELECT count(*) FROM bkp_copies WHERE state IN ('complete','tested') AND json_extract(body,'$.key')=k.id) FROM bkp_keys k ORDER BY created_at DESC, rowid DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Key{}
	for rows.Next() {
		k := &Key{}
		if err := rows.Scan(&k.ID, &k.secret, &k.words, &k.object, &k.Password, &k.CreatedAt, &k.ConfirmedAt, &k.TriedAt, &k.RetiredAt, &k.Why, &k.Copies); err != nil {
			return nil, err
		}
		if k.RetiredAt == "" && k.ConfirmedAt != "" {
			k.Try = m.now().Sub(core.ParseTime(max(k.ConfirmedAt, k.TriedAt))) > tryAgain
		}
		if k.RetiredAt == "" && k.ConfirmedAt == "" {
			// Always the same words, so that asking again and again does not
			// reveal which were wrong.
			b := []byte(k.ID + "abc")
			for i := 0; len(k.Ask) < 3; i++ {
				if n := int(b[i%len(b)]+byte(i*7))%12 + 1; !slices.Contains(k.Ask, n) {
					k.Ask = append(k.Ask, n)
				}
			}
			slices.Sort(k.Ask)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

func noKey() error { return fault.Spec("BKP-07-E1") }

// open returns a key of the copies. An empty id is the present one.
func (m *Module) open(ctx context.Context, id string) (*vault.Keys, *Key, error) {
	l, err := m.keys(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, k := range l {
		if k.ID == id || id == "" && k.RetiredAt == "" {
			s, err := m.secrets()
			if err != nil {
				return nil, nil, err
			}
			v, err := s.Kept(ctx, k.secret)
			if err != nil {
				return nil, nil, noKey()
			}
			b, err := base64.StdEncoding.DecodeString(v)
			if err != nil {
				return nil, nil, err
			}
			x, err := vault.KeysFrom(b)
			return x, k, err
		}
	}
	return nil, nil, noKey()
}

type MakeKeyIn struct {
	Password string `json:"password,omitempty"` // in addition to the words
	// Change replaces the present key; without it, a second key is refused.
	Change bool `json:"change,omitempty"`
}

func (MakeKeyIn) Object() core.Object { return keyObject }

var keyObject = core.Object{Kind: "backup-key", ID: "backup-key", Name: "Backup key"}

type MadeKey struct {
	Words []string `json:"words"`
	Ask   []int    `json:"ask"`
}

// makeKey creates the key and shows its words once (BKP-04).
func (m *Module) makeKey(c *core.Ctx, in MakeKeyIn) (MadeKey, error) {
	out := MadeKey{}
	if len(in.Password) > 1024 || in.Password != "" && len([]rune(in.Password)) < 8 {
		return out, fault.Invalid("password", "Use at least 8 characters, or none.")
	}
	l, err := m.keys(c)
	if err != nil {
		return out, err
	}
	var old *Key
	for _, k := range l {
		if k.RetiredAt == "" {
			old = k
		}
	}
	if old != nil && !in.Change && old.ConfirmedAt != "" {
		return out, fault.New(409, "BKP-KEY-EXISTS", "There is a key already.", "Change it if somebody has seen the words, or if they are lost.")
	}
	k, err := vault.NewKeys()
	if err != nil {
		return out, err
	}
	s := vault.NewSecret()
	s.Password = in.Password
	o, err := k.Close(s, m.now())
	if err != nil {
		return out, err
	}
	why := ""
	if old != nil {
		why = "changed"
	}
	if err := m.addKey(c, k, o, in.Password != "", strings.Join(s.Words(), " "), "", why); err != nil {
		return out, err
	}
	if old != nil {
		if err := m.exec(c, `UPDATE bkp_keys SET retired_at=? WHERE id=?`, core.Now(), old.ID); err != nil {
			return out, err
		}
		if err := m.dropUnused(c); err != nil {
			return out, err
		}
	}
	m.keysEverywhere(c)
	c.Target = keyObject
	c.Note("changed", old != nil)
	c.Note("password", in.Password != "")
	n := 0
	if old != nil {
		n = old.Copies
	}
	m.k.Emit("backup.key-changed", keyObject, core.Data{"copies": n})
	l, err = m.keys(c)
	if err != nil {
		return out, err
	}
	out.Words, out.Ask = s.Words(), l[0].Ask
	return out, nil
}

func (m *Module) addKey(c *core.Ctx, k *vault.Keys, object []byte, password bool, words, retired, why string) error {
	s, err := m.secrets()
	if err != nil {
		return err
	}
	id, err := s.Keep(c, c.Person.ID, "", "BACKUP_KEY_"+strings.ToUpper(k.ID()[:8]), "Opens the backup copies", base64.StdEncoding.EncodeToString(k.Bytes()))
	if err != nil {
		return err
	}
	w := ""
	if words != "" {
		// Only until the person has proven that they were kept.
		if w, err = s.Keep(c, c.Person.ID, "", "BACKUP_WORDS_"+strings.ToUpper(k.ID()[:8]), "Kept until the words of the backup key are confirmed", words); err != nil {
			return errors.Join(err, s.Drop(c, id))
		}
	}
	return m.exec(c, `INSERT INTO bkp_keys VALUES (?,?,?,?,?,?,'','',?,?)`, k.ID(), id, w, object, password, core.Now(), retired, why)
}

// dropUnused removes old keys that open nothing any more.
func (m *Module) dropUnused(ctx context.Context) error {
	l, err := m.keys(ctx)
	if err != nil {
		return err
	}
	s, err := m.secrets()
	if err != nil {
		return err
	}
	for _, k := range l {
		if k.RetiredAt == "" || k.Copies > 0 || k.Why == "entered" {
			continue
		}
		var open int
		if err := m.idx.Read().QueryRowContext(ctx, `SELECT count(*) FROM packs WHERE target GLOB '*:'||?`, k.ID).Scan(&open); err != nil {
			return err
		}
		if open > 0 {
			continue // its remains at the targets are cleaned first
		}
		if k.words != "" {
			err = s.Drop(ctx, k.words)
		}
		if err := errors.Join(err, s.Drop(ctx, k.secret), m.exec(ctx, `DELETE FROM bkp_keys WHERE id=?`, k.ID)); err != nil {
			return err
		}
	}
	return nil
}

type WordsIn struct {
	// Words by their number; or all twelve in Text, to try or to enter a key.
	Words    map[string]string `json:"words,omitempty"`
	Text     string            `json:"text,omitempty"`
	Password string            `json:"password,omitempty"`
	Target   string            `json:"target,omitempty"` // to enter the key of copies that lie there
}

func (WordsIn) Object() core.Object { return keyObject }

// confirm checks some words after they were shown, or all of them later.
func (m *Module) confirm(c *core.Ctx, in WordsIn) (struct{}, error) {
	none := struct{}{}
	l, err := m.keys(c)
	if err != nil {
		return none, err
	}
	i := slices.IndexFunc(l, func(k *Key) bool { return k.RetiredAt == "" })
	if i < 0 {
		return none, noKey()
	}
	k := l[i]
	wrong := fault.New(422, "BKP-WORDS", "These words are not the right ones.", "Look at your note again. If the words are lost, make a new key.")
	c.Target = keyObject
	if in.Text != "" {
		s, err := vault.ParseWords(in.Text)
		if err != nil {
			return none, explain(err)
		}
		s.Password = in.Password
		if _, err := vault.OpenKeys(k.object, s); err != nil {
			return none, explain(err)
		}
	} else {
		if k.words == "" {
			return none, fault.Invalid("text", "Enter all twelve words.")
		}
		s, err := m.secrets()
		if err != nil {
			return none, err
		}
		v, err := s.Kept(c, k.words)
		if err != nil {
			return none, err
		}
		right := strings.Fields(v)
		for _, n := range k.Ask {
			if !strings.EqualFold(strings.TrimSpace(in.Words[strconv.Itoa(n)]), right[n-1]) {
				return none, wrong
			}
		}
	}
	now := core.FormatTime(m.now())
	if k.ConfirmedAt == "" {
		if err := m.exec(c, `UPDATE bkp_keys SET confirmed_at=?, words='' WHERE id=?`, now, k.ID); err != nil {
			return none, err
		}
		if k.words != "" {
			s, err := m.secrets()
			if err != nil {
				return none, err
			}
			return none, s.Drop(c, k.words)
		}
		return none, nil
	}
	return none, m.exec(c, `UPDATE bkp_keys SET tried_at=? WHERE id=?`, now, k.ID)
}

// enter brings in the key of copies that another server made, for example the
// one that is lost, and lists these copies.
func (m *Module) enter(c *core.Ctx, in WordsIn) (EnteredOut, error) {
	out := EnteredOut{}
	s, err := vault.ParseWords(in.Text)
	if err != nil {
		return out, explain(err)
	}
	s.Password = in.Password
	t, err := m.target(c, in.Target)
	if err != nil {
		return out, err
	}
	st, err := m.store(c, t)
	if err != nil {
		return out, err
	}
	own, err := m.keys(c)
	if err != nil {
		return out, err
	}
	var names []string
	if err := st.List(c, "keys/", func(o vault.Object) error { names = append(names, o.Name); return nil }); err != nil {
		return out, err
	}
	found := false
	last := error(vault.ErrKey)
	for _, n := range names {
		// A second target of the same lost server has the same key.
		known := slices.ContainsFunc(own, func(k *Key) bool { return vault.KeyName(k.ID) == n })
		b, err := st.Get(c, n, 0, -1)
		if err != nil {
			return out, err
		}
		k, err := vault.OpenKeys(b, s)
		if err != nil {
			last = err
			continue
		}
		if vault.KeyName(k.ID()) != n {
			last = vault.ErrDamaged
			continue
		}
		found = true
		if !known {
			password, _ := vault.NeedsPassword(b)
			if err := m.addKey(c, k, b, password, "", core.Now(), "entered"); err != nil {
				return out, err
			}
			if err := m.exec(c, `UPDATE bkp_keys SET confirmed_at=? WHERE id=?`, core.Now(), k.ID()); err != nil {
				return out, err
			}
		}
		n, err := m.learn(c, t, st, k)
		out.Copies += n
		if err != nil {
			return out, err
		}
	}
	if !found {
		return out, explain(last)
	}
	c.Target = keyObject
	c.Note("entered", out.Copies)
	return out, nil
}

type EnteredOut struct {
	Copies int `json:"copies"`
}

// learn reads what lies at a target and belongs to a key.
func (m *Module) learn(ctx context.Context, t *Target, st vault.Store, k *vault.Keys) (int, error) {
	if err := m.index(t, k.ID()).doubt(ctx); err != nil {
		return 0, err
	}
	x, err := m.learned(ctx, t, k.ID(), st)
	if err != nil {
		return 0, err
	}
	r, err := k.Read(vault.Source{Store: st, Index: x})
	if err != nil {
		return 0, err
	}
	defer r.Close()
	ids, err := vault.Copies(ctx, st)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, id := range ids {
		x, err := r.Copy(ctx, id)
		if errors.Is(err, vault.ErrDamaged) {
			continue // of another key
		}
		if err != nil {
			return n, err
		}
		had, err := m.copies(ctx, `WHERE c.id=?`, id)
		if err != nil {
			return n, err
		}
		if len(had) > 0 { // from another target, or its own
			if c := had[0]; c.State != removed {
				if !slices.ContainsFunc(c.Held, func(h Held) bool { return h.Target == t.ID }) {
					c.Held = append(c.Held, Held{Target: t.ID, State: "there"})
					if err := m.saveCopy(ctx, c); err != nil {
						return n, err
					}
				}
				n++
			}
			continue
		}
		c := &Copy{ID: x.ID, Plan: "", State: complete, At: core.FormatTime(x.At), Ended: core.FormatTime(x.Ended), Why: "found", Note: x.Name, Raw: x.Raw, New: x.New, key: k.ID(), Held: []Held{{Target: t.ID, State: "there"}}}
		for _, p := range x.Parts {
			q := partOf(p)
			c.Files += q.Files
			c.Parts = append(c.Parts, q)
		}
		if err := m.saveCopy(ctx, c); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// placeKeys stores the closed keys at a target.
func (m *Module) placeKeys(ctx context.Context, t *Target) error {
	l, err := m.keys(ctx)
	if err != nil {
		return err
	}
	st, err := m.store(ctx, t)
	if err != nil {
		return err
	}
	there := map[string]bool{}
	if err := st.List(ctx, "keys/", func(o vault.Object) error { there[o.Name] = true; return nil }); err != nil {
		return err
	}
	for _, k := range l {
		if n := vault.KeyName(k.ID); !there[n] && k.RetiredAt == "" {
			if err := st.Put(ctx, n, k.object); err != nil {
				return err
			}
		}
	}
	return nil
}

func (m *Module) keysEverywhere(ctx context.Context) {
	l, err := m.targets(ctx, ``)
	for _, t := range l {
		if e := m.placeKeys(ctx, t); e != nil {
			err = e
		}
	}
	if err != nil {
		m.k.Log.Warn("the new key does not lie at every target yet; the next copy brings it", "err", err)
	}
}
