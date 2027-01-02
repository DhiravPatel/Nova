package trm

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/trm"
	"github.com/nova-desktop/nova/internal/worker/trm/past"
)

// Profiles (TRM-13). Folder, environment and start action can belong to a
// project; font, size, colours and lines always belong to the person.

const (
	profilesMost = 100
	envMost      = 50
	startMost    = 4000
)

// Snippets is offered by the RBK module as "rbk.start": the finished line of a
// snippet whose blanks all have a value from the start.
type Snippets interface {
	StartLine(c *core.Ctx, snippet string) (line string, err error)
}

type ProfileBody struct {
	Folder safefs.Name `json:"folder,omitempty"`
	Shell  string      `json:"shell,omitempty"`
	Env    []Variable  `json:"env"`
	// Start is a command, Snippet the identity of one. Only one is set.
	Start   string `json:"start,omitempty"`
	Snippet string `json:"snippet,omitempty"`
}

type Variable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type Look struct {
	Font    string `json:"font,omitempty"`    // empty: that of the theme
	Size    int    `json:"size,omitempty"`    // 0: that of the person
	Colours string `json:"colours,omitempty"` // empty: those of the theme
	Lines   int    `json:"lines,omitempty"`   // 0: as on this server
}

// Fonts and Palettes are the lists to choose from.
var (
	Fonts    = []string{"", "atkinson", "symbols", "system"}
	Palettes = []string{"", "dark", "light", "warm", "contrast"}
)

type Profile struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Project string `json:"project,omitempty"` // shared with it
	Mine    bool   `json:"mine"`
	By      string `json:"by"`
	Version int    `json:"version"`
	At      string `json:"at"`
	ProfileBody
	Look Look `json:"look"`
}

type ProfileIn struct {
	ID      string `json:"id,omitempty"` // empty for a new one
	Name    string `json:"name"`
	Project string `json:"project,omitempty"`
	ProfileBody
	Look Look `json:"look"`
}

func (in ProfileIn) Object() core.Object {
	return core.Object{Kind: "profile", ID: in.ID, Name: in.Name, Project: in.Project}
}

type LookIn struct {
	ID   string `json:"id"`
	Look Look   `json:"look"`
}

type VersionIn struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}

func (in VersionIn) Object() core.Object { return core.Object{Kind: "profile", ID: in.ID} }

type ProfileVersion struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
	At      string `json:"at"`
	ProfileBody
}

func (m *module) registerProfiles() {
	k := m.k
	core.Handle(k, core.Action{Name: "terminal.profiles", Feature: "TRM-13", Risk: core.View}, func(c *core.Ctx, _ struct{}) ([]Profile, error) { return m.profiles(c, "") })
	core.Handle(k, core.Action{Name: "terminal.profile.save", Feature: "TRM-13"}, m.saveProfile)
	core.Handle(k, core.Action{Name: "terminal.profile.look", Feature: "TRM-13", Quiet: true}, m.saveLook)
	core.Handle(k, core.Action{Name: "terminal.profile.remove", Feature: "TRM-13"}, m.removeProfile)
	core.Handle(k, core.Action{Name: "terminal.profile.return", Feature: "TRM-13"}, m.returnProfile)
	core.Handle(k, core.Action{Name: "terminal.profile.versions", Feature: "TRM-13", Risk: core.View}, m.profileVersions)
	core.Handle(k, core.Action{Name: "terminal.profile.restore", Feature: "TRM-13"}, m.restoreProfile)
	k.OnStart(func(context.Context) error {
		if s, ok := core.Use[*dsk.Search](k, "search"); ok {
			s.Add(dsk.Finder{Name: "TRM", Kinds: []string{"terminal-profile"}, Permission: "terminal.use", Find: m.findProfiles})
		}
		return nil
	})
}

func (l Look) check() error {
	switch {
	case !slices.Contains(Fonts, l.Font):
		return fault.Invalid("look.font", "Choose a font from the list.")
	case l.Size != 0 && (l.Size < 8 || l.Size > 32):
		return fault.Invalid("look.size", "Choose a size from 8 to 32 pixels.")
	case !slices.Contains(Palettes, l.Colours):
		return fault.Invalid("look.colours", "Choose colours from the list.")
	case l.Lines != 0 && (l.Lines < 1000 || l.Lines > 100_000):
		return fault.Invalid("look.lines", "Choose from 1,000 to 100,000 lines.")
	}
	return nil
}

