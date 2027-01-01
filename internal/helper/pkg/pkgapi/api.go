// Package pkgapi is what Core and the Privileged Helper say to each other
// about packages: wishes, plans, and the record of the present run, which the
// run itself writes because it goes on when every other part of NOVA is gone.
package pkgapi

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/paths"
)

// Names of the operations.
const (
	OpLook         = "pkg.look"
	OpRefresh      = "pkg.refresh"
	OpPreview      = "pkg.preview"
	OpApply        = "pkg.apply"
	OpSourceAdd    = "pkg.source.add"
	OpSourceRemove = "pkg.source.remove"
)

// Families of systems.
const (
	Apt = "apt"
	Dnf = "dnf"
)

// Own is the package of NOVA. Its updates belong to the Updater.
const Own = "nova-desktop"

// Most packages in one wish, and most sources.
const (
	MostNames   = 3000
	MostSources = 100
)

var (
	nameRule    = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9+._-]{0,120}[A-Za-z0-9+._])?(?::[a-z0-9]{1,20})?$`)
	versionRule = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.+:~^_-]{0,120}$`)
)

// ValidName and ValidVersion keep everything out that a package manager could
// read as an option, a path, a pattern or an instruction, such as the minus
// behind a name, with which apt removes it.
func ValidName(s string) bool    { return nameRule.MatchString(s) }
func ValidVersion(s string) bool { return versionRule.MatchString(s) }

// LookIn asks about packages without changing anything.
type LookIn struct {
	What  string   `json:"what"`
	Words []string `json:"words,omitempty"` // search: all of them have to fit
	Names []string `json:"names,omitempty"` // search: also these; changes: one
}

// What can be looked at.
const (
	LookState     = "state"
	LookInstalled = "installed"
	LookUpdates   = "updates"
	LookSearch    = "search"
	LookSources   = "sources"
	LookRunning   = "running"
	LookChanges   = "changes"
)

// State is the condition of the package manager.
type State struct {
	Family  string    `json:"family"`
	System  string    `json:"system"` // for people, such as Ubuntu 24.04 LTS
	ListsAt time.Time `json:"listsAt"`
	// Half are packages of an installation that was not finished.
	Half []string `json:"half"`
	// Cut: a run of NOVA itself ended before its time.
	Cut bool `json:"cut"`
	// Busy names the program that works with packages at this moment.
	Busy string `json:"busy,omitempty"`
	Auto Auto   `json:"auto"`
}

// Auto is what the system's own mechanism for automatic updates is set to.
type Auto struct {
	Mechanism string `json:"mechanism"` // unattended-upgrades, dnf-automatic or ""
	Package   string `json:"package"`   // the one that brings it
	Installed bool   `json:"installed"`
	On        bool   `json:"on"`
	Which     string `json:"which"` // security, all, custom
	Restart   bool   `json:"restart"`
	RestartAt string `json:"restartAt,omitempty"`
	// Skips are names or patterns that are left out.
	Skips  []string  `json:"skips"`
	LastAt time.Time `json:"lastAt"`
	NextAt time.Time `json:"nextAt"`
	// Last are the packages of the last run.
	Last []string `json:"last"`
	// Failed is the cause if the last run did not succeed: disk, sources,
	// interrupted or unknown.
	Failed string `json:"failed,omitempty"`
	Unit   string `json:"unit"`
}

// Installed is one package on this server.
type Installed struct {
	Name    string `json:"name"`
	Arch    string `json:"arch"`
	Version string `json:"version"`
	Summary string `json:"summary"`
	Size    int64  `json:"size"`
	// Chosen: it was installed on purpose and did not come along.
	Chosen bool   `json:"chosen"`
	Vital  bool   `json:"vital"`
	Source string `json:"source"` // ID of the source, "" if none offers it
	Held   bool   `json:"held"`
}

// Kinds of updates.
const (
	Security = "security"
	Repair   = "repair"
	Version  = "version"
)

// Update is one newer package.
type Update struct {
	Name     string `json:"name"`
	Arch     string `json:"arch"`
	From     string `json:"from"`
	To       string `json:"to"`
	Kind     string `json:"kind"`
	Severity string `json:"severity,omitempty"` // critical, important, moderate, low; only where the system tells
	Size     int64  `json:"size"`
	Summary  string `json:"summary"`
	Source   string `json:"source"`
	Kernel   bool   `json:"kernel"`
	// Waits says why it is not offered now: steps, held or needs-more.
	Waits string `json:"waits,omitempty"`
	// Users are the services that use it at this moment.
	Users []User `json:"users"`
}

