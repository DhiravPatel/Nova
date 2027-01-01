package api

import (
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/compose"
)

// Stacks (CTR-21, CTR-22).
const (
	OpStacks      = "stacks.list"
	OpStackPlan   = "stacks.plan"
	OpStackApply  = "stacks.apply" // stream of StackNews
	OpStackRemove = "stacks.remove"
)

// Labels of the containers of a stack that NOVA carried out.
const (
	// LabelStack is the keyed fingerprint of the settings of a service.
	LabelStack = "app.nova.stack"
	// LabelStackImage is the name of the image as the file says it.
	LabelStackImage = "app.nova.stack-image"
)

type StacksIn struct {
	Engine string `json:"engine"`
}

// StackSeen is a stack as its labels tell.
type StackSeen struct {
	Name     string   `json:"name"`
	Folder   string   `json:"folder,omitempty"`
	Files    []string `json:"files"`
	Services []string `json:"services"`
	// Made: NOVA carried it out.
	Made    bool `json:"made,omitempty"`
	Running int  `json:"running"`
	All     int  `json:"all"`
}

// StackIn is a complete wish for one stack.
type StackIn struct {
	Engine string        `json:"engine"`
	Stack  compose.Stack `json:"stack"`
	// Owner is the identity of the project.
	Owner string `json:"owner,omitempty"`
	// Folder and Files are noted at the containers, as other tools expect it.
	Folder string   `json:"folder,omitempty"`
	Files  []string `json:"files,omitempty"`
	// Key goes into the fingerprints, so that nobody can guess a secret from
	// them. It stays the same for a stack.
	Key string `json:"key"`
	// Known: this stack was carried out by NOVA before, or a person has said
	// that NOVA may take over what exists under its name.
	Known bool `json:"known,omitempty"`
	// Seals are those of the last time, by service.
	Seals map[string]string `json:"seals,omitempty"`
	// All creates every container anew, changed or not.
	All bool `json:"all,omitempty"`
	// Orphans removes containers whose service is gone from the files.
	Orphans bool `json:"orphans,omitempty"`
	// Only names the services to work on; empty for all.
	Only []string `json:"only,omitempty"`
	// Pull looks for newer images under the same names.
	Pull   bool    `json:"pull,omitempty"`
	Logins []Login `json:"logins,omitempty"`
	// Images are fingerprints to use instead of the names, by service: for
	// going back to an earlier version.
	Images map[string]string `json:"images,omitempty"`
	Rules  Rules             `json:"rules"`
	Who    Who               `json:"who"`
	// Mark is guard.Mark of what an administrator has looked at.
	Mark string      `json:"mark,omitempty"`
	Used []UsedRange `json:"used,omitempty"`
}

// What happens with a part.
const (
	PartKeep     = "keep"
	PartStart    = "start" // it exists and is stopped
	PartCreate   = "create"
	PartSettings = "settings" // created anew with other settings
	PartImage    = "image"    // created anew with another image
	PartAgain    = "again"    // created anew although nothing changed
	PartRemove   = "remove"
	PartOrphan   = "orphan" // gone from the files, and stays
)

type Part struct {
	Service string `json:"service"`
	Action  string `json:"action"`
	// Changed names the settings that differ, as the file calls them.
	Changed []string `json:"changed"`
	// ByHand: somebody changed the container beside NOVA. How tells what:
	// settings, networks, gone.
	ByHand bool   `json:"byHand,omitempty"`
	How    string `json:"how,omitempty"`
	// Foreign: it was started in a terminal, so NOVA cannot compare it.
	Foreign   bool   `json:"foreign,omitempty"`
	Container *Ref   `json:"container,omitempty"`
	Running   bool   `json:"running,omitempty"`
	State     string `json:"state,omitempty"`
	Image     string `json:"image,omitempty"`
	// Fetch: the image is not here yet. Build: it is built first.
	Fetch    bool            `json:"fetch,omitempty"`
	Build    bool            `json:"build,omitempty"`
	Findings []guard.Finding `json:"findings"`
	// Keeps are volumes of a part that goes; they stay.
	Keeps []string `json:"keeps,omitempty"`
}

type StackPlan struct {
	Parts []Part `json:"parts"`
	// New and Gone networks and volumes.
	Networks []string `json:"networks"`
	Volumes  []string `json:"volumes"`
	// Verdict of the guard: "", asks, refused.
	Verdict  string `json:"verdict,omitempty"`
	Critical bool   `json:"critical,omitempty"`
	Mark     string `json:"mark"`
	// Taken: things with these names exist and do not belong to the stack.
	Taken []string `json:"taken"`
	// Adopt: containers of this name were made by another program.
	Adopt bool `json:"adopt,omitempty"`
}

// StackNews is a message while a stack is carried out.
type StackNews struct {
	// Service and what happens with it: fetch, build, create, start, wait,
	// ready, failed, removed, back.
	Service string `json:"service,omitempty"`
	Step    string `json:"step,omitempty"`
	Done    int64  `json:"done,omitempty"`
	Total   int64  `json:"total,omitempty"`
	// Over is the last message.
	Over *StackDone `json:"over,omitempty"`
}

type StackDone struct {
	Parts []PartDone `json:"parts"`
}

type PartDone struct {
	Service   string `json:"service"`
	Action    string `json:"action"`
	Container *Ref   `json:"container,omitempty"`
	Seal      string `json:"seal,omitempty"`
	ImageID   string `json:"imageId,omitempty"`
	Digest    string `json:"digest,omitempty"`
	// State: healthy, running, finished, failed, waiting (a part before it
	// failed), unhealthy, kept (the former one works on).
	State string `json:"state"`
	// Why it failed: a code, and the words of the engine.
	Code   string `json:"code,omitempty"`
	Exit   int    `json:"exit,omitempty"`
	Detail string `json:"detail,omitempty"`
}

type StackRemoveIn struct {
	Engine string `json:"engine"`
	Name   string `json:"name"`
	// Volumes that go too, each by its name.
	Volumes []string `json:"volumes,omitempty"`
}

type StackRemoved struct {
	Containers []string `json:"containers"`
	Networks   []string `json:"networks"`
	Volumes    []string `json:"volumes"`
	// Kept volumes of the stack.
	Kept   []string          `json:"kept"`
	Failed map[string]string `json:"failed,omitempty"`
}
