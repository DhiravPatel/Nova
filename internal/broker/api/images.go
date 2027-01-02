package api

import "github.com/nova-desktop/nova/internal/broker/looker"

// Images and registries (CTR-12 to 17).
const (
	OpImages      = "images.list"
	OpImageLook   = "images.look" // asks the registry, fetches nothing
	OpImageLayers = "images.layers"
	OpImagePull   = "images.pull"  // stream of PullStep
	OpImagePush   = "images.push"  // stream of PullStep
	OpImageMake   = "images.build" // stream: the source, then release.News
	OpImageName   = "images.name"
	OpImageDrop   = "images.remove"
	OpLogin       = "registries.try"
)

// Login opens a registry for one transfer. The broker forgets it afterwards.
type Login struct {
	Registry string `json:"registry"` // docker.io, ghcr.io, registry.example.com:5000
	User     string `json:"user"`
	Password string `json:"password"`
}

type User struct {
	Ref
	Running bool `json:"running"`
	// Project is the name of its stack.
	Project string `json:"project,omitempty"`
	Folder  string `json:"folder,omitempty"`
}

type Image struct {
	ID string `json:"id"`
	// Names are tags, Digests names with a fingerprint.
	Names     []string `json:"names"`
	Digests   []string `json:"digests"`
	Size      int64    `json:"size"`
	Shared    int64    `json:"shared"` // with other images; -1: not known
	CreatedAt string   `json:"createdAt"`
	Users     []User   `json:"users"`
	// Release: the Deployment Center keeps it for going back.
	Release *Release          `json:"release,omitempty"`
	Labels  map[string]string `json:"labels,omitempty"` // only those of NOVA
	// Page is where the publisher writes what is new.
	Page string `json:"page,omitempty"`
}

type ImagesIn struct {
	Engine string `json:"engine"`
}

type ImagesOut struct {
	Images []Image `json:"images"`
	// Total is the room that all take together, layers counted once.
	Total int64 `json:"total"`
	// Store is the store of the builder.
	Store     int64 `json:"store"`
	StoreFree int64 `json:"storeFree"` // what could go
	Free      int64 `json:"free"`      // room on the disk, 0: not known
}

type ImageLookIn struct {
	Engine string `json:"engine"`
	Image  string `json:"image"`
	Login  *Login `json:"login,omitempty"`
	Rules  Rules  `json:"rules"`
}

type ImageLookOut struct {
	Name      string   `json:"name"` // in full
	Digest    string   `json:"digest"`
	Platforms []string `json:"platforms"` // linux/arm64
	Server    string   `json:"server"`
	Fits      bool     `json:"fits"`
	// Have is the image that this name means on the server now.
	Have       string `json:"have,omitempty"`
	HaveDigest string `json:"haveDigest,omitempty"`
	Same       bool   `json:"same,omitempty"`
}

type PullIn struct {
	Engine   string `json:"engine"`
	Image    string `json:"image"`
	Platform string `json:"platform,omitempty"`
	Login    *Login `json:"login,omitempty"`
	Rules    Rules  `json:"rules"`
}

type PullStep struct {
	Done  int64 `json:"done,omitempty"`
	Total int64 `json:"total,omitempty"`
	// Layers that are ready, and all.
	Ready  int     `json:"ready,omitempty"`
	Layers int     `json:"layers,omitempty"`
	Pulled *Pulled `json:"pulled,omitempty"` // the last message
}

type Pulled struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Digest string `json:"digest"` // name@sha256:…, "" if the registry gave none
	Size   int64  `json:"size"`
	// Before is the image that the name meant until now, if it was another one.
	Before       string `json:"before,omitempty"`
	BeforeDigest string `json:"beforeDigest,omitempty"`
	Same         bool   `json:"same,omitempty"` // it was here already
}

type PushIn struct {
	Engine string `json:"engine"`
	ID     string `json:"id"`
	Name   string `json:"name"` // with the registry
	Login  *Login `json:"login,omitempty"`
}

type Layer struct {
	Command string `json:"command"`
	Size    int64  `json:"size"`
	At      string `json:"at,omitempty"`
}

type LayersOut struct {
	Layers []Layer `json:"layers"`
	Arch   string  `json:"arch"`
	User   string  `json:"user"`
}

type ImageRef struct {
	Engine string `json:"engine"`
	ID     string `json:"id"`
}

type NameIn struct {
	ImageRef
	Add    string `json:"add,omitempty"`
	Remove string `json:"remove,omitempty"`
}

