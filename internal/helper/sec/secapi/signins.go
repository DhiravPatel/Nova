package secapi

import (
	"net/netip"
	"time"
)

const (
	// OpSignins reads the system's sign-in records: SSH, the console and the
	// use of raised rights (SEC-07).
	OpSignins = "sec.signins.read"
	// OpGaps looks for times without any record.
	OpGaps = "sec.signins.gaps"
)

// Kinds of sign-ins.
const (
	ViaSSH     = "ssh"
	ViaConsole = "console"
	ViaRaise   = "raise" // sudo and su
)

// SigninsIn: After is the mark of the answer before, or Since a time.
type SigninsIn struct {
	After string    `json:"after,omitempty"`
	Since time.Time `json:"since"`
}

// Signin is one sign-in. Words that somebody typed behind a command are never
// part of it, because they can hold a password.
type Signin struct {
	// Ref joins a beginning with its end.
	Ref         string     `json:"ref"`
	Kind        string     `json:"kind"`
	At          time.Time  `json:"at"`
	Account     string     `json:"account"`
	As          string     `json:"as,omitempty"` // whose rights were taken
	From        netip.Addr `json:"from"`
	Method      string     `json:"method,omitempty"`
	Fingerprint string     `json:"fingerprint,omitempty"`
	Program     string     `json:"program,omitempty"`
	TTY         string     `json:"tty,omitempty"`
	Failed      bool       `json:"failed,omitempty"`
}

type Ended struct {
	Ref string    `json:"ref"`
	At  time.Time `json:"at"`
}

// Tried are failures at the SSH server, summed up by origin and day.
type Tried struct {
	Day      string     `json:"day"`
	From     netip.Addr `json:"from"`
	Count    int        `json:"count"`
	Accounts int        `json:"accounts"`
}

type Signins struct {
	Signins []Signin `json:"signins"`
	Ended   []Ended  `json:"ended"`
	Tried   []Tried  `json:"tried"`
	Mark    string   `json:"mark"`
	Cut     bool     `json:"cut"` // there were more than could be read
}

// Span is a time in which there should be records.
type Span struct {
	From time.Time `json:"from"`
	To   time.Time `json:"to"`
}

type GapsIn struct {
	Spans []Span `json:"spans"`
}

type Gaps struct {
	// Empty are the spans without any record.
	Empty []Span `json:"empty"`
	// Since is the oldest record. Lasting is false if the records end with
	// every stop of the server.
	Since   time.Time `json:"since"`
	Lasting bool      `json:"lasting"`
}
