// Package protapi holds the shapes of the three actions of the Privileged
// Helper for files: read one protected file, write one, and change owner and
// mode of chosen items.
package protapi

import "time"

const (
	OpRead     = "fil.protected-read"
	OpWrite    = "fil.protected-write"
	OpVersions = "fil.protected-versions"
	OpRestore  = "fil.protected-restore"
	OpRights   = "fil.rights"
	OpBack     = "fil.rights-back"

	// Most is the largest file.
	Most = 5 << 20
)

type ReadIn struct {
	Path string `json:"path"`
}

type File struct {
	// Path is the real one, without links. Only this one can be written.
	Path     string    `json:"path"`
	Content  []byte    `json:"content"`
	Version  string    `json:"version"`
	Size     int64     `json:"size"`
	Modified time.Time `json:"modifiedAt"`
	Mode     string    `json:"mode"`
	Owner    string    `json:"owner"`
	Group    string    `json:"group"`
	About
}

// About says what NOVA knows about a place.
type About struct {
	// Checker names the program that tests the content, or is empty.
	Checker string `json:"checker,omitempty"`
	// Special: a mistake here could lock everybody out, so the test cannot be
	// left out.
	Special string `json:"special,omitempty"` // sudo, ssh, start
	// Service can take over the new settings.
	Service string `json:"service,omitempty"`
	// Package owns the file, so that an update may ask about changes.
	Package string `json:"package,omitempty"`
	// Beside is a place for additions that no update touches.
	Beside string `json:"beside,omitempty"`
}

type WriteIn struct {
	Path    string `json:"path"`
	Version string `json:"version"` // on which the text is based
	Content []byte `json:"content"`
	// Unchecked leaves out the test, where that is allowed.
	Unchecked bool   `json:"unchecked,omitempty"`
	Reason    string `json:"reason"`
	By        string `json:"by"` // name of the person, for the list of versions
	Keep      int    `json:"keep"`
}

type Written struct {
	Path    string `json:"path"`
	Version string `json:"version"`
	Size    int64  `json:"size"`
	// Kept is the version that was there before.
	Kept    string `json:"kept"`
	Checked string `json:"checked,omitempty"` // name of the program that tested it
	Same    bool   `json:"same,omitempty"`
	About
	// Diff is for the record. Secrets are hidden in it.
	Diff string `json:"diff"`
}

type Kept struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"` // when it was replaced
	By      string    `json:"by"`
	Reason  string    `json:"reason"` // of the change that replaced it
	Size    int64     `json:"size"`
	Version string    `json:"version"`
}

type RestoreIn struct {
	Path    string `json:"path"`
	ID      string `json:"id"`
	Version string `json:"version"` // of the present file
	Reason  string `json:"reason"`
	By      string `json:"by"`
	Keep    int    `json:"keep"`
}
