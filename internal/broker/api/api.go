// Package api holds the shapes that Core and the Engine Broker exchange.
// docs/api-containers-logs.md describes those that go on to the browser.
package api

import (
	"encoding/json"

	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/redact"
)

const (
	Docker = "docker"
	Podman = "podman"
)

// The closed list of operations.
const (
	OpLook    = "engine.look"
	OpEvents  = "engine.events"
	OpList    = "containers.list"
	OpInspect = "containers.inspect"
	OpChanges = "containers.changes"
	OpReveal  = "containers.reveal"
	OpAct     = "containers.act"
	OpLogs    = "containers.logs"
	// Reading the past for the Log Center (LOG-03).
	OpLogSearch = "containers.log-search"
	OpLogAround = "containers.log-around"
)

// States of an engine.
const (
	Works    = "works"
	Old      = "old"    // works for looking, but gets no security updates
	Absent   = "absent" // not installed
	Stopped  = "stopped"
	Denied   = "denied"  // the broker's account may not open it
	Silent   = "silent"  // opened, but no answer
	TooNew   = "too-new" // speaks no version of the interface that NOVA knows
	TooOld   = "too-old"
	TwoNames = "second-name" // the same engine as another entry
)

type Engine struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"` // Docker, Podman
	State   string `json:"state"`
	Version string `json:"version,omitempty"`
	API     string `json:"api,omitempty"` // version agreed for this connection
	// Rootless engines separate containers better.
	Rootless  bool   `json:"rootless,omitempty"`
	LogDriver string `json:"logDriver,omitempty"`
	Storage   string `json:"storage,omitempty"`
	// Weak names weaknesses that NOVA found: open-network, no-live-restore,
	// insecure-registry, no-log-limit, no-filter.
	Weak []string `json:"weak"`
	// Missing names abilities that this engine does not have.
	Missing []string `json:"missing"`
	Detail  string   `json:"detail,omitempty"`
}

// Rules are the facts that only Core knows. They come with each request.
type Rules struct {
	Policy guard.Policy `json:"policy"`
	// Folders of projects, by the name that Compose gives them and by the
	// identity that NOVA gives them.
	Folders    map[string]string `json:"folders,omitempty"`
	Production bool              `json:"production,omitempty"`
	Cloud      bool              `json:"cloud,omitempty"`
}

// Same gives one name to a project. Compose knows it by a name and NOVA by an
// identity; both lead to the same folder. The shortest name is for people.
func (r Rules) Same(project string) string {
	f := r.Folders[project]
	if f == "" {
		return project
	}
	for p, g := range r.Folders {
		if g == f && (len(p) < len(project) || len(p) == len(project) && p < project) {
			project = p
		}
	}
	return project
}

type Port struct {
	Address  string `json:"address,omitempty"`
	Port     int    `json:"port,omitempty"` // on the server; 0 if only inside
	Inside   int    `json:"inside"`
	Protocol string `json:"protocol"`
}

type Container struct {
	Engine  string `json:"engine"`
	ID      string `json:"id"`
	Name    string `json:"name"`
	Image   string `json:"image"`
	Project string `json:"project,omitempty"` // of Compose
	Service string `json:"service,omitempty"`
	Folder  string `json:"folder,omitempty"` // where the Compose file lies, as it says itself
	// Tool names another program that manages this container.
	Tool string `json:"tool,omitempty"`
	// Release is set for a container that belongs to the Deployment Center.
	Release   *Release `json:"release,omitempty"`
	DependsOn []string `json:"dependsOn,omitempty"` // services of the same project

	Status string `json:"status"` // the engine's word: created, running, paused, restarting, exited, dead, removing
	Health string `json:"health,omitempty"`
	// CheckKind is the kind of its health check, Failing counts the last
	// failures in a row.
	CheckKind  string `json:"checkKind,omitempty"`
	Failing    int    `json:"failing,omitempty"`
	ExitCode   int    `json:"exitCode"`
	OOM        bool   `json:"oom,omitempty"`
	Error      string `json:"error,omitempty"` // why it could not be started
	Restarts   int    `json:"restarts"`
	Restart    string `json:"restart,omitempty"` // rule
	CreatedAt  string `json:"createdAt"`
	StartedAt  string `json:"startedAt,omitempty"`
	FinishedAt string `json:"finishedAt,omitempty"`

	Ports       []Port          `json:"ports"`
	LogDriver   string          `json:"logDriver"`
	LogLimited  bool            `json:"logLimited"`
	MemoryLimit int64           `json:"memoryLimit,omitempty"`
	CPULimit    float64         `json:"cpuLimit,omitempty"`
	StopTimeout int             `json:"stopTimeoutSec"`
	Findings    []guard.Finding `json:"findings"`
	Mark        string          `json:"mark"` // of the findings, for exceptions
}

type ListIn struct {
	Engine string   `json:"engine"`
	IDs    []string `json:"ids,omitempty"` // only these
	Rules  Rules    `json:"rules"`
}

