// Package carry brings objects of copies to a target and back (BKP-02). Core
// has no contact with the network and may not write outside of its folder, so
// two other parts do the work with the same operations: the sender for object
// storage and SFTP, the privileged helper for folders of disks and shares.
// Neither of them can read what it carries.
package carry

import "github.com/nova-desktop/nova/internal/vault"

// Kinds of targets.
const (
	S3     = "s3"
	SFTP   = "sftp"
	Folder = "folder"
)

// Place says where the objects lie and how to get in. It holds access data:
// it is sealed in Core, never logged and never part of an error.
type Place struct {
	Kind string `json:"kind"`
	// Prefix comes before every name: a folder below the bucket or home.
	Prefix string `json:"prefix,omitempty"`
	// OwnNetwork permits a private address, such as a storage box at home.
	// Never the machine itself.
	OwnNetwork bool `json:"ownNetwork,omitempty"`

	// Object storage.
	Endpoint  string `json:"endpoint,omitempty"` // https://…
	Region    string `json:"region,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
	AccessKey string `json:"accessKey,omitempty"`
	SecretKey string `json:"secretKey,omitempty"`

	// SFTP.
	Host       string `json:"host,omitempty"`
	Port       int    `json:"port,omitempty"`
	User       string `json:"user,omitempty"`
	Password   string `json:"password,omitempty"`
	PrivateKey string `json:"privateKey,omitempty"`
	// HostKey is the key of the server in the form of authorized_keys. Only
	// OpLook may be called without it.
	HostKey string `json:"hostKey,omitempty"`

	// Folder of a disk or share. NOVA uses only its own folder below it.
	Folder string `json:"folder,omitempty"`
	// Mark is what Look found or left in this folder. With it, copies never go
	// to another disk or to the empty folder of one that is not mounted.
	Mark string `json:"mark,omitempty"`
}

// Operations, the same in the sender and in the helper. The content travels in
// the stream, everything else in the parameters.
const (
	OpPut    = "carry.put"
	OpGet    = "carry.get"
	OpList   = "carry.list"
	OpDelete = "carry.delete"
	OpLook   = "carry.look"
)

type In struct {
	Place Place  `json:"place"`
	Name  string `json:"name,omitempty"` // of the object, or the prefix of a list
	Off   int64  `json:"off,omitempty"`
	N     int64  `json:"n,omitempty"`
	Size  int64  `json:"size,omitempty"` // of what comes with OpPut
}

// Page is one message of a list.
type Page struct {
	Objects []vault.Object `json:"objects"`
}

// Look is what a visit at the target shows. It writes one small object, reads
// it back and tries to delete it.
type Look struct {
	HostKey     string `json:"hostKey,omitempty"`     // SFTP: if none was given, nothing else was tried
	Fingerprint string `json:"fingerprint,omitempty"` // SHA256:…, for people
	// Deletes: this access can delete objects for good. Where the storage keeps
	// earlier versions, hiding an object does not count.
	Deletes bool `json:"deletes"`
	// Lock: the storage can protect objects from being deleted ("on", "off", or
	// "" if it cannot be found out).
	Lock string `json:"lock,omitempty"`
	// Speeds in bytes for each second, measured with a few megabytes.
	Up   int64 `json:"up"`
	Down int64 `json:"down"`
	// Free and Total bytes, -1 if unknown.
	Free  int64 `json:"free"`
	Total int64 `json:"total"`
	// SameDisk: the folder lies on the disk of the system.
	SameDisk bool `json:"sameDisk,omitempty"`
	// Address that was really used, to recognise the provider.
	Address string `json:"address,omitempty"`
	// Region that the object storage named, to be kept in Place.
	Region string `json:"region,omitempty"`
	// Mark of the folder, to be kept in Place.
	Mark string `json:"mark,omitempty"`
}
