// Package logapi holds the shapes that Core exchanges with the Privileged
// Helper and the Session Worker about logs.
package logapi

import (
	"regexp"
	"slices"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/fields"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	OpSources = "log.sources" // Helper: which logs it can read
	OpFollow  = "log.follow"  // Helper: read one of them; Worker: a file of the person
	OpSearch  = "log.search"  // both: search some of them, a stream of scan.Part
	OpAround  = "log.around"  // both: the entries beside a hit, or one in full
	OpLook    = "log.look"    // both: facts about a file before it is added
	OpFind    = "log.find"    // Worker: files that look like logs
)

// Kinds of sources of the helper.
const (
	Service = "service" // Name is a unit, such as nginx.service
	Kernel  = "kernel"  // no name
	File    = "file"    // Name is an identity from the list, never a path
	Journal = "journal" // everything in the journal, no name
	Added   = "added"   // Name is the path of a file that was added, or a pattern
	Path    = "path"    // Worker: Path is a file of the person
	Program = "program" // Worker: Name is the folder of an output below NOVA's own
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
	// At begins files at a moment, in nanoseconds.
	At int64 `json:"at,omitempty"`
	// Zone is the one that a person has set for a file whose times name none.
	Zone string `json:"zone,omitempty"`
	// Named writes positions as OpAround reads them.
	Named bool `json:"named,omitempty"`
	// Age leaves out files of a pattern that were not written for so many days.
	Age int `json:"age,omitempty"`
}

// Target is one source of a search.
type Target struct {
	Kind string      `json:"kind"`
	Name string      `json:"name,omitempty"`
	Path safefs.Name `json:"path,omitempty"`
	Zone string      `json:"zone,omitempty"`
	Age  int         `json:"age,omitempty"`
	// Format is a known one; Own is an own pattern. Without both it is found.
	Format string `json:"format,omitempty"`
	Own    string `json:"own,omitempty"`
	// After goes on behind a place: what Part.Mark said the last time.
	After string `json:"after,omitempty"`
}

type SearchIn struct {
	Targets []Target   `json:"targets"` // 1 to 100
	Query   scan.Query `json:"query"`
	Hide    scan.Hide  `json:"hide"` // never filled for a worker
	Seconds int        `json:"seconds"`
}

type AroundIn struct {
	Target
	Pos    string    `json:"pos"` // of the hit
	At     int64     `json:"at,omitempty"`
	Before int       `json:"before"`
	Behind int       `json:"behind"`
	Full   bool      `json:"full,omitempty"` // only this entry, up to 4 MB
	Hide   scan.Hide `json:"hide"`
}

type AroundOut struct {
	Lines []logline.Raw `json:"lines"`
	At    int           `json:"at"` // index of the hit, -1 if it is gone
}

type LookIn struct {
	Name string    `json:"name"` // a path or a pattern
	Hide scan.Hide `json:"hide"`
}

type Look struct {
	Files int   `json:"files"` // that fit now
	Size  int64 `json:"size"`  // of all together
	Mod   int64 `json:"mod"`   // the last change, nanoseconds
	// Newest is the file that is read.
	Newest string `json:"newest"`
	Format string `json:"format"`
	Fits   int    `json:"fits"`
	Of     int    `json:"of"`
	// Zoned is false if its times name no zone, and none could be found.
	Zoned  bool     `json:"zoned"`
	Sample []string `json:"sample"` // the last lines, secrets hidden
	// Foreign: it belongs to another account than the one that asks.
	Foreign bool `json:"foreign,omitempty"`
}

type FindIn struct {
	Folders []safefs.Name `json:"folders"` // of projects
}

type Candidate struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
	Mod  int64  `json:"mod"`
	// Program holds it open for writing.
	Program string `json:"program,omitempty"`
	// Growing: it has grown while we looked.
	Growing bool `json:"growing,omitempty"`
	// Readable by the account that asks.
	Readable bool `json:"readable"`
	// Like says how many files of the same folder have a similar name.
	Like int `json:"like,omitempty"`
}

type FollowIn struct {
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
	Place
}

// FileIn is for the Session Worker, which can open what the person can open.
type FileIn struct {
	Path safefs.Name `json:"path,omitempty"`
	// Program is the folder of an output that NOVA keeps, instead of a path.
	Program string `json:"program,omitempty"`
	Place
}

// Reader for the entries of a target.
func Reader(t Target) (fields.Reader, error) {
	r := fields.Reader{Format: t.Format}
	if t.Own != "" {
		x, err := regexp.Compile(t.Own)
		if err != nil || len(t.Own) > 1000 {
			return r, fault.Invalid("own", "This pattern cannot be read.")
		}
		r.Format, r.Own = fields.Own, x
	} else if t.Format != "" && !slices.Contains(fields.Formats(), t.Format) {
		return r, fault.Invalid("format", "Choose one of the known formats.")
	}
	return r, nil
}

// LookOf writes the facts for the browser: a few lines are enough to recognise
// a file.
func LookOf(f scan.Facts) Look {
	return Look{Files: f.Files, Size: f.Size, Mod: f.Mod.UnixNano(), Newest: f.Newest, Format: f.Found.Format, Fits: f.Found.Fits, Of: f.Found.Of, Zoned: f.Zoned, Sample: f.Sample}
}
