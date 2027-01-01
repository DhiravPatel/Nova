package filapi

import (
	"strconv"

	"github.com/nova-desktop/nova/internal/fault"
)

// Bits changes some of the rights and leaves the others. Both are octal
// numbers as text, for example mode 0640 and mask 0777.
type Bits struct {
	Mode string `json:"mode"`
	Mask string `json:"mask"`
}

// Parse refuses everything but read, change and run for owner, group and
// others; folders may also hand on their group.
func (b *Bits) Parse(folder bool) (mode, mask uint32, err error) {
	if b == nil {
		return 0, 0, nil
	}
	m, err1 := strconv.ParseUint(b.Mode, 8, 16)
	k, err2 := strconv.ParseUint(b.Mask, 8, 16)
	most := uint64(0o777)
	if folder {
		most = 0o2777
	}
	if err1 != nil || err2 != nil || m&^most != 0 || k&^most != 0 || m&^k != 0 {
		return 0, 0, fault.Invalid("mode", "Choose who may read, change and run. Other rights are not set here.")
	}
	return uint32(m), uint32(k), nil
}

type RightsIn struct {
	Paths []Name `json:"paths"`
	// Inside also changes everything below the chosen folders.
	Inside bool   `json:"inside,omitempty"`
	Owner  string `json:"owner,omitempty"` // an existing account; empty: as it is
	Group  string `json:"group,omitempty"`
	File   *Bits  `json:"file,omitempty"`
	Folder *Bits  `json:"folder,omitempty"`
	// Everybody confirms that every account may change the files afterwards.
	Everybody bool `json:"everybody,omitempty"`
}

// Access is what one account can do with an item.
type Access struct {
	Account string `json:"account"`
	// Why: owner, group, others, list, root.
	Why    string `json:"why"`
	Read   bool   `json:"read"`
	Change bool   `json:"change"`
	Run    bool   `json:"run"`
	// Blocked: a folder above that the account may not enter.
	Blocked Name `json:"blocked,omitempty"`
	Server  bool `json:"webServer,omitempty"`
}

// Advice is the smallest change for a purpose.
type Advice struct {
	Purpose string `json:"purpose"` // read, write
	Account string `json:"account"`
	Already bool   `json:"already,omitempty"`
	Group   string `json:"group,omitempty"` // the group to give, empty: as it is
	// Instead is the group that loses its access by this.
	Instead string `json:"instead,omitempty"`
	File    *Bits  `json:"file,omitempty"`
	Folder  *Bits  `json:"folder,omitempty"`
	// Raised: this needs raised rights.
	Raised bool `json:"raised,omitempty"`
	// Blocked: this folder above has to be opened for passing through as well.
	Blocked       Name `json:"blocked,omitempty"`
	BlockedRaised bool `json:"blockedRaised,omitempty"`
}

type RightsPlanIn struct {
	RightsIn
	// Account is asked about in addition to the web servers.
	Account string `json:"account,omitempty"`
}

type RightsPlan struct {
	Files   int64 `json:"files"`
	Folders int64 `json:"folders"`
	Partial bool  `json:"partial,omitempty"`
	// Foreign items belong to other accounts, so they need raised rights.
	Foreign int64 `json:"foreign"`
	// Everybody: the wish opens the items to every account (FIL-11-E1).
	Everybody bool     `json:"everybody,omitempty"`
	Keys      []Name   `json:"keys"` // that would become unusable and stay as they are
	Access    []Access `json:"access"`
	Advice    []Advice `json:"advice"`
	// Groups and accounts that can be chosen without raised rights.
	Mine []string `json:"myGroups"`
}

type Owners struct {
	Accounts []string `json:"accounts"`
	Groups   []string `json:"groups"`
	Mine     []string `json:"myGroups"`
}

// OldRights is the state before a change, for the way back.
type OldRights struct {
	Path  Name   `json:"p"`
	Ident string `json:"i"`
	UID   uint32 `json:"u"`
	GID   uint32 `json:"g"`
	Mode  uint32 `json:"m"`
}

type RightsOut struct {
	Changed   int64  `json:"changed"`
	Same      int64  `json:"same"` // had these rights before
	Left      []Left `json:"left"`
	LeftCount int    `json:"leftCount"`
	Keys      []Name `json:"keys"`
	Stopped   bool   `json:"stopped,omitempty"`
	// The values of the first item, for the record.
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// RightsMessage: progress, groups of old values, and the result at the end.
type RightsMessage struct {
	Progress *Progress   `json:"progress,omitempty"`
	Old      []OldRights `json:"old,omitempty"`
	Out      *RightsOut  `json:"out,omitempty"`
}