// User is something that runs and uses files of packages.
type User struct {
	Kind string `json:"kind"` // service, personal, container, session, nova, system
	Name string `json:"name"`
	UID  uint32 `json:"uid,omitempty"`
}

// Stale is something that still runs with files that were replaced.
type Stale struct {
	User
	Programs []string `json:"programs"`
	Files    []string `json:"files"` // a few examples
	Count    int      `json:"count"`
	// Account is the person whose session this is.
	Account string `json:"account,omitempty"`
}

// Running is the answer to what needs a restart.
type Running struct {
	Stale []Stale `json:"stale"`
	// Users of the packages that were asked for, by package.
	Users map[string][]User `json:"users"`
	// Kernel that runs and the newest one that is installed for it.
	Kernel    string `json:"kernel"`
	Installed string `json:"installed"`
	// Patched: the running kernel is repaired while it runs.
	Patched string `json:"patched,omitempty"`
	// Marked: the system itself says that a restart is due, for these packages.
	Marked   bool     `json:"marked"`
	For      []string `json:"for"`
	MarkedAt string   `json:"markedAt,omitempty"`
}

// Restart tells whether the whole server has to start again for the kernel.
func (r *Running) Restart() bool {
	return r.Installed != "" && r.Installed != r.Kernel && r.Patched == ""
}

// Found is one hit of a search.
type Found struct {
	Name      string `json:"name"`
	Summary   string `json:"summary"`
	Version   string `json:"version"`
	Installed string `json:"installed,omitempty"`
	Size      int64  `json:"size"`
	Source    string `json:"source"`
	Foreign   bool   `json:"foreign"` // not from the system's own sources
	// By tells why it was found: name, words, command.
	By string `json:"by"`
}

// Change is one entry of a package's history.
type Change struct {
	Version string   `json:"version"`
	Text    []string `json:"text"`
	Holes   []string `json:"holes"` // CVE numbers
}

// Look is the answer; only the field that was asked for is filled.
type Look struct {
	State     *State      `json:"state,omitempty"`
	Installed []Installed `json:"installed,omitempty"`
	Updates   []Update    `json:"updates,omitempty"`
	Found     []Found     `json:"found,omitempty"`
	Sources   []Source    `json:"sources,omitempty"`
	Running   *Running    `json:"running,omitempty"`
	Changes   []Change    `json:"changes,omitempty"`
}

// Refreshed is the result of asking all sources.
type Refreshed struct {
	At      time.Time `json:"at"`
	Sources int       `json:"sources"`
	Silent  []Silent  `json:"silent"`
}

// Silent is a source that did not give a usable list.
type Silent struct {
	Address string `json:"address"`
	Why     string `json:"why"` // no-answer, key-expired, key-missing, other-system, refused
	Detail  string `json:"detail"`
}

// What a run does.
const (
	Install = "install"
	Updates = "update"
	Remove  = "remove"
	Back    = "back"   // to an earlier version
	Finish  = "finish" // what was interrupted
)

// Exact is a package with its version.
type Exact struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
}

// PreviewIn asks what would happen.
type PreviewIn struct {
	Do       string  `json:"do"`
	Packages []Exact `json:"packages"`
	// Recommended also installs what the makers recommend.
	Recommended bool `json:"recommended,omitempty"`
	// Purge also removes the settings, Unused what nothing needs any more.
	Purge  bool `json:"purge,omitempty"`
	Unused bool `json:"unused,omitempty"`
}

// Part is one package of a plan.
type Part struct {
	Name    string `json:"name"`
	Arch    string `json:"arch"`
	From    string `json:"from,omitempty"`
	To      string `json:"to,omitempty"`
	Asked   bool   `json:"asked"` // the others come or go along with it
	Unused  bool   `json:"unused,omitempty"`
	Size    int64  `json:"size"` // to fetch
	Disk    int64  `json:"disk"` // installed
	Summary string `json:"summary,omitempty"`
	Source  string `json:"source,omitempty"`
	Kernel  bool   `json:"kernel,omitempty"`
	// Returns: the sources still have the version from before.
	Returns bool `json:"returns,omitempty"`
}

