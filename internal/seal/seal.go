// Package seal encrypts single values of the records with the master key.
//
// Every value is bound to its place: a sealed value that somebody copies into
// another row, column or person does not open there. Each purpose has its own
// key, derived from the master key with HKDF, so that a value of one module
// never opens in another one.
package seal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// KeySize is the size of the master key.
const KeySize = 32

const version = 1

// ErrOpen says that a value is damaged, foreign or in the wrong place. It
// never says which.
var ErrOpen = errors.New("sealed value cannot be opened")

// Box seals values of one purpose, for example "iam.totp".
type Box struct{ aead cipher.AEAD }

// New derives the key for a purpose. The purpose is fixed text in the program.
func New(master []byte, purpose string) (*Box, error) {
	if len(master) != KeySize {
		return nil, fmt.Errorf("the master key has %d bytes instead of %d", len(master), KeySize)
	}
	if purpose == "" {
		return nil, errors.New("seal: a purpose is needed")
	}
	key, err := hkdf.Key(sha256.New, master, nil, "nova seal v1 "+purpose, 32)
	if err != nil {
		return nil, err
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	// The nonce is random and part of the result. 2^32 values per purpose are
	// far beyond what one server stores.
	a, err := cipher.NewGCMWithRandomNonce(b)
	if err != nil {
		return nil, err
	}
	return &Box{a}, nil
}

// Load reads the master key that `nova setup` created.
func Load(path, purpose string) (*Box, error) {
	k, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("master key: %w", err)
	}
	defer clear(k)
	return New(k, purpose)
}

// place writes the parts with their lengths, so that ("ab","c") and
// ("a","bc") are different places.
func place(parts []string) []byte {
	var b strings.Builder
	b.WriteByte(version)
	for _, p := range parts {
		b.WriteString(strconv.Itoa(len(p)))
		b.WriteByte(':')
		b.WriteString(p)
	}
	return []byte(b.String())
}

// Seal encrypts a value for a place, for example the identity of its row.
func (b *Box) Seal(value []byte, at ...string) []byte {
	return b.aead.Seal([]byte{version}, nil, value, place(at)) //nolint:gosec // this cipher makes a random nonce itself
}

// Open returns the value if it was sealed for the same purpose and place.
func (b *Box) Open(sealed []byte, at ...string) ([]byte, error) {
	if len(sealed) < 1 || sealed[0] != version {
		return nil, ErrOpen
	}
	v, err := b.aead.Open(nil, nil, sealed[1:], place(at))
	if err != nil {
		return nil, ErrOpen
	}
	return v, nil
}
