package trm

import (
	"context"
	"path/filepath"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/trm/remote"
)

const sshExe = "/usr/bin/ssh"

// SshIn names another machine. Kept holds private keys out of the secret
// store; they are used and never written down.
type SshIn struct {
	remote.Target
	Kept remote.Kept `json:"kept,omitempty"`
	Name string      `json:"name,omitempty"` // of the connection
}

func (in SshIn) label() string {
	if in.Name != "" {
		return in.Name
	}
	return in.Host
}

type TrustIn struct {
	Host string `json:"host"`
	Port int    `json:"port"`
	Key  string `json:"key"`
}

type KeysOut struct {
	Keys []remote.Key `json:"keys"`
}

type ImportOut struct {
	Found []remote.Found `json:"found"`
}

func (s *shells) ssh() remote.Remote {
	return remote.Remote{Dir: filepath.Join(filepath.Dir(s.root), "ssh"), Home: home()}
}

func (s *shells) remoteOps(r *ops.Registry) {
	ops.Handle(r, "term.ssh.trust", func(c *ops.Call, in TrustIn) (struct{}, error) {
		return struct{}{}, s.ssh().Trust(in.Host, in.Port, in.Key)
	})
	ops.Handle(r, "term.ssh.keys", func(c *ops.Call, _ struct{}) (KeysOut, error) { return KeysOut{s.ssh().Keys()}, nil })
	ops.Handle(r, "term.ssh.import", func(c *ops.Call, _ struct{}) (ImportOut, error) {
		l, err := s.ssh().Import(c)
		return ImportOut{l}, err
	})
}

// reach goes to the other machine and stops at anything unexpected.
func (s *shells) reach(ctx context.Context, in SshIn) (remote.Checked, error) {
	c, err := s.ssh().Look(ctx, in.Target, in.Kept)
	if err != nil {
		return c, err
	}
	for _, i := range c.Identities {
		switch i.State {
		case "known":
			continue
		case "new":
			return c, fault.New(409, "TRM-10-NEW", "This server meets this machine for the first time.", "Compare the fingerprint with the one of the other machine.").With("identity", i)
		}
		return c, fault.Spec("TRM-10-E1").WithStatus(409).With("identity", i)
	}
	if c.Key == "refused" {
		return c, fault.Spec("TRM-10-E2").WithStatus(409).With("public", c.Public).With("at", c.Refuse)
	}
	return c, nil
}
