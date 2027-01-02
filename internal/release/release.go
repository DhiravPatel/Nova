// Package release holds what Core, the Session Worker, the Builder and the
// Engine Broker say to each other about releases. It has no logic beyond the
// form of the values, so that every part can check them again.
//
// Who does what, and why: docs/decisions/releases.md.
package release

import (
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Styles of an application.
const (
	Folder    = "folder"
	Static    = "static"
	Container = "container"
)

// Methods of building.
const (
	Automatic = "automatic"
	File      = "file"     // the project's own build file
	Commands  = "commands" // the steps as the person wrote them
	Image     = "image"    // a finished image, nothing is built
	Plain     = "plain"    // files as they are, nothing is built
)

var (
	// IDRule is the form of the identity of an application, a release or a project.
	IDRule = regexp.MustCompile(`^[a-z0-9]{8,40}$`)
	// EnvRule is the form of the name of an environment.
	EnvRule = regexp.MustCompile(`^[a-z][a-z0-9-]{0,19}$`)
	// StepRule is the form of the identity of a step.
	StepRule   = regexp.MustCompile(`^[a-z][a-z0-9-]{0,29}$`)
	commitRule = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	// ImageRule is a name with a fingerprint or the identity of a local image.
	ImageRule = regexp.MustCompile(`^(?:[a-z0-9.\-_/:]+@)?sha256:[0-9a-f]{64}$`)
	varRule   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)
)

func Commit(s string) bool   { return commitRule.MatchString(s) }
func Variable(s string) bool { return varRule.MatchString(s) }

// Runtime is one version of a language.
type Runtime struct {
	Lang    string `json:"lang"` // node, python
	Version string `json:"version"`
}

// Step is one step of a build, or one that runs once in a finished release.
type Step struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Command is one line for /bin/sh -c.
	Command string `json:"command"`
}

// Kept is a folder that outlives the releases of an environment.
type Kept struct {
	Path string `json:"path"` // below the application's folder; in a container absolute
}

// Plan says how an application is built and started. It is what the person
// has seen and accepted; no later version of the detection changes it.
type Plan struct {
	Style    string    `json:"style"`
	Method   string    `json:"method"`
	Dir      string    `json:"dir,omitempty"` // of the application in the repository
	Runtimes []Runtime `json:"runtimes"`
	Steps    []Step    `json:"steps"`           // of the build
	Start    string    `json:"start,omitempty"` // one line; folder: needed, container: replaces the image's own
	// Output is the folder with the result of a static site.
	Output string `json:"output,omitempty"`
	Single bool   `json:"single,omitempty"` // unknown paths lead to the start page
	File   string `json:"file,omitempty"`   // of an image, such as Dockerfile
	Image  string `json:"image,omitempty"`  // method image: the name that people write
	Port   int    `json:"port,omitempty"`   // inside a container
	Kept   []Kept `json:"kept"`
	// Assets are folders below the result whose files carry a fingerprint in
	// their names. Those of the former release stay available for a day.
	Assets   []string `json:"assets"`
	MemoryMB int      `json:"memoryMB,omitempty"` // for running, 0: no own limit
	Store    bool     `json:"store"`              // keep the store of packages between builds
}

func line(s string, limit int) bool {
	return len(s) <= limit && !strings.ContainsAny(s, "\x00\r\n")
}

func below(p string) bool {
	return p == "" || len(p) <= 1000 && safefs.Name(p).CheckRelative() == nil
}

