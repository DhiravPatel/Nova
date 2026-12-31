// Package vault keeps copies: it divides contents into pieces, compresses and
// encrypts them, and stores equal pieces once. What lies at a target is
// described in docs/format-copies.md, so that others can read it.
//
// The package decides nothing and knows nothing of NOVA. It only reads and
// writes objects of a Store.
package vault

import (
	"context"
	"errors"
	"time"
)

// Object is one stored thing.
type Object struct {
	Name string    `json:"name"`
	Size int64     `json:"size"`
	At   time.Time `json:"at"`
}

// ObjectMax is the largest object that is ever stored.
const ObjectMax = 24 << 20

var (
	// ErrAbsent: the object is not there.
	ErrAbsent = errors.New("vault: no such object")
	// ErrKept: the target refuses to delete, by a lock or for lack of rights.
	ErrKept = errors.New("vault: the target does not allow deleting")
)

// Store is a place for objects. Names consist of a-z, 0-9, "-", "." and "/".
type Store interface {
	// Put stores a whole object or nothing. An object that is there is replaced
	// by the same content only: callers never write two contents under one name.
	Put(ctx context.Context, name string, data []byte) error
	// Get reads n bytes from off on; n < 0 reads to the end.
	Get(ctx context.Context, name string, off, n int64) ([]byte, error)
	// List names all objects whose name begins with prefix, in any order.
	List(ctx context.Context, prefix string, each func(Object) error) error
	Delete(ctx context.Context, name string) error
}
