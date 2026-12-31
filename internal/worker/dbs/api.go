// Package dbs is the part of databases that works with files of a person:
// databases of SQLite (DBS-21) and the step files of projects.
package dbs

import (
	"time"

	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Operations for files of SQLite. Sessions are databases.session and
// databases.test, as in the part `nova data`.
const (
	OpFileLook   = "databases.file.look"
	OpFileCheck  = "databases.file.check"  // reads the whole file
	OpFileCopy   = "databases.file.copy"   // one consistent moment
	OpFileRescue = "databases.file.rescue" // what a damaged file still gives
	OpFilesFind  = "databases.files.find"
)

type FileIn struct {
	Path safefs.Name `json:"path"`
}

type FileLook struct {
	Path     safefs.Name `json:"path"` // of the file itself, if a link was given
	Size     int64       `json:"size"`
	Modified time.Time   `json:"modifiedAt"`
	Owner    string      `json:"owner"`
	Writable bool        `json:"writable"` // for this account
	// Version is that of the SQLite which wrote last, for example "3.45.1".
	Version  string `json:"version,omitempty"`
	PageSize int64  `json:"pageSize,omitempty"`
	Pages    int64  `json:"pages,omitempty"`
	Journal  string `json:"journal,omitempty"` // "wal" or "rollback"
	// Companions are the endings of the files beside it: -wal, -shm, -journal.
	Companions []string `json:"companions"`
	// CompanionsMissing: changes go into a log first, and there is none. That
	// is right after the application has closed the file. If the file was
	// copied while the application ran, the newest changes are missing.
	CompanionsMissing bool `json:"companionsMissing,omitempty"`
	// Unsettled: a change was interrupted, or one is being made right now.
	Unsettled bool `json:"unsettled,omitempty"`
	Network   bool `json:"network,omitempty"` // locks may not work there
	Busy      bool `json:"busy,omitempty"`    // the application holds it, so no look inside was possible
	Damaged   bool `json:"damaged,omitempty"` // found without reading everything
	// NotADatabase: SQLite does not know the file. Encrypted: probably because
	// it is encrypted.
	NotADatabase bool `json:"notADatabase,omitempty"`
	Encrypted    bool `json:"encrypted,omitempty"`
}

type FileCheck struct {
	OK    bool     `json:"ok"`
	Lines []string `json:"lines"` // at most 100, in the words of SQLite
}

type FileTo struct {
	Path safefs.Name `json:"path"`
	To   safefs.Name `json:"to"` // must not exist
}

type FileMade struct {
	Path safefs.Name `json:"path"`
	Size int64       `json:"size"`
}

type FileRescued struct {
	FileMade
	// Tables: the table “lost_and_found” holds rows of which nobody knows any
	// more to which table they belong. It is only there if there are some.
	Tables []RescuedTable `json:"tables"`
	// Left are the names of tables, indexes, views and triggers that could not
	// be made again.
	Left []string `json:"left"`
}

type RescuedTable struct {
	Name string `json:"name"`
	Rows int64  `json:"rows"`
	Lost int64  `json:"lost"` // -1: some are missing, but nobody knows how many
}

type FindIn struct {
	Folders []safefs.Name `json:"folders"` // absolute
}

type Found struct {
	Files []FoundFile `json:"files"`
	Cut   bool        `json:"cut"` // time or number was not enough for everything
}

type FoundFile struct {
	Path     safefs.Name `json:"path"`
	Size     int64       `json:"size"`
	Modified time.Time   `json:"modifiedAt"`
	// Copy: the file or a folder above it is named like a backup.
	Copy bool `json:"copy,omitempty"`
}