// Check refuses what no part could carry out.
func (p Plan) Check() error {
	methods := map[string][]string{Folder: {Automatic, Commands}, Static: {Automatic, Commands, Plain}, Container: {Automatic, File, Image}}[p.Style]
	switch {
	case methods == nil:
		return fault.Invalid("style", "Choose container, folder or static files.")
	case !slices.Contains(methods, p.Method):
		return fault.Invalid("method", "This way of building does not fit the style.")
	case !below(p.Dir):
		return fault.Invalid("dir", "The folder lies inside of the project.")
	case !below(p.Output) || p.Output != "" && p.Style != Static:
		return fault.Invalid("output", "The folder with the results lies inside of the application.")
	case !below(p.File) || p.File != "" && p.Style != Container:
		return fault.Invalid("file", "The build file lies inside of the project.")
	case len(p.Steps) > 20 || len(p.Runtimes) > 4 || len(p.Kept) > 20 || len(p.Assets) > 10:
		return fault.Invalid("steps", "These are too many entries.")
	case p.Style == Folder && strings.TrimSpace(p.Start) == "":
		return fault.Invalid("start", "Write the command that starts the program.")
	case !line(p.Start, 4000):
		return fault.Invalid("start", "Write one line with the command.")
	case p.Style == Container && (p.Port < 1 || p.Port > 65535):
		return fault.Invalid("port", "Enter the port on which the program listens in the container.")
	case p.MemoryMB != 0 && (p.MemoryMB < 32 || p.MemoryMB > 1<<20):
		return fault.Invalid("memoryMB", "Give at least 32 MB.")
	case p.Method == Image && (p.Image == "" || !line(p.Image, 400) || strings.ContainsAny(p.Image, " \t")):
		return fault.Invalid("image", "Enter the name of the image.")
	}
	seen := map[string]bool{}
	for _, s := range p.Steps {
		if err := s.Check(); err != nil {
			return err
		}
		if seen[s.ID] {
			return fault.Invalid("steps", "Two steps have the same name.")
		}
		seen[s.ID] = true
	}
	for _, r := range p.Runtimes {
		if !regexp.MustCompile(`^[a-z]{2,20}$`).MatchString(r.Lang) || !regexp.MustCompile(`^[0-9][0-9A-Za-z.+-]{0,40}$`).MatchString(r.Version) {
			return fault.Invalid("runtimes", "This version of a language does not exist.")
		}
	}
	for i, k := range p.Kept {
		ok := k.Path != "" && below(k.Path)
		if p.Style == Container {
			ok = len(k.Path) > 1 && k.Path[0] == '/' && below(k.Path[1:])
		}
		if !ok || p.Style == Static {
			return fault.Invalid("kept", "Enter a folder of the application that has to stay.")
		}
		for _, o := range p.Kept[:i] {
			if k.Path == o.Path || strings.HasPrefix(k.Path, o.Path+"/") || strings.HasPrefix(o.Path, k.Path+"/") {
				return fault.Invalid("kept", "One of these folders lies inside of another one.")
			}
		}
	}
	for _, a := range p.Assets {
		if a == "" || !below(a) {
			return fault.Invalid("assets", "This folder lies outside of the result.")
		}
	}
	return nil
}

func (s Step) Check() error {
	if !StepRule.MatchString(s.ID) {
		return fault.Invalid("steps", "A step needs a name of small letters.")
	}
	if strings.TrimSpace(s.Command) == "" || !line(s.Command, 4000) || !line(s.Title, 200) {
		return fault.Invalid("steps", "Write one line with the command of each step.")
	}
	return nil
}

// Line is one line of a log. Secrets are hidden before it is sent.
type Line struct {
	Step string    `json:"step"`
	At   time.Time `json:"at"`
	Bad  bool      `json:"bad,omitempty"` // from the error output
	Text string    `json:"text"`
}

// StepEnd tells how a step ended.
type StepEnd struct {
	Step   string `json:"step"`
	Code   int    `json:"code"`
	Reason string `json:"reason,omitempty"` // "", exit, memory, time, disk, stopped, start
	Ms     int64  `json:"ms"`
}

// News is a message of a part while it builds or runs something once. Exactly
// one field is set.
type News struct {
	Begin string    `json:"begin,omitempty"` // a step begins
	Lines []Line    `json:"lines,omitempty"`
	End   *StepEnd  `json:"end,omitempty"`
	Built *Built    `json:"built,omitempty"` // the last message; archives follow
	Tools []Runtime `json:"tools,omitempty"` // what was really used, also npm, pip, engine
}

// ---- Builder ---------------------------------------------------------------

