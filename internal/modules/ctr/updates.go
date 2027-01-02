package ctr

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/mon"
)

// Updating images (CTR-16). Core asks the registry for fingerprints only, and
// fetches nothing until somebody wants the update. An update is a change of the
// container as in change.go, with the same way back, and with a copy of its
// volumes where a newer program could change the data.

const (
	setLook   = "ctr.look-for-newer-images"
	setUpdate = "ctr.update-containers"

	followFixes = "fixes"
	followSmall = "small"
	followExact = "exact"
	howTell     = "tell"
	howWindow   = "window"

	askPause   = 12 * time.Hour // at most twice a day
	updateLife = 30 * 24 * time.Hour
	maxSteps   = 20 // versions that are tried in a row
)

func (m *Module) registerUpdates(read func(name, feature string) core.Action) {
	k := m.k
	core.Handle(k, read("images.newer", "CTR-16"), m.newerList)
	core.Handle(k, core.Action{Name: "images.newer.check", Feature: "CTR-16", Risk: core.Change, Timeout: 5 * time.Minute}, m.newerCheck)
	core.Handle(k, core.Action{Name: "images.follow", Feature: "CTR-16", Risk: core.Change}, m.setFollow)
	core.Handle(k, core.Action{Name: "images.update", Feature: "CTR-16"}, m.update)
	core.Handle(k, core.Action{Name: "images.update.back", Feature: "CTR-16"}, m.updateBack)
	core.Handle(k, read("images.updates", "CTR-16"), m.updateList)
	for _, d := range []core.SettingDef{
		{Key: setLook, Kind: core.Choice, Default: "daily", Options: []string{"never", "daily", "weekly"}},
		{Key: setUpdate, Kind: core.Choice, Default: howTell, Options: []string{howTell, howWindow}},
	} {
		if err := k.Setting(d); err != nil {
			panic(err) // a mistake in these lines
		}
	}
}

func (m *Module) startImages() {
	m.k.Every(time.Hour, func(ctx context.Context) { m.lookRegularly(ctx, time.Now()) })
	m.k.Every(10*time.Minute, func(ctx context.Context) { m.updateRegularly(ctx, time.Now()) })
	m.k.Every(time.Hour, m.forgetUpdates)
}

func (m *Module) total() uint64 {
	if x, ok := core.Use[*mon.Module](m.k, "mon"); ok {
		if r, ok := x.Now(); ok {
			return r.Machine.Memory
		}
	}
	return 0
}

// ---- Versions ------------------------------------------------------------------------

var versionRule = regexp.MustCompile(`^(v?)(\d{1,9})(?:\.(\d{1,9}))?(?:\.(\d{1,9}))?((?:[-_+.][A-Za-z0-9_.-]*)?)$`)

// version is a tag that counts. n has one to three numbers.
type version struct {
	before, after string
	n             []int
}

func versionOf(tag string) (v version, ok bool) {
	x := versionRule.FindStringSubmatch(tag)
	if x == nil {
		return v, false
	}
	v.before, v.after = x[1], x[5]
	for _, s := range x[2:5] {
		if s != "" {
			n, _ := strconv.Atoi(s)
			v.n = append(v.n, n)
		}
	}
	// A date such as 20250101 is no version that is counted up.
	return v, v.n[0] < 10_000
}

func (v version) String() string {
	l := make([]string, len(v.n))
	for i, n := range v.n {
		l[i] = strconv.Itoa(n)
	}
	return v.before + strings.Join(l, ".") + v.after
}

// next raises one number and sets those after it to zero.
func (v version) next(i, by int) version {
	v.n = slices.Clone(v.n)
	v.n[i] += by
	for j := i + 1; j < len(v.n); j++ {
		v.n[j] = 0
	}
	return v
}

// split takes an image name apart: name, tag, fingerprint.
func split(image string) (name, tag, sum string) {
	name, sum, _ = strings.Cut(image, "@")
	if i := strings.LastIndex(name, ":"); i > strings.LastIndex(name, "/") {
		name, tag = name[:i], name[i+1:]
	}
	return name, tag, sum
}

func join(name, tag string) string { return name + ":" + cmp.Or(tag, "latest") }

// line is the part of a version inside of which a database keeps its format.
// "" means that it is not known.
func line(kind, v string) string {
	p := strings.Split(v, ".")
	if v == "" || p[0] == "" {
		return ""
	}
	switch kind {
	case "mysql", "mariadb", "mongodb", "mongo":
		if len(p) > 1 {
			return p[0] + "." + p[1]
		}
	}
	return p[0]
}

// database tells which database a plan runs, from its image and the variables
// that the image sets.
func database(image string, l []api.PlanVariable) (k recipe.Known, ok bool) {
	env := make([]string, 0, len(l))
	for _, v := range l {
		env = append(env, v.Name+"="+v.Value)
	}
	return recipe.Recognise(image, env, func(int) bool { return true })
}

// ---- What is newer --------------------------------------------------------------------

