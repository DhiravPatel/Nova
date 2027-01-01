// Package prmapi holds the forms in which Core asks the Privileged Helper to
// change ordinary Linux accounts.
package prmapi

const (
	OpCreate = "prm.create"
	OpLock   = "prm.lock"
	OpUnlock = "prm.unlock"
	OpGroups = "prm.groups"
)

type CreateIn struct {
	Name string `json:"name"`
	Full string `json:"full"` // name of the person
}

type Created struct {
	Home string `json:"home"`
}

type LockIn struct {
	Account string `json:"account"`
}

// Locked: Until is the end that the account had before, as a day since 1970;
// 0 means none. Core gives it back with UnlockIn.
type Locked struct {
	Locked bool `json:"locked"` // false: it was locked already, and not by NOVA
	Until  int  `json:"until"`
}

type UnlockIn struct {
	Account string `json:"account"`
	Until   int    `json:"until"`
}

type GroupsIn struct {
	Account string `json:"account"`
	// Groups are all further groups that the account shall have.
	Groups []string `json:"groups"`
	// Strong says that the person has confirmed groups with full control.
	Strong bool `json:"strong"`
}

type Groups struct {
	Groups      []string `json:"groups"`
	FullControl []string `json:"fullControl"`
}
