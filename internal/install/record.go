package install

import (
	"errors"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/nova-desktop/nova/internal/paths"
)

// Item is one thing that the installation created.
type Item struct {
	Kind   string    `json:"kind"` // package, source, file, folder, account, membership, unit
	Name   string    `json:"name"`
	SHA256 string    `json:"sha256,omitempty"`
	At     time.Time `json:"at"`
	Gone   bool      `json:"gone,omitempty"` // removed by an unfinished removal
}

type Change struct {
	Version string    `json:"version"`
	From    string    `json:"from,omitempty"`
	At      time.Time `json:"at"`
	By      string    `json:"by"`
}

// Record is the install record. Repair and removal read it and nothing else.
type Record struct {
	Version       string    `json:"version"`
	Channel       string    `json:"channel"`
	By            string    `json:"by"`
	At            time.Time `json:"at"`
	PackageSHA256 string    `json:"packageSha256,omitempty"`
	ScriptVersion string    `json:"scriptVersion,omitempty"`
	ScriptSHA256  string    `json:"scriptSha256,omitempty"`
	Check         *Report   `json:"check,omitempty"` // the machine on the first day
	Items         []Item    `json:"items"`
	History       []Change  `json:"history"`
	Removing      string    `json:"removing,omitempty"` // what to do with the data, while a removal runs
}

func RecordPath(d paths.Dirs) string { return filepath.Join(d.State, "install.json") }

// LoadRecord returns nil without an error if there is none.
func LoadRecord(d paths.Dirs) (*Record, error) {
	var r Record
	err := readJSON(RecordPath(d), &r)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (r *Record) Save(d paths.Dirs) error { return WriteJSON(RecordPath(d), r, 0o644) }

func (r *Record) find(kind, name string) *Item {
	for i := range r.Items {
		if r.Items[i].Kind == kind && r.Items[i].Name == name {
			return &r.Items[i]
		}
	}
	return nil
}

// Add notes something that was just created, once.
func (r *Record) Add(kind, name, sum string) {
	if it := r.find(kind, name); it != nil {
		it.SHA256, it.Gone = sum, false
		return
	}
	r.Items = append(r.Items, Item{Kind: kind, Name: name, SHA256: sum, At: time.Now().UTC().Truncate(time.Second)})
}

// Has tells whether something was created by NOVA and is still there.
func (r *Record) Has(kind, name string) bool {
	it := r.find(kind, name)
	return it != nil && !it.Gone
}

func (r *Record) Left(kind string) (out []string) {
	for _, it := range r.Items {
		if it.Kind == kind && !it.Gone {
			out = append(out, it.Name)
		}
	}
	return out
}

// keepFiles replaces the list of files with that of the present version.
func (r *Record) keepFiles(files []File) {
	have := map[string]bool{}
	for _, f := range files {
		have[f.Path] = true
		r.Add("file", f.Path, f.SHA256)
	}
	out := r.Items[:0]
	for _, it := range r.Items {
		if it.Kind != "file" || have[it.Name] {
			out = append(out, it)
		}
	}
	r.Items = out
}
