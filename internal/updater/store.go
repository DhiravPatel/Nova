package updater

import (
	"context"
	"crypto/ed25519"
	"errors"
	"io"
	"time"

	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/paths"
)

// KindStore is the list of the App store (APP-01). It is signed with the key of
// the notices, which is used more often than the one of the versions.
const KindStore = "nova-store-v1"

// OpenStore reads a signed list of the App store.
func OpenStore(raw []byte, key ed25519.PublicKey, into any) error {
	return open(KindStore, raw, []ed25519.PublicKey{key}, into)
}

// FetchStore loads the list of the App store from where new versions of NOVA
// come from too. Whoever gets it checks the signature.
func FetchStore(ctx context.Context, d paths.Dirs, version string) ([]byte, error) {
	rel, err := install.LoadRelease(d)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	res, err := get(ctx, rel, version, "lists/store.json")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxList+1))
	if err == nil && len(b) > maxList {
		err = errors.New("the list is too large")
	}
	return b, err
}
