package api

import (
	"github.com/nova-desktop/nova/internal/broker/guard"
)

// Operations that make, change and remove containers (CTR-05, 08 to 11, 25).
const (
	OpDescribe = "containers.describe" // an image, as far as a form needs it
	OpFetch    = "containers.fetch"    // stream of FetchStep
	OpMake     = "containers.make"
	OpPlan     = "containers.plan"
	OpReplace  = "containers.replace"
	OpSwap     = "containers.swap"
	OpLimits   = "containers.limits"
	OpHolds    = "containers.holds"
	OpRemove   = "containers.remove"
	OpSave     = "containers.save"  // stream: a tar archive of what exists only inside
	OpTry      = "containers.try"   // stream of TryStep
	OpShell    = "containers.shell" // stream
)

// KeptEnd is between the name of a container that was replaced and a number.
const KeptEnd = ".nova-kept-"

// LabelHelper marks a container that only brings tools for a shell. Its value
// is the container whose view it shares.
const LabelHelper = "app.nova.helper"

// Ways to reach a port.
const (
	ReachNone   = "none"   // only other containers in the same networks
	ReachServer = "server" // 127.0.0.1 of this server
	ReachAll    = "all"    // every address, past the firewall
)

type PlanVariable struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	// Secret values are never sent out. Keep says: as it is now.
	Secret bool `json:"secret,omitempty"`
	Keep   bool `json:"keep,omitempty"`
	// From names a secret of the project whose value Core puts in.
	From string `json:"from,omitempty"`
}

type PlanPort struct {
	Inside   int    `json:"inside"`
	Protocol string `json:"protocol"` // tcp, udp
	Reach    string `json:"reach"`
	// Port on the server; 0 lets the engine choose.
	Port int `json:"port,omitempty"`
	// Address is only for what another tool made: one single address.
	Address string `json:"address,omitempty"`
}

type PlanMount struct {
	Kind     string `json:"kind"`             // volume, folder, memory
	Source   string `json:"source,omitempty"` // name of the volume, or the folder
	Target   string `json:"target"`
	ReadOnly bool   `json:"readOnly,omitempty"`
	// Fill copies what is at this place in the old container into the volume,
	// only when a container is replaced (CTR-10-E2).
	Fill bool `json:"fill,omitempty"`
}

// Kinds of checks.
const (
	CheckNone    = "none"
	CheckImage   = "image" // whatever the image says
	CheckWeb     = "web"
	CheckPort    = "port"
	CheckCommand = "command"
)

type PlanCheck struct {
	Kind    string `json:"kind"`
	Port    int    `json:"port,omitempty"`
	Path    string `json:"path,omitempty"` // of a web address
	Command string `json:"command,omitempty"`
	// Words is a command without a shell, as images and other tools set it.
	// People cannot enter it, only keep it.
	Words      []string `json:"words,omitempty"`
	EverySec   int      `json:"everySec,omitempty"`
	TimeoutSec int      `json:"timeoutSec,omitempty"`
	Failures   int      `json:"failures,omitempty"`
	// GraceSec is the time to start, in which failures do not count.
	GraceSec int `json:"graceSec,omitempty"`
}

// Restart rules.
const (
	RestartNever   = "never"
	RestartFailure = "failure"
	RestartStopped = "unless-stopped"
	RestartAlways  = "always"
)

// Plan is everything that people can choose about a container. Nothing else of
// the engine can be set through NOVA.
type Plan struct {
	Name      string         `json:"name"`
	Image     string         `json:"image"`
	Variables []PlanVariable `json:"variables"`
	Ports     []PlanPort     `json:"ports"`
	Mounts    []PlanMount    `json:"mounts"`
	Networks  []string       `json:"networks"` // empty: the engine's common one
	// Memory in bytes and CPUs; 0 is no limit.
	Memory  int64     `json:"memory"`
	CPUs    float64   `json:"cpus"`
	Restart string    `json:"restart"`
	Tries   int       `json:"tries,omitempty"` // with failure; 0 is without end
	Check   PlanCheck `json:"check"`

	// For experts.
	User       string   `json:"user,omitempty"`
	Command    []string `json:"command,omitempty"`    // empty: of the image
	Entrypoint []string `json:"entrypoint,omitempty"` // empty: of the image
	WorkFolder string   `json:"workFolder,omitempty"`
	Hostname   string   `json:"hostname,omitempty"`
	Processes  int64    `json:"processes,omitempty"`
	ReadOnly   bool     `json:"readOnly,omitempty"` // its own files
	Init       bool     `json:"init,omitempty"`
	StopSec    int      `json:"stopSec,omitempty"`
	LogMB      int      `json:"logMB,omitempty"` // each of three files
	// These need an administrator.
	Privileged  bool     `json:"privileged,omitempty"`
	HostNetwork bool     `json:"hostNetwork,omitempty"`
	GainRights  bool     `json:"gainRights,omitempty"`
	Rights      []string `json:"rights,omitempty"`
	Devices     []string `json:"devices,omitempty"`
}