// Newer is what the last look at the registry said about one container.
type Newer struct {
	Engine    string `json:"engine"`
	Name      string `json:"name"`
	Container string `json:"container"`
	// Image is the name that is followed.
	Image string `json:"image"`
	Have  string `json:"have"`
	// Target and Digest are what an update would bring; empty if there is
	// nothing newer.
	Target string `json:"target,omitempty"`
	Digest string `json:"digest,omitempty"`
	// Kind: same (the name means something newer), fixes, small.
	Kind string `json:"kind,omitempty"`
	// Large is a new main version. It is always a decision of its own.
	Large string `json:"large,omitempty"`
	// Skipped: this one did not work, so NOVA waits for the next.
	Skipped bool   `json:"skipped,omitempty"`
	Stack   string `json:"stack,omitempty"`
	// Checked tells that a health check exists, which automatic updates need.
	Checked bool   `json:"checked"`
	Follow  Follow `json:"follow"`
	// Fault says why the registry could not be asked.
	Fault string `json:"fault,omitempty"`
	At    string `json:"at"`
	// Notes is where the publisher writes what is new, as the image says.
	Notes string `json:"notes,omitempty"`
	skip  string
}

// Follow is which newer versions count, and what happens with them.
type Follow struct {
	Follow string `json:"follow"`
	How    string `json:"how"`
	From   int    `json:"from"` // hours of the day, in the time of the server
	To     int    `json:"to"`
}

func (m *Module) standardFollow() Follow {
	return Follow{Follow: followFixes, How: m.k.Settings.String(setUpdate), From: 3, To: 5}
}

