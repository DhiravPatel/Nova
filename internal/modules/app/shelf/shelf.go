// Package shelf holds the descriptions of the App store: what an application
// is for, its Compose files, and the strict check that every one of them has to
// pass, also those of NOVA itself. A description is untrusted input.
package shelf

import (
	"bytes"
	"cmp"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/compose"
)

// Limits of a list.
const (
	MaxEntries  = 2000
	MaxVersions = 40
	MaxFile     = 64 << 10
	// MaxWait is how long a part may take to become healthy by its own check,
	// so that the promise of three minutes (APP-02-E1) holds.
	MaxWait = 180 * time.Second
)

// Kinds of a first account.
const (
	Generated = "generated" // NOVA makes the password
	Setup     = "setup"     // the first visitor becomes the administrator
	Open      = "open"      // it has no sign-in at all
)

// Account is how people get in the first time.
type Account struct {
	Kind string `json:"kind"`
	// User and Secret: the name, if there is one, and the variable with the
	// password.
	User   string `json:"user,omitempty"`
	Secret string `json:"secret,omitempty"`
	// Path is the page to begin with, Text one sentence about it.
	Path string `json:"path,omitempty"`
	Text string `json:"text"`
}

// Secret is a value that NOVA makes. It is never part of a description.
type Secret struct {
	Name   string `json:"name"`
	Length int    `json:"length"`
}

type Web struct {
	Service string `json:"service"`
	Port    int    `json:"port"`
}

// Checked says what was tried, and not more (APP "does not do": checking
// foreign software completely).
type Checked struct {
	At      string `json:"at"`
	Version string `json:"version"`
	Arch    string `json:"arch"`
	// Rest and Most are measured memory in MB: at rest, and the highest during
	// the trial. Seconds is the time until it answered.
	Rest    int `json:"rest"`
	Most    int `json:"most"`
	Seconds int `json:"seconds"`
	// Space is what the images take on the disk, in MB.
	Space int `json:"space"`
}

type Change struct {
	Text string `json:"text"`
	// Attention: somebody has to do or decide something.
	Attention bool `json:"attention,omitempty"`
}

type Version struct {
	Version string `json:"version"`
	Date    string `json:"date"`
	// Compose is the file. After is the lowest version from which this one can
	// be reached directly; empty: from every one.
	Compose string   `json:"compose,omitempty"`
	File    string   `json:"file,omitempty"` // only in the folder of NOVA
	After   string   `json:"after,omitempty"`
	Small   bool     `json:"small,omitempty"`
	Changes []Change `json:"changes"`
}

type Entry struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Purpose string   `json:"purpose"` // begins with "for"
	Words   []string `json:"words"`
	Icon    string   `json:"icon"`
	Licence string   `json:"licence"`
	// Commercial is one sentence if the licence limits commercial use.
	Commercial string `json:"commercial,omitempty"`
	Home       string `json:"home"`
	Source     string `json:"source"`
	// People worked on it, as far as its source says.
	People int `json:"people"`
	// Ended: nobody maintains it any more.
	Ended   bool     `json:"ended,omitempty"`
	Arch    []string `json:"arch"`
	Web     Web      `json:"web"`
	Account Account  `json:"account"`
	Secrets []Secret `json:"secrets"`
	// HTTPS: it works only under an encrypted address.
	HTTPS bool `json:"https,omitempty"`
	// Export tells how people get their data out in a form for other programs.
	Export string `json:"export,omitempty"`
	// Itself: the application changes its own version.
	Itself bool `json:"itself,omitempty"`
	// Wants are rights that NOVA does not give to an application of the store.
	Wants    []string  `json:"wants,omitempty"`
	Checked  *Checked  `json:"checked,omitempty"`
	Versions []Version `json:"versions"` // the newest first
}

// List is everything that the store offers.
type List struct {
	Serial  int64   `json:"serial"`
	Day     string  `json:"day"`
	Entries []Entry `json:"entries"`
}

//go:embed entries list.json
var built embed.FS

// Built is the list that comes with NOVA.
func Built() (List, error) { return Read(built) }

// Read makes a list of a folder: list.json, and for each application
// entries/<id>/entry.json with its Compose files beside it.
func Read(f fs.FS) (l List, err error) {
	b, err := fs.ReadFile(f, "list.json")
	if err != nil {
		return l, err
	}
	if err := strict(b, &l); err != nil {
		return l, err
	}
	dirs, err := fs.ReadDir(f, "entries")
	if err != nil {
		return l, err
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		at := path.Join("entries", d.Name())
		b, err := fs.ReadFile(f, path.Join(at, "entry.json"))
		if err != nil {
			return l, err
		}
		var e Entry
		if err := strict(b, &e); err != nil {
			return l, fmt.Errorf("%s: %w", at, err)
		}
		if e.ID != d.Name() {
			return l, fmt.Errorf("%s: the identity is %q", at, e.ID)
		}
		for i := range e.Versions {
			v := &e.Versions[i]
			t, err := fs.ReadFile(f, path.Join(at, path.Base(v.File)))
			if err != nil {
				return l, err
			}
			v.Compose, v.File = string(t), ""
		}
		l.Entries = append(l.Entries, e)
	}
	return l, l.Check()
}

