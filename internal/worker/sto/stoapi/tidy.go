package stoapi

import "time"

// Operations of the Session Worker for the guided clean-up (STO-03).
const (
	OpTidy    = "sto.tidy"
	OpTidyRun = "sto.tidy-run"
)

// The levels differ by what happens if one was wrong. Each holds the ones
// before it.
const (
	Harmless = "harmless" // is made again by itself
	Sensible = "sensible" // costs something
	Thorough = "thorough" // needs a decision for each entry
)

var Levels = []string{Harmless, Sensible, Thorough}

type TidyIn struct {
	Mount Name   `json:"mount"`
	Level string `json:"level"`
	// Projects are folders that nothing is taken from.
	Projects []Name `json:"projects"`
}

// Spare is something that could go, or that takes much space and stays.
type Spare struct {
	// Gain has the further kinds forgotten, newLarge, projectLogs, packages.
	Gain
	Level string `json:"level"`
	// Stays says why it is only shown: new, project, packages.
	Stays string `json:"stays,omitempty"`
	// Owner is the account that a file belongs to.
	Owner   string    `json:"owner,omitempty"`
	Changed time.Time `json:"changedAt,omitzero"`
	// Read is missing where the disk does not note when a file was read.
	Read time.Time `json:"readAt,omitzero"`
}

type Tidy struct {
	Items []Spare `json:"items"`
	// Partly: there was not enough time to look everywhere.
	Partly bool `json:"partly,omitempty"`
}

type TidyRunIn struct {
	TidyIn
	IDs []string `json:"ids"`
}
