package filapi

import "time"

// Formats of archives that can be made.
const (
	Zip    = "zip"
	TarGz  = "tar.gz"
	TarZst = "tar.zst"
)

type LookIn struct {
	Path Name `json:"path"`
	// Encoding of the names, for archives that do not say it. Empty: judged.
	Encoding string `json:"encoding,omitempty"`
}

// ArchiveLook is what an archive says about itself. Nothing was unpacked.
type ArchiveLook struct {
	Type    string        `json:"type"`
	Items   []ArchiveItem `json:"items"` // the first 1,000
	More    bool          `json:"more,omitempty"`
	Files   int64         `json:"files"`
	Folders int64         `json:"folders"`
	Bytes   int64         `json:"bytes"`  // unpacked
	Packed  int64         `json:"packed"` // size of the archive
	Free    int64         `json:"free"`   // on its disk
	// Suspicious: it may be made to fill disks.
	Suspicious bool `json:"suspicious,omitempty"`
	Password   bool `json:"password,omitempty"`
	// Encoding of the names. Unsure: the archive does not say it.
	Encoding string `json:"encoding"`
	Unsure   bool   `json:"unsure,omitempty"`
	// Unsafe names lead out of the folder and are skipped.
	Unsafe      []Name `json:"unsafe"`
	UnsafeCount int    `json:"unsafeCount"`
	// Partial: not everything was looked at; the real numbers are higher.
	Partial bool `json:"partial,omitempty"`
	// Damaged: the list ends in the middle.
	Damaged bool `json:"damaged,omitempty"`
	// Folder is the name that a new folder gets.
	Folder Name `json:"folder"`
}

type ExtractIn struct {
	Path Name `json:"path"`
	To   Name `json:"to"` // an existing folder
	// Here puts the items into To itself; otherwise a new folder is made.
	Here bool `json:"here,omitempty"`
	// Only these entries, with everything below them.
	Only     []Name `json:"only,omitempty"`
	Encoding string `json:"encoding,omitempty"`
	// Password is asked for and not stored.
	Password string `json:"password,omitempty"`
	// Limit in bytes confirms an archive of suspicious size.
	Limit int64 `json:"limit,omitempty"`
}

type ExtractOut struct {
	Target Name   `json:"target"` // the new folder, or the folder it went to
	New    []Name `json:"new"`
	Files  int64  `json:"files"`
	Bytes  int64  `json:"bytes"`
	// Outside: entries that wanted to go out of the folder. Skipped.
	Outside      []Name `json:"outside"`
	OutsideCount int    `json:"outsideCount"`
	Left         []Left `json:"left"`
	LeftCount    int    `json:"leftCount"`
	// Limited: the chosen limit was reached.
	Limited bool   `json:"limited,omitempty"`
	Damaged bool   `json:"damaged,omitempty"`
	Stopped bool   `json:"stopped,omitempty"`
	Undo    []Step `json:"steps,omitempty"`
}

type CompressIn struct {
	Paths    []Name   `json:"paths"`
	To       Name     `json:"to"`
	Name     Name     `json:"name"`             // with or without the ending
	Format   string   `json:"format,omitempty"` // zip
	LeaveOut []string `json:"leaveOut,omitempty"`
}

type CompressOut struct {
	Path    Name   `json:"path"`
	Files   int64  `json:"files"`
	Bytes   int64  `json:"bytes"` // before
	Size    int64  `json:"size"`  // after
	Left    int    `json:"left"`
	Changed int    `json:"changed"`
	Secrets []Name `json:"secrets"`
	Undo    []Step `json:"steps,omitempty"`
}

// ArchiveMessage is one message of archive work.
type ArchiveMessage struct {
	Progress *Progress    `json:"progress,omitempty"`
	Extract  *ExtractOut  `json:"extract,omitempty"`
	Compress *CompressOut `json:"compress,omitempty"`
}

// Facts.

type SizeIn struct {
	Path Name `json:"path"`
}

// SizeMessage counts a folder while it goes on.
type SizeMessage struct {
	Files   int64 `json:"files"`
	Folders int64 `json:"folders"`
	Bytes   int64 `json:"bytes"`
	Used    int64 `json:"used"`
	Unread  int64 `json:"unread"`
	Mounts  int64 `json:"mounts"`
	Done    bool  `json:"done,omitempty"`
	// At is the time of the count.
	At *time.Time `json:"at,omitempty"`
}

type ChecksumIn struct {
	Path  Name     `json:"path"`
	Kinds []string `json:"kinds,omitempty"` // sha256
}

type ChecksumMessage struct {
	Done     int64             `json:"done"`
	Total    int64             `json:"total"`
	Sums     map[string]string `json:"sums,omitempty"` // only at the end
	Modified *time.Time        `json:"modifiedAt,omitempty"`
}

// Exists is the present state of a remembered place.
type Exists struct {
	Path   Name   `json:"path"`
	Is     bool   `json:"is"`
	Folder bool   `json:"folder,omitempty"`
	Ident  string `json:"ident,omitempty"`
}