func strict(b []byte, v any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	return d.Decode(v)
}

var (
	idRule      = regexp.MustCompile(`^[a-z][a-z0-9-]{1,38}[a-z0-9]$`)
	versionRule = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+-]{0,39}$`)
	secretRule  = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,50}$`)
	pathRule    = regexp.MustCompile(`^/([A-Za-z0-9_.?=&-][A-Za-z0-9/_.?=&-]{0,200})?$`)
	linkRule    = regexp.MustCompile(`^https://[a-z0-9.-]+(/[A-Za-z0-9/_.~-]*)?$`)
	imageRule   = regexp.MustCompile(`^[a-z0-9][a-z0-9./:_-]{0,200}:[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}@sha256:[0-9a-f]{64}$`)
)

// Icons are the pictures that the interface has. A description brings none of
// its own: a picture from outside would be foreign content in the desktop.
var Icons = []string{"bell", "book", "bookmark", "chart", "checklist", "code", "document", "gauge", "headphones", "key", "money", "news", "note", "tool", "web"}

// Rights that an application may want and does not get here.
var Rights = []string{"engine", "server", "files", "devices", "network"}

func plain(s string, most int) bool {
	return s != "" && len(s) <= most && s == strings.TrimSpace(s) && !strings.ContainsFunc(s, func(r rune) bool {
		return r < ' ' || r == 0x7f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
	})
}

func day(s string) bool { _, err := time.Parse(time.DateOnly, s); return err == nil }

// Check refuses a list with anything that NOVA would not carry out.
func (l *List) Check() error {
	if l.Serial <= 0 || !day(l.Day) || len(l.Entries) == 0 || len(l.Entries) > MaxEntries {
		return errors.New("the list has no number, no day or no entries")
	}
	seen := map[string]bool{}
	for i := range l.Entries {
		e := &l.Entries[i]
		if seen[e.ID] {
			return fmt.Errorf("%s is there twice", e.ID)
		}
		seen[e.ID] = true
		if err := e.check(); err != nil {
			return fmt.Errorf("%q: %w", e.ID, err)
		}
	}
	return nil
}

func (e *Entry) check() error {
	bad := func(s string) error { return errors.New(s + " is not valid") }
	switch {
	case !idRule.MatchString(e.ID) || strings.HasPrefix(e.ID, "nova"):
		return bad("the identity")
	case !plain(e.Name, 40):
		return bad("the name")
	case !plain(e.Purpose, 160) || !strings.HasPrefix(e.Purpose, "for "):
		return errors.New(`the purpose has to begin with "for"`)
	case len(e.Words) == 0 || len(e.Words) > 30 || slices.ContainsFunc(e.Words, func(w string) bool { return !plain(w, 40) }):
		return bad("the list of words")
	case !slices.Contains(Icons, e.Icon):
		return bad("the icon")
	case !plain(e.Licence, 60) || e.Commercial != "" && !plain(e.Commercial, 200):
		return bad("the licence")
	case !linkRule.MatchString(e.Home) || !linkRule.MatchString(e.Source):
		return bad("the address of its page")
	case e.People < 0 || len(e.Arch) == 0 || len(e.Arch) > 10:
		return bad("the list of processors")
	case e.Export != "" && !plain(e.Export, 300):
		return bad("the export")
	case slices.ContainsFunc(e.Wants, func(w string) bool { return !slices.Contains(Rights, w) }):
		return bad("the list of rights")
	case len(e.Versions) == 0 || len(e.Versions) > MaxVersions:
		return bad("the list of versions")
	case len(e.Secrets) > 10:
		return bad("the list of secrets")
	}
	names := map[string]bool{}
	for _, s := range e.Secrets {
		if !secretRule.MatchString(s.Name) || strings.HasPrefix(s.Name, "NOVA_") || names[s.Name] || s.Length < 16 || s.Length > 128 {
			return bad("the secret " + strconv.Quote(s.Name))
		}
		names[s.Name] = true
	}
	a := e.Account
	switch a.Kind {
	case Generated:
		if a.User != "" && !plain(a.User, 60) || !names[a.Secret] {
			return errors.New("the first account needs a generated password")
		}
	case Setup, Open:
		if a.User != "" || a.Secret != "" {
			return errors.New("only a generated account has a name and a password")
		}
	default:
		return bad("the first account")
	}
	if !plain(a.Text, 300) || a.Path != "" && !pathRule.MatchString(a.Path) {
		return bad("the text about the first account")
	}
	if c := e.Checked; c != nil && (!day(c.At) || c.Arch == "" || c.Rest <= 0 || c.Most < c.Rest) {
		return bad("what was tried")
	}
	for i, v := range e.Versions {
		if !versionRule.MatchString(v.Version) || !day(v.Date) || v.After != "" && !versionRule.MatchString(v.After) || len(v.Changes) > 20 ||
			slices.ContainsFunc(v.Changes, func(c Change) bool { return !plain(c.Text, 400) }) {
			return bad("the version " + strconv.Quote(v.Version))
		}
		if i > 0 && Compare(v.Version, e.Versions[i-1].Version) >= 0 {
			return errors.New("the versions are not in order")
		}
		if v.After != "" && (Compare(v.After, v.Version) >= 0 || i == len(e.Versions)-1 || e.find(v.After) < 0) {
			return fmt.Errorf("the way to version %s does not exist", v.Version)
		}
		if len(e.Wants) > 0 {
			continue // never carried out from here
		}
		s, err := e.Look(v.Compose)
		if err != nil {
			return fmt.Errorf("version %s: %w", v.Version, err)
		}
		if why := slices.IndexFunc(s.Services, func(x compose.Service) bool {
			return x.Name == e.Web.Service && x.Health != nil && !x.Health.Off && len(x.Health.Test) > 0
		}); why < 0 {
			return fmt.Errorf("version %s: the part %q with the page has no health check", v.Version, e.Web.Service)
		}
	}
	return nil
}

