package dom

import (
	"slices"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/fault"
)

// Kinds of targets as people choose them.
const (
	app       = "app"
	container = "container"
	port      = "port"
	folder    = "folder"
	redirect  = "redirect"
	release   = "release" // an environment of an application (DEP)
	// The last word of a deleted application (Farewell). Nobody chooses these.
	closed = "closed" // 410
	last   = "last"   // a notice
	door   = "door"   // NOVA itself (own.go)
)

// States of an address.
const (
	waiting   = "waiting"   // for the record in the domain; goes on by itself
	preparing = "preparing" // the certificate is being requested
	works     = "works"
	failing   = "failing"
	off       = "off" // disconnected; kept for a while for the way back
)

// Kinds of protection.
const (
	none     = "none"
	password = "password"
	people   = "people"
)

// Notices instead of the site.
const (
	Resting     = "resting"
	Maintenance = "maintenance"
)

// Target is where a route leads.
type Target struct {
	Kind      string `json:"kind"`
	Project   string `json:"project,omitempty"`
	Service   string `json:"service,omitempty"` // part of the project
	Container string `json:"container,omitempty"`
	Port      int    `json:"port,omitempty"` // inside of the container, or on this server
	Folder    string `json:"folder,omitempty"`
	Whole     bool   `json:"whole,omitempty"`
	To        string `json:"to,omitempty"`
	Permanent bool   `json:"permanent,omitempty"`
	App       string `json:"app,omitempty"` // kind release, with Env
	Env       string `json:"env,omitempty"`
	Title     string `json:"title,omitempty"` // kind last
	Text      string `json:"text,omitempty"`
}

type SideDoor struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
	Why     string `json:"why"` // program, container
}

// Shut says why a folder is not shown any more, although a route leads there
// (see watchFolders).
type Shut struct {
	Where string `json:"where"`
	Why   string `json:"why"` // writable, link, large, disk, missing
}

// States of a target.
const (
	answers = "answers"
	silent  = "silent"
	unknown = "unknown"
)

// Seen is how the server sees a target now.
type Seen struct {
	Label       string    `json:"label"`
	Address     string    `json:"address,omitempty"`
	State       string    `json:"state"`
	Project     string    `json:"project,omitempty"`
	ProjectName string    `json:"projectName,omitempty"`
	SideDoor    *SideDoor `json:"sideDoor,omitempty"`
	Shut        *Shut     `json:"shut,omitempty"`
	// Notice: visitors get an answer of NOVA itself, and why (see release.go).
	// Pass: people who are signed in to NOVA see the application meanwhile.
	Notice string `json:"notice,omitempty"`
	Pass   bool   `json:"pass,omitempty"`
}

type Route struct {
	ID     string `json:"id"`
	Path   string `json:"path"`
	Strip  bool   `json:"strip"`
	Target Target `json:"target"`
	Seen   Seen   `json:"seen"` // only in answers
	// Weight is the share of Target if visitors are spread over More.
	Weight int   `json:"weight"`
	More   []Way `json:"more"`
}

// Way is one of several targets of a route.
type Way struct {
	Target Target `json:"target"`
	Weight int    `json:"weight"`
	Seen   Seen   `json:"seen"` // only in answers
}

const waysMax = 10 // targets of one route

// ways are all targets of a route, the first one included.
func (q Route) ways() []Way {
	return append([]Way{{q.Target, max(q.Weight, 1), q.Seen}}, q.More...)
}

func (q *Route) setWays(l []Way) {
	q.Target, q.Weight, q.Seen, q.More = l[0].Target, l[0].Weight, l[0].Seen, append([]Way{}, l[1:]...)
}

// same compares what people have chosen, not how it looks now.
func (q Route) same(o Route) bool {
	return q.ID == o.ID && q.Path == o.Path && q.Strip == o.Strip && slices.EqualFunc(q.ways(), o.ways(), func(a, b Way) bool { return a.Target == b.Target && a.Weight == b.Weight })
}

type Redirect = entrance.Redirect

type protection struct {
	Kind     string   `json:"kind"`
	Roles    []string `json:"roles"`
	People   []string `json:"people"`
	Open     []string `json:"open"`
	PassName bool     `json:"passName"`
	Digest   string   `json:"digest,omitempty"` // of the password, slow
	Home     string   `json:"home,omitempty"`   // where people sign in to NOVA
	Tunnel   bool     `json:"tunnel,omitempty"` // which only works through one
}