// Who is the person as far as the guard has to know.
type Who struct {
	Admin bool `json:"admin,omitempty"`
	// Reason: an administrator gave one. Critical: and has confirmed this
	// with the name and a fresh look at the identity.
	Reason   bool     `json:"reason,omitempty"`
	Critical bool     `json:"critical,omitempty"`
	Except   []string `json:"except,omitempty"`
}

// ImageFacts is what an image says about itself.
type ImageFacts struct {
	Name    string `json:"name"` // in full
	Present bool   `json:"present"`
	ID      string `json:"id,omitempty"`
	// Digest is the name with its fingerprint, if the engine knows one.
	Digest    string         `json:"digest,omitempty"`
	Size      int64          `json:"size,omitempty"`
	CreatedAt string         `json:"createdAt,omitempty"`
	Ports     []PlanPort     `json:"ports"`
	Folders   []string       `json:"folders"` // that hold data
	Variables []PlanVariable `json:"variables"`
	User      string         `json:"user,omitempty"`
	// Users are accounts of the image that are not root, if it names some.
	Users      []string `json:"users"`
	Command    []string `json:"command"`
	Entrypoint []string `json:"entrypoint"`
	WorkFolder string   `json:"workFolder,omitempty"`
	HasCheck   bool     `json:"hasCheck,omitempty"`
	// Arch is its processor type, ServerArch that of this server.
	Arch       string `json:"arch,omitempty"`
	ServerArch string `json:"serverArch,omitempty"`
}

type DescribeIn struct {
	Engine string `json:"engine"`
	Image  string `json:"image"`
	Rules  Rules  `json:"rules"`
	// Login for a private registry, only for fetching.
	Login *Login `json:"login,omitempty"`
}

type FetchStep struct {
	Done  int64       `json:"done,omitempty"`
	Total int64       `json:"total,omitempty"`
	Image *ImageFacts `json:"image,omitempty"` // the last message
}

type MakeIn struct {
	Engine  string `json:"engine"`
	Plan    Plan   `json:"plan"`
	Project string `json:"project,omitempty"` // its identity
	Rules   Rules  `json:"rules"`
	Who     Who    `json:"who"`
	// Hidden names the variables whose values came from Secrets.
	Hidden []string `json:"hidden,omitempty"`
	// Watched: Core ends restarts that come again and again, so the rule need
	// not be changed for people without administrator rights.
	Watched bool `json:"watched,omitempty"`
	// Dry only judges: nothing is made.
	Dry bool `json:"dry,omitempty"`
}

type MakeOut struct {
	Ref
	Image string `json:"image"` // fingerprint
	// Findings is everything that the guard has to say about the settings.
	Findings []guard.Finding `json:"findings"`
	Mark     string          `json:"mark"`
	// Ask is what CTR-GUARD-ASKS or CTR-GUARD-REFUSED would say, for Dry.
	Verdict  string `json:"verdict,omitempty"` // "", asks, refused
	Critical bool   `json:"critical,omitempty"`
	// Lost are folders of the image that hold data and are not connected.
	Lost []string `json:"lost"`
	// Volumes that were made for it.
	Volumes []string `json:"volumes"`
	// NameTaken, for Dry.
	NameTaken bool `json:"nameTaken,omitempty"`
}

type PlanIn struct {
	Ref
	Rules Rules `json:"rules"`
}

type PlanOut struct {
	Plan  Plan       `json:"plan"`
	Image ImageFacts `json:"image"`
	// Sharing are containers that use the network of this one.
	Sharing []string `json:"sharing"`
	Project string   `json:"project,omitempty"` // as NOVA marked it
}

// Diff is one setting before and after, without values of variables.
type Diff struct {
	Field  string `json:"field"`
	Before string `json:"before"`
	After  string `json:"after"`
}

type ReplaceIn struct {
	Ref
	Plan    Plan     `json:"plan"`
	Project string   `json:"project,omitempty"`
	Rules   Rules    `json:"rules"`
	Who     Who      `json:"who"`
	Hidden  []string `json:"hidden,omitempty"`
	Watched bool     `json:"watched,omitempty"`
	Dry     bool     `json:"dry,omitempty"`
}

type ReplaceOut struct {
	MakeOut
	Old     Ref     `json:"old"`     // under its new name
	OldMark string  `json:"oldMark"` // of its findings, to let it run again
	Running bool    `json:"running"` // the old one ran
	Policy  Restart `json:"policy"`  // of the old one, for the way back
	Diffs   []Diff  `json:"diffs"`
}