type ListOut struct {
	Containers []Container `json:"containers"`
	// Failed counts containers that vanished or could not be read meanwhile.
	Failed int `json:"failed,omitempty"`
}

// Ref names one container. The name has to belong to the identity, so that a
// confirmation for one container never reaches another one.
type Ref struct {
	Engine string `json:"engine"`
	ID     string `json:"id"`
	Name   string `json:"name"`
}

type InspectIn struct {
	Ref
	Rules Rules `json:"rules"`
	Raw   bool  `json:"raw,omitempty"`
}

type Variable struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Secret bool   `json:"secret,omitempty"` // covered; Value is empty
}

type Mount struct {
	Kind     string `json:"kind"`
	Name     string `json:"name,omitempty"`
	Source   string `json:"source,omitempty"`
	Target   string `json:"target"`
	ReadOnly bool   `json:"readOnly,omitempty"`
}

type Network struct {
	Name     string   `json:"name"`
	Address  string   `json:"address,omitempty"`
	Address6 string   `json:"address6,omitempty"`
	Aliases  []string `json:"aliases,omitempty"`
}

type Probe struct {
	At     string `json:"at"`
	Code   int    `json:"code"`
	Output string `json:"output"`
}

type Details struct {
	Container
	ImageID    string            `json:"imageId"`
	Command    []string          `json:"command"`
	User       string            `json:"user"`
	WorkFolder string            `json:"workFolder,omitempty"`
	Hostname   string            `json:"hostname,omitempty"`
	Variables  []Variable        `json:"variables"`
	Mounts     []Mount           `json:"mounts"`
	Networks   []Network         `json:"networks"`
	Labels     map[string]string `json:"labels"`
	CPUs       float64           `json:"cpus,omitempty"`
	Pids       int64             `json:"pids,omitempty"`
	StopSignal string            `json:"stopSignal,omitempty"`
	Check      []string          `json:"check,omitempty"` // command of the health check
	Failures   int               `json:"failures,omitempty"`
	Probes     []Probe           `json:"probes,omitempty"`
	Raw        json.RawMessage   `json:"raw,omitempty"`
}

type FileChange struct {
	Path string `json:"path"`
	Kind string `json:"kind"` // changed, added, deleted
}

type ChangesOut struct {
	Total int          `json:"total"`
	Files []FileChange `json:"files"`
}

type RevealIn struct {
	Ref
	Variable string `json:"variable"`
}

type RevealOut struct {
	Value string `json:"value"`
}

type ActIn struct {
	Ref
	Verb       string   `json:"verb"` // start, stop, restart, pause, unpause
	TimeoutSec *int     `json:"timeoutSec,omitempty"`
	Rules      Rules    `json:"rules"`
	Admin      bool     `json:"admin,omitempty"`
	Reason     bool     `json:"reason,omitempty"` // an administrator gave one
	Except     []string `json:"except,omitempty"` // marks with an exception
}

type ActOut struct {
	Findings []guard.Finding `json:"findings"` // that were allowed by a reason or an exception
}

// EventsIn asks for the events from now on, or with Since only for those
// between then and now, as far as the engine still knows them.
type EventsIn struct {
	Engine string `json:"engine"`
	Since  int64  `json:"since,omitempty"` // nanoseconds
}

// Event of the engine about one container.
type Event struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Action   string `json:"action"`
	At       int64  `json:"at"` // nanoseconds
	ExitCode int    `json:"exitCode,omitempty"`
	Signal   string `json:"signal,omitempty"`
}

type LogsIn struct {
	Ref
	Lines  int    `json:"lines,omitempty"`  // the last ones; 0 for all since Since
	Since  int64  `json:"since,omitempty"`  // nanoseconds
	Limit  int    `json:"limit,omitempty"`  // end after so many
	Show   string `json:"show,omitempty"`   // "", output, errors
	Follow bool   `json:"follow,omitempty"` //
}

// LogSearchIn searches the log of one container; a stream of scan.Part.
type LogSearchIn struct {
	Ref
	Source  int        `json:"source"` // for Part.Source
	Query   scan.Query `json:"query"`
	Hide    scan.Hide  `json:"hide"`
	Format  string     `json:"format,omitempty"`
	Own     string     `json:"own,omitempty"`
	After   string     `json:"after,omitempty"`
	Seconds int        `json:"seconds"`
}

// LogAroundIn asks for the entries beside a hit: logapi.AroundOut.
type LogAroundIn struct {
	Ref
	Pos    string    `json:"pos"`
	Before int       `json:"before"`
	Behind int       `json:"behind"`
	Hide   scan.Hide `json:"hide"`
}

// LogsHead is the first message of the stream; logline.Batch follow.
type LogsHead struct {
	Driver    string        `json:"driver"`
	Limited   bool          `json:"limited"`
	StartedAt string        `json:"startedAt"`
	Secrets   redact.Prints `json:"secrets"`
}

type LogsBatch = logline.Batch