// OpBuild is the only operation of the Builder. Core sends BuildIn, then three
// archives (tar) one after the other: files of the commit, runtimes, store.
// Each archive is announced by Piece and followed by raw bytes of exactly that
// length in frames; a length of -1 ends with an empty Piece{}. The Builder
// answers with News, and after Built with the archives "result" and "store" in
// the same form.
const OpBuild = "builder.build"

// Piece announces an archive in a stream. The zero value ends one.
type Piece struct {
	Name string `json:"name,omitempty"` // source, runtime:<lang>, store, result
	Size int64  `json:"size,omitempty"` // -1: not known before
}

type BuildIn struct {
	Release  string            `json:"release"`
	Plan     Plan              `json:"plan"`
	Env      map[string]string `json:"env,omitempty"`
	Hand     *unit.Hand        `json:"hand,omitempty"` // only what was named for the build
	MemoryMB int               `json:"memoryMB"`
	Limit    time.Duration     `json:"limit"`
	DiskMB   int               `json:"diskMB"`
	KeepMB   int               `json:"keepMB"`   // largest store that is returned, 0: none
	Packages bool              `json:"packages"` // network only for sources of packages
}

type Built struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
	// PeakMB is the largest memory that was used.
	PeakMB int `json:"peakMB"`
	// Image is the identity of a built or fetched image.
	Image string `json:"image,omitempty"`
}

// ---- Session Worker -----------------------------------------------------------

// Operations of the Session Worker. dir is always the project's folder.
const (
	OpLook    = "dep.look"    // LookIn -> Look: what can be released from here, and how
	OpRefs    = "dep.refs"    // RefsIn -> Refs: branches and tags at the host, or here
	OpFetch   = "dep.fetch"   // FetchIn -> Commits: get commits of the host
	OpCommits = "dep.commits" // CommitsIn -> Commits: between two commits
	OpSource  = "dep.source"  // SourceIn, stream: archive of exactly one commit
	OpRuntime = "dep.runtime" // Runtime, stream: archive of an installed version
	OpStore   = "dep.store"   // StoreIn, stream: takes an archive, last message Stored
	OpCache   = "dep.cache"   // CacheIn, stream: gives, takes or empties the kept store
	OpStart   = "dep.start"   // StartIn -> State
	OpStop    = "dep.stop"    // UnitIn -> State; waits until requests are finished
	OpStates  = "dep.states"  // AppIn -> []State
	OpWatch   = "dep.watch"   // stream of []State of this account
	OpLog     = "dep.log"     // LogIn, stream of unit log messages, as prj.log
	OpOnce    = "dep.once"    // OnceIn, stream of News: database steps, own tests
	OpCheck   = "dep.check"   // CheckIn -> []Checked, once each
	OpSteps   = "dep.steps"   // StepsIn -> Changes: database steps of a stored release
	OpRemove  = "dep.remove"  // UnitIn: the files of a release, never one that runs
	OpUsage   = "dep.usage"   // AppIn -> Usage
	OpKept    = "dep.kept"    // KeptIn: removes the kept folders of an environment
	OpHost    = "dep.host"    // HostIn -> HostOut: checks, reports and messages of a code host
)

type LookIn struct {
	Dir safefs.Name `json:"dir"`
	Sub string      `json:"sub,omitempty"`
}

// Choice is one way to release what was found, the most fitting first.
type Choice struct {
	Plan Plan   `json:"plan"`
	Name string `json:"name"`
	// Why explains in keys for the interface: build-file, next, vite,
	// django, plain-files, ...
	Why    string `json:"why"`
	Weight int    `json:"weight"` // 0 to 100; close weights are uncertain (DEP-02-E1)
	Health string `json:"health"` // path that probably answers
	Port   int    `json:"port,omitempty"`
	// Steps of the database that the framework brings.
	Database *Step `json:"database,omitempty"`
	Test     *Step `json:"test,omitempty"`
	// Broken: the build file exists but cannot be read.
	Broken string `json:"broken,omitempty"`
}