// record is an address as it lies in the records and in memory. A record in
// memory is never changed, only replaced (see draft.edit).
type record struct {
	ID         string       `json:"id"`
	Names      []string     `json:"names"`
	ToMain     bool         `json:"toMain"`
	Project    string       `json:"project"`
	State      string       `json:"state"`
	Since      string       `json:"since"` // of the state
	Problem    *fault.Fault `json:"problem,omitempty"`
	Routes     []Route      `json:"routes"`
	Redirects  int          `json:"redirects"`
	Record     bool         `json:"record"`
	Notice     string       `json:"notice"`
	NoticeText string       `json:"noticeText,omitempty"`
	Protection protection   `json:"protection"`
	// Certificate that visitors see.
	Certificate string `json:"certificate,omitempty"`
	// File and Kind of the web server from which it was taken over.
	File    string `json:"file,omitempty"`
	Kind    string `json:"kind,omitempty"`
	Shield  string `json:"shield,omitempty"`
	At      string `json:"at"`
	By      string `json:"by"`
	Person  string `json:"person"`
	Version int64  `json:"version"`
	// Told: the person was reminded that the record is still missing.
	Told bool `json:"told,omitempty"`
	// Home is where people sign in to NOVA, for notices that let them through.
	Home string `json:"home,omitempty"`
	// Own: people reach NOVA itself here, at Port if it is not 443. Only the
	// connection settings change it (own.go).
	Own  bool `json:"own,omitempty"`
	Port int  `json:"port,omitempty"`
}

func (r *record) name() string { return r.Names[0] }

func (r *record) object() core.Object {
	return core.Object{Kind: "address", ID: r.ID, Name: r.name(), Project: r.Project}
}

func (r *record) clone() *record {
	x := *r
	x.Names = append([]string{}, r.Names...)
	x.Routes = cloneRoutes(r.Routes)
	x.Protection.Roles = append([]string{}, r.Protection.Roles...)
	x.Protection.People = append([]string{}, r.Protection.People...)
	x.Protection.Open = append([]string{}, r.Protection.Open...)
	return &x
}

func cloneRoutes(l []Route) []Route {
	out := append([]Route{}, l...)
	for i := range out {
		out[i].setWays(out[i].ways())
	}
	return out
}

func (r *record) become(state string, why *fault.Fault) {
	if r.State != state {
		r.State, r.Since = state, core.Now()
	}
	r.Problem = why
}

// ---- answers ----------------------------------------------------------------

type Protection struct {
	Kind     string   `json:"kind"`
	Roles    []string `json:"roles"`
	People   []string `json:"people"`
	Open     []string `json:"open"`
	PassName bool     `json:"passName"`
	Tokens   int      `json:"tokens"`
}

type Lately struct {
	Requests int64     `json:"requests"`
	Failed   int64     `json:"failed"`
	Series   [24]int64 `json:"series"`
}

type Address struct {
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Shown       string       `json:"shown"`
	Names       []string     `json:"names"`
	ToMain      bool         `json:"toMain"`
	Project     string       `json:"project"`
	ProjectName string       `json:"projectName"`
	State       string       `json:"state"`
	Problem     *fault.Fault `json:"problem,omitempty"`
	Target      string       `json:"target"`
	Routes      []Route      `json:"routes"`
	Redirects   int          `json:"redirects"`
	Certificate *Certificate `json:"certificate,omitempty"`
	Protection  Protection   `json:"protection"`
	Record      bool         `json:"record"`
	Notice      string       `json:"notice"`
	Traffic     *Lately      `json:"traffic,omitempty"`
	File        string       `json:"file,omitempty"`
	Kind        string       `json:"kind,omitempty"`
	Own         bool         `json:"own,omitempty"` // of NOVA itself
	At          string       `json:"at"`
	By          string       `json:"by"`
}

type Former struct {
	ID  string `json:"id"`
	End string `json:"end"`
}

type Certificate struct {
	ID        string       `json:"id"`
	Names     []string     `json:"names"`
	Authority string       `json:"authority"`
	Method    string       `json:"method"`
	Start     string       `json:"start"`
	End       string       `json:"end"`
	State     string       `json:"state"`
	Next      string       `json:"next,omitempty"`
	Attempts  int          `json:"attempts"`
	Problem   *fault.Fault `json:"problem,omitempty"`
	Own       bool         `json:"own"` // of one's own authority, or taken over
	Former    *Former      `json:"former,omitempty"`
}

// ---- inputs -----------------------------------------------------------------

type idIn struct {
	ID string `json:"id"`
}

func (in idIn) Object() core.Object { return core.Object{Kind: "address", ID: in.ID} }

// namedIn is for actions that a person confirms: the name has to be the one
// of the address.
type namedIn struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (in namedIn) Object() core.Object {
	return core.Object{Kind: "address", ID: in.ID, Name: in.Name}
}