type DropIn struct {
	ImageRef
	// Names are those that the person saw. With another one it stays.
	Names []string `json:"names"`
}

type DropOut struct {
	Freed int64 `json:"freed"`
}

// BuildIn builds an image for a project. The source follows as an archive.
type BuildIn struct {
	Engine  string            `json:"engine"`
	Name    string            `json:"name"`
	Dir     string            `json:"dir,omitempty"` // in the archive
	File    string            `json:"file"`
	Target  string            `json:"target,omitempty"`
	Args    map[string]string `json:"args,omitempty"`
	Secrets map[string]string `json:"secrets,omitempty"` // for RUN --mount=type=secret,id=…
	Labels  map[string]string `json:"labels,omitempty"`
	Logins  []Login           `json:"logins,omitempty"` // for the images it begins with
	Fresh   bool              `json:"fresh,omitempty"`
	// Anyway: files that look like secrets may go into the image.
	Anyway   bool  `json:"anyway,omitempty"`
	MemoryMB int   `json:"memoryMB"`
	LimitSec int   `json:"limitSec"`
	Size     int64 `json:"size"`
}

type LoginIn struct {
	Engine string `json:"engine"`
	Login
}

// ---- Volumes (CTR-18, CTR-19) ------------------------------------------------

const (
	OpVolumes      = "volumes.list"
	OpVolumeSee    = "volumes.see" // what is in them
	OpVolumeMake   = "volumes.create"
	OpVolumeDrop   = "volumes.remove"
	OpVolumeCopy   = "volumes.copy"
	OpVolumeFiles  = "volumes.files" // look and change
	OpVolumeRead   = "volumes.read"  // stream: looker.Out, then the bytes
	OpVolumeWrite  = "volumes.write" // stream: the bytes, then looker.Out
	OpVolumeClosed = "volumes.close"
	OpVolumePack   = "volumes.pack"   // stream: looker.Out, then a tar archive of everything
	OpVolumeUnpack = "volumes.unpack" // stream: a tar archive, then looker.Out; makes the volume
)

type Volume struct {
	Name     string `json:"name"`
	Driver   string `json:"driver"`
	Kind     string `json:"kind"` // local, folder, network, other
	Place    string `json:"place,omitempty"`
	Nameless bool   `json:"nameless,omitempty"`
	Size     int64  `json:"size"` // -1: not known
	At       string `json:"at"`   // made
	Project  string `json:"project,omitempty"`
	// Owner is the identity of the project for which NOVA made it.
	Owner    string            `json:"owner,omitempty"`
	Release  *Release          `json:"release,omitempty"`
	Database string            `json:"database,omitempty"` // that NOVA installed
	Labels   map[string]string `json:"labels"`
	Users    []User            `json:"users"`
}

type VolumesOut struct {
	Volumes []Volume `json:"volumes"`
}

type VolumesIn struct {
	Engine string   `json:"engine"`
	Names  []string `json:"names,omitempty"`
	// Sizes: count them, which takes the engine a while.
	Sizes bool `json:"sizes,omitempty"`
}

type VolumeMakeIn struct {
	Engine string `json:"engine"`
	Name   string `json:"name"`
	// Folder of the server that the volume shows; empty for an ordinary one.
	Folder  string `json:"folder,omitempty"`
	Project string `json:"project,omitempty"` // its identity
	Rules   Rules  `json:"rules"`
	Who     Who    `json:"who"`
}

type VolumeIn struct {
	Engine string `json:"engine"`
	Name   string `json:"name"`
}

type VolumeCopyIn struct {
	VolumeIn
	To      string `json:"to"` // must not exist
	Project string `json:"project,omitempty"`
	// Stopped is how Core says that it has ended what writes there. A database
	// that runs is never copied this way.
	Running bool `json:"running,omitempty"`
	// Same: the copy belongs to the same stack as the original, so that the
	// stack can go on with it (APP-03).
	Same bool `json:"same,omitempty"`
}

// VolumeUnpackIn makes a volume from an archive of volumes.pack. It belongs to a
// stack, or to none without Stack and Key.
type VolumeUnpackIn struct {
	VolumeIn
	Stack   string `json:"stack,omitempty"`
	Key     string `json:"key,omitempty"` // its name in the file of the stack
	Project string `json:"project,omitempty"`
}

type FilesIn struct {
	VolumeIn
	Write bool   `json:"write,omitempty"`
	Op    string `json:"op"` // list, folder, rename, remove, undo
	looker.In
}