func (e *Entry) find(version string) int {
	return slices.IndexFunc(e.Versions, func(v Version) bool { return v.Version == version })
}

// Version is nil if the list does not have it.
func (e *Entry) Version(version string) *Version {
	if i := e.find(version); i >= 0 {
		return &e.Versions[i]
	}
	return nil
}

// Way lists the versions on the way, the last one being the goal (APP-03-E2).
func (e *Entry) Way(from, to string) (out []string, err error) {
	for at := to; ; {
		v := e.Version(at)
		if v == nil || Compare(at, from) <= 0 {
			return nil, fmt.Errorf("there is no way from %s to %s", from, to)
		}
		out = append([]string{at}, out...)
		if v.After == "" || Compare(from, v.After) >= 0 {
			return out, nil
		}
		at = v.After // Check says that it is smaller and exists
	}
}

// Given are the variables that NOVA fills in besides the secrets.
var Given = map[string]string{"NOVA_URL": "http://localhost", "NOVA_HOST": "localhost"}

// Input makes the values for reading a file without the real ones.
func (e *Entry) Input(text string) compose.Input {
	in := compose.Input{Name: "check", Files: []compose.File{{Name: "compose.yaml", Text: text}}, Values: map[string]string{}, Secrets: map[string]bool{}, Private: true}
	for k, v := range Given {
		in.Values[k] = v
	}
	for _, s := range e.Secrets {
		in.Values[s.Name], in.Secrets[s.Name] = strings.Repeat("x", s.Length), true
	}
	return in
}

// Problem is something in a file that an application of the store may not
// have. Right is the one of Rights that it would need, if it is about one.
type Problem struct {
	Service string `json:"service,omitempty"`
	Line    int    `json:"line,omitempty"`
	Text    string `json:"text"`
	Right   string `json:"right,omitempty"`
}

func (p *Problem) Error() string {
	if p.Service != "" {
		return "“" + p.Service + "”: " + p.Text
	}
	if p.Line > 0 {
		return fmt.Sprintf("Line %d: %s", p.Line, p.Text)
	}
	return p.Text
}

// Look reads the file of an application and refuses everything that would
// reach beyond it. The guard of the broker looks once more at what is carried
// out; this check is narrower, because a file of the store comes from outside.
func (e *Entry) Look(text string) (*compose.Stack, error) {
	if len(text) > MaxFile {
		return nil, &Problem{Text: "The file is too large."}
	}
	r := compose.Read(e.Input(text))
	for _, i := range r.Issues {
		if !i.Hint {
			return nil, &Problem{Line: i.Line, Service: "", Text: i.Message}
		}
	}
	if l := r.Missing(); len(l) > 0 {
		return nil, &Problem{Text: "The value “" + l[0].Name + "” is not known to NOVA."}
	}
	if r.Stack == nil || len(r.Stack.Services) == 0 {
		return nil, &Problem{Text: "The file has no parts."}
	}
	if len(r.Profiles) > 0 || len(r.Beside) > 0 {
		return nil, &Problem{Text: "Optional parts and files beside this one are not possible here."}
	}
	if err := narrow(r.Stack); err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(r.Stack.Services, func(s compose.Service) bool { return s.Name == e.Web.Service }) {
		return nil, &Problem{Text: "The part “" + e.Web.Service + "” with the page of the application is missing."}
	}
	if e.Web.Port < 1 || e.Web.Port > 65535 {
		return nil, &Problem{Text: "The port of the page is missing."}
	}
	return r.Stack, nil
}

