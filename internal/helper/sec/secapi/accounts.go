package secapi

import "time"

// OpAccounts reads the accounts of the server and the rules for raising
// rights (SEC-12). It changes nothing.
const OpAccounts = "sec.accounts.read"

// Kinds of accounts.
const (
	KindRoot    = "root"
	KindPerson  = "person"
	KindService = "service"
	KindNova    = "nova"
)

// Account is one Linux account. Its password is never part of an answer, only
// whether there is one.
type Account struct {
	Name string `json:"name"`
	UID  int    `json:"uid"`
	Kind string `json:"kind"`
	Full string `json:"full"` // name of the person, from the comment field
	Home string `json:"home"`
	// Shell and Login: Login is false if the shell lets nobody in.
	Shell string `json:"shell"`
	Login bool   `json:"login"`
	// Password: set, none (nobody can sign in with one), empty (no password is
	// asked for) or unknown.
	Password string     `json:"password"`
	Changed  *time.Time `json:"changed,omitempty"` // the day of the last change
	// Ended: the account has passed its end and lets nobody in. Locked: NOVA
	// did that.
	Ended  bool     `json:"ended"`
	Locked bool     `json:"locked"`
	Groups []string `json:"groups"`
	// Strong are the reasons why it has full control, as the sign-in of NOVA
	// uses them: uid, group:docker, owns:/etc, sudo, sudo-without-password.
	Strong []string `json:"strong"`
	// Standard is the provider whose images bring this account.
	Standard string `json:"standard,omitempty"`
	Running  int    `json:"running"` // programs of this account
}

// Command is one thing that a rule permits.
type Command struct {
	Text string `json:"text"` // ALL, or the path with its words
	// Except: the rule takes this one out again.
	Except bool `json:"except,omitempty"`
	// Root says why the command gives full control all the same: starts (it can
	// start other programs), writes (it can write any file), pattern (its words
	// are open), writable (the account can replace the program), folder (every
	// program of a folder) or edit (a file that decides about rights).
	Root string `json:"root,omitempty"`
}

// Rule is one rule for raising rights, with its names resolved.
type Rule struct {
	// Kind and Name say whom it is for: user, group, everyone or other.
	Kind string `json:"kind"`
	Name string `json:"name"`
	Not  bool   `json:"not,omitempty"` // everybody of this list but not this one
	// Missing: no account or group of this name exists on the server
	// (SEC-12-E1).
	Missing bool `json:"missing"`
	// Accounts are the accounts that it reaches.
	Accounts []string `json:"accounts"`
	// As are the accounts whose rights it gives; empty means root.
	As       []string  `json:"as"`
	Commands []Command `json:"commands"`
	Free     bool      `json:"free"` // no password is asked for
	// All: every command as root. Root: full control, openly or not.
	All  bool `json:"all"`
	Root bool `json:"root"`
	// Elsewhere: it is limited to another server and does nothing here.
	Hosts []string `json:"hosts"`
	// Files are where the name stands. Empty if it was not found.
	Files []string `json:"files"`
}

// Accounts is the whole answer.
type Accounts struct {
	Accounts []Account `json:"accounts"`
	Rules    []Rule    `json:"rules"`
	// RulesProblem: the rules could not be read, so nothing is claimed about
	// them.
	RulesProblem string `json:"rulesProblem,omitempty"`
	// Files are all files with rules.
	Files []string `json:"files"`
}