// Restart is the engine's own rule of a container.
type Restart struct {
	Name  string `json:"name"`
	Tries int    `json:"tries,omitempty"`
}

// SwapIn puts a container that was replaced back into its place.
type SwapIn struct {
	Now Ref `json:"now"` // ID "" if it is gone
	Old Ref `json:"old"`
	// Name is the one that both are known by.
	Name   string  `json:"name"`
	Policy Restart `json:"policy"`
	Start  bool    `json:"start,omitempty"`
	// Drop removes the present one; otherwise it is kept in turn.
	Drop  bool  `json:"drop,omitempty"`
	Rules Rules `json:"rules"`
	Who   Who   `json:"who"`
}

type SwapOut struct {
	Ref            // works now
	Kept   *Ref    `json:"kept,omitempty"` // the other one
	Policy Restart `json:"policy"`         // of the other one
	// Log is the end of what the removed one said.
	Log []string `json:"log"`
}

type LimitsIn struct {
	Ref
	Memory *int64   `json:"memory,omitempty"` // bytes; 0 is none
	CPUs   *float64 `json:"cpus,omitempty"`   // 0 is none
	// Restart changes the engine's own rule.
	Restart *Restart `json:"restart,omitempty"`
	Rules   Rules    `json:"rules"`
	Who     Who      `json:"who"`
}

type Limits struct {
	Memory  int64   `json:"memory"`
	CPUs    float64 `json:"cpus"`
	Restart Restart `json:"restart"`
}

type LimitsOut struct {
	Before Limits `json:"before"`
	After  Limits `json:"after"`
}

// Held is a volume of a container.
type Held struct {
	Name   string `json:"name"`
	Target string `json:"target"`
	// Nameless volumes got a long number from the engine.
	Nameless bool     `json:"nameless,omitempty"`
	Size     int64    `json:"size"`  // -1 if not known
	Users    []string `json:"users"` // other containers
}

type HoldsOut struct {
	// Inside is the size of what exists nowhere else, Files the number of
	// files that differ from the image.
	Inside  int64    `json:"inside"`
	Files   int      `json:"files"`
	Some    []string `json:"some"` // a few of them
	Volumes []Held   `json:"volumes"`
	Sharing []string `json:"sharing"`
	Running bool     `json:"running"`
}

type RemoveIn struct {
	Ref
	// Stop: it may be stopped first.
	Stop bool `json:"stop,omitempty"`
	// Volumes that go too, each by its name.
	Volumes []string `json:"volumes,omitempty"`
}

type RemoveOut struct {
	Plan    Plan     `json:"plan"` // without secrets
	Project string   `json:"project,omitempty"`
	ImageID string   `json:"imageId"`
	Removed []string `json:"removed"` // volumes
	Kept    []string `json:"kept"`
	// Failed tells why a volume stayed although it should go.
	Failed map[string]string `json:"failed,omitempty"`
}

type TryIn struct {
	Ref
	Check PlanCheck `json:"check"`
	Times int       `json:"times"`
}

// TryStep is one run of a check, or at last the whole.
type TryStep struct {
	N      int    `json:"n"`
	Good   bool   `json:"good"`
	Code   int    `json:"code"`
	TookMs int64  `json:"tookMs"`
	Output string `json:"output,omitempty"`
	Over   bool   `json:"over,omitempty"`
	// Why is a likely reason: no-shell, no-tool, redirect, status, host,
	// refused, slow. To is where a redirect leads, Status the answer.
	Why    string `json:"why,omitempty"`
	Status int    `json:"status,omitempty"`
	To     string `json:"to,omitempty"`
}

type ShellIn struct {
	Ref
	Root bool `json:"root,omitempty"`
	// Helper starts a container with tools beside one that has no shell.
	Helper bool  `json:"helper,omitempty"`
	Cols   int   `json:"cols"`
	Rows   int   `json:"rows"`
	Rules  Rules `json:"rules"`
	Who    Who   `json:"who"`
}

// ShellInfo is in the shape of the terminal (internal/worker/trm/keep).
type ShellInfo struct {
	ID        string `json:"id"`
	Account   string `json:"account"` // inside
	Shell     string `json:"shell"`
	Folder    string `json:"folder"`
	Program   string `json:"program"`
	Cols      int    `json:"cols"`
	Rows      int    `json:"rows"`
	Viewers   int    `json:"viewers"`
	StartedAt string `json:"startedAt"`
	ActiveAt  string `json:"activeAt"`
	State     string `json:"state"` // running, ended
	EndedAt   string `json:"endedAt,omitempty"`
	ExitCode  *int   `json:"exitCode,omitempty"`
	// Reason of the end: container (it stopped), or empty.
	Reason string `json:"reason,omitempty"`
}