type Look struct {
	Repository bool      `json:"repository"`
	Remote     string    `json:"remote,omitempty"` // address without access data
	Branch     string    `json:"branch,omitempty"`
	Commit     string    `json:"commit,omitempty"`
	Unsent     bool      `json:"unsent,omitempty"` // files are changed and not in a commit
	Apps       []LookApp `json:"apps"`
	Deployed   []string  `json:"deployed"` // signs of another way: pm2, a service file, compose, ...
}

type LookApp struct {
	Dir     string   `json:"dir"`
	Choices []Choice `json:"choices"`
}

type RefsIn struct {
	Dir  safefs.Name `json:"dir"`
	Host bool        `json:"host"` // ask the host (ls-remote), otherwise what is here
	// Access is only used together with Host.
	Access *Access `json:"access,omitempty"`
}

type Ref struct {
	Name   string `json:"name"`
	Tag    bool   `json:"tag,omitempty"`
	Commit string `json:"commit"`
}

type Refs struct {
	Refs []Ref `json:"refs"`
}

type FetchIn struct {
	Dir    safefs.Name `json:"dir"`
	Ref    string      `json:"ref"` // branch, tag or commit
	Tag    bool        `json:"tag,omitempty"`
	Offer  bool        `json:"offer"` // false: only what is here already
	Access *Access     `json:"access,omitempty"`
}

// Access is for one call to a host and never stored by the worker.
type Access struct {
	User   string `json:"user,omitempty"`
	Secret string `json:"secret,omitempty"`
	// For is the host for which it was entered. It is never sent to another
	// one, whatever the settings of the repository say by now.
	For string `json:"for,omitempty"`
	// Key is the private half of a deploy key that NOVA has made for the
	// project (GIT-02). It is used from memory and only for the host in For.
	Key string `json:"key,omitempty"`
}

type CommitsIn struct {
	Dir   safefs.Name `json:"dir"`
	From  string      `json:"from,omitempty"` // "" for the newest Limit
	To    string      `json:"to"`
	Paths []string    `json:"paths,omitempty"` // only changes below these
	Limit int         `json:"limit,omitempty"`
}

type CommitInfo struct {
	ID      string    `json:"id"`
	Subject string    `json:"subject"`
	Author  string    `json:"author"`
	Email   string    `json:"email,omitempty"`
	At      time.Time `json:"at"`
	Skip    bool      `json:"skip,omitempty"` // the message asks for no release
}

type Commits struct {
	Commit  string       `json:"commit"` // the resolved "to"
	Commits []CommitInfo `json:"commits"`
	Total   int          `json:"total"`
	Files   []string     `json:"files"`          // changed, at most 500
	Back    bool         `json:"back,omitempty"` // "to" is older than "from"
	Jump    bool         `json:"jump,omitempty"` // the branch was rewritten
	Gone    bool         `json:"gone,omitempty"` // "from" no longer exists
}

type SourceIn struct {
	Dir    safefs.Name `json:"dir"`
	Commit string      `json:"commit"`
}

type StoreIn struct {
	App     string `json:"app"`
	Release string `json:"release"`
	Plan    Plan   `json:"plan"`
	// Former is the release whose fingerprinted files stay available.
	Former string `json:"former,omitempty"`
}

type Stored struct {
	Folder safefs.Name `json:"folder"` // for the entrance: only static releases
	Files  int         `json:"files"`
	Bytes  int64       `json:"bytes"`
	Digest string      `json:"digest"` // of all names, modes and contents
	// Packages are names and versions from the lock file, for comparisons.
	Packages map[string]string `json:"packages"`
	Left     []string          `json:"left"` // secret files that were left out
	Single   bool              `json:"single,omitempty"`
}

type CacheIn struct {
	App   string `json:"app"`
	Do    string `json:"do"` // give, take, clear
	MaxMB int    `json:"maxMB,omitempty"`
}

type AppIn struct {
	App string `json:"app"` // "" for all of the account
}

type UnitIn struct {
	App     string        `json:"app"`
	Release string        `json:"release"`
	Env     string        `json:"env"`
	Finish  time.Duration `json:"finish,omitempty"` // time for open requests
}