func (m *Module) follows(ctx context.Context) (map[string]Follow, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT engine,name,follow,how,hour_from,hour_to FROM ctr_follow`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]Follow{}
	for rows.Next() {
		var engine, name string
		var f Follow
		if err := rows.Scan(&engine, &name, &f.Follow, &f.How, &f.From, &f.To); err != nil {
			return nil, err
		}
		out[ruleKey(engine, name)] = f
	}
	return out, rows.Err()
}

// newer joins the last look with the containers of now.
func (m *Module) newer(ctx context.Context) ([]Newer, error) {
	rules, err := m.follows(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := m.k.DB().QueryContext(ctx, `SELECT engine,name,image,have,target,digest,kind,large,skip,fault,at,notes FROM ctr_newer ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := m.named()
	out := []Newer{}
	for rows.Next() {
		var n Newer
		if err := rows.Scan(&n.Engine, &n.Name, &n.Image, &n.Have, &n.Target, &n.Digest, &n.Kind, &n.Large, &n.skip, &n.Fault, &n.At, &n.Notes); err != nil {
			return nil, err
		}
		r, ok := now[ruleKey(n.Engine, n.Name)]
		if !ok || r.Kept {
			continue
		}
		n.Container, n.Checked = r.ID, r.CheckKind != "" || r.Health != ""
		if s := stackOfRow(&r); s != nil {
			n.Stack = s.Project
		}
		n.Skipped = n.skip != "" && n.skip == n.Digest
		if n.Follow, ok = rules[ruleKey(n.Engine, n.Name)]; !ok {
			n.Follow = m.standardFollow()
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

type newerOut struct {
	Containers []Newer `json:"containers"`
	// Next is the earliest time at which the registries are asked again.
	Next string `json:"next,omitempty"`
}

func (m *Module) newerList(c *core.Ctx, _ struct{}) (out newerOut, err error) {
	l, err := m.newer(c)
	if err != nil {
		return out, err
	}
	out.Containers = slices.DeleteFunc(l, func(n Newer) bool {
		r, _, ok := m.row(n.Engine, n.Container)
		return !ok || !m.may(c, "containers.read", &r)
	})
	for _, n := range out.Containers {
		if t := core.FormatTime(core.ParseTime(n.At).Add(askPause)); out.Next == "" || t < out.Next {
			out.Next = t
		}
	}
	return out, nil
}

// newerCheck asks the registries now, each name at most twice a day.
func (m *Module) newerCheck(c *core.Ctx, _ struct{}) (out newerOut, err error) {
	if !c.MayAll("containers.update") {
		return out, fault.NotFound()
	}
	n, err := m.askRegistries(c, askPause)
	if err != nil {
		return out, err
	}
	c.Note("asked", n)
	return m.newerList(c, struct{}{})
}

// lookRegularly is the look that nobody asked for.
func (m *Module) lookRegularly(ctx context.Context, _ time.Time) {
	pause := 24 * time.Hour
	switch m.k.Settings.String(setLook) {
	case "never":
		return
	case "weekly":
		pause *= 7
	}
	if _, err := m.askRegistries(m.k.System(ctx, "images.newer.check", "CTR-16"), pause-time.Minute); err != nil && ctx.Err() == nil {
		// Without an alarm: the next hour tries again.
		m.k.Log.Info("the registries could not be asked for newer images", "err", fault.From(err).Code)
	}
}

// askRegistries looks for newer images of all containers whose last look is
// older than pause. One look at a time.
func (m *Module) askRegistries(c *core.Ctx, pause time.Duration) (asked int, err error) {
	if !m.looking.TryLock() {
		return 0, fault.New(409, "BUSY", "NOVA is asking the registries already.", "Wait until it is finished.")
	}
	defer m.looking.Unlock()
	rules, err := m.follows(c)
	if err != nil {
		return 0, err
	}
	last, err := pairs(c, m.k.DB(), `SELECT engine || '/' || name, at || ' ' || image || ' ' || have || ' ' || skip FROM ctr_newer`)
	if err != nil {
		return 0, err
	}
	known := map[string]api.ImageLookOut{} // names that several containers share
	for _, kind := range m.kinds() {
		l, err := core.Call[api.ImagesOut](c, c.Broker(), api.OpImages, api.ImagesIn{Engine: kind})
		if err != nil {
			return asked, err
		}
		var rows []Row
		m.every(func(r *Row) {
			if r.Engine == kind && !r.Kept && r.Release == nil && r.Tool == "" {
				rows = append(rows, *r)
			}
		})
		slices.SortFunc(rows, func(a, b Row) int { return strings.Compare(a.Name, b.Name) })
		for i := range rows {
			r := &rows[i]
			at, rest, _ := strings.Cut(last[ruleKey(kind, r.Name)], " ")
			was := strings.Split(rest+"  ", " ")
			name, tag, _ := split(r.Image)
			sums := sumsOf(l.Images, r.ID, name)
			if len(sums) == 0 {
				continue // it did not come from a registry
			}
			image := join(name, tag)
			if at != "" && time.Since(core.ParseTime(at)) < pause && was[0] == image && slices.Contains(sums, was[1]) {
				continue
			}
			f, ok := rules[ruleKey(kind, r.Name)]
			if !ok {
				f = m.standardFollow()
			}
			n := Newer{Engine: kind, Name: r.Name, Image: image, Have: sums[0], skip: was[2], Notes: pageOf(l.Images, r.ID)}
			m.lookFor(c, r, &n, sums, f.Follow, known)
			asked++
			if c.Err() != nil {
				return asked, c.Err()
			}
			if n.Fault != "" && at != "" && was[0] == image {
				continue // what was known stays, and the next look tries again
			}
			if err := m.exec1(c, `INSERT INTO ctr_newer VALUES (?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(engine,name) DO UPDATE SET image=excluded.image,have=excluded.have,target=excluded.target,digest=excluded.digest,kind=excluded.kind,large=excluded.large,fault=excluded.fault,at=excluded.at,notes=excluded.notes`,
				n.Engine, n.Name, n.Image, n.Have, n.Target, n.Digest, n.Kind, n.Large, n.skip, n.Fault, core.Now(), n.Notes); err != nil {
				return asked, err
			}
		}
	}
	return asked, nil
}

func pageOf(l []api.Image, container string) string {
	for _, x := range l {
		if slices.ContainsFunc(x.Users, func(u api.User) bool { return u.ID == container }) {
			return x.Page
		}
	}
	return ""
}

// sumsOf are the fingerprints under which a registry knows the image that a
// container runs.
func sumsOf(l []api.Image, container, name string) (out []string) {
	reg, repo := guard.ImageName(name)
	for _, x := range l {
		if !slices.ContainsFunc(x.Users, func(u api.User) bool { return u.ID == container }) {
			continue
		}
		for _, d := range x.Digests {
			if a, b := guard.ImageName(d); a == reg && b == repo {
				_, sum, _ := strings.Cut(d, "@")
				out = append(out, sum)
			}
		}
	}
	return out
}

func (m *Module) lookFor(c *core.Ctx, r *Row, n *Newer, sums []string, follow string, known map[string]api.ImageLookOut) {
	name, tag, _ := split(n.Image)
	project := m.place(r).Project
	ask := func(tag string) (api.ImageLookOut, error) {
		key := r.Engine + " " + project + " " + join(name, tag)
		if x, ok := known[key]; ok {
			return x, nil
		}
		l, err := m.accessFor(c, project, name)
		if err != nil {
			return api.ImageLookOut{}, err
		}
		x, err := core.Call[api.ImageLookOut](c, c.Broker(), api.OpImageLook, api.ImageLookIn{Engine: r.Engine, Image: join(name, tag), Login: l, Rules: m.facts(c)})
		if err == nil {
			known[key] = x
		}
		return x, err
	}
	x, err := ask(tag)
	if err != nil {
		n.Fault = fault.From(err).Code
		return
	}
	if !slices.Contains(sums, x.Digest) && x.Fits {
		n.Target, n.Digest, n.Kind = n.Image, x.Digest, "same"
	}
	v, ok := versionOf(tag)
	if !ok || follow == followExact {
		return
	}
	// climb goes up as long as the registry knows the next one. A version
	// that was never published is jumped over once.
	climb := func(v version, i int) (version, api.ImageLookOut, bool) {
		var best api.ImageLookOut
		found := false
		for range maxSteps {
			up := false
			for by := 1; by <= 2 && !up; by++ {
				t := v.next(i, by)
				if x, err := ask(t.String()); err == nil && x.Fits {
					v, best, found, up = t, x, true, true
				}
			}
			if !up {
				break
			}
		}
		return v, best, found
	}
	take := func(v version, x api.ImageLookOut, kind string) {
		n.Target, n.Digest, n.Kind = join(name, v.String()), x.Digest, kind
	}
	if follow == followSmall && len(v.n) > 1 {
		if t, x, ok := climb(v, 1); ok {
			v = t
			take(t, x, "small")
		}
	}
	if len(v.n) == 3 {
		if t, x, ok := climb(v, 2); ok {
			take(t, x, cmp.Or(map[bool]string{true: "small"}[n.Kind == "small"], "fixes"))
		}
	}
	if x, err := ask(v.next(0, 1).String()); err == nil && x.Fits {
		n.Large = join(name, v.next(0, 1).String())
	}
}

// ---- Rules -------------------------------------------------------------------------------

type FollowIn struct {
	api.Ref
	Follow
}

func (i FollowIn) Object() core.Object {
	return core.Object{Kind: "container", ID: i.ID, Name: i.Name}
}

func (m *Module) setFollow(c *core.Ctx, in FollowIn) (out Follow, err error) {
	r, err := m.rowFor(c, in.Ref)
	if err != nil {
		return out, err
	}
	if err := m.ours(&r); err != nil {
		return out, err
	}
	f := in.Follow
	switch {
	case !slices.Contains([]string{followFixes, followSmall, followExact}, f.Follow):
		return out, fault.Invalid("follow", "Choose fixes, small versions, or exactly this name.")
	case f.How != howTell && f.How != howWindow:
		return out, fault.Invalid("how", "Choose being told, or updates in a time window.")
	case f.From < 0 || f.From > 23 || f.To < 0 || f.To > 24 || f.From == f.To:
		return out, fault.Invalid("from", "Choose two different hours of the day.")
	case f.How == howWindow && r.Service != "":
		return out, fault.New(409, "CTR-IN-STACK", "This container belongs to the stack "+r.Project+".", "Update the stack instead.").With("stack", stackOfRow(&r))
	case f.How == howWindow && r.CheckKind == "" && r.Health == "":
		return out, fault.New(409, "CTR-UPDATE-CHECK", "Updates without anybody present need a health check.", "Give the container a health check first. Without one NOVA cannot see whether the new version works.")
	}
	c.Note("follow", f.Follow)
	c.Note("how", f.How)
	if err := m.exec1(c, `INSERT INTO ctr_follow VALUES (?,?,?,?,?,?,?,?) ON CONFLICT(engine,name) DO UPDATE SET follow=excluded.follow,how=excluded.how,hour_from=excluded.hour_from,hour_to=excluded.hour_to,at=excluded.at,person=excluded.person`,
		r.Engine, r.Name, f.Follow, f.How, f.From, f.To, core.Now(), c.Person.Name); err != nil {
		return out, err
	}
	// The other rule may find another version.
	return f, m.exec1(c, `UPDATE ctr_newer SET at='2000-01-01T00:00:00Z', target='', digest='', kind='' WHERE engine=? AND name=? AND kind<>'same'`, r.Engine, r.Name)
}

// ---- Updating ------------------------------------------------------------------------------

type UpdateIn struct {
	Targets []api.Ref `json:"targets"`
	// To is another version of the same image; only for one container.
	To string `json:"to,omitempty"`
	// Large: a new main version is meant.
	Large bool `json:"large,omitempty"`
	// Lose: files that exist only inside may be lost.
	Lose bool `json:"lose,omitempty"`
}

func (i UpdateIn) Object() core.Object { return RemoveIn{Targets: i.Targets}.Object() }

// Updated is what became of one container.
type Updated struct {
	Name   string `json:"name"`
	Before string `json:"before"`
	After  string `json:"after"`
	Result string `json:"result"` // updated, reversed, failed
	// Copies of volumes that were made before.
	Copies map[string]string `json:"copies"`
	Fault  *fault.Fault      `json:"fault,omitempty"`
}

// step is one container with what it gets.
type step struct {
	row    Row
	target string // tag name
	digest string // expected fingerprint, "" if any
	large  bool
	lose   bool
	// careful copies all volumes, because nobody is present.
	careful bool
	// back goes to an earlier image; swap replaces volumes by their copies.
	back bool
	swap map[string]string
}

func (m *Module) update(c *core.Ctx, in UpdateIn) (job core.JobInfo, err error) {
	if n := len(in.Targets); n == 0 || n > maxTargets || n > 1 && in.To != "" {
		return job, fault.Invalid("targets", "Choose 1 to 50 containers.")
	}
	all, err := m.newer(c)
	if err != nil {
		return job, err
	}
	var steps []step
	for _, t := range in.Targets {
		r, err := m.rowFor(c, t)
		if err != nil {
			return job, err
		}
		if c.Person != nil && !m.may(c, "containers.update", &r) {
			return job, fault.NotFound()
		}
		s, err := m.stepFor(&r, in, all)
		if err != nil {
			return job, err
		}
		steps = append(steps, s)
	}
	return m.updateJob(c, in.Object(), steps)
}

// stepFor refuses what can be refused before anything happens.
func (m *Module) stepFor(r *Row, in UpdateIn, all []Newer) (s step, err error) {
	s = step{row: *r, target: in.To, large: in.Large, lose: in.Lose}
	if err := m.ours(r); err != nil {
		return s, err
	}
	if x := stackOfRow(r); x != nil {
		return s, fault.New(409, "CTR-IN-STACK", "This container belongs to the stack "+x.Project+".", "Update the stack instead. It looks for newer images when you choose that.").With("stack", x)
	}
	name, tag, _ := split(r.Image)
	if in.To == "" {
		i := slices.IndexFunc(all, func(n Newer) bool { return n.Engine == r.Engine && n.Name == r.Name })
		if i < 0 || all[i].Target == "" {
			return s, fault.New(409, "CTR-NOTHING-NEWER", "NOVA knows no newer image for "+r.Name+".", "Look for newer images, or choose a version.")
		}
		s.target, s.digest = all[i].Target, all[i].Digest
	}
	to, version, _ := split(s.target)
	aReg, aRepo := guard.ImageName(name)
	bReg, bRepo := guard.ImageName(to)
	if aReg != bReg || aRepo != bRepo {
		return s, fault.Invalid("to", "An update stays with the same image. Change the container to use another one.")
	}
	v, known := versionOf(tag)
	w, alsoKnown := versionOf(version)
	if known && alsoKnown && v.n[0] != w.n[0] {
		if k, ok := database(r.Image, nil); ok {
			return s, newMain(r.Name, k.Kind, tag, version)
		}
		if !in.Large {
			return s, fault.New(409, "CTR-UPDATE-LARGE", "This is a new main version of “"+aRepo+"”.", "Read what its makers changed, and confirm that you want it.").With("before", tag).With("after", version)
		}
	}
	return s, nil
}

func newMain(name, kind, before, after string) error {
	f := fault.Spec("CTR-16-E2").With("name", name).With("kind", kind).With("before", before).With("after", after)
	f.Next = "Make a backup of the database, create a new one with the new version, and restore the backup into it."
	return f
}

func (m *Module) updateJob(c *core.Ctx, o core.Object, steps []step) (core.JobInfo, error) {
	locks := []string{"images.update"}
	for _, s := range steps {
		locks = append(locks, "container:"+s.row.ID, "container-name:"+s.row.Name)
	}
	title := "Update " + o.Name
	if steps[0].back {
		title = "Put the earlier image of " + o.Name + " back"
	}
	by := "NOVA"
	if c.Person != nil {
		by = c.Person.Name
	}
	return m.job(c, core.JobSpec{Kind: "images.update", Title: title, Object: o, Locks: locks}, func(j *core.Job, note core.Data) (any, error) {
		out, bad := []Updated{}, 0
		for _, s := range steps {
			u, err := m.updateOne(j, s, by)
			if err != nil {
				bad++
				u.Fault = fault.From(err)
				if s.careful && u.Result == "failed" && j.Err() == nil {
					m.setAside(j.Ctx, s, u, by)
				}
			}
			out = append(out, u)
			result := []core.Data{}
			for _, x := range out {
				result = append(result, core.Data{"name": x.Name, "before": x.Before, "after": x.After, "result": x.Result})
			}
			note["containers"] = result
			if j.Err() != nil {
				return out, j.Err()
			}
		}
		if bad == 0 {
			return out, nil
		}
		i := slices.IndexFunc(out, func(u Updated) bool { return u.Fault != nil })
		if len(out) == 1 {
			return out, out[i].Fault
		}
		f := fault.New(422, "CTR-UPDATES-FAILED", several(bad, len(out), "updates did not work.")+" The containers run as before.", "Look at each of them.")
		return out, f.With("first", out[i].Fault.Message)
	})
}

// setAside keeps NOVA from trying the same thing every night. A registry that
// does not answer is no reason.
func (m *Module) setAside(c *core.Ctx, s step, u Updated, by string) {
	if slices.Contains([]string{"CTR-PULL-UNREACHABLE", "CTR-12-E1", "CTR-12-E3", "TOO-SLOW"}, u.Fault.Code) {
		return
	}
	err := errors.Join(m.exec1(c, `UPDATE ctr_newer SET skip=? WHERE engine=? AND name=?`, s.digest, s.row.Engine, s.row.Name),
		m.exec1(c, `INSERT INTO ctr_update VALUES (?,?,?,?,?,?,'failed',?,'{}',?,?)`, core.NewID(), s.row.Engine, s.row.Name, m.place(&s.row).Project, u.Before, cmp.Or(u.After, s.target), u.Fault.Code, core.Now(), by))
	if err != nil {
		m.k.Log.Warn("a failed update could not be written down", "err", err)
	}
}

func (m *Module) updateOne(j *core.Job, s step, by string) (out Updated, err error) {
	r := &s.row
	project := m.place(r).Project
	out = Updated{Name: r.Name, Before: r.Image, Result: "failed", Copies: map[string]string{}}
	c := j.Ctx
	p, err := m.bring(j, r.Engine, s.target, project, false)
	if err != nil {
		return out, err
	}
	// The name with its version and the fingerprint: people read the first
	// part, and a restart never brings a different program.
	name, tag, _ := split(s.target)
	_, _, sum := split(p.Digest)
	image := join(name, tag)
	if sum != "" {
		image += "@" + sum
	}
	out.After = image
	old, err := core.Call[api.PlanOut](c, c.Broker(), api.OpPlan, api.PlanIn{Ref: r.ref(), Rules: m.facts(c)})
	if err != nil {
		return out, err
	}
	if images, err := core.Call[api.ImagesOut](c, c.Broker(), api.OpImages, api.ImagesIn{Engine: r.Engine}); err == nil {
		if l := sumsOf(images.Images, r.ID, name); len(l) > 0 {
			if _, _, had := split(out.Before); had == "" {
				a, b, _ := split(out.Before)
				out.Before = join(a, b) + "@" + l[0]
			}
		}
	}
	if old.Plan.Image == image {
		return out, fault.New(409, "CTR-NOTHING-NEWER", "The container uses this image already.", "Nothing needs to be done.")
	}
	facts, err := core.Call[api.ImageFacts](c, c.Broker(), api.OpDescribe, api.DescribeIn{Engine: r.Engine, Image: p.Name, Rules: m.facts(c)})
	if err != nil {
		return out, err
	}
	db, isDB := database(old.Plan.Image, old.Image.Variables)
	if isDB && !s.back {
		next, _ := database(image, facts.Variables)
		// A version that nobody can tell may be a new main one.
		if a, b := line(db.Kind, db.Version), line(db.Kind, next.Version); a == "" || a != b {
			return out, newMain(r.Name, db.Kind, db.Version, next.Version)
		}
	}
	plan := old.Plan
	plan.Image = image
	plan.Mounts = slices.Clone(plan.Mounts)
	for i, x := range plan.Mounts {
		if to := s.swap[x.Source]; x.Kind == "volume" && to != "" {
			plan.Mounts[i].Source = to
		}
	}
	w := m.who(c, "", false)
	w.Except = m.excepted(r.ID)
	wish := api.ReplaceIn{Ref: r.ref(), Plan: plan, Project: project, Rules: m.facts(c), Who: w, Watched: true, Dry: true}
	dry, err := core.Call[api.ReplaceOut](c, c.Broker(), api.OpReplace, wish)
	if err != nil {
		return out, err
	}
	if err := m.verdict(c, dry.MakeOut, r.Name); err != nil {
		return out, err
	}
	if !s.lose {
		if err := m.wouldLose(c, r, plan); err != nil {
			return out, err
		}
	}
	runs := dry.Running
	m.planned(r.ID, by)
	again := func() { // nothing was changed yet, so it goes on as it was
		if runs && isDB {
			if _, err := m.verb(c.With(context.WithoutCancel(c)), r, "start"); err != nil {
				m.k.Log.Warn("a database could not be started again after a failed update", "container", r.Name, "err", fault.From(err).Code)
			}
		}
	}
	if (isDB || s.careful) && len(s.swap) == 0 {
		if runs && isDB {
			j.Step("Stopping " + r.Name + " for a copy of its data")
			if _, err := m.verb(c, r, "stop"); err != nil {
				again()
				return out, err
			}
		}
		if out.Copies, err = m.copies(j, r, old.Plan, project); err != nil {
			again()
			return out, err
		}
	}
	j.Step("Exchanging " + r.Name)
	wish.Dry = false
	made, err := core.Call[api.ReplaceOut](c, c.Broker(), api.OpReplace, wish)
	if err != nil {
		again()
		m.dropCopies(c, r.Engine, out.Copies)
		out.Copies = map[string]string{}
		return out, err
	}
	// From here on the record leads back, also after a restart of NOVA.
	t := trial{id: core.NewID(), engine: r.Engine, name: r.Name, now: made.ID, old: made.Old, policy: made.Policy, mark: made.OldMark, runs: runs, diffs: made.Diffs, person: by}
	if err := m.putTrial(c, &t); err != nil {
		return out, err
	}
	if err := m.made(c, made.Ref, project, "", made.MakeOut); err != nil {
		return out, err
	}
	if runs && !made.Running { // it was stopped for the copy
		if _, err := m.verb(c, &Row{Container: api.Container{Engine: made.Engine, ID: made.ID, Name: made.Name}}, "start"); err != nil {
			m.k.Log.Info("the updated container did not start", "container", r.Name, "err", fault.From(err).Code)
		}
	}
	j.Step("Waiting until " + r.Name + " works")
	_, err = m.finish(c, t)
	if err != nil && c.Err() != nil {
		return out, err // the next start goes on with the trial
	}
	return out, m.updated(c, s, &out, project, sum, by, err)
}

// verb starts or stops a container with the rights it has already.
func (m *Module) verb(c *core.Ctx, r *Row, verb string) (api.ActOut, error) {
	return core.Call[api.ActOut](c, c.Broker(), api.OpAct, api.ActIn{Ref: r.ref(), Verb: verb, Rules: m.facts(c), Admin: true, Except: append(m.excepted(r.ID), r.Mark)})
}

// updated writes down what came of it.
func (m *Module) updated(c *core.Ctx, s step, out *Updated, project, sum, by string, why error) error {
	r := &s.row
	code := ""
	out.Result = "updated"
	if why != nil {
		f := fault.From(why)
		out.Result, code = "reversed", f.Code
		if f.Code == "CTR-NOT-BACK" {
			out.Result = "failed"
		} else {
			x := fault.Spec("CTR-16-E1").WithStatus(422).With("name", r.Name).With("cause", f.Data["cause"]).With("log", f.Data["log"]).With("copies", out.Copies)
			x.Message = "The update was reversed. “" + r.Name + "” runs the earlier version again."
			x.Next = "NOVA skips this version and waits for the next one."
			why = x
		}
	}
	copies, _ := json.Marshal(out.Copies)
	err := m.k.Tx(c, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO ctr_update VALUES (?,?,?,?,?,?,?,?,?,?,?)`, core.NewID(), r.Engine, r.Name, project, out.Before, out.After, out.Result, code, string(copies), core.Now(), by); err != nil {
			return err
		}
		skip := ""
		if why != nil {
			skip = sum
		} else if s.back {
			_, _, skip = split(out.Before) // the one that somebody did not want
		}
		if why == nil {
			if _, err := tx.Exec(`UPDATE ctr_newer SET target='',digest='',kind='',at='2000-01-01T00:00:00Z' WHERE engine=? AND name=?`, r.Engine, r.Name); err != nil {
				return err
			}
		}
		_, err := tx.Exec(`UPDATE ctr_newer SET skip=? WHERE engine=? AND name=?`, skip, r.Engine, r.Name)
		return err
	})
	before, after := out.Before, out.After
	c.EmitFor("container.updated", core.Object{Kind: "container", Name: r.Name, Project: project}, core.Data{"container": r.Name, "before": before, "after": after, "result": out.Result})
	return errors.Join(why, err)
}

// copies copies the volumes of a container (CTR-16, step 3).
func (m *Module) copies(j *core.Job, r *Row, p api.Plan, project string) (map[string]string, error) {
	out := map[string]string{}
	at := time.Now().UTC().Format("20060102-150405")
	for i, x := range p.Mounts {
		if x.Kind != "volume" || x.Source == "" || x.ReadOnly || out[x.Source] != "" {
			continue
		}
		j.Step("Copying the data of " + r.Name)
		base := x.Source
		if len(base) > 40 { // a number, or a very long name
			base = fmt.Sprintf("%.40s-%d", r.Name, i+1)
		}
		to := base + "-before-" + at
		if _, err := core.Call[struct{}](j.Ctx, j.Broker(), api.OpVolumeCopy, api.VolumeCopyIn{VolumeIn: api.VolumeIn{Engine: r.Engine, Name: x.Source}, To: to, Project: project, Running: true}); err != nil {
			m.dropCopies(j.Ctx, r.Engine, out)
			return map[string]string{}, err
		}
		out[x.Source] = to
	}
	return out, nil
}

// dropCopies removes copies that NOVA made itself for an update. One that is
// used stays: the broker refuses.
func (m *Module) dropCopies(c *core.Ctx, engine string, l map[string]string) {
	c = c.With(context.WithoutCancel(c))
	for _, v := range l {
		if _, err := core.Call[struct{}](c, c.Broker(), api.OpVolumeDrop, api.VolumeIn{Engine: engine, Name: v}); err != nil {
			m.k.Log.Info("a copy of a volume stays", "volume", v, "err", fault.From(err).Code)
		}
	}
}

// ---- What was done ------------------------------------------------------------------------------

// UpdateView is an update of the last 30 days.
type UpdateView struct {
	ID        string            `json:"id"`
	Engine    string            `json:"engine"`
	Name      string            `json:"name"`
	Container string            `json:"container,omitempty"` // that has the name now
	Before    string            `json:"before"`
	After     string            `json:"after"`
	Result    string            `json:"result"`
	Error     string            `json:"error,omitempty"`
	Copies    map[string]string `json:"copies"`
	At        string            `json:"at"`
	By        string            `json:"by"`
	// Back: the earlier image can be put back.
	Back    bool `json:"back"`
	project string
}

type updatesOut struct {
	Updates []UpdateView `json:"updates"`
}

func (m *Module) updates(ctx context.Context, where string, args ...any) ([]UpdateView, error) {
	rows, err := m.k.DB().QueryContext(ctx, `SELECT id,engine,name,project,before,after,result,error,copies,at,person FROM ctr_update `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := m.named()
	out := []UpdateView{}
	for rows.Next() {
		var u UpdateView
		var copies string
		if err := rows.Scan(&u.ID, &u.Engine, &u.Name, &u.project, &u.Before, &u.After, &u.Result, &u.Error, &copies, &u.At, &u.By); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(copies), &u.Copies); err != nil {
			return nil, err
		}
		r, ok := now[ruleKey(u.Engine, u.Name)]
		u.Container = r.ID
		// Only the last step can be taken back: the container runs what it gave.
		u.Back = ok && u.Result == "updated" && strings.Contains(u.Before, "@") && r.Image == u.After
		out = append(out, u)
	}
	return out, rows.Err()
}

func (m *Module) updateList(c *core.Ctx, _ struct{}) (out updatesOut, err error) {
	l, err := m.updates(c, `ORDER BY at DESC LIMIT 200`)
	out.Updates = slices.DeleteFunc(l, func(u UpdateView) bool {
		return !sees(c, "containers.read", core.Object{Kind: "container", ID: u.Engine + "/" + u.Name, Name: u.Name, Project: u.project})
	})
	return out, err
}

type UpdateBackIn struct {
	api.Ref
	Update string `json:"update"`
	// Data: the copies of the volumes of that time come back, too. What was
	// written since then is not in them.
	Data bool `json:"data,omitempty"`
}

func (i UpdateBackIn) Object() core.Object {
	return core.Object{Kind: "container", ID: i.ID, Name: i.Name}
}

func (m *Module) updateBack(c *core.Ctx, in UpdateBackIn) (job core.JobInfo, err error) {
	r, err := m.rowFor(c, in.Ref)
	if err != nil {
		return job, err
	}
	if err := m.ours(&r); err != nil {
		return job, err
	}
	l, err := m.updates(c, `WHERE id=? AND engine=? AND name=?`, in.Update, r.Engine, r.Name)
	if err != nil {
		return job, err
	}
	if len(l) == 0 || !l[0].Back {
		return job, fault.New(404, "CTR-NO-WAY-BACK", "There is no way back to this image any more.", "Choose a version by hand.")
	}
	s := step{row: r, target: l[0].Before, back: true, lose: true}
	if in.Data {
		if s.swap = l[0].Copies; len(s.swap) == 0 {
			return job, fault.Invalid("data", "No copy of the data was made with this update.")
		}
	}
	c.Note("data", in.Data)
	return m.updateJob(c, in.Object(), []step{s})
}

// forgetUpdates ends the way back after 30 days. Of several updates only the
// newest keeps its copies, so that they do not fill the disk.
func (m *Module) forgetUpdates(ctx context.Context) {
	l, err := m.updates(ctx, `WHERE copies<>'{}' OR at < ? ORDER BY at DESC`, core.FormatTime(time.Now().Add(-updateLife)))
	if err != nil {
		m.k.Log.Warn("earlier updates could not be read", "err", err)
		return
	}
	c := m.k.System(ctx, "images.update", "CTR-16")
	seen := map[string]bool{}
	for _, u := range l {
		old := time.Since(core.ParseTime(u.At)) > updateLife
		key := ruleKey(u.Engine, u.Name)
		if !old && !seen[key] {
			seen[key] = true
			continue
		}
		if m.usable(u.Engine) != nil {
			continue // later
		}
		m.dropCopies(c, u.Engine, u.Copies)
		q := `UPDATE ctr_update SET copies='{}' WHERE id=?`
		if old {
			q = `DELETE FROM ctr_update WHERE id=?`
		}
		if err := m.exec1(c, q, u.ID); err != nil {
			m.k.Log.Warn("an earlier update could not be forgotten", "err", err)
		}
	}
}

// updateRegularly updates in the time window what somebody has chosen for it.
func (m *Module) updateRegularly(ctx context.Context, now time.Time) {
	l, err := m.newer(ctx)
	if err != nil {
		m.k.Log.Warn("newer images could not be read", "err", err)
		return
	}
	var steps []step
	for _, n := range l {
		if n.Target == "" || n.Skipped || n.Stack != "" || !n.Checked || n.Follow.How != howWindow || !within(now.Hour(), n.Follow.From, n.Follow.To) || len(steps) == maxTargets {
			continue
		}
		r, _, ok := m.row(n.Engine, n.Container)
		if !ok || r.Status != "running" || m.usable(n.Engine) != nil {
			continue
		}
		s, err := m.stepFor(&r, UpdateIn{}, l)
		if err != nil {
			continue // it is shown in the list, and a person decides
		}
		s.careful = true
		steps = append(steps, s)
	}
	if len(steps) == 0 {
		return
	}
	o := core.Object{Kind: "container", Name: count(len(steps), "container")}
	if len(steps) == 1 {
		o = m.object(&steps[0].row)
	}
	if _, err := m.updateJob(m.k.System(ctx, "images.update", "CTR-16"), o, steps); err != nil && fault.From(err).Code != "BUSY" {
		m.k.Log.Warn("updates of containers could not begin", "err", fault.From(err).Code)
	}
}

func within(hour, from, to int) bool {
	if from < to {
		return hour >= from && hour < to
	}
	return hour >= from || hour < to
}