func envName(k string) bool {
	for i, r := range k {
		if !(r == '_' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return k != "" && len(k) <= 100
}

func (b *ProfileBody) check() error {
	if b.Env == nil {
		b.Env = []Variable{}
	}
	if b.Folder != "" && b.Folder.CheckPath() != nil {
		return fault.Invalid("folder", "This is not a complete path.")
	}
	if b.Shell != "" && safefs.Name(b.Shell).CheckPath() != nil {
		return fault.Invalid("shell", "Choose a shell of this server.")
	}
	if b.Start != "" && b.Snippet != "" {
		return fault.Invalid("start", "Choose either a command or a snippet.")
	}
	if len(b.Start) > startMost || !utf8.ValidString(b.Start) || strings.ContainsFunc(b.Start, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) {
		return fault.Invalid("start", "Write one line without hidden characters.")
	}
	secret := func(field string) error {
		return fault.Invalid(field, "This looks like a secret. Keep it in the secret store, because a profile can be read by others.")
	}
	if b.Start != "" && past.Secret(b.Start) {
		return secret("start")
	}
	if len(b.Env) > envMost {
		return fault.Invalid("env", "A profile has room for 50 variables.")
	}
	seen := map[string]bool{}
	for _, v := range b.Env {
		if !envName(v.Name) || seen[v.Name] {
			return fault.Invalid("env", "Use letters, digits and underscores for the name of a variable, and each name once.")
		}
		seen[v.Name] = true
		if len(v.Value) > 4000 || !utf8.ValidString(v.Value) || strings.ContainsFunc(v.Value, unicode.IsControl) {
			return fault.Invalid("env", "The value of “"+v.Name+"” does not fit.")
		}
		if v.Value != "" && (redact.SecretName(v.Name) || net.Text(v.Name+"="+v.Value) != v.Name+"="+v.Value) {
			return secret("env")
		}
	}
	return nil
}

// profiles lists those of the person and of the projects that they see.
func (m *module) profiles(c *core.Ctx, id string) ([]Profile, error) {
	rows, err := m.k.DB().QueryContext(c, `SELECT p.id,p.person,p.project,p.name,p.body,p.version,p.changed_at,coalesce(l.look,'{}') FROM trm_profiles p
		LEFT JOIN trm_profile_looks l ON l.profile=p.id AND l.person=?1
		WHERE p.removed_at='' AND (p.person=?1 OR p.project<>'') AND (?2='' OR p.id=?2) ORDER BY p.name COLLATE NOCASE, p.id`, c.Person.ID, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Profile{}
	names := map[string]string{c.Person.ID: c.Person.Name}
	for rows.Next() {
		var p Profile
		var person, body, look string
		if err := rows.Scan(&p.ID, &person, &p.Project, &p.Name, &body, &p.Version, &p.At, &look); err != nil {
			return nil, err
		}
		p.Mine = person == c.Person.ID
		if !p.Mine && !c.MayAt("terminal.use", core.Object{Kind: "project", ID: p.Project, Project: p.Project}) {
			continue
		}
		if json.Unmarshal([]byte(body), &p.ProfileBody) != nil || json.Unmarshal([]byte(look), &p.Look) != nil {
			continue
		}
		if p.Env == nil {
			p.Env = []Variable{}
		}
		if _, ok := names[person]; !ok {
			names[person] = ""
			if o, err := m.k.IDs.Person(c, person); err == nil {
				names[person] = o.Name
			}
		}
		p.By = names[person]
		out = append(out, p)
	}
	return out, rows.Err()
}

func (m *module) profile(c *core.Ctx, id string) (Profile, error) {
	if id == "" {
		return Profile{}, fault.NotFound()
	}
	l, err := m.profiles(c, id)
	if err != nil {
		return Profile{}, err
	}
	if len(l) == 0 {
		return Profile{}, fault.NotFound()
	}
	return l[0], nil
}

func (m *module) saveProfile(c *core.Ctx, in ProfileIn) (Profile, error) {
	none := Profile{}
	if strings.TrimSpace(in.Name) == "" {
		return none, fault.Invalid("name", "Give the profile a name.")
	}
	if err := checkName(in.Name); err != nil {
		return none, err
	}
	if err := in.ProfileBody.check(); err != nil {
		return none, err
	}
	if err := in.Look.check(); err != nil {
		return none, err
	}
	if in.Project != "" && !c.MayAt("terminal.use", core.Object{Kind: "project", ID: in.Project, Project: in.Project}) {
		return none, fault.NotFound()
	}
	if in.Snippet != "" {
		if _, err := m.startLine(c, in.ProfileBody); err != nil {
			return none, err
		}
	}
	id := in.ID
	if id != "" {
		old, err := m.profile(c, id)
		if err != nil {
			return none, err
		}
		if !old.Mine {
			return none, fault.New(403, "TRM-PROFILE-SHARED", "This profile belongs to “"+old.By+"”.", "Save a copy of your own.")
		}
	} else {
		id = core.NewID()
	}
	if err := m.write(c, id, in.Name, in.Project, in.ProfileBody, &in.Look); err != nil {
		return none, err
	}
	return m.profile(c, id)
}

func (m *module) write(c *core.Ctx, id, name, project string, b ProfileBody, l *Look) error {
	body, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return m.k.Tx(c, func(tx *sql.Tx) error {
		var n, v int
		if err := tx.QueryRow(`SELECT count(*) FROM trm_profiles WHERE person=? AND removed_at='' AND id<>?`, c.Person.ID, id).Scan(&n); err != nil {
			return err
		}
		if n >= profilesMost {
			return fault.New(409, "TRM-PROFILES", "You have 100 profiles, which is the limit.", "Delete one that you no longer need.")
		}
		if err := tx.QueryRow(`SELECT coalesce(max(version),0)+1 FROM trm_profile_versions WHERE profile=?`, id).Scan(&v); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO trm_profiles (id,person,project,name,body,version,changed_at) VALUES (?,?,?,?,?,?,?)
			ON CONFLICT (id) DO UPDATE SET project=excluded.project, name=excluded.name, body=excluded.body, version=excluded.version, changed_at=excluded.changed_at, removed_at=''`,
			id, c.Person.ID, project, name, string(body), v, core.Now()); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO trm_profile_versions VALUES (?,?,?,?,?,?)`, id, v, string(body), name, project, core.Now()); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM trm_profile_versions WHERE profile=? AND version<=?`, id, v-50); err != nil {
			return err
		}
		if l != nil {
			return putLook(tx, c.Person.ID, id, *l)
		}
		return nil
	})
}

func putLook(tx *sql.Tx, person, id string, l Look) error {
	b, err := json.Marshal(l)
	if err == nil {
		_, err = tx.Exec(`INSERT INTO trm_profile_looks VALUES (?,?,?) ON CONFLICT (person,profile) DO UPDATE SET look=excluded.look`, person, id, string(b))
	}
	return err
}

// saveLook is for a profile of somebody else as well: the look is always that
// of the person who looks.
func (m *module) saveLook(c *core.Ctx, in LookIn) (Profile, error) {
	if err := in.Look.check(); err != nil {
		return Profile{}, err
	}
	p, err := m.profile(c, in.ID)
	if err != nil {
		return p, err
	}
	p.Look = in.Look
	return p, m.k.Tx(c, func(tx *sql.Tx) error { return putLook(tx, c.Person.ID, p.ID, in.Look) })
}

func (m *module) own(c *core.Ctx, id string, removed bool) (name, project string, err error) {
	q := `SELECT name, project FROM trm_profiles WHERE id=? AND person=? AND removed_at=''`
	if removed {
		q = `SELECT name, project FROM trm_profiles WHERE id=? AND person=?`
	}
	err = m.k.DB().QueryRowContext(c, q, id, c.Person.ID).Scan(&name, &project)
	if errors.Is(err, sql.ErrNoRows) {
		err = fault.NotFound()
	}
	return name, project, err
}

func (m *module) removeProfile(c *core.Ctx, in EndIn) (struct{}, error) {
	name, _, err := m.own(c, in.ID, false)
	if err != nil {
		return struct{}{}, err
	}
	c.Note("name", name)
	_, err = m.k.Records.Exec(c, `UPDATE trm_profiles SET removed_at=? WHERE id=?`, core.Now(), in.ID)
	return struct{}{}, err
}

// returnProfile is the way back after removing.
func (m *module) returnProfile(c *core.Ctx, in IDIn) (Profile, error) {
	name, _, err := m.own(c, in.ID, true)
	if err != nil {
		return Profile{}, err
	}
	c.Note("name", name)
	if _, err = m.k.Records.Exec(c, `UPDATE trm_profiles SET removed_at='' WHERE id=? AND (SELECT count(*) FROM trm_profiles WHERE person=? AND removed_at='')<?`, in.ID, c.Person.ID, profilesMost); err != nil {
		return Profile{}, err
	}
	return m.profile(c, in.ID)
}

func (m *module) profileVersions(c *core.Ctx, in IDIn) ([]ProfileVersion, error) {
	if _, _, err := m.own(c, in.ID, false); err != nil {
		return nil, err
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT version,name,at,body FROM trm_profile_versions WHERE profile=? ORDER BY version DESC`, in.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProfileVersion{}
	for rows.Next() {
		var v ProfileVersion
		var b string
		if err := rows.Scan(&v.Version, &v.Name, &v.At, &b); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(b), &v.ProfileBody)
		if v.Env == nil {
			v.Env = []Variable{}
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// restoreProfile makes an earlier version the newest one. It stays shared as
// it is now, so that going back never shares anything again.
func (m *module) restoreProfile(c *core.Ctx, in VersionIn) (Profile, error) {
	_, project, err := m.own(c, in.ID, false)
	if err != nil {
		return Profile{}, err
	}
	l, err := m.profileVersions(c, IDIn{in.ID})
	if err != nil {
		return Profile{}, err
	}
	for _, v := range l {
		if v.Version == in.Version {
			c.Note("name", v.Name)
			if err := m.write(c, in.ID, v.Name, project, v.ProfileBody, nil); err != nil {
				return Profile{}, err
			}
			return m.profile(c, in.ID)
		}
	}
	return Profile{}, fault.NotFound()
}

func (m *module) startLine(c *core.Ctx, b ProfileBody) (string, error) {
	if b.Snippet == "" {
		return b.Start, nil
	}
	s, ok := core.Use[Snippets](m.k, "rbk.start")
	if !ok {
		return "", fault.Unavailable("Snippets")
	}
	return s.StartLine(c, b.Snippet)
}

// useProfile fills in what the profile says. What somebody else has written
// there is shown before it is used for the first time, and again after every
// change: otherwise a profile would be a way to run commands in the name of a
// colleague.
func (m *module) useProfile(c *core.Ctx, in OpenIn, w *trm.OpenIn) error {
	p, err := m.profile(c, in.Profile)
	if err != nil {
		return err
	}
	line, err := m.startLine(c, p.ProfileBody)
	if err != nil {
		return err
	}
	// A snippet can be changed by somebody else, also if the profile is one's own.
	if p.Snippet != "" || !p.Mine && (line != "" || len(p.Env) > 0 || p.Shell != "") {
		raw, _ := json.Marshal([]any{p.Folder, p.Shell, p.Env, line})
		sum := sha256.Sum256(raw)
		mark := hex.EncodeToString(sum[:16])
		var had string
		err := m.k.DB().QueryRowContext(c, `SELECT mark FROM trm_profile_seen WHERE person=? AND profile=?`, c.Person.ID, p.ID).Scan(&had)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		if had != mark && in.Seen != mark {
			says := "“" + p.By + "” has written what this profile does."
			if p.Mine {
				says = "You have not seen yet what the snippet of this profile does now."
			}
			return fault.New(409, "TRM-13-LOOK", says, "Look at it before it runs under your account.").
				With("seen", mark).With("start", line).With("env", p.Env).With("shell", p.Shell).With("by", p.By).With("name", p.Name)
		}
		if had != mark {
			if _, err := m.k.Records.Exec(c, `INSERT INTO trm_profile_seen VALUES (?,?,?) ON CONFLICT (person,profile) DO UPDATE SET mark=excluded.mark`, c.Person.ID, p.ID, mark); err != nil {
				return err
			}
		}
	}
	c.Note("profile", p.Name)
	w.Profile, w.Start, w.HomeIfGone, w.Lines = p.ID, line, true, p.Look.Lines
	if w.Folder == "" {
		w.Folder = p.Folder
	}
	if w.Project == "" {
		w.Project = p.Project
	}
	if w.Shell == "" {
		w.Shell = p.Shell
	}
	if w.Name == "" {
		w.Name = p.Name
	}
	w.Env = map[string]string{}
	for _, v := range p.Env {
		w.Env[v.Name] = v.Value
	}
	return nil
}

func (m *module) findProfiles(c *core.Ctx, q dsk.Query) ([]dsk.Found, error) {
	l, err := m.profiles(c, "")
	out := []dsk.Found{}
	for _, p := range l {
		if len(out) < q.Limit && (q.Project == "" || p.Project == q.Project) && strings.Contains(strings.ToLower(p.Name), q.Text) {
			out = append(out, dsk.Found{Kind: "terminal-profile", ID: p.ID, Name: p.Name, Place: p.Folder.Display(), Project: p.Project})
		}
	}
	return out, err
}
