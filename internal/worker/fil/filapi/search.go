package filapi

import (
	"time"

	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// SearchIn is the wish of FIL-10.
type SearchIn struct {
	Path Name   `json:"path"`
	Text string `json:"text,omitempty"`
	// Pattern: * and ? in names, a regular expression in contents.
	Pattern   bool `json:"pattern,omitempty"`
	MatchCase bool `json:"matchCase,omitempty"`
	// Inside also reads the files.
	Inside bool `json:"inside,omitempty"`
	// Kinds: folder, file, picture, document, code, archive, media, log.
	Kinds   []string   `json:"kinds,omitempty"`
	MinSize int64      `json:"minSize,omitempty"`
	MaxSize int64      `json:"maxSize,omitempty"`
	Since   *time.Time `json:"since,omitempty"`
	Until   *time.Time `json:"until,omitempty"`
	Owner   string     `json:"owner,omitempty"`
	// Include what is left out otherwise: dependencies, builds, versions.
	Include []string `json:"include,omitempty"`
	// Mounts also enters other disks. Core decides about it: a mount can lead
	// out of the places that a person may see.
	Mounts bool `json:"mounts,omitempty"`
}

// SearchLine is one matching line with its neighbours.
type SearchLine struct {
	Line int `json:"line"`
	// Col counts from 1, as editors do.
	Col  int    `json:"col"`
	Text string `json:"text"` // cut around the match
	// From and To mark the match in Text, in the units of JavaScript.
	From   int    `json:"from"`
	To     int    `json:"to"`
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

type SearchHit struct {
	Path     Name         `json:"path"`
	Kind     safefs.Kind  `json:"kind"`
	Size     int64        `json:"size"`
	Modified time.Time    `json:"modifiedAt"`
	Name     bool         `json:"inName,omitempty"`
	Lines    []SearchLine `json:"lines,omitempty"`
	Count    int          `json:"count,omitempty"` // matching lines, also those that are not sent
	// Binary: the text is in it, but there are no lines to show.
	Binary bool `json:"binary,omitempty"`
	// Secret: the values are hidden and were not searched.
	Secret bool `json:"secret,omitempty"`
}

// Skipped is a place where the search did not look.
type Skipped struct {
	Path Name   `json:"path"`
	Why  string `json:"why"` // access, system, network, disk, dependencies, builds, versions, large
}

type SearchState struct {
	Files int64 `json:"files"` // looked at
	Found int   `json:"found"`
}

type SearchEnd struct {
	SearchState
	Skipped []Skipped      `json:"skipped"` // the first 200
	Counts  map[string]int `json:"counts"`  // all, by reason
	// More: there are more hits than one answer holds.
	More bool `json:"more,omitempty"`
}

// SearchMessage holds one of its fields.
type SearchMessage struct {
	Hits  []SearchHit  `json:"hits,omitempty"`
	State *SearchState `json:"state,omitempty"`
	End   *SearchEnd   `json:"end,omitempty"`
}

// FindIn asks the index of names.
type FindIn struct {
	Text  string `json:"text"`
	Roots []Name `json:"roots"` // projects; the home folder is always part of it
	Limit int    `json:"limit"`
}

type FoundName struct {
	Path   Name `json:"path"`
	Folder bool `json:"folder,omitempty"`
}

type FindOut struct {
	Found []FoundName `json:"found"`
	// Building: the index is not ready yet.
	Building bool `json:"building,omitempty"`
}
