// Package api is what Core may ask the Privileged Helper about the web server
// (chapter 3.5: write own files, test, reload, store a certificate and its key).
package api

import (
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
)

const (
	OpLook    = "entrance.look"    // {} -> Look
	OpInstall = "entrance.install" // stream: InstallIn -> Step…
	OpJoin    = "entrance.join"    // JoinIn -> Server: from now on it reads NOVA's folder
	OpPart    = "entrance.part"    // {} -> {}: takes everything of NOVA out again
	OpApply   = "entrance.apply"   // stream: ApplyIn -> Applied, then Keep <- Core, then Kept
	OpKey     = "entrance.key"     // KeyIn -> KeyOut
	OpStore   = "entrance.store"   // StoreIn -> Stored
	OpTake    = "entrance.take"    // TakeIn -> Stored: the certificate of a found site
	OpForget  = "entrance.forget"  // {id} -> {}
	OpProbe   = "entrance.folder"  // FolderIn -> FolderOut: may the web server read it?
	OpShow    = "entrance.show"    // FolderIn -> FolderOut: makes the copy of a static release that is shown
)

// Roles of NOVA beside a web server (DOM-10).
const (
	Watch   = "watch"   // only reading
	Add     = "add"     // own files in an own folder
	Replace = "replace" // installed by NOVA, or handed over completely
)

type Look struct {
	Servers []Server `json:"servers"`
	// Holders are the programs on ports 80 and 443.
	Holders []Holder `json:"holders"`
	// Offers are the kinds that OpInstall takes on this server now, best first.
	Offers []string `json:"offers"`
}

type Holder struct {
	Port      int    `json:"port"`
	Address   string `json:"address"`
	Program   string `json:"program"`
	Unit      string `json:"unit,omitempty"`
	Container string `json:"container,omitempty"` // id, if a container publishes it
}

type Server struct {
	Kind      string `json:"kind"`
	Version   string `json:"version"`
	Unit      string `json:"unit"`
	Running   bool   `json:"running"`
	Config    string `json:"config"` // its first file
	Role      string `json:"role"`
	Installed bool   `json:"installed"` // by NOVA
	// Broken: its present settings do not pass its own test (DOM-10-E2).
	Broken *Broken              `json:"broken,omitempty"`
	Sites  []entrance.FoundSite `json:"sites"` // without those that NOVA wrote
	// Version of the state in force, 0 without one.
	State int64 `json:"state"`
	// Open are folders of its own sites that a present Caddy shows although
	// others than root can put links into them. Such a link reaches its
	// private keys, and those of NOVA once NOVA adds addresses there.
	Open []Closed `json:"open"`
	// Can: gate, traffic. Older or other kinds lack some.
	Can []string `json:"can"`
}

type Broken struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

type InstallIn struct {
	Kind string `json:"kind"`
}

type JoinIn struct {
	Kind string `json:"kind"`
}

type Step struct {
	Step string `json:"step,omitempty"`
	Line string `json:"line,omitempty"`
	Done bool   `json:"done,omitempty"`
}

// ApplyIn replaces the whole state. Park are files of the web server that are
// taken over: they are moved to a folder of NOVA in the same step, and Return
// are parked ones that go back to their place.
type ApplyIn struct {
	State  entrance.State `json:"state"`
	Park   []string       `json:"park"`
	Return []string       `json:"return"`
}

// Applied is sent when the web server passed its test and was reloaded. The
// helper then waits up to Patience for Keep. Without a yes, and also if Core
// disappears, the former state returns and is reloaded (DOM-R1).
type Applied struct {
	Version int64 `json:"version"`
	TookMs  int64 `json:"tookMs"`
	// Closed are folders that were shown before and now answer with "not found",
	// because somebody else than root can put links into them by now (Open below).
	Closed []Closed `json:"closed"`
}
type Closed struct {
	Site   string `json:"site"`
	Route  string `json:"route"`
	Folder string `json:"folder"`
	Where  string `json:"where"`
	Why    string `json:"why"` // as FolderOut.Open, or missing
}
type Keep struct {
	Keep bool `json:"keep"`
}
type Kept struct {
	Version int64 `json:"version"` // the state in force afterwards
}

const Patience = 20 * time.Second

// KeyIn makes a new private key and a request for a certificate. The key
// stays with the helper (DOM-R4).
type KeyIn struct {
	ID    string   `json:"id"`
	Names []string `json:"names"`
}
type KeyOut struct {
	Request []byte `json:"request"` // PKCS #10, DER
}

// StoreIn hands over the issued chain. It is refused if key, names or dates do not fit.
type StoreIn struct {
	ID    string `json:"id"`
	Chain string `json:"chain"` // PEM, own certificate first
}
type TakeIn struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	File string `json:"file"` // FoundSite.File; the helper reads the places from there itself
	Name string `json:"name"`
}
type Stored struct {
	ID          string   `json:"id"`
	Names       []string `json:"names"`
	Issuer      string   `json:"issuer"`
	Start       string   `json:"start"`
	End         string   `json:"end"`
	Fingerprint string   `json:"fingerprint"` // SHA-256, hex
	Leaf        string   `json:"leaf"`        // PEM, for the question when to renew
}

type FolderIn struct {
	Folder string `json:"folder"`
}
type FolderOut struct {
	Readable bool   `json:"readable"`
	Blocked  string `json:"blocked,omitempty"` // the folder on the way that is closed
	// By is what closes it: rights, or selinux (then other rights do not help).
	By     string `json:"by,omitempty"`
	Index  bool   `json:"index"`  // index.html is there
	Hidden int    `json:"hidden"` // entries that begin with a dot, which are not served
	// Open is only there with a Caddy that NOVA did not install, which cannot show
	// this folder (DOM-FOLDER-OPEN): writable (others than root can change OpenAt),
	// link (OpenAt leads out of the folder), large (too much to look through),
	// disk (a kind of disk whose rights NOVA cannot judge).
	Open   string `json:"open,omitempty"`
	OpenAt string `json:"openAt,omitempty"`
}