type StartIn struct {
	UnitIn
	Plan   Plan              `json:"plan"`
	Digest string            `json:"digest"` // checked before the first start of a stored release
	Port   int               `json:"port"`
	Values map[string]string `json:"values,omitempty"`
	Hand   *unit.Hand        `json:"hand,omitempty"`
}

// State is a running or stopped release. A container and a program of a folder
// look the same from here on.
type State struct {
	App      string     `json:"app"`
	Env      string     `json:"env"`
	Release  string     `json:"release"`
	Phase    string     `json:"phase"` // as in unit
	Reason   string     `json:"reason,omitempty"`
	Code     int        `json:"code"`
	Restarts int        `json:"restarts"`
	Port     int        `json:"port,omitempty"`   // the promised one
	Listen   []int      `json:"listen,omitempty"` // where it really listens
	Since    time.Time  `json:"since"`
	EndedAt  *time.Time `json:"endedAt,omitempty"`
	MemoryMB int        `json:"memoryMB,omitempty"`
	Ref      string     `json:"ref,omitempty"` // of the container
	Unit     string     `json:"unit,omitempty"`
}

func (s State) Running() bool { return s.Phase != "" && s.Phase != unit.Ended }

type LogIn struct {
	UnitIn
	After int64 `json:"after"`
	Limit int   `json:"limit,omitempty"`
}

type OnceIn struct {
	UnitIn
	Plan   Plan              `json:"plan"`
	Step   Step              `json:"step"`
	Values map[string]string `json:"values,omitempty"`
	Hand   *unit.Hand        `json:"hand,omitempty"`
	Limit  time.Duration     `json:"limit"`
}

// Check is one proof of health.
type Check struct {
	Kind   string `json:"kind"`             // address, port, command
	Path   string `json:"path,omitempty"`   // address
	Status int    `json:"status,omitempty"` // address: 0 means 200 to 299
	Word   string `json:"word,omitempty"`   // that the answer contains
	// Command is one line that runs in the release and ends without an error.
	Command string `json:"command,omitempty"`
	Seconds int    `json:"seconds"` // limit for one attempt, 1 to 60
}

var pathRule = regexp.MustCompile(`^/[A-Za-z0-9._~/%?=&+,:@-]{0,300}$`)

func (k Check) Check() error {
	if k.Seconds < 1 || k.Seconds > 60 {
		return fault.Invalid("seconds", "Choose 1 to 60 seconds.")
	}
	switch k.Kind {
	case "address":
		if !pathRule.MatchString(k.Path) || k.Status != 0 && (k.Status < 100 || k.Status > 599) || !line(k.Word, 200) {
			return fault.Invalid("checks", "Write a path such as /health.")
		}
	case "port":
	case "command":
		if strings.TrimSpace(k.Command) == "" || !line(k.Command, 4000) {
			return fault.Invalid("checks", "Write one line with the command.")
		}
	default:
		return fault.Invalid("checks", "Choose address, port or command.")
	}
	return nil
}

type CheckIn struct {
	UnitIn
	Plan   Plan              `json:"plan"`
	Port   int               `json:"port"`
	Host   string            `json:"host,omitempty"` // name that the application expects
	Checks []Check           `json:"checks"`
	Values map[string]string `json:"values,omitempty"`
	Hand   *unit.Hand        `json:"hand,omitempty"`
}

type Checked struct {
	OK bool `json:"ok"`
	// Why: "", refused (nothing listens), time, status, redirect, word, exit
	Why    string `json:"why,omitempty"`
	Status int    `json:"status,omitempty"`
	To     string `json:"to,omitempty"`   // redirect: path or other origin, without a query
	Text   string `json:"text,omitempty"` // start of the answer, secrets hidden
	Ms     int64  `json:"ms"`
	// Easy: the same answer comes for an address that cannot exist.
	Easy bool `json:"easy,omitempty"`
	// Database: the answer or the output speaks of a database that is missing.
	Database bool `json:"database,omitempty"`
}

type StepsIn struct {
	App     string `json:"app"`
	Release string `json:"release"`
	Former  string `json:"former,omitempty"` // steps that are there too are old
	Plan    Plan   `json:"plan"`
}

