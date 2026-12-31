package api

import "github.com/nova-desktop/nova/internal/db/recipe"

// Operations for databases in containers.
const (
	OpDbOffer   = "databases.offer"
	OpDbLook    = "databases.look"
	OpDbInstall = "databases.install" // stream
	OpDbRemove  = "databases.remove"
	OpDbDump    = "databases.dump" // stream
	OpDbLoad    = "databases.load" // stream
)

// Labels of what NOVA installed.
const (
	LabelDatabase = "app.nova.database" // the name
	LabelKind     = "app.nova.kind"
	LabelVersion  = "app.nova.version"
	LabelProject  = "org.nova.project"
	// LabelMade marks one installation, so that a failed one takes back only
	// what it made itself.
	LabelMade = "app.nova.made"
	DbPrefix  = "nova-db-" // of the container and its volume
)

type DbOffer struct {
	recipe.Image
	Support string `json:"support"` // supported, ending (within a year), ended
}

type DbLookIn struct {
	Engine string `json:"engine"`
}

// DbFound is a container that is a database, running or not.
type DbFound struct {
	Ref
	Image   string `json:"image"`
	Kind    string `json:"kind"`
	Version string `json:"version"` // "" if it does not say
	Running bool   `json:"running"`
	Inside  int    `json:"inside"` // port in the container
	// Ports are the published ones of Inside. An address such as 0.0.0.0 is
	// open to everybody. For a stopped one they are those that it will have;
	// port 0 is one that the engine chooses at the start.
	Ports []Port `json:"ports"`
	// Inner are its own addresses in the engine's networks, while it runs.
	Inner   []string `json:"inner"`
	Project string   `json:"project,omitempty"` // of Compose, or of NOVA
	Service string   `json:"service,omitempty"`
	Folder  string   `json:"folder,omitempty"`
	// Installed is the name of a database that NOVA installed.
	Installed string  `json:"installed,omitempty"`
	Health    string  `json:"health,omitempty"`
	Mounts    []Mount `json:"mounts"`
	// Access names the variables that hold access data, never their values.
	Access []string `json:"access"`
}

type DbInstallIn struct {
	Engine   string `json:"engine"`
	Kind     string `json:"kind"`
	Version  string `json:"version"`
	Name     string `json:"name"`
	Port     int    `json:"port"` // on 127.0.0.1; there is no way to say another address
	Size     string `json:"size"`
	MemoryMB int    `json:"memoryMB"`
	// AdminPassword belongs to the account with all rights, Password to User,
	// who gets Database.
	AdminPassword string `json:"adminPassword"`
	Database      string `json:"database,omitempty"` // not for Valkey and Redis
	User          string `json:"user"`
	Password      string `json:"password"`
	Project       string `json:"project,omitempty"`
	Rules         Rules  `json:"rules"`
}

// DbStep is a message of OpDbInstall: pull (with bytes), create, start, wait,
// account, and at last done with the result.
type DbStep struct {
	Step      string       `json:"step"`
	Done      int64        `json:"done,omitempty"`
	Total     int64        `json:"total,omitempty"`
	Installed *DbInstalled `json:"installed,omitempty"`
}

type DbInstalled struct {
	Ref
	Volume  string `json:"volume"`
	Image   string `json:"image"` // with its digest
	Version string `json:"version"`
	Port    int    `json:"port"`
	Admin   string `json:"admin"` // account of AdminPassword
}

// DbRemoveIn names what NOVA installed. Container and volume are looked up by
// this name; what is gone already is no error.
type DbRemoveIn struct {
	Engine string `json:"engine"`
	Name   string `json:"name"` // as it was installed, without prefix
	Data   bool   `json:"data"`
}

// DbRemoved tells what was there and was removed.
type DbRemoved struct {
	Container bool `json:"container"`
	Data      bool `json:"data"`
}

// DbDumpIn asks for a copy of one database. Its bytes are the frames of the
// stream. Only a result without a fault means that the copy is whole: a cut
// stream ends without any result.
type DbDumpIn struct {
	Ref
	recipe.Access
	Database  string `json:"database,omitempty"` // not for Valkey and Redis
	Structure bool   `json:"structure,omitempty"`
}

// DbLoadIn reads a copy into the database To, which must not exist. The broker
// sends one empty message when it is ready; then the bytes follow and the end
// of sending. Without that end nothing is kept.
type DbLoadIn struct {
	Ref
	recipe.Access
	From      string `json:"from,omitempty"` // its name in the copy (MongoDB)
	To        string `json:"to"`
	Like      string `json:"like,omitempty"` // a present one: owner, character set and (MySQL, MariaDB) the rights of its accounts
	Structure bool   `json:"structure,omitempty"`
}
