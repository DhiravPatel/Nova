package rbk

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/rbk/form"
	"github.com/nova-desktop/nova/internal/modules/trm"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/trm/past"
)

// Who sees a snippet.
const (
	Me      = "me"
	Project = "project"
	Team    = "team"
)

// Body is what has versions.
type Body struct {
	Purpose string       `json:"purpose"`
	Command string       `json:"command"`
	Blanks  []form.Blank `json:"blanks"`
	// Risk is what the owner says. It never counts less than what the command
	// shows.
	Risk string `json:"risk,omitempty"`
	// System is the only one on which it works, or empty.
	System string `json:"system,omitempty"`
}

type Snippet struct {
	ID string `json:"id"`
	Body
	Name    string `json:"name"`
	Visible string `json:"visible"`
	Project string `json:"project,omitempty"`
	Mine    bool   `json:"mine"`
	By      string `json:"by"`
	// Why are the reasons for the risk, as words.
	Why      []string `json:"why"`
	Released bool     `json:"released"`
	// Elsewhere: it is for another system than this one.
	Elsewhere bool   `json:"elsewhere,omitempty"`
	Origin    string `json:"origin,omitempty"`
	Version   int    `json:"version"`
	At        string `json:"at"`
	Used      string `json:"used,omitempty"` // last time by this person
	// Kept names the blanks whose secret lies in the store.
	Kept []string `json:"kept"`

	owner string
}

func (s *Snippet) object() core.Object {
	return core.Object{Kind: "snippet", ID: s.ID, Name: s.Name, Project: s.Project}
}

type ListIn struct {
	Project string `json:"project,omitempty"`
	// Elsewhere also lists those for other systems.
	Elsewhere bool `json:"elsewhere,omitempty"`
}

type ListOut struct {
	Snippets []Snippet `json:"snippets"`
	Hidden   int       `json:"hidden"` // for other systems
	System   string    `json:"system"`
	Label    string    `json:"label"`
	Most     int       `json:"most"`
	// Terminal: this person may use one.
	Terminal bool `json:"terminal"`
	Release  bool `json:"release"`
}

type IDIn struct {
	ID string `json:"id"`
}

func (in IDIn) Object() core.Object { return core.Object{Kind: "snippet", ID: in.ID} }

type SaveIn struct {
	ID string `json:"id,omitempty"`
	Body
	Name    string `json:"name"`
	Visible string `json:"visible"`
	Project string `json:"project,omitempty"`
	// Version is the one that was changed; another one means that somebody was
	// faster.
	Version int `json:"version,omitempty"`
	// From is the snippet of which this is a copy.
	From string `json:"from,omitempty"`
	// Keep moves the secrets of the command to the secret store (RBK-01-E1).
	Keep bool `json:"keep,omitempty"`
	// Harmless: the person says that what looks like a secret is none. It
	// counts only where NOVA cannot tell which part it is.
	Harmless bool `json:"harmless,omitempty"`
}

func (in SaveIn) Object() core.Object {
	return core.Object{Kind: "snippet", ID: in.ID, Name: in.Name, Project: in.Project}
}

func inProject(id string) core.Object { return core.Object{Kind: "project", ID: id, Project: id} }

// somewhere is a right that this person holds for what is their own.
func mine(c *core.Ctx, permission string) bool {
	return c.MayAt(permission, core.Object{Kind: core.OwnThing})
}

// sees decides who knows that a snippet exists.
func (s *Snippet) sees(c *core.Ctx) bool {
	switch {
	case c.Person == nil:
		return false
	case s.Mine:
		return s.Project == "" || s.Visible != Project || c.MayAt(run, inProject(s.Project))
	case s.Visible == Project:
		return c.MayAt(run, inProject(s.Project))
	case s.Visible == Team:
		return c.MayAll(run) || s.Released && mine(c, run)
	}
	return false
}