// Plan is what the package manager says it would do. Nothing else is done.
type Plan struct {
	ID       string    `json:"id"`
	Do       string    `json:"do"`
	Made     time.Time `json:"made"`
	Install  []Part    `json:"install"`
	Update   []Part    `json:"update"`
	Remove   []Part    `json:"remove"`
	Download int64     `json:"download"`
	Disk     int64     `json:"disk"` // more (or less) on the disk afterwards
	Free     int64     `json:"free"` // on the system disk now
	// Services that packages are known to bring, with their ports.
	Services []Brings `json:"services"`
	Users    []User   `json:"users"` // what uses the packages now
	// Idle came along with what is removed and is needed by nothing else.
	Idle []Part `json:"idle"`
	// Parents need a package that is to be removed.
	Parents []Parent `json:"parents"`
	// Left are folders with data that are never removed.
	Left []Folder `json:"left"`
	// Settings that NOVA still keeps from a removal.
	Kept string `json:"kept,omitempty"`

	Recommended bool `json:"recommended,omitempty"`
	Purge       bool `json:"purge,omitempty"`
}

type Brings struct {
	Package string `json:"package"`
	Service string `json:"service"`
	Ports   []int  `json:"ports"`
}

type Parent struct {
	Name string `json:"name"`
	Of   string `json:"of"`
}

type Folder struct {
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	Changed time.Time `json:"changed"`
}

// Need is the room that the plan takes at its peak.
func (p *Plan) Need() int64 { return p.Download + max(p.Disk, 0) + 50<<20 }

// Name is what a person types to confirm the plan: what would be removed
// stands before everything else.
func (p *Plan) Name() string {
	l := p.Remove
	if p.Do != Remove && len(l) > 0 {
		return joined(l)
	}
	if p.Do == Remove {
		return joined(asked(l))
	}
	l = append(append([]Part{}, p.Install...), p.Update...)
	return joined(asked(l))
}

func asked(l []Part) []Part {
	out := []Part{}
	for _, x := range l {
		if x.Asked {
			out = append(out, x)
		}
	}
	if len(out) == 0 {
		return l
	}
	return out
}

func joined(l []Part) string {
	switch {
	case len(l) == 0:
		return ""
	case len(l) <= 3:
		n := []string{}
		for _, x := range l {
			n = append(n, x.Name)
		}
		return strings.Join(n, ", ")
	}
	return itoa(len(l)) + " packages"
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// ApplyIn carries out a plan that was shown.
type ApplyIn struct {
	Plan string `json:"plan"` // "" only to finish what was interrupted
	Do   string `json:"do"`   // the same as in the plan, or finish
	// Hold keeps new services from starting by themselves.
	Hold bool `json:"hold"`
	// New takes the new settings files instead of keeping changed ones.
	New bool `json:"new"`
	// Removes says that the removals in an installation were confirmed.
	Removes bool `json:"removes"`
}

// Phases of a run.
const (
	Waiting  = "waiting"
	Fetching = "fetching"
	Changing = "changing"
	Checking = "checking"
	Over     = "over"
)

// Results of a run.
const (
	Worked  = "worked"
	Partly  = "partly" // the packages are there, but something does not run
	Failed  = "failed"
	CutOff  = "interrupted"
	Nothing = "nothing" // failed before anything was changed
)

// Run is one change of packages. The file with it is written only by the
// run itself.
type Run struct {
	ID      string    `json:"id"`
	Do      string    `json:"do"`
	Plan    Plan      `json:"plan"`
	Wish    ApplyIn   `json:"wish"`
	Person  string    `json:"person"`
	Phase   string    `json:"phase"`
	Percent int       `json:"percent"`
	Now     string    `json:"now,omitempty"` // the package, or the program that is waited for
	Started time.Time `json:"started"`
	Changed time.Time `json:"changed"`
	Ended   time.Time `json:"ended"`
	Result  string    `json:"result,omitempty"`
	// Code and Detail say why it failed.
	Code   string `json:"code,omitempty"`
	Detail string `json:"detail,omitempty"`
	// Parts is what really changed.
	Parts []Part `json:"parts"`
	// Before is what ran when the run began.
	Before Before `json:"before"`
	// Broken ran before and does not now; Quiet are ports that no longer answer.
	Broken []string `json:"broken"`
	Quiet  []int    `json:"quiet"`
	// Brought are new services, Opened the ports that are open now.
	Brought []NewService `json:"brought"`
	Opened  []int        `json:"opened"`
	// Settings are files that differ from the ones in the new packages.
	Settings []Setting `json:"settings"`
	// SSH: whether a new connection is accepted; "" if it was not concerned.
	SSH string   `json:"ssh,omitempty"`
	Log []string `json:"log"` // the last lines
}

type Before struct {
	Services []string `json:"services"`
	Ports    []int    `json:"ports"`
}

type NewService struct {
	Name string `json:"name"`
	Runs bool   `json:"runs"`
	Held bool   `json:"held"` // kept from starting
}

// Setting is a settings file with two versions.
type Setting struct {
	Package string `json:"package"`
	File    string `json:"file"`  // in use
	Other   string `json:"other"` // beside it
	// Kept: the one in use is the person's own; otherwise it is the new one.
	Kept bool `json:"kept"`
}

// Dir holds the record of the run. Everybody may read it, so nothing secret
// belongs there; what is, lies in its folder "kept".
func Dir(d paths.Dirs) string { return filepath.Join(d.State, "packages") }

func runFile(d paths.Dirs) string  { return filepath.Join(Dir(d), "run.json") }
func LockFile(d paths.Dirs) string { return filepath.Join(Dir(d), "lock") }

// Load reads the present or last run; nil if there was none.
func Load(d paths.Dirs) (*Run, error) {
	b, err := os.ReadFile(runFile(d))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil //nolint:nilnil // no run is not an error
	}
	if err != nil {
		return nil, err
	}
	r := &Run{}
	return r, json.Unmarshal(b, r)
}

