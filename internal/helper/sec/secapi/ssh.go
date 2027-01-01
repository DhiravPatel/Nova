package secapi

import (
	"net/netip"
	"time"
)

const (
	OpSSH      = "sec.ssh.read"
	OpSSHPlan  = "sec.ssh.plan"
	OpSSHSet   = "sec.ssh.set"
	OpKeys     = "sec.keys.list"
	OpKeyAdd   = "sec.keys.add"
	OpKeyDrop  = "sec.keys.drop"
	OpRefuse   = "sec.keys.refuse"
	OpAttempts = "sec.attempts"
)

// Use is a way in which an account came in, from the system's own records.
type Use struct {
	Account     string     `json:"account"`
	Method      string     `json:"method"` // publickey, password, keyboard-interactive, ...
	Fingerprint string     `json:"fingerprint,omitempty"`
	From        netip.Addr `json:"from"`
	Count       int        `json:"count"`
	First       time.Time  `json:"first"`
	Last        time.Time  `json:"last"`
}

// Choice is what a person decides about the SSH server.
type Choice struct {
	Passwords string `json:"passwords"` // allow or refuse
	Root      string `json:"root"`      // refuse, key or allow
	Methods   string `json:"methods"`   // compatible or modern
	// Except are accounts that may still use a password.
	Except []string `json:"except"`
	// RootFrom are networks from which root may come in with a key all the same.
	RootFrom []netip.Prefix `json:"rootFrom"`
}

// SSHAccount is one account that can sign in.
type SSHAccount struct {
	Name string `json:"name"`
	Full bool   `json:"full"` // can become root
	// Secret: it has a password that works.
	Secret bool `json:"secret"`
	// MayPassword: the SSH server takes a password from it.
	MayPassword bool `json:"mayPassword"`
	// MayEnter is false for root while root is refused.
	MayEnter bool       `json:"mayEnter"`
	Keys     int        `json:"keys"`
	ByKey    *time.Time `json:"byKey,omitempty"` // last time with a key that still counts
	ByWord   *time.Time `json:"byWord,omitempty"`
}

// SSHFile is a file with settings that is not the main one.
type SSHFile struct {
	Path string `json:"path"`
	// By is the provider's tool that writes it, if it is known.
	By   string   `json:"by,omitempty"`
	Sets []string `json:"sets"`
}

// SSH is the present state, as the SSH server itself reads its settings.
type SSH struct {
	Present   bool         `json:"present"`
	Ports     []int        `json:"ports"`
	Passwords string       `json:"passwords"`
	Root      string       `json:"root"`
	Methods   string       `json:"methods"`
	Own       *Choice      `json:"own,omitempty"` // what NOVA has written
	Accounts  []SSHAccount `json:"accounts"`
	Files     []SSHFile    `json:"files"`
	// KeysFrom is a program that gives the server further keys, which no list
	// can show.
	KeysFrom string `json:"keysFrom,omitempty"`
	// Steps is set if this server asks for several proofs one after the other.
	Steps string `json:"steps,omitempty"`
	// Agents are tools of providers that write keys or settings by themselves.
	Agents []string `json:"agents"`
	// Since is the beginning of the records.
	Since time.Time `json:"since"`
	Uses  []Use     `json:"uses"`
}

// SSHPlan says beforehand what new settings do.
type SSHPlan struct {
	Before Choice `json:"before"`
	After  Choice `json:"after"`
	// NoKey are accounts that sign in with a password and have no key.
	NoKey []string `json:"noKey"`
	// Silent are accounts with a password and no key that have not come in.
	Silent []string `json:"silent"`
	// Ways are the accounts with full control that are proven to get in
	// afterwards. Without any the change is refused.
	Ways []string `json:"ways"`
	// Overruled are accounts for which another file says something else.
	Overruled []string `json:"overruled"`
	// RootUsed: root has come in during the last 90 days and could not any more.
	RootUsed bool `json:"rootUsed"`
}

type SSHSet struct {
	Choice  Choice `json:"choice"`
	Minutes int    `json:"minutes,omitempty"`
}

type SSHWaiting struct {
	ID    string    `json:"id"`
	Until time.Time `json:"until"`
	Plan  SSHPlan   `json:"plan"`
}

// Place is one line in one file.
type Place struct {
	Account string `json:"account"`
	File    string `json:"file"`
	Line    int    `json:"line"`
	Comment string `json:"comment"`
	// Options are the limits in front of the key.
	Options []string `json:"options"`
	// Own: the line lies in NOVA's own section.
	Own bool `json:"own"`
	// Over: its end has passed.
	Over bool `json:"over"`
	// By is another tool that writes this file, so the key would return.
	By string `json:"by,omitempty"`
}

// Key is one key with all its places.
type Key struct {
	Fingerprint string `json:"fingerprint"`
	Kind        string `json:"kind"`
	Bits        int    `json:"bits"`
	// Weak: too short or of a kind that is no longer safe.
	Weak bool `json:"weak"`
	// Authority: it does not sign in itself but vouches for other keys.
	Authority bool    `json:"authority"`
	Refused   bool    `json:"refused"` // on the list of refused keys
	Places    []Place `json:"places"`
}

// Keys are all keys that the SSH server accepts.
type Keys struct {
	Keys     []Key    `json:"keys"`
	Unread   []string `json:"unread"` // files that could not be read
	KeysFrom string   `json:"keysFrom,omitempty"`
	Agents   []string `json:"agents"`
	// Listed: the SSH server looks at NOVA's list of refused keys.
	Listed bool      `json:"listed"`
	Since  time.Time `json:"since"`
	Uses   []Use     `json:"uses"`
	Cut    bool      `json:"cut"` // more keys than are shown
}

// KeyAdd writes one key into NOVA's section of an account.
type KeyAdd struct {
	Account string `json:"account"`
	Key     string `json:"key"`   // kind and data, without options
	Owner   string `json:"owner"` // becomes the comment
	// Limits
	From   []netip.Prefix `json:"from"`
	Until  *time.Time     `json:"until,omitempty"`
	Tunnel bool           `json:"tunnel"` // only for the way to NOVA
}

type KeyAdded struct {
	Fingerprint string `json:"fingerprint"`
	Kind        string `json:"kind"`
	Bits        int    `json:"bits"`
}

type KeyDrop struct {
	Account     string `json:"account"`
	Fingerprint string `json:"fingerprint"`
}

// Refuse puts a key on the list of refused keys, or takes it off.
type Refuse struct {
	Fingerprint string `json:"fingerprint"`
	On          bool   `json:"on"`
	Minutes     int    `json:"minutes,omitempty"`
}

// Refused: Waiting is set if the SSH server had to be told about the list
// first, which needs a confirmation like every change of its settings.
type Refused struct {
	Waiting *SSHWaiting `json:"waiting,omitempty"`
}

// AttemptsIn asks for what has happened since the last question.
type AttemptsIn struct {
	After string    `json:"after,omitempty"` // the mark of the last answer
	Since time.Time `json:"since"`
}

// Failure sums up the failed sign-ins of one address.
type Failure struct {
	From     netip.Addr  `json:"from"`
	At       []time.Time `json:"at"` // at most 60, the latest
	Accounts int         `json:"accounts"`
}

type Attempts struct {
	Mark     string    `json:"mark"`
	Failures []Failure `json:"failures"`
	Uses     []Use     `json:"uses"`
	Cut      bool      `json:"cut"`
}
