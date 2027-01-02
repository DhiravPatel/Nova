package updater

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"encoding/json"

	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/paths"
)

// Phases of an update, in the words of the life cycle "NOVA update".
const (
	Available = "available" // asked for, nothing done yet
	Prepared  = "prepared"  // fetched and checked, records copied
	Trial     = "trial"     // the new version reads a copy of the records
	Switching = "switching" // the exchange has begun; a power cut here leads back
	Watched   = "watched"
	Kept      = "kept"
	Returning = "returning"
	Returned  = "returned"
	Failed    = "failed" // stopped before anything was changed
)

// State is the present step of an update. It is on the disk before the step
// begins.
type State struct {
	ID        string    `json:"id"`
	Phase     string    `json:"phase"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Back      bool      `json:"back,omitempty"` // a person goes back to the version before
	Started   time.Time `json:"started"`
	Changed   time.Time `json:"changed"`
	WatchEnds time.Time `json:"watchEnds,omitzero"`
	WatchMin  int       `json:"watchMinutes"`
	Code      string    `json:"code,omitempty"`   // error of the specification
	Reason    string    `json:"reason,omitempty"` // for a person
	OldFile   string    `json:"oldFile,omitempty"`
	NewFile   string    `json:"newFile,omitempty"`
	Records   string    `json:"records,omitempty"` // copy from before the exchange
	DownMs    int64     `json:"downMs,omitempty"`  // how long the interface did not answer
	SeenBoots int       `json:"seenBoots,omitempty"`
	// Why and Lost belong to a way back (UPD-07). They stand here, because the
	// records that could keep them may be replaced by older ones.
	Why  string `json:"why,omitempty"`
	Lost *Loss  `json:"lost,omitempty"`
	// Tunnel closes every address except the SSH tunnel before the other
	// version starts.
	Tunnel bool `json:"tunnel,omitempty"`
	// After is a copy of the records from the moment of an automatic return.
	// It names what was withdrawn since the update.
	After string `json:"after,omitempty"`
	// Replaced is set before the records of an earlier time are put in place.
	// They say nothing about what was withdrawn since.
	Replaced bool `json:"replaced,omitempty"`
}

func (s State) Over() bool {
	switch s.Phase {
	case Kept, Returned, Failed, "":
		return true
	}
	return false
}

// Previous is the stored version before the present one (UPD-R5).
type Previous struct {
	Version string    `json:"version"`
	File    string    `json:"file"`
	Records string    `json:"records"`
	Until   time.Time `json:"until"`       // the way back ends here
	At      time.Time `json:"at,omitzero"` // age of Records
}

// Status is what Core and the interface may know. It holds no secret.
type Status struct {
	Share         int       `json:"share"` // this server's place from 0 to 99, for steps of a release
	VersionsAt    time.Time `json:"versionsAt,omitzero"`
	NoticesAt     time.Time `json:"noticesAt,omitzero"`
	VersionsError string    `json:"versionsError,omitempty"`
	NoticesError  string    `json:"noticesError,omitempty"`
	TriedAt       time.Time `json:"triedAt,omitzero"`
	SeenVersions  Seen      `json:"seenVersions"`
	SeenNotices   Seen      `json:"seenNotices"`
	List          *List     `json:"list,omitempty"`
	Notices       *Notices  `json:"notices,omitempty"`
	Previous      *Previous `json:"previous,omitempty"`
	// Earlier are the versions before Previous, newest first (UPD-07).
	Earlier []Previous `json:"earlier,omitempty"`
	// Sums are size and checksum of the stored packages, out of the signed
	// list from which they came. A list names old versions no longer one day.
	Sums        map[string]Package `json:"sums,omitempty"`
	VersionsKey string             `json:"versionsKey,omitempty"` // an announced replacement
	NoticesKey  string             `json:"noticesKey,omitempty"`
}

// Dir is the Updater's own folder. Only root writes there.
func Dir(d paths.Dirs) string { return filepath.Join(d.State, "updater") }

func file(d paths.Dirs, name string) string { return filepath.Join(Dir(d), name) }

func load[T any](path string) (v T, err error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return v, nil
	}
	if err != nil {
		return v, err
	}
	return v, json.Unmarshal(b, &v)
}

func LoadState(d paths.Dirs) (State, error)   { return load[State](file(d, "state.json")) }
func LoadStatus(d paths.Dirs) (Status, error) { return load[Status](file(d, "status.json")) }

func (s *State) save(d paths.Dirs) error {
	s.Changed = time.Now().UTC()
	return install.WriteJSON(file(d, "state.json"), s, 0o644)
}

func (s *Status) save(d paths.Dirs) error {
	return install.WriteJSON(file(d, "status.json"), s, 0o644)
}

// Task is what the helper or the console asks of the Updater.
type Task struct {
	Do       string `json:"do"` // install, back, look
	Version  string `json:"version"`
	WatchMin int    `json:"watchMinutes"`
	// Records chooses for a way back: Translated, OfThen, or "" for
	// translated where possible.
	Records string `json:"records,omitempty"`
	Why     string `json:"why,omitempty"`
	// Tunnel limits NOVA to the SSH tunnel before the earlier version starts,
	// because it has a hole that is being attacked (UPD-07-E2).
	Tunnel bool `json:"tunnel,omitempty"`
}

func SaveTask(d paths.Dirs, t Task) error {
	if err := os.MkdirAll(Dir(d), 0o755); err != nil {
		return err
	}
	return install.WriteJSON(file(d, "task.json"), t, 0o644)
}
