// Package logapi holds the shapes that Core exchanges with the Privileged
// Helper and the Session Worker about logs.
package logapi

import "github.com/nova-desktop/nova/internal/worker/safefs"

const (
	OpSources = "log.sources" // Helper: which logs it can read
	OpFollow  = "log.follow"  // Helper: read one of them; Worker: a file of the person
)

// Kinds of sources of the helper.
const (
	Service = "service" // Name is a unit, such as nginx.service
	Kernel  = "kernel"  // no name
	File    = "file"    // Name is an identity from the list, never a path
)

type Source struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Service string `json:"service,omitempty"` // the service that a file belongs to
	Path    string `json:"path,omitempty"`    // only for people
	Size    int64  `json:"size,omitempty"`
}

// Place tells where to begin.
type Place struct {
	Lines int `json:"lines,omitempty"` // the last ones
	// Since is a time in nanoseconds, for files a position in bytes. With it,
	// Lines is a limit from the end only if both are set.
	Since int64 `json:"since,omitempty"`
	Limit int   `json:"limit,omitempty"` // end after so many
}

type FollowIn struct {
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
	Place
}

// FileIn is for the Session Worker, which can open what the person can open.
type FileIn struct {
	Path safefs.Name `json:"path"`
	Place
}
