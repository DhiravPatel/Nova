// Package stoapi holds the shapes that Core, the Session Worker and the
// Privileged Helper exchange about disks. docs/api-files.md describes them.
package stoapi

import (
	"time"

	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
)

type Name = safefs.Name

// Reserve is the file that exists only to be removed when a disk is full.
type Reserve struct {
	// Possible is false where NOVA has no full rights, for example in
	// development.
	Possible bool  `json:"possible"`
	Size     int64 `json:"size"` // 0: not there
	Want     int64 `json:"want"`
}

// Facts is what the helper reads.
type Facts struct {
	Disks     []disks.Disk        `json:"disks"`
	Unmounted []disks.Part        `json:"unmounted"`
	Deleted   []disks.OpenDeleted `json:"deleted"`
	Reserve   Reserve             `json:"reserve"`
}

type MapIn struct {
	Path Name `json:"path"`
}

// Node is a folder, a large file, or what is too small to be named (rest).
type Node struct {
	Name  Name   `json:"name"`
	Kind  string `json:"kind"` // folder, file, rest
	Size  int64  `json:"size"` // on the disk
	Files int64  `json:"files"`
	// Newest is the latest change inside.
	Newest time.Time `json:"newestAt"`
	// Label: containers, logs, databases, trash, caches, backups,
	// dependencies, packages. Empty: no special meaning.
	Label string `json:"label,omitempty"`
	// Growth since the count that is compared with; set by Core.
	Growth *int64  `json:"growth,omitempty"`
	Inside []*Node `json:"inside,omitempty"`
}

type Crowd struct {
	Path  Name  `json:"path"`
	Files int64 `json:"files"`
}

// Map is a count, also an unfinished one.
type Map struct {
	Path    Name  `json:"path"`
	Tree    *Node `json:"tree"`
	Files   int64 `json:"files"`
	Folders int64 `json:"folders"`
	// Unread folders could not be counted; the first are named.
	Unread      int64  `json:"unread"`
	UnreadPaths []Name `json:"unreadPaths"`
	OtherDisks  []Name `json:"otherDisks"`
	// Used is what the disk itself says; only set when the root of the disk
	// was counted. Used - Tree.Size is what could not be seen.
	Used    int64   `json:"used,omitempty"`
	Crowded []Crowd `json:"crowded"` // folders with the most files
	Done    bool    `json:"done"`
	// Now is the folder that is being counted.
	Now Name `json:"now,omitempty"`
}

// Gain is one quick way to free space.
type Gain struct {
	ID    string `json:"id"`
	Kind  string `json:"kind"` // trash, cache, oldLogs, bigLog
	Path  Name   `json:"path"`
	Size  int64  `json:"size"` // that becomes free
	Files int64  `json:"files"`
	// Keeps is what stays of a big log.
	Keeps int64 `json:"keeps,omitempty"`
}

type GainsIn struct {
	Mount Name `json:"mount"`
}

type CleanIn struct {
	Mount Name     `json:"mount"`
	IDs   []string `json:"ids"`
}

type Cleaned struct {
	Freed int64  `json:"freed"`
	Files int64  `json:"files"`
	Left  int64  `json:"left"`
	Done  []Gain `json:"done"`
}

// Writer is a program that writes much right now.
type Writer struct {
	PID   int    `json:"pid"`
	Start uint64 `json:"start"` // tells programs with the same number apart
	Name  string `json:"name"`
	Rate  int64  `json:"perSecond"`
	Held  bool   `json:"held"` // paused
}

type HoldIn struct {
	PID   int    `json:"pid"`
	Start uint64 `json:"start"`
	Name  string `json:"name"`
	Hold  bool   `json:"hold"`
}