type FilesOut struct {
	looker.Out
	// Owners are names of accounts inside the container that uses the volume.
	Owners map[uint32]string `json:"owners,omitempty"`
	Groups map[uint32]string `json:"groups,omitempty"`
	// Database names a running one that works with these files: only reading.
	Database string `json:"database,omitempty"`
}

// ---- Networks (CTR-20) --------------------------------------------------------

const (
	OpNetworks    = "networks.list"
	OpNetworkMake = "networks.create"
	OpNetworkDrop = "networks.remove"
	OpNetworkJoin = "networks.connect"
	OpNetworkTest = "networks.test"
)

type Net struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Driver   string   `json:"driver"`
	Internal bool     `json:"internal,omitempty"`
	Ranges   []string `json:"ranges"`
	Project  string   `json:"project,omitempty"`
	Owner    string   `json:"owner,omitempty"`
	// Common is the engine's own network, in which names are not found; Server
	// the network of the server itself.
	Common  bool     `json:"common,omitempty"`
	Server  bool     `json:"server,omitempty"`
	Release *Release `json:"release,omitempty"`
	At      string   `json:"at,omitempty"`
	Members []Member `json:"members"`
}

type Member struct {
	User
	Address string   `json:"address,omitempty"`
	Aliases []string `json:"aliases"` // names by which others find it
	Ports   []int    `json:"ports"`   // inside, that the image names
	Release *Release `json:"release,omitempty"`
}

type NetMakeIn struct {
	Engine   string `json:"engine"`
	Name     string `json:"name"`
	Range    string `json:"range,omitempty"`
	Internal bool   `json:"internal,omitempty"`
	Project  string `json:"project,omitempty"`
	// Used are ranges of the server that Core knows of, with a word for each.
	Used []UsedRange `json:"used,omitempty"`
}

type UsedRange struct {
	Range string `json:"range"`
	By    string `json:"by"`
}

type NetRef struct {
	Engine string `json:"engine"`
	ID     string `json:"id"`
	Name   string `json:"name"`
}

type JoinIn struct {
	NetRef
	Container Ref      `json:"container"`
	Leave     bool     `json:"leave,omitempty"`
	Aliases   []string `json:"aliases,omitempty"`
	Rules     Rules    `json:"rules"`
	Who       Who      `json:"who"`
}

type NetTestIn struct {
	From Ref    `json:"from"`
	To   Ref    `json:"to"`
	Host string `json:"host"` // name or address to look for
	Port int    `json:"port"`
}

type NetTestOut struct {
	Steps []looker.Step `json:"steps"`
	// Common are networks that both are in; NoNames: only the engine's own one.
	Common  []string `json:"common"`
	NoNames bool     `json:"noNames,omitempty"`
}

// ---- Cleaning up (CTR-24) --------------------------------------------------------

const (
	OpCleanLook = "clean.look"
	OpClean     = "clean.run"
)

// Kinds of what can be cleaned.
const (
	CleanContainers = "containers"
	CleanImages     = "images"
	CleanVolumes    = "volumes"
	CleanNetworks   = "networks"
	CleanStore      = "store"
)

type CleanLookIn struct {
	Engine string `json:"engine"`
	Days   int    `json:"days"`
}

type Spare struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"` // that goes with it alone; -1: not known
	At   string `json:"at,omitempty"`
	// Why: stopped, nameless, no-container, no-member, store.
	Why  string `json:"why"`
	Code int    `json:"code,omitempty"` // exit code of a container
	// Keep tells why it must not go: release, young, data, replaced, database,
	// stack.
	Keep    string            `json:"keep,omitempty"`
	Project string            `json:"project,omitempty"`
	Labels  map[string]string `json:"-"`
}

type CleanLookOut struct {
	Items []Spare `json:"items"`
	Store int64   `json:"store"`
}

type CleanIn struct {
	Engine string   `json:"engine"`
	Days   int      `json:"days"`
	Items  []Choice `json:"items"`
	Store  bool     `json:"store,omitempty"`
}

type Choice struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
	Name string `json:"name"`
}

type CleanOut struct {
	Removed []Spare  `json:"removed"`
	Stayed  []Stayed `json:"stayed"`
	// Freed is what the disk really has more, as far as it can be seen.
	Freed int64 `json:"freed"`
	Store int64 `json:"store"`
}

type Stayed struct {
	Choice
	Why string `json:"why"`
}