func narrow(s *compose.Stack) error {
	for _, v := range s.Volumes {
		if v.External || v.Driver != "" && v.Driver != "local" || len(v.Options) > 0 || v.Name != "" && v.Name != s.Name+"_"+v.Key {
			return &Problem{Right: "files", Text: "The volume “" + v.Key + "” is not one of its own."}
		}
	}
	for _, n := range s.Networks {
		if n.External || n.Name != "" && n.Name != s.Name+"_"+n.Key || n.Driver != "" && n.Driver != "bridge" || len(n.Options) > 0 {
			return &Problem{Right: "network", Text: "The network “" + n.Key + "” is not one of its own."}
		}
	}
	for _, x := range s.Services {
		p := func(right, text string) error { return &Problem{Service: x.Name, Right: right, Text: text} }
		switch {
		case x.Build != nil || !imageRule.MatchString(x.Image):
			return p("", "It needs an image with a version and its sha256 digest.")
		case x.Privileged, x.PidMode != "", x.IpcMode != "", x.UTSMode != "", x.UsernsMode != "", x.Cgroup != "", x.Runtime != "", len(x.Security) > 0, len(x.Sysctls) > 0, len(x.Groups) > 0:
			return p("server", "It wants rights over the server.")
		case len(x.CapAdd) > 0:
			return p("server", "It wants additional rights of the system: "+strings.Join(x.CapAdd, ", ")+".")
		case len(x.Devices) > 0 || x.GPUs != nil:
			return p("devices", "It wants devices of the server.")
		case x.NetworkMode != "" && x.NetworkMode != "none":
			return p("network", "It wants the network of the server or of another container.")
		case len(x.Ports) > 0:
			return p("network", "It may not publish ports by itself. NOVA gives its page an address.")
		case x.Container != "":
			return p("", "It may not choose the name of its container, because it can be installed twice.")
		case len(x.ExtraHosts) > 0 || len(x.DNS) > 0:
			return p("network", "It may not change how names are found.")
		case x.Memory <= 0:
			return p("", "It needs a limit for its memory.")
		case waits(x.Health) > MaxWait:
			return p("", "Its health check takes longer than three minutes.")
		case x.Restart == "" || x.Restart == "no":
			return p("", "It would not start again with the server.")
		}
		for _, m := range x.Mounts {
			if m.Kind == "volume" && m.Source == "" {
				return p("", "The data below "+m.Target+" need a volume with a name, or they would be lost with an update.")
			}
			if m.Kind != "volume" && m.Kind != "tmpfs" || m.Kind == "volume" && !slices.ContainsFunc(s.Volumes, func(v compose.Volume) bool { return v.Key == m.Source || v.Name == m.Source }) {
				if strings.Contains(m.Source, "docker.sock") || strings.Contains(m.Source, "podman.sock") {
					return p("engine", "It wants full access to the container engine.")
				}
				return p("files", "It wants a folder of the server.")
			}
		}
	}
	return nil
}

// waits is how long the engine looks before it calls a part unhealthy. Without
// a value it counts as the engine does: every 30 seconds, three times.
func waits(h *compose.Health) time.Duration {
	if h == nil || h.Off {
		return 0
	}
	or := func(v, d int64) int64 {
		if v > 0 {
			return v
		}
		return d
	}
	ms := h.PeriodMs + or(int64(h.Retries), 3)*(or(h.IntervalMs, 30000)+min(or(h.TimeoutMs, 30000), 5000))
	return time.Duration(ms) * time.Millisecond
}

// Memory is the sum of the limits, in bytes.
func Memory(s *compose.Stack) (n int64) {
	for _, x := range s.Services {
		n += x.Memory
	}
	return n
}

// Compare orders versions part by part, numbers as numbers. v1.2 is 1.2.
func Compare(a, b string) int {
	split := func(s string) []string {
		return strings.FieldsFunc(strings.TrimPrefix(s, "v"), func(r rune) bool { return r == '.' || r == '-' || r == '+' })
	}
	x, y := split(a), split(b)
	for i := range min(len(x), len(y)) {
		m, e1 := strconv.Atoi(x[i])
		n, e2 := strconv.Atoi(y[i])
		c := strings.Compare(x[i], y[i])
		switch {
		case e1 == nil && e2 == nil:
			c = cmp.Compare(m, n)
		case e1 == nil:
			c = 1
		case e2 == nil:
			c = -1
		}
		if c != 0 {
			return c
		}
	}
	return len(x) - len(y)
}
