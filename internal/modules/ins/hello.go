package ins

import (
	"crypto/sha256"
	"encoding/base64"
	"os"
	"strings"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/iam"
)

// Hello is all that a stranger learns.
type Hello struct {
	Version    string `json:"version"`
	Claimed    bool   `json:"claimed"`
	SignedIn   bool   `json:"signedIn"`
	ServerName string `json:"serverName"`
	Label      string `json:"label"`
	Mode       string `json:"mode"`
	Reset      bool   `json:"reset"`              // root has asked for a recovery
	Safe       bool   `json:"safe"`               // secrets may be typed here
	Passkeys   bool   `json:"passkeys"`           // the address can have passkeys
	DiskFull   bool   `json:"diskFull,omitempty"` // STO-04 begins on the page of the sign-in
	SafeMode   bool   `json:"safeMode,omitempty"` // UPD-06: only the most important parts run
	Dev        bool   `json:"dev,omitempty"`
}

func (m *Module) registerHello() {
	core.Handle(m.k, core.Action{Name: "ins.hello", Feature: "INS-05", Permission: core.Public, Risk: core.View}, func(c *core.Ctx, _ struct{}) (Hello, error) {
		s := m.iam.Server(c.Meta)
		cl, err := m.load(c, m.k.DB())
		if err != nil {
			return Hello{}, err
		}
		h := Hello{Version: s.Version, ServerName: s.Name, Label: s.Label, Mode: s.Mode, Safe: iam.Safe(c.Meta), Passkeys: iam.PasskeysPossible(c.Meta), Dev: iam.Dev(m.k),
			Claimed: cl.State == "claimed" || cl.State == "reset-requested", Reset: cl.State == "reset-requested" && cl.Code != nil}
		_, _, err = m.k.IDs.Authenticate(c, c.Token(), c.Meta)
		h.SignedIn = err == nil
		m.roads.saw(c.Meta)
		if iam.Public(c.Meta) && !h.SignedIn {
			h.Version = "" // strangers learn nothing about it (INS-08)
		}
		if full, ok := core.Use[func() bool](m.k, "sto.full"); ok {
			h.DiskFull = full()
		}
		if safe, ok := core.Use[func() bool](m.k, "upd.safe-mode"); ok {
			h.SafeMode = safe()
		}
		return h, nil
	})
}

type HostKey struct {
	Kind        string `json:"kind"`
	Fingerprint string `json:"fingerprint"`
}

// hostKeys returns what `ssh` shows at the first connection, so that a person
// can see that this page belongs to the same machine.
func hostKeys() []HostKey {
	out := []HostKey{}
	for _, k := range []string{"ed25519", "ecdsa", "rsa"} {
		b, err := os.ReadFile("/etc/ssh/ssh_host_" + k + "_key.pub")
		if err != nil || len(b) > 10000 {
			continue
		}
		f := strings.Fields(string(b))
		if len(f) < 2 {
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(f[1])
		if err != nil {
			continue
		}
		h := sha256.Sum256(raw)
		out = append(out, HostKey{strings.ToUpper(k), "SHA256:" + base64.RawStdEncoding.EncodeToString(h[:])})
	}
	return out
}