// Change is one database step of a project, such as a migration file.
type Change struct {
	Name string `json:"name"`
	File string `json:"file"`
	// Dangers: drop-column, drop-table, rename, type, not-null, lock-table, delete
	Dangers []string `json:"dangers"`
	What    string   `json:"what,omitempty"` // table or column
	Unread  bool     `json:"unread,omitempty"`
}

type Changes struct {
	Tool string   `json:"tool"` // prisma, django, alembic, knex, sql, "" if none
	New  []Change `json:"new"`
	Gone []Change `json:"gone"` // that only the former release has
}

type Usage struct {
	Releases map[string]int64 `json:"releases"` // what removing one frees
	Total    int64            `json:"total"`
	Store    int64            `json:"store"`
	Kept     map[string]int64 `json:"kept"` // for each environment
	Free     int64            `json:"free"`
}

type KeptIn struct {
	App string `json:"app"`
	Env string `json:"env"`
}

// HostIn asks a code host. The worker decides from the address of the
// repository which kind it is.
type HostIn struct {
	Dir    safefs.Name `json:"dir"`
	Access Access      `json:"access"`
	// Do: test, checks, report, message-add, message-remove
	Do     string `json:"do"`
	Commit string `json:"commit,omitempty"`
	// Report: pending, success, failure
	State  string `json:"state,omitempty"`
	Text   string `json:"text,omitempty"`
	Env    string `json:"env,omitempty"`
	Target string `json:"target,omitempty"` // link back, or the address for messages
	Secret string `json:"secret,omitempty"` // for signing messages
	ID     string `json:"id,omitempty"`     // of a message address
}

type HostOut struct {
	Kind   string `json:"kind"` // github, gitlab, gitea, "" unknown
	Name   string `json:"name,omitempty"`
	Checks string `json:"checks,omitempty"` // none, pending, success, failure
	ID     string `json:"id,omitempty"`
	Can    bool   `json:"can"` // the access is enough for this
}

// ---- Engine Broker ----------------------------------------------------------------

const (
	OpImageBuild  = "release.build"  // ImageIn, stream: takes the source archive, answers with News
	OpImageFetch  = "release.fetch"  // FetchImageIn, stream of News; Built.Image is the fingerprint
	OpImageStart  = "release.start"  // RunIn -> State
	OpImageStop   = "release.stop"   // UnitIn -> State; the container is removed
	OpImageStates = "release.states" // {} -> []State
	OpImageOnce   = "release.once"   // RunOnceIn, stream of News
	OpImageRemove = "release.remove" // ImageRemoveIn; never one that is used
	OpImageUsage  = "release.usage"  // AppIn -> Usage
	OpVolumes     = "release.kept"   // KeptIn: removes the volumes of an environment
)

type ImageIn struct {
	App      string            `json:"app"`
	Release  string            `json:"release"`
	Plan     Plan              `json:"plan"`
	Env      map[string]string `json:"env,omitempty"` // build arguments, never secrets
	Size     int64             `json:"size"`          // of the archive that follows
	MemoryMB int               `json:"memoryMB"`
	Limit    time.Duration     `json:"limit"`
	Fresh    bool              `json:"fresh"` // without the kept layers
}

type FetchImageIn struct {
	App     string `json:"app"`
	Release string `json:"release"`
	Image   string `json:"image"`
	// Rules limit where images come from; without them the guard is strict.
	Rules api.Rules `json:"rules"`
}

type RunIn struct {
	UnitIn
	Project string            `json:"project"`
	Image   string            `json:"image"` // fingerprint
	Plan    Plan              `json:"plan"`
	Port    int               `json:"port"` // on 127.0.0.1
	Values  map[string]string `json:"values,omitempty"`
	Hand    *unit.Hand        `json:"hand,omitempty"`
	Rules   api.Rules         `json:"rules"`
}

type RunOnceIn struct {
	RunIn
	Step  Step          `json:"step"`
	Limit time.Duration `json:"limit"`
}

type ImageRemoveIn struct {
	App     string `json:"app"`
	Release string `json:"release"`
	Image   string `json:"image"`
}
