// Package filapi holds the shapes that Core and the Session Worker exchange
// about files. Most of them go on to the browser unchanged; docs/api-files.md
// describes them. Names travel as safefs.Name.
package filapi

import (
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type Name = safefs.Name

// Entry is one line of a listing.
type Entry struct {
	Name     Name        `json:"name"`
	Kind     safefs.Kind `json:"kind"`
	Size     int64       `json:"size"`
	Modified time.Time   `json:"modifiedAt"`
	Mode     string      `json:"mode"` // for example 0644
	Owner    string      `json:"owner"`
	Group    string      `json:"group"`
	// Locked: the account may not read it (or not enter the folder).
	Locked   bool `json:"locked,omitempty"`
	ReadOnly bool `json:"readOnly,omitempty"`
	// Protected: Linux or NOVA need it.
	Protected bool        `json:"protected,omitempty"`
	Target    Name        `json:"target,omitempty"`     // of a link
	Leads     safefs.Kind `json:"targetKind,omitempty"` // empty if it leads nowhere
	Mount     bool        `json:"mount,omitempty"`      // another disk begins here
	Version   string      `json:"version"`
}

type Sort string

const (
	ByName Sort = "name"
	BySize Sort = "size"
	ByDate Sort = "date"
	ByKind Sort = "kind"
)

// Listing asks for a part of a folder.
type Listing struct {
	Path        Name   `json:"path"`
	Sort        Sort   `json:"sort,omitempty"` // name
	Descending  bool   `json:"descending,omitempty"`
	Mixed       bool   `json:"mixed,omitempty"` // folders among the files
	Hidden      bool   `json:"hidden,omitempty"`
	Filter      string `json:"filter,omitempty"`
	FoldersOnly bool   `json:"foldersOnly,omitempty"`
	// Deep also follows what changes in the folders below (FIL-19).
	Deep  bool    `json:"deep,omitempty"`
	Limit int     `json:"limit,omitempty"`
	After *Cursor `json:"after,omitempty"`
}

// Cursor names the last entry of a page. It needs no memory on the server and
// survives changes of the folder.
type Cursor struct {
	Folder bool  `json:"folder,omitempty"`
	Value  int64 `json:"value,omitempty"` // size or time in nanoseconds
	Name   Name  `json:"name"`
}

type Disk struct {
	Free       int64   `json:"free"`
	Total      int64   `json:"total"`
	Type       string  `json:"type"`
	Network    bool    `json:"network,omitempty"`
	ReadOnly   bool    `json:"readOnly,omitempty"`
	NearlyFull bool    `json:"nearlyFull,omitempty"`
	Percent    float64 `json:"percent"`
}

type Page struct {
	Path     Name    `json:"path"`
	Entries  []Entry `json:"entries"`
	Next     *Cursor `json:"next,omitempty"`
	Total    int     `json:"total"` // that fit, all pages
	Hidden   int     `json:"hiddenCount"`
	Owner    string  `json:"owner"`
	Group    string  `json:"group"`
	Mode     string  `json:"mode"`
	Writable bool    `json:"writable"`
	Disk     *Disk   `json:"disk,omitempty"`
	// Partial: the folder is still being read, this is the best so far.
	Partial bool `json:"partial,omitempty"`
	// Slow: the disk needs unusually long.
	Slow bool `json:"slow,omitempty"`
}

// FolderMessage is one message of an open folder. Exactly one field is set.
type FolderMessage struct {
	Page    *Page    `json:"page,omitempty"`
	Changes *Changes `json:"changes,omitempty"`
	// Reload: too much has changed to be named.
	Reload bool `json:"reload,omitempty"`
	// Polling says why changes arrive with a delay: "limit" or "network".
	Polling string `json:"polling,omitempty"`
	// Setting of the system that decides about the limit, with its value.
	Setting string `json:"setting,omitempty"`
	Value   int    `json:"value,omitempty"`
	// Deep tells how much of the folders below is followed.
	Deep *Deep `json:"deep,omitempty"`
}

type Deep struct {
	Folders int `json:"folders"`
	// Partial: there are more folders than can be followed.
	Partial bool `json:"partial,omitempty"`
}

type Changes struct {
	Put  []Entry `json:"put"`
	Gone []Name  `json:"gone"`
	// Inside names folders of this list in which something changed.
	Inside []Name `json:"inside,omitempty"`
}

type Place struct {
	Path Name   `json:"path"`
	Kind string `json:"kind"` // home, root, disk, project
	Disk *Disk  `json:"disk,omitempty"`
}

type PathIn struct {
	Path Name `json:"path"`
}

// Real is a path without links, and the home folder of the account.
type Real struct {
	Path Name `json:"path"`
	Home Name `json:"home"`
}

type PathsIn struct {
	Paths []Name `json:"paths"`
}

type Program struct {
	PID  int    `json:"pid"`
	Name string `json:"name"`
	Path Name   `json:"path"`
}

type Sized struct {
	Path Name  `json:"path"`
	Size int64 `json:"size"`
}

// Measured describes a selection before something is done with it.
type Measured struct {
	Files   int64     `json:"files"`
	Folders int64     `json:"folders"`
	Bytes   int64     `json:"bytes"` // of content
	Used    int64     `json:"used"`  // on the disk
	Largest []Sized   `json:"largest"`
	Mounts  []Name    `json:"mounts"`
	Secrets []Name    `json:"secrets"`
	Heavy   []Sized   `json:"heavy"` // dependency folders and build results
	Unread  []Name    `json:"unreadable"`
	OpenBy  []Program `json:"openBy"`
	// Protected ones cannot be moved or deleted.
	Protected []Name `json:"protected"`
	// Partial: counting took too long; the real numbers are higher.
	Partial bool `json:"partial,omitempty"`
	Network bool `json:"network,omitempty"`
}

type PreviewIn struct {
	Path     Name   `json:"path"`
	Limit    int64  `json:"limit,omitempty"`
	Offset   int64  `json:"offset,omitempty"`
	Encoding string `json:"encoding,omitempty"`
	Reveal   bool   `json:"reveal,omitempty"`
}

type Preview struct {
	Entry
	// Is: text, image, archive, empty, secret, binary, folder, special.
	Is       string        `json:"is"`
	Type     string        `json:"type"` // for people and for images, for example image/png
	Text     string        `json:"text,omitempty"`
	Encoding string        `json:"encoding,omitempty"`
	Certain  bool          `json:"certain,omitempty"`
	Offset   int64         `json:"offset,omitempty"`
	End      int64         `json:"end,omitempty"` // first byte that was not read
	Items    []ArchiveItem `json:"items,omitempty"`
	More     bool          `json:"more,omitempty"`
	OpenedBy []Program     `json:"openedBy,omitempty"`
}

type ArchiveItem struct {
	Name   Name  `json:"name"`
	Size   int64 `json:"size"`
	Folder bool  `json:"folder,omitempty"`
	// Unsafe names would leave the folder when unpacked carelessly.
	Unsafe bool `json:"unsafe,omitempty"`
}

type FollowIn struct {
	Path Name  `json:"path"`
	From int64 `json:"from"`
}

type FollowMessage struct {
	Text  string `json:"text"`
	Size  int64  `json:"size"`
	Reset bool   `json:"reset,omitempty"` // shortened or replaced
}

type CreateIn struct {
	Folder   Name   `json:"folder"`
	Name     Name   `json:"name"` // may contain slashes
	Kind     string `json:"kind"` // folder, file, template
	Template string `json:"template,omitempty"`
}

type Created struct {
	Path   Name   `json:"path"`
	Kind   string `json:"kind"`
	Hidden bool   `json:"hidden"`
	Entry  Entry  `json:"entry"`
	// First is the topmost new item; undo moves it to the trash.
	First Item `json:"first"`
}

// Item names an object with its identity, so that an undo never touches
// something else that has taken its name.
type Item struct {
	Path  Name   `json:"path"`
	Ident string `json:"ident"`
}

type Rename struct {
	From Name `json:"from"`
	To   Name `json:"to"`
}

type Pattern struct {
	Mode string `json:"mode"` // replace, text, counter, date
	Find string `json:"find,omitempty"`
	With string `json:"with,omitempty"`
	// Text is added to the name (text) or replaces it before a number
	// (counter). The mode date puts the day of the last change before the name.
	Text       string `json:"text,omitempty"`
	Behind     bool   `json:"behind,omitempty"` // for text: behind the name, not before
	Start      int    `json:"start,omitempty"`
	Digits     int    `json:"digits,omitempty"`
	KeepEnding bool   `json:"keepEnding"`
	IgnoreCase bool   `json:"ignoreCase,omitempty"`
}

type PlanIn struct {
	Folder  Name    `json:"folder"`
	Names   []Name  `json:"names"`
	Pattern Pattern `json:"pattern"`
}

type Planned struct {
	From Name `json:"from"`
	To   Name `json:"to"`
	// Problem: "", same, duplicate, taken, invalid.
	Problem string `json:"problem,omitempty"`
	// Suggestion solves a duplicate or taken name.
	Suggestion Name   `json:"suggestion,omitempty"`
	InUse      string `json:"inUse,omitempty"` // name of a program
}

type RenameIn struct {
	Folder Name     `json:"folder"`
	Items  []Rename `json:"items"`
	// Idents, if given, must fit the items (for undo).
	Idents []string `json:"idents,omitempty"`
}

type Renamed struct {
	Count  int      `json:"count"`
	Idents []string `json:"idents"`
}

// Conflict policies for whole items.
const (
	Ask      = "ask"
	Skip     = "skip"
	KeepBoth = "keepBoth"
	Replace  = "replace"
	Merge    = "merge"
)

type TransferIn struct {
	Paths    []Name        `json:"paths"`
	To       Name          `json:"to"`
	Move     bool          `json:"move"`
	Conflict string        `json:"conflict,omitempty"` // ask
	Inside   safefs.Policy `json:"inside,omitempty"`   // in merged folders: skip
	Verify   bool          `json:"verify,omitempty"`
	// Part names the unfinished copies of this attempt; Core chooses it.
	Part string `json:"part,omitempty"`
	// Resume uses what an earlier attempt with the same Part has finished.
	Resume bool `json:"resume,omitempty"`
}

type Conflict struct {
	Name   Name        `json:"name"`
	Kind   safefs.Kind `json:"kind"`   // of the new item
	Exists safefs.Kind `json:"exists"` // of the one that is there
	Size   int64       `json:"size"`
	Was    int64       `json:"existsSize"`
	When   time.Time   `json:"existsModifiedAt"`
}

// Plan is the answer to "what will happen" before copying.
type Plan struct {
	Conflicts []Conflict `json:"conflicts"`
	// Instant: everything stays on one disk, only names change.
	Instant bool  `json:"instant"`
	Files   int64 `json:"files"`
	Bytes   int64 `json:"bytes"`
	Free    int64 `json:"free"`
	Partial bool  `json:"partial,omitempty"`
	Network bool  `json:"network,omitempty"`
}

// Left is something that was not copied or deleted, with a sentence.
type Left struct {
	Path   Name   `json:"path"`
	Code   string `json:"code"`
	Reason string `json:"reason"`
}

type Progress struct {
	Files      int64  `json:"files"`
	TotalFiles int64  `json:"totalFiles"`
	Bytes      int64  `json:"bytes"`
	TotalBytes int64  `json:"totalBytes"`
	Now        Name   `json:"now"`
	Step       string `json:"step,omitempty"` // counting, copying, checking, deleting
}

// Step is one part of a way back.
type Step struct {
	Do    string `json:"do"` // trash, restore, move, rename
	Item  Item   `json:"item,omitempty"`
	To    Name   `json:"to,omitempty"`
	Trash string `json:"trash,omitempty"` // id of an entry
	Root  Name   `json:"root,omitempty"`
	// Rename takes back a whole batch.
	Rename *RenameIn `json:"rename,omitempty"`
}

type TransferOut struct {
	Items     int          `json:"items"`
	Files     int64        `json:"files"`
	Bytes     int64        `json:"bytes"`
	Skipped   []Name       `json:"skipped"`
	Left      []Left       `json:"left"`
	LeftCount int          `json:"leftCount"`
	Undo      []Step       `json:"steps,omitempty"`
	New       []Name       `json:"new"`
	Roots     []Name       `json:"roots,omitempty"` // of trashes that were used
	Stopped   bool         `json:"stopped,omitempty"`
	Part      string       `json:"part,omitempty"` // an unfinished copy that can be continued
	Rest      []Name       `json:"rest,omitempty"` // not finished, for continuing
	Error     *fault.Fault `json:"error,omitempty"`
}

// Message is what long work sends: progress, and a result at the end.
type Message struct {
	Progress *Progress    `json:"progress,omitempty"`
	Transfer *TransferOut `json:"transfer,omitempty"`
	Deleted  *DeletedOut  `json:"deleted,omitempty"`
}

type TrashIn struct {
	Paths []Name `json:"paths"`
	// Idents, if given, must fit (for undo).
	Idents []string `json:"idents,omitempty"`
}

type TrashEntry struct {
	ID      string      `json:"id"`
	Root    Name        `json:"root"`
	Path    Name        `json:"path"` // where it was
	Kind    safefs.Kind `json:"kind"`
	Size    int64       `json:"size"` // on the disk; -1 while unknown
	Owner   string      `json:"owner"`
	Group   string      `json:"group"`
	Mode    string      `json:"mode"`
	Deleted time.Time   `json:"deletedAt"`
}

type Trashed struct {
	Entries []TrashEntry `json:"entries"`
	Left    []Left       `json:"left"`
	OpenBy  []Program    `json:"openBy"`
	Roots   []Name       `json:"roots"`
}

type TrashListIn struct {
	Roots []Name `json:"roots"`
}

type TrashRoot struct {
	Root  Name  `json:"root"`
	Bytes int64 `json:"bytes"`
	Disk  *Disk `json:"disk,omitempty"`
}

type TrashList struct {
	Entries []TrashEntry `json:"entries"`
	Roots   []TrashRoot  `json:"roots"`
	Partial bool         `json:"partial,omitempty"` // sizes are still being counted
}

type RestoreIn struct {
	Entries  []TrashRef `json:"entries"`
	Conflict string     `json:"conflict,omitempty"` // ask, keepBoth, replace, skip
	// CreateFolder makes the old folder again if it is gone.
	CreateFolder bool `json:"createFolder,omitempty"`
	// To is another folder instead of the old place.
	To Name `json:"to,omitempty"`
}

type TrashRef struct {
	ID   string `json:"id"`
	Root Name   `json:"root"`
}

type Restored struct {
	Paths []Name `json:"paths"`
	Items []Item `json:"items"`
	Left  []Left `json:"left"`
	Roots []Name `json:"roots,omitempty"`
	Undo  []Step `json:"steps,omitempty"`
}

type DeleteIn struct {
	Paths []Name     `json:"paths,omitempty"`
	Trash []TrashRef `json:"trash,omitempty"`
}

type DeletedOut struct {
	Files     int64  `json:"files"`
	Freed     int64  `json:"freed"`
	Gone      []Name `json:"gone"` // of the chosen items
	Left      []Left `json:"left"`
	LeftCount int    `json:"leftCount"`
	Mounts    []Name `json:"mounts"`
	Stopped   bool   `json:"stopped,omitempty"`
}

type SweepIn struct {
	Roots   []Name `json:"roots"`
	Days    int    `json:"days"`
	Percent int    `json:"percent"`
}

type UndoIn struct {
	Steps []Step `json:"steps"`
}

type Undone struct {
	Done  int    `json:"done"`
	Left  []Left `json:"left"`
	Roots []Name `json:"roots,omitempty"`
}

// Uploads.

// PieceSize is the size of a numbered piece of a large file.
const PieceSize = 8 << 20

type UploadCheckIn struct {
	Folder Name   `json:"folder"`
	Paths  []Name `json:"paths"` // relative
	Bytes  int64  `json:"bytes"`
}

type UploadCheck struct {
	Conflicts []Name `json:"conflicts"`
	Free      int64  `json:"free"`
}

// UploadFile names a file of an upload.
type UploadFile struct {
	Upload   string     `json:"upload"`
	Folder   Name       `json:"folder"`
	Path     Name       `json:"path"` // relative
	Size     int64      `json:"size"`
	Modified *time.Time `json:"modifiedAt,omitempty"` // to keep times
	Conflict string     `json:"conflict,omitempty"`
}

type PieceIn struct {
	UploadFile
	Index  int    `json:"index"`
	SHA256 string `json:"sha256"`
}

type FinishIn struct {
	UploadFile
	// SHA256 of the checksums of all pieces, one after the other.
	SHA256 string `json:"sha256"`
}

// PackHead stands before every file in a pack, as JSON behind its length in
// four bytes (big endian). The content follows.
type PackHead struct {
	Path     Name       `json:"path"`
	Size     int64      `json:"size"`
	Modified *time.Time `json:"modifiedAt,omitempty"`
	SHA256   string     `json:"sha256"`
	Folder   bool       `json:"folder,omitempty"` // an empty folder
}

type PackIn struct {
	Upload   string `json:"upload"`
	Folder   Name   `json:"folder"`
	Conflict string `json:"conflict"`
}

type UploadedFile struct {
	Path Name `json:"path"` // as sent
	// State: done, skipped, damaged, conflict, failed.
	State  string    `json:"state"`
	Final  Name      `json:"final,omitempty"`
	Size   int64     `json:"size"`
	Ident  string    `json:"ident,omitempty"`
	Trash  *TrashRef `json:"trash,omitempty"`     // what was replaced
	NewDir *Item     `json:"newFolder,omitempty"` // topmost folder made for it
	Reason string    `json:"reason,omitempty"`
	Code   string    `json:"code,omitempty"`
}

type PackOut struct {
	Files []UploadedFile `json:"files"`
	// Full: the disk is full; the files that are not named did not arrive.
	Full bool `json:"full,omitempty"`
}

type PieceOut struct {
	Index  int   `json:"index"`
	NewDir *Item `json:"newFolder,omitempty"`
}

type PieceState struct {
	Path Name `json:"path"`
	// Have lists the numbers of the pieces that lie safely on the disk.
	Have []int `json:"have"`
}

type DropIn struct {
	Upload string `json:"upload"`
	Folder Name   `json:"folder"`
	Paths  []Name `json:"paths"`
}

// Downloads.

type DownloadIn struct {
	Paths  []Name `json:"paths"`
	Format string `json:"format,omitempty"` // zip, tar
	// LeaveOut: dependencies, builds.
	LeaveOut []string `json:"leaveOut,omitempty"`
	Inline   bool     `json:"inline,omitempty"`
	Offset   int64    `json:"offset,omitempty"`
}

// Head is the first message of a download.
type Head struct {
	Name   string `json:"name"`
	Size   *int64 `json:"size,omitempty"` // of what follows
	Type   string `json:"type"`
	Inline bool   `json:"inline"`
	// Version, From and Full let a browser continue a single file.
	Version string `json:"version,omitempty"`
	From    int64  `json:"from,omitempty"`
	Full    int64  `json:"full,omitempty"`
}

// Sent is the last message of a download, for the record.
type Sent struct {
	Files   int64  `json:"files"`
	Bytes   int64  `json:"bytes"`
	Secrets []Name `json:"secrets"`
	Left    int    `json:"left"`
	Changed int    `json:"changed"`
}
