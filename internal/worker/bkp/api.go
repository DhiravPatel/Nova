// Package bkp reads and writes the files of an account for copies (BKP-03,
// BKP-07). It runs as the account and knows neither keys nor targets: Core
// divides, encrypts and stores what this package hands to it.
package bkp

import (
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	OpScan  = "bkp.scan"  // how much is there, and what is left out
	OpRead  = "bkp.read"  // stream: the files of a folder
	OpWrite = "bkp.write" // stream: files come back
	OpCount = "bkp.count" // stream: a database file is opened and counted
)

// Entry is one file, folder or link. Path is relative to the folder of the
// copy, "" for this folder itself.
type Entry struct {
	Path  safefs.Name `json:"path"`
	Kind  string      `json:"kind"` // file, folder, link
	Mode  uint32      `json:"mode"` // permission bits only
	Size  int64       `json:"size,omitempty"`
	MTime int64       `json:"mtime"`          // nanoseconds since 1970
	Link  safefs.Name `json:"link,omitempty"` // where a link points
	// Version changes with every change of the file. Core reads the content only
	// if it is another one than in the last copy.
	Version string `json:"version,omitempty"`
	// Method is "sqlite" when the content is a consistent copy that the database
	// itself made, and not the bytes of the file. In a batch it says that this
	// will be tried; the Entry of End says how it went.
	Method string `json:"method,omitempty"`
}

// Before reports whether a stands before b in a copy: by the parts of the
// path, so that everything below a folder stays together and directly follows it.
func Before(a, b safefs.Name) bool {
	n := min(len(a), len(b))
	for i := range n {
		if a[i] != b[i] {
			return b[i] != '/' && (a[i] == '/' || a[i] < b[i])
		}
	}
	return len(a) < len(b)
}

type ScanIn struct {
	Dir safefs.Name `json:"dir"`
	// Skip are further paths relative to Dir that the person leaves out.
	Skip []safefs.Name `json:"skip,omitempty"`
	// All: nothing is left out by itself.
	All bool `json:"all,omitempty"`
}

type Left struct {
	Path safefs.Name `json:"path"`
	// Why: dependencies, cache, build, environment, chosen, disk, special,
	// denied, deep (nested too deeply or the path is too long), database (a
	// file with the last changes of a database that refused its copy).
	Why   string `json:"why"`
	Bytes int64  `json:"bytes"`
	Files int    `json:"files"`
}

// The list of what was left out is limited. What did not fit is summed up in one
// more entry for each reason, with an empty path.

type ScanOut struct {
	Bytes int64  `json:"bytes"`
	Files int    `json:"files"`
	Left  []Left `json:"left"`
	// Databases are files of SQLite, relative to Dir.
	Databases []safefs.Name `json:"databases"`
	Partial   bool          `json:"partial"` // the time was up; the numbers are a lower bound
}

// ReadIn begins a stream. The worker sends the entries in the order of Before,
// in batches. Core answers every batch with one Want, possibly empty. The worker
// then sends for every wanted file: a Begin, the content as data frames, an End.
// After the last batch it sends Done and ends.
type ReadIn struct {
	ScanIn
	// Rate limits the reading, in bytes for each second; 0 = no limit.
	Rate int64 `json:"rate,omitempty"`
}

// ReadMsg from the worker; exactly one field is set.
type ReadMsg struct {
	Entries []Entry   `json:"entries,omitempty"`
	Begin   *int      `json:"begin,omitempty"` // index in the batch
	End     *End      `json:"end,omitempty"`
	Done    *ReadDone `json:"done,omitempty"`
}

// End tells how the reading of one file went. If Again is set, the file was
// changed meanwhile: what was sent does not count and the file is sent once more
// from its start, without a new Begin.
type End struct {
	Again bool `json:"again,omitempty"`
	// Entry as it was when the content was read.
	Entry Entry `json:"entry"`
	// Changed: it was changed during the second reading, too. The content is kept
	// and marked.
	Changed bool `json:"changed,omitempty"`
	// Error: it could not be read, and what was sent does not count:
	//   denied      the account may not read it
	//   gone        it was moved, deleted or became something else
	//   unreadable  the disk reports an error
	// Or the database gave no consistent copy. Then the content is the bytes of
	// the file and is kept, marked with the reason:
	//   database-locked   a program kept it locked or changed it all the time
	//   database-damaged  it is broken
	//   database-no-room  there was no place for the copy
	Error string `json:"error,omitempty"`
	// Tables with their number of rows, for Method sqlite.
	Tables map[string]int64 `json:"tables,omitempty"`
}

type ReadDone struct {
	Left []Left `json:"left"`
}

// Want is the answer of Core to a batch.
type Want struct {
	Files []int `json:"files"`
}

// WriteIn begins a stream in the other direction. Core sends a WriteMsg with an
// Entry, for a file its content as data frames and a WriteMsg with End, and after
// everything a WriteMsg with Last. The worker answers with one WriteOut.
//
// Everything is first written into a hidden folder on the same disk. Only when
// Last has come it is moved into place, so a stop or a full disk changes nothing.
type WriteIn struct {
	// To is the folder below which the entries are written.
	To safefs.Name `json:"to"`
	// How: "beside" gives what exists already another free name ("name (from a
	// copy)" for the topmost entries), "replace" sets the present one aside,
	// "new" demands that To does not exist yet and creates it. "exchange" sets
	// the whole present folder To aside, also what the copy does not have.
	How string `json:"how"`
	// Label is written into the name of what is put beside, for example the date.
	Label string `json:"label,omitempty"`
}

type WriteMsg struct {
	Entry *Entry `json:"entry,omitempty"`
	End   bool   `json:"end,omitempty"` // of the content of a file
	Last  bool   `json:"last,omitempty"`
}

type WriteOut struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
	// Names of the topmost things as they are called now: complete paths, at
	// most 1000.
	Names []safefs.Name `json:"names"`
	// Aside: what was replaced lies in the trash of the account under this
	// identity, as with files.trash, and can be brought back with files.undo.
	// If it is more than one entry, this is the first; Steps has all.
	Aside string `json:"aside,omitempty"`
	// Steps is the way back for files.undo, empty if there are too many. Roots
	// are the trashes that were used.
	Steps []filapi.Step `json:"steps,omitempty"`
	Roots []safefs.Name `json:"roots,omitempty"`
	// Failed entries, at most 100, and their number.
	Failed  []Failed `json:"failed"`
	FailedN int      `json:"failedN"`
}

type Failed struct {
	Path safefs.Name `json:"path"`
	// Error is one of: path (not allowed, or below something that is no folder),
	// kind, link, name (the disk does not allow it), duplicate, incomplete (the
	// content has another size), taken, aside (the present one could not be put
	// into the trash, so it stays), denied, gone, unreadable.
	Error string `json:"error"`
}

// CountIn begins a stream with the content of a database file as data frames.
// The worker answers with one CountOut.
type CountIn struct {
	Size int64 `json:"size"`
}

type CountOut struct {
	OK     bool             `json:"ok"` // the database finds no damage in itself
	Detail string           `json:"detail,omitempty"`
	Tables map[string]int64 `json:"tables"`
}
