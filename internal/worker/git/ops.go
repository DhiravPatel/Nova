// Package git holds the operations of the Session Worker for source control.
//
// It runs the git that is installed, as the person's own account. A repository
// is data of a stranger: its settings can name programs. So every call has a
// fixed environment and fixed settings, hooks are off, and for a project that
// is not trusted the settings are read and judged first (check.go).
package git

import (
	"os"
	"path/filepath"

	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// Default is the module for the account of this process.
func Default() *Module {
	m := &Module{Git: program("git"), Allow: "https:ssh", State: filepath.Join(filepath.Dir(unit.Root()), "git")}
	m.Home, _ = os.UserHomeDir()
	m.Self, _ = os.Executable()
	return m
}

type None struct{}

type Msg[T any] struct {
	Step *Step `json:"step,omitempty"`
	Out  *T    `json:"out,omitempty"`
}

type SendIn struct {
	SyncIn
	Path []string `json:"path,omitempty"`
}

type AddressIn struct {
	Address string `json:"address"`
}

// Register adds the operations.
func Register(r *ops.Registry) { Default().Register(r) }

type named interface{ ref() Ref }

func (r Ref) ref() Ref { return r }

func handle[In named, Out any](m *Module, reg *ops.Registry, name string, fn func(*ops.Call, *Repo, In) (Out, error)) {
	ops.Handle(reg, name, func(c *ops.Call, in In) (out Out, err error) {
		r, err := m.open(c, in.ref())
		if err != nil {
			return out, err
		}
		return fn(c, r, in)
	})
}

func stream[In named, Out any](m *Module, reg *ops.Registry, name string, fn func(*ops.Call, *Repo, In, func(Step)) (Out, error)) {
	ops.Stream(reg, name, func(c *ops.Call, in In, s *rpc.Stream) error {
		r, err := m.open(c, in.ref())
		if err != nil {
			return err
		}
		o, err := fn(c, r, in, func(x Step) { _ = s.Send(Msg[Out]{Step: &x}) })
		if err != nil {
			return err
		}
		return s.Send(Msg[Out]{Out: &o})
	})
}

func (m *Module) Register(r *ops.Registry) {
	handle(m, r, "git.status", func(c *ops.Call, r *Repo, _ Ref) (Status, error) { return m.Status(c, r) })
	handle(m, r, "git.diff", func(c *ops.Call, r *Repo, in DiffIn) (Diff, error) { return m.Diff(c, r, in) })
	handle(m, r, "git.history", func(c *ops.Call, r *Repo, in HistoryIn) (History, error) { return m.History(c, r, in) })
	handle(m, r, "git.commit-files", func(c *ops.Call, r *Repo, in CommitIn) ([]File, error) { return m.Changed(c, r, in.Commit) })
	handle(m, r, "git.commit", func(c *ops.Call, r *Repo, in RecordIn) (Recorded, error) { return m.Record(c, r, in) })
	handle(m, r, "git.take-back", func(c *ops.Call, r *Repo, in TakeBackIn) (Commit, error) { return m.TakeBack(c, r, in.Commit) })
	handle(m, r, "git.discard", func(c *ops.Call, r *Repo, in DiscardIn) (Discarded, error) { return m.Discard(c, r, in) })
	handle(m, r, "git.points", func(c *ops.Call, r *Repo, _ Ref) ([]Point, error) { return m.Points(c, r) })
	handle(m, r, "git.restore", func(c *ops.Call, r *Repo, in PointIn) (Discarded, error) { return m.Restore(c, r, in.Point) })
	handle(m, r, "git.ignore", func(c *ops.Call, r *Repo, in IgnoreIn) (None, error) { return None{}, m.Ignore(r, in) })
	handle(m, r, "git.ignore-modes", func(c *ops.Call, r *Repo, _ Ref) (None, error) {
		_, err := m.git(c, r, "config", "--local", "core.fileMode", "false")
		return None{}, err
	})
	handle(m, r, "git.connect", func(c *ops.Call, r *Repo, in RemoteIn) (Address, error) { return m.Connect(c, r, in.Address) })
	handle(m, r, "git.news", func(c *ops.Call, r *Repo, _ Ref) (News, error) {
		n, _, err := m.where(c, r)
		if err != nil {
			return n, err
		}
		return n, m.compare(c, r, &n)
	})
	stream(m, r, "git.fetch", func(c *ops.Call, r *Repo, in SyncIn, step func(Step)) (News, error) { return m.Fetch(c, r, in, step) })
	stream(m, r, "git.receive", func(c *ops.Call, r *Repo, in ReceiveIn, step func(Step)) (Received, error) {
		return m.Receive(c, r, in, step)
	})
	stream(m, r, "git.send", func(c *ops.Call, r *Repo, in SendIn, step func(Step)) (Sent, error) {
		return m.Send(c, r, in.SyncIn, in.Path, step)
	})
	ops.Handle(r, "git.address", func(c *ops.Call, in AddressIn) (Address, error) { return ParseAddress(in.Address) })
	ops.Handle(r, "git.init", func(c *ops.Call, in InitIn) (Recorded, error) { return m.Init(c, in) })
	ops.Stream(r, "git.clone", func(c *ops.Call, in CloneIn, s *rpc.Stream) error {
		o, err := m.Clone(c, in, func(x Step) { _ = s.Send(Msg[Cloned]{Step: &x}) })
		if err != nil {
			return err
		}
		return s.Send(Msg[Cloned]{Out: &o})
	})
	ops.Handle(r, "git.host", func(c *ops.Call, in HostIn) (HostOut, error) {
		k, err := m.scan(c, in.Host)
		return HostOut{in.Host, k}, err
	})
	ops.Handle(r, "git.host-trust", func(c *ops.Call, in HostIn) (None, error) { return None{}, m.trust(c, in) })
	ops.Handle(r, "git.keys", func(c *ops.Call, _ None) ([]PublicKey, error) { return m.publicKeys(), nil })
	ops.Handle(r, "git.forget", func(c *ops.Call, _ None) (None, error) {
		m.mu.Lock()
		m.known = nil
		m.mu.Unlock()
		return None{}, nil
	})
}