// Live tells whether a run works at this moment. The kernel releases its lock
// when it ends, however it ends.
func Live(d paths.Dirs) bool {
	f, err := os.Open(LockFile(d))
	if err != nil {
		return false
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB) //nolint:gosec // a file number fits
	return errors.Is(err, syscall.EWOULDBLOCK)
}

// Dead tells whether a run ended without saying so. A new one gets a moment to
// begin.
func (r *Run) Dead(d paths.Dirs) bool {
	return r != nil && r.Result == "" && time.Since(r.Changed) > 20*time.Second && !Live(d)
}

// Save writes the record so that nobody reads half of it.
func Save(d paths.Dirs, r *Run) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return Write(runFile(d), b, 0o644)
}

// Write replaces a file in one step.
func Write(path string, b []byte, mode fs.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	if err := errors.Join(err, f.Chmod(mode), f.Sync(), f.Close()); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Source is one origin of packages.
type Source struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Address without an account and password that may be in it.
	Address string   `json:"address"`
	Suites  []string `json:"suites"`
	Parts   []string `json:"parts"`
	File    string   `json:"file"`
	On      bool     `json:"on"`
	// Own: of the distribution. Nova: NOVA's own, or added with NOVA.
	Own   bool  `json:"own"`
	Nova  bool  `json:"nova"`
	Added bool  `json:"added"`
	Keys  []Key `json:"keys"`
	// Limited: it may not replace packages of other sources.
	Limited bool     `json:"limited"`
	Only    []string `json:"only"` // packages for which it comes first
	// Used are packages on this server that come from it.
	Used  int      `json:"used"`
	Names []string `json:"names"` // a few of them
	Lists string   `json:"lists,omitempty"`
	// Warnings: no-key, key-for-everything, not-encrypted, not-used, trusted,
	// key-expired, key-revoked, other-system, old.
	Warnings []string `json:"warnings"`
}

// Key is a public key that vouches for packages.
type Key struct {
	Print   string `json:"print"` // fingerprint
	Owner   string `json:"owner"`
	Created string `json:"created,omitempty"`
	Ends    string `json:"ends,omitempty"`
	Expired bool   `json:"expired"`
	Revoked bool   `json:"revoked"`
}

// SourceIn adds a source, or puts one back.
type SourceIn struct {
	// Back is the ID of one that was removed; then nothing else is given.
	Back string `json:"back,omitempty"`

	Name    string   `json:"name,omitempty"`
	Address string   `json:"address,omitempty"`
	Suites  []string `json:"suites,omitempty"` // apt only
	Parts   []string `json:"parts,omitempty"`  // apt only
	Key     string   `json:"key,omitempty"`    // the public key, as text
	Print   string   `json:"print,omitempty"`  // the fingerprint that the person compared
	// Everything: it may also replace packages of the system.
	Everything bool     `json:"everything,omitempty"`
	Only       []string `json:"only,omitempty"`
	// Instead are sources that this one replaces, for an own mirror. It then
	// has to carry the same key as they do.
	Instead []string `json:"instead,omitempty"`
}

// SourceOut tells what came of it.
type SourceOut struct {
	Source Source `json:"source"`
}

type SourceRef struct {
	ID string `json:"id"`
}
