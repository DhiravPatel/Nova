// Package dbs holds the actions on databases of the closed list of the
// Privileged Helper (chapter 3.5 of the specification): find databases that
// run as services, admit an account of NOVA through their local entrance,
// install and remove one as a service, copy and read back one database.
//
// To read it in one go: ops.go (what is asked), look.go (what is found),
// child.go (how programs are called), admit.go and copies.go (what is done in
// a database), install.go with systems.go (packages, files and services). All
// commands and statements are in internal/db/recipe.
package dbs

import (
	"path/filepath"
	"sync"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/paths"
)

// Names of the operations.
const (
	OpLook    = "databases.look"
	OpAdmit   = "databases.admit"
	OpInstall = "databases.install" // stream of Step
	OpRemove  = "databases.remove"
	OpDump    = "databases.dump" // stream
	OpLoad    = "databases.load" // stream
)

type LookOut struct {
	Found []Found `json:"found"`
	// Partial is true if the size of a folder was not finished in time.
	Partial bool `json:"partial"`
	// Offers are the kinds that OpInstall takes on this server now.
	Offers []string `json:"offers"`
}

// Found is a database that runs, or could run, as a service.
type Found struct {
	Kind    string `json:"kind"`
	Version string `json:"version"`
	Unit    string `json:"unit"`
	Cluster string `json:"cluster,omitempty"` // "16/main" on Debian and Ubuntu
	Running bool   `json:"running"`
	Port    int    `json:"port"` // 0 if it opens none
	// Addresses it listens on; those of a stopped one are not known.
	Addresses []string `json:"addresses"`
	Open      bool     `json:"open"` // on more than this server
	Data      string   `json:"data"`
	Bytes     int64    `json:"bytes"` // -1 if not known
	// Installed: by NOVA, so OpRemove takes it.
	Installed bool `json:"installed"`
}

// Which names a running database. What it is gets looked up here again.
type Which struct {
	Kind string `json:"kind"`
	Port int    `json:"port"`
}

type AdmitIn struct {
	Which
	Account string `json:"account"` // begins with nova_
	// Verifier is for PostgreSQL, Password for MySQL and MariaDB.
	Verifier string `json:"verifier,omitempty"`
	Password string `json:"password,omitempty"`
	Rights   string `json:"rights"` // read, write, admin
}

type AdmitOut struct {
	Account string `json:"account"`
	// Databases on which reading or writing was granted (MySQL, MariaDB). New
	// ones are not among them until the account is admitted again.
	Databases []string `json:"databases"`
}

type InstallIn struct {
	Kind     string `json:"kind"`
	Port     int    `json:"port"` // on 127.0.0.1; there is no way to say another address
	Size     string `json:"size"`
	MemoryMB int    `json:"memoryMB"`
	Database string `json:"database,omitempty"` // not for Valkey and Redis
	User     string `json:"user"`
	Password string `json:"password"`
	// AdminPassword only for Valkey and Redis; the others are administered
	// through their local entrance, see OpAdmit.
	AdminPassword string `json:"adminPassword,omitempty"`
}

// Step is a message of OpInstall: packages, settings, start, account, done.
type Step struct {
	Step      string `json:"step"`
	Installed *Found `json:"installed,omitempty"`
}

type RemoveIn struct {
	Kind     string `json:"kind"`
	Data     bool   `json:"data"`
	Packages bool   `json:"packages"`
}

type RemoveOut struct {
	Data     bool `json:"data"`
	Packages bool `json:"packages"`
	// PackagesWhy tells why they stayed although they should go.
	PackagesWhy string `json:"packagesWhy,omitempty"`
}

// DumpIn asks for a copy of one database. As in the Engine Broker, only a
// result without a fault means that the copy is whole.
type DumpIn struct {
	Which
	Database string `json:"database,omitempty"`
	// Password of the account "default" of Valkey and Redis.
	Password  string `json:"password,omitempty"`
	Structure bool   `json:"structure,omitempty"`
}

// LoadIn reads a copy into the new database To. The helper sends one empty
// message when it is ready; then the bytes and the end of sending follow.
type LoadIn struct {
	Which
	To        string `json:"to"`
	Like      string `json:"like,omitempty"` // a present one, as in the broker
	Structure bool   `json:"structure,omitempty"`
}

type helper struct {
	note string     // file about what was installed
	one  sync.Mutex // installing and removing

	copies  sync.Mutex
	running int // copies with an account of their own
}

// Register adds the operations.
func Register(r *ops.Registry) {
	(&helper{note: filepath.Join(paths.FromEnv().State, "helper", "databases.json")}).register(r)
}

func (h *helper) register(r *ops.Registry) {
	ops.Handle(r, OpLook, h.look)
	ops.Handle(r, OpAdmit, h.admit)
	ops.Stream(r, OpInstall, h.install)
	ops.Handle(r, OpRemove, h.remove)
	ops.Stream(r, OpDump, h.dump)
	ops.Stream(r, OpLoad, h.load)
}

const words = "Read the database's own words in the details."

func badKind() error {
	return fault.New(422, "DBS-KIND", "This is not possible with this kind of database.", "Choose another way.")
}