func (m *Module) read(c *core.Ctx, where string, args ...any) ([]Snippet, error) {
	rows, err := m.k.DB().QueryContext(c, `SELECT s.id,s.owner,s.visible,s.project,s.name,s.body,s.version,s.changed_at,s.released,s.origin,coalesce(l.at,''),
		(SELECT coalesce(group_concat(x.blank),'') FROM rbk_secrets x WHERE x.snippet=s.id)
		FROM rbk_snippets s LEFT JOIN rbk_last l ON l.snippet=s.id AND l.person=? `+where, append([]any{c.Person.ID}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out, names := []Snippet{}, map[string]string{c.Person.ID: c.Person.Name}
	for rows.Next() {
		var s Snippet
		var body, released, kept string
		if err := rows.Scan(&s.ID, &s.owner, &s.Visible, &s.Project, &s.Name, &body, &s.Version, &s.At, &released, &s.Origin, &s.Used, &kept); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &s.Body); err != nil {
			return nil, err
		}
		s.Mine, s.Released, s.Elsewhere = s.owner == c.Person.ID, released != "", s.System != "" && s.System != m.system
		if s.Blanks == nil {
			s.Blanks = []form.Blank{}
		}
		s.Kept = []string{}
		if kept != "" {
			s.Kept = strings.Split(kept, ",")
		}
		s.risk()
		if !s.sees(c) {
			continue
		}
		if _, ok := names[s.owner]; !ok {
			names[s.owner] = ""
			if o, err := m.k.IDs.Person(c, s.owner); err == nil {
				names[s.owner] = o.Name
			}
		}
		s.By = names[s.owner]
		out = append(out, s)
	}
	return out, rows.Err()
}

func (s *Snippet) risk() {
	j := form.Judge(s.Command)
	s.Why = j.Why
	if s.Risk == "" || !form.Graver(s.Risk, j.Risk) {
		s.Risk = j.Risk
	} else if s.Risk != j.Risk {
		s.Why = append([]string{"owner"}, s.Why...)
	}
}

func (m *Module) one(c *core.Ctx, id string) (*Snippet, error) {
	l, err := m.read(c, `WHERE s.id=? AND s.removed_at=''`, id)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 {
		return nil, fault.NotFound()
	}
	c.Target = l[0].object()
	return &l[0], nil
}

func (m *Module) list(c *core.Ctx, in ListIn) (ListOut, error) {
	out := ListOut{Snippets: []Snippet{}, System: m.system, Label: m.label, Most: most, Terminal: c.Can(shell), Release: c.Can(manage)}
	l, err := m.read(c, `WHERE s.removed_at='' AND (?='' OR s.project=?) ORDER BY s.name COLLATE NOCASE, s.id`, in.Project, in.Project)
	for _, s := range l {
		if s.Elsewhere && !in.Elsewhere {
			out.Hidden++
			continue
		}
		out.Snippets = append(out.Snippets, s)
	}
	return out, err
}

func (m *Module) get(c *core.Ctx, in IDIn) (*Snippet, error) { return m.one(c, in.ID) }

func text(field, s string, least, most int) error {
	n := len([]rune(s))
	if strings.TrimSpace(s) != s || n < least || n > most || !form.Visible(strings.ReplaceAll(s, "\n", " ")) {
		return fault.Invalid(field, fmt.Sprintf("Write %d to %d visible characters.", least, most))
	}
	return nil
}

func (m *Module) save(c *core.Ctx, in SaveIn) (*Snippet, error) {
	if in.Blanks == nil {
		in.Blanks = []form.Blank{}
	}
	if err := text("name", in.Name, 1, 80); err != nil || strings.Contains(in.Name, "\n") {
		return nil, fault.Invalid("name", "Write a name of up to 80 visible characters.")
	}
	if err := text("purpose", in.Purpose, 0, 2000); err != nil {
		return nil, err
	}
	switch {
	case !slices.Contains([]string{Me, Project, Team}, in.Visible):
		return nil, fault.Invalid("visible", "Choose yourself, a project or the team.")
	case in.Visible == Project && in.Project == "":
		return nil, fault.Invalid("project", "Choose a project.")
	case in.Risk != "" && !slices.Contains(form.Risks, in.Risk):
		return nil, fault.Invalid("risk", "Choose one of the known risks.")
	case in.System != "" && in.System != m.system && !m.hadSystem(c, in):
		return nil, fault.Invalid("system", "Choose every system, or only this one.")
	case in.Project != "" && !c.MayAt(write, inProject(in.Project)):
		return nil, fault.Invalid("project", "Choose one of your projects.")
	case in.Visible == Team && !c.MayAll(write):
		return nil, fault.Invalid("visible", "Your rights end at single projects. Choose yourself or a project.")
	case !form.Graver(orView(in.Risk), form.Judge(in.Command).Risk):
		in.Risk = "" // it cannot be made smaller than it is
	}
	old := (*Snippet)(nil)
	origin := ""
	if in.ID != "" {
		var err error
		if old, err = m.owned(c, in.ID); err != nil {
			return nil, err
		}
		if in.Version != 0 && in.Version != old.Version {
			return nil, fault.New(409, "RBK-CHANGED", "This snippet was changed somewhere else meanwhile.", "Look at the newest version and change it again.")
		}
		origin = old.Origin
	} else if in.From != "" {
		f, err := m.one(c, in.From)
		if err != nil {
			return nil, err
		}
		origin = f.Name + " · " + f.By
		c.Note("copyOf", f.ID)
	}
	command, blanks, found := form.TakeOut(in.Command, in.Blanks)
	if len(found) > 0 && !in.Keep {
		return nil, fault.Spec("RBK-01-E1").WithStatus(409).With("command", command).With("blanks", blanks).With("moves", true)
	}
	if form.Left(command, past.Secret) && !in.Harmless {
		return nil, fault.Spec("RBK-01-E1").WithStatus(409).With("command", in.Command).With("moves", false)
	}
	for _, t := range append([]string{in.Name, in.Purpose}, defaults(blanks)...) {
		if past.Secret(t) && !in.Harmless {
			f := fault.Spec("RBK-01-E1").WithStatus(409).With("moves", false)
			f.Message = "The name, the explanation or a value from the start contains something that looks like a password."
			return nil, f
		}
	}
	in.Command, in.Blanks = command, blanks
	if err := form.Check(in.Command, in.Blanks); err != nil {
		return nil, err
	}
	if in.Harmless {
		c.Note("saidHarmless", true)
	}
	id := in.ID
	if id == "" {
		id = core.NewID()
	}
	kept, err := m.keep(c, id, in.Name, found)
	if err != nil {
		return nil, err
	}
	if err := m.put(c, id, in.Name, in.Visible, in.Project, origin, in.Body, kept); err != nil {
		m.drop(c, kept)
		return nil, err
	}
	c.Note("visible", in.Visible)
	c.Note("secrets", len(found))
	m.tell()
	return m.one(c, id)
}

func orView(r string) string {
	if r == "" {
		return form.Risks[0]
	}
	return r
}

func defaults(l []form.Blank) (out []string) {
	for _, b := range l {
		out = append(append(out, b.Default, b.Label), b.Options...)
	}
	return out
}

// hadSystem: a snippet for another system stays one when it is changed here.
func (m *Module) hadSystem(c *core.Ctx, in SaveIn) bool {
	id := in.ID
	if id == "" {
		id = in.From
	}
	s, err := m.one(c, id)
	return err == nil && s.System == in.System
}

func (m *Module) owned(c *core.Ctx, id string) (*Snippet, error) {
	s, err := m.one(c, id)
	if err != nil {
		return nil, err
	}
	if !s.Mine {
		return nil, fault.New(403, "RBK-OWNER", "This snippet belongs to “"+s.By+"”.", "Save a copy of your own.")
	}
	return s, nil
}

func (m *Module) put(c *core.Ctx, id, name, visible, project, origin string, b Body, kept map[string]string) error {
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return m.k.Tx(c, func(tx *sql.Tx) error {
		var n, v int
		if err := tx.QueryRow(`SELECT count(*) FROM rbk_snippets WHERE removed_at='' AND id<>?`, id).Scan(&n); err != nil {
			return err
		}
		if n >= most {
			return fault.New(409, "RBK-FULL", "This server has 2,000 snippets, which is the limit.", "Delete some that nobody needs any more.")
		}
		if err := tx.QueryRow(`SELECT coalesce(max(version),0)+1 FROM rbk_versions WHERE snippet=?`, id).Scan(&v); err != nil {
			return err
		}
		// Every change takes the release away: it was given for what was seen.
		if _, err := tx.Exec(`INSERT INTO rbk_snippets (id,owner,visible,project,name,body,version,changed_at,origin) VALUES (?,?,?,?,?,?,?,?,?)
			ON CONFLICT (id) DO UPDATE SET visible=excluded.visible, project=excluded.project, name=excluded.name, body=excluded.body,
			version=excluded.version, changed_at=excluded.changed_at, removed_at='', released=''`,
			id, c.Person.ID, visible, project, name, string(raw), v, core.Now(), origin); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO rbk_versions VALUES (?,?,?,?,?,?)`, id, v, name, string(raw), core.Now(), c.Person.Name); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM rbk_versions WHERE snippet=? AND version<=?`, id, v-versions); err != nil {
			return err
		}
		for blank, secret := range kept {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO rbk_secrets VALUES (?,?,?)`, id, blank, secret); err != nil {
				return err
			}
		}
		return nil
	})
}

// remove can be taken back. People who manage others can also remove what
// somebody has shared.
func (m *Module) remove(c *core.Ctx, in IDIn) (struct{}, error) {
	s, err := m.one(c, in.ID)
	if err == nil && !s.Mine && !c.MayAll(manage) {
		_, err = m.owned(c, in.ID)
	}
	if err != nil {
		return struct{}{}, err
	}
	_, err = m.k.Records.Exec(c, `UPDATE rbk_snippets SET removed_at=?, released='' WHERE id=?`, core.Now(), s.ID)
	m.tell()
	return struct{}{}, err
}

func (m *Module) giveBack(c *core.Ctx, in IDIn) (*Snippet, error) {
	l, err := m.read(c, `WHERE s.id=?`, in.ID)
	if err != nil {
		return nil, err
	}
	if len(l) == 0 || !l[0].Mine && !c.MayAll(manage) {
		return nil, fault.NotFound()
	}
	c.Target = l[0].object()
	if _, err := m.k.Records.Exec(c, `UPDATE rbk_snippets SET removed_at='' WHERE id=? AND (SELECT count(*) FROM rbk_snippets WHERE removed_at='')<?`, in.ID, most); err != nil {
		return nil, err
	}
	m.tell()
	return m.one(c, in.ID)
}

type Version struct {
	Version int    `json:"version"`
	Name    string `json:"name"`
	At      string `json:"at"`
	By      string `json:"by"`
	Body
}

func (m *Module) versions(c *core.Ctx, in IDIn) ([]Version, error) {
	if _, err := m.owned(c, in.ID); err != nil {
		return nil, err
	}
	rows, err := m.k.DB().QueryContext(c, `SELECT version,name,at,by,body FROM rbk_versions WHERE snippet=? ORDER BY version DESC`, in.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Version{}
	for rows.Next() {
		var v Version
		var b string
		if err := rows.Scan(&v.Version, &v.Name, &v.At, &v.By, &b); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(b), &v.Body); err != nil {
			return nil, err
		}
		if v.Blanks == nil {
			v.Blanks = []form.Blank{}
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

type RestoreIn struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}

func (in RestoreIn) Object() core.Object { return core.Object{Kind: "snippet", ID: in.ID} }

// restore makes an earlier version the newest one. Who sees it stays.
func (m *Module) restore(c *core.Ctx, in RestoreIn) (*Snippet, error) {
	s, err := m.owned(c, in.ID)
	if err != nil {
		return nil, err
	}
	l, err := m.versions(c, IDIn{in.ID})
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(l, func(v Version) bool { return v.Version == in.Version })
	if i < 0 {
		return nil, fault.NotFound()
	}
	c.Note("version", in.Version)
	if err := m.put(c, s.ID, l[i].Name, s.Visible, s.Project, s.Origin, l[i].Body, nil); err != nil {
		return nil, err
	}
	m.tell()
	return m.one(c, s.ID)
}

type ReleaseIn struct {
	ID      string `json:"id"`
	Version int    `json:"version"` // the one that was read
	On      bool   `json:"on"`
}

func (in ReleaseIn) Object() core.Object { return core.Object{Kind: "snippet", ID: in.ID} }

// release makes a button for people without a terminal. They run exactly this
// command with exactly these blanks.
func (m *Module) release(c *core.Ctx, in ReleaseIn) (*Snippet, error) {
	s, err := m.one(c, in.ID)
	if err != nil {
		return nil, err
	}
	switch {
	case !c.MayAll(manage) && !(s.Project != "" && c.MayAt(manage, inProject(s.Project))):
		return nil, fault.Forbidden(manage)
	case s.Visible == Me:
		return nil, fault.New(409, "RBK-PRIVATE", "Only its owner sees this snippet.", "Share it with a project or the team first.")
	case in.On && s.Version != in.Version:
		return nil, fault.New(409, "RBK-CHANGED", "This snippet was changed meanwhile.", "Read it again before you release it.")
	}
	by := ""
	if in.On {
		by = c.Person.ID
	}
	c.Note("on", in.On)
	if _, err := m.k.Records.Exec(c, `UPDATE rbk_snippets SET released=? WHERE id=? AND version=?`, by, s.ID, s.Version); err != nil {
		return nil, err
	}
	m.tell()
	return m.one(c, s.ID)
}

func (m *Module) watch(c *core.Ctx, _ struct{}, s *rpc.Stream) error {
	for n := 1; ; n++ {
		m.mu.Lock()
		ch := m.changed
		m.mu.Unlock()
		if err := s.Send(map[string]int{"n": n}); err != nil {
			return nil //nolint:nilerr // the browser has left
		}
		select {
		case <-c.Done():
			return nil
		case <-ch:
		}
		select {
		case <-c.Done():
			return nil
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// ---- suggestions -----------------------------------------------------------

type SuggestIn struct {
	Command string `json:"command"`
}

type SuggestOut struct {
	Name    string       `json:"name"`
	Command string       `json:"command"`
	Blanks  []form.Blank `json:"blanks"`
	form.Judgement
	// Secret: the command contained one. It is not in this answer.
	Secret  bool     `json:"secret"`
	Similar []IDName `json:"similar"`
}

type IDName struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (m *Module) suggest(c *core.Ctx, in SuggestIn) (SuggestOut, error) {
	out := SuggestOut{Similar: []IDName{}}
	command := strings.TrimSpace(in.Command)
	if command == "" || len(command) > 4000 || !form.Visible(command) {
		return out, fault.Invalid("command", "Write one line of up to 4,000 visible characters.")
	}
	command, secrets, found := form.TakeOut(command, nil)
	var before []string
	if t, ok := core.Use[*trm.Module](m.k, "trm"); ok {
		before = t.Past(c, strings.Fields(command)[0])
	}
	out.Command, out.Blanks = form.Suggest(command, before)
	out.Blanks = append(out.Blanks, secrets...)
	if form.Check(out.Command, out.Blanks) != nil {
		out.Command, out.Blanks = command, append([]form.Blank{}, secrets...)
	}
	out.Name, out.Judgement, out.Secret = form.Name(command), form.Judge(command), len(found) > 0
	l, err := m.read(c, `WHERE s.removed_at='' ORDER BY s.name COLLATE NOCASE`)
	shape := form.Shape(command)
	for _, s := range l {
		if len(out.Similar) < 5 && form.Similar(shape, form.Shape(s.Command)) {
			out.Similar = append(out.Similar, IDName{s.ID, s.Name})
		}
	}
	return out, err
}

func (m *Module) find(c *core.Ctx, q dsk.Query) ([]dsk.Found, error) {
	l, err := m.read(c, `WHERE s.removed_at='' ORDER BY s.name COLLATE NOCASE`)
	out := []dsk.Found{}
	for _, s := range l {
		if len(out) >= q.Limit {
			break
		}
		if !s.Elsewhere && (q.Project == "" || s.Project == q.Project) &&
			(strings.Contains(strings.ToLower(s.Name), q.Text) || strings.Contains(strings.ToLower(s.Purpose), q.Text) || strings.Contains(strings.ToLower(s.Command), q.Text)) {
			out = append(out, dsk.Found{Kind: "snippet", ID: s.ID, Name: s.Name, Place: s.Command, Project: s.Project})
		}
	}
	return out, err
}

// handsOver: what somebody has shared does not go with them (PRM-09).
func (m *Module) handsOver() core.Work {
	return core.Work{Kind: "snippet",
		Of: func(ctx context.Context, person string) ([]core.Object, error) {
			rows, err := m.k.DB().QueryContext(ctx, `SELECT id,name,project FROM rbk_snippets WHERE owner=? AND visible<>'me' AND removed_at='' ORDER BY name`, person)
			if err != nil {
				return nil, err
			}
			defer rows.Close()
			out := []core.Object{}
			for rows.Next() {
				o := core.Object{Kind: "snippet"}
				if err := rows.Scan(&o.ID, &o.Name, &o.Project); err != nil {
					return nil, err
				}
				out = append(out, o)
			}
			return out, rows.Err()
		},
		Give: func(tx *sql.Tx, from, to string) error {
			_, err := tx.Exec(`UPDATE rbk_snippets SET owner=? WHERE owner=? AND visible<>'me'`, to, from)
			return err
		},
		Read: func(context.Context) error { m.tell(); return nil },
	}
}
