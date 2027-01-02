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
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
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
	Path   []string        `json:"path,omitempty"`
	Strict string          `json:"strict,omitempty"`
	Marks  []string        `json:"marks,omitempty"`
	Prints []redact.Prints `json:"prints,omitempty"`
}

type AddressIn struct {
	Address string `json:"address"`
}

type DropCopyIn struct {
	Ref
	Copy safefs.Name `json:"copy"`
}

// EntryIn names an entry that was put aside, and maybe a file in it.
type EntryIn struct {
	Ref
	ID   string      `json:"id"`
	Path safefs.Name `json:"path,omitempty"`
	Days int         `json:"days,omitempty"`
}

type AddressOf struct {
	Remote  string   `json:"remote"`
	Address *Address `json:"address,omitempty"`
}

// Register adds the operations.
func Register(r *ops.Registry) { Default().Register(r) }

type refers interface{ ref() Ref }

func (r Ref) ref() Ref { return r }

func handle[In refers, Out any](m *Module, reg *ops.Registry, name string, fn func(*ops.Call, *Repo, In) (Out, error)) {
	ops.Handle(reg, name, func(c *ops.Call, in In) (out Out, err error) {
		r, err := m.open(c, in.ref())
		if err != nil {
			return out, err
		}
		return fn(c, r, in)
	})
}

func stream[In refers, Out any](m *Module, reg *ops.Registry, name string, fn func(*ops.Call, *Repo, In, func(Step)) (Out, error)) {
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
	handle(m, r, "git.branches", func(c *ops.Call, r *Repo, in BranchesIn) (Branches, error) { return m.Branches(c, r, in) })
	handle(m, r, "git.switch", func(c *ops.Call, r *Repo, in SwitchIn) (Switched, error) { return m.Switch(c, r, in) })
	handle(m, r, "git.branch-rename", func(c *ops.Call, r *Repo, in RenameIn) (None, error) { return None{}, m.Rename(c, r, in) })
	handle(m, r, "git.branch-remove", func(c *ops.Call, r *Repo, in DropIn) (Dropped, error) { return m.DropBranches(c, r, in) })
	handle(m, r, "git.branch-compare", func(c *ops.Call, r *Repo, in CompareIn) (Compared, error) { return m.Compare(c, r, in) })
	handle(m, r, "git.copy", func(c *ops.Call, r *Repo, in CopyIn) (CopyOut, error) { return m.Copy(c, r, in) })
	handle(m, r, "git.copy-remove", func(c *ops.Call, r *Repo, in DropCopyIn) (None, error) { return None{}, m.DropCopy(c, r, in.Copy) })
	handle(m, r, "git.combine-look", func(c *ops.Call, r *Repo, in CombineIn) (CombineLook, error) { return m.Look(c, r, in) })
	handle(m, r, "git.combine", func(c *ops.Call, r *Repo, in CombineIn) (Combined, error) { return m.Combine(c, r, in) })
	handle(m, r, "git.combine-finish", func(c *ops.Call, r *Repo, in FinishIn) (Combined, error) { return m.Finish(c, r, in) })
	handle(m, r, "git.combine-cancel", func(c *ops.Call, r *Repo, in FinishIn) (Cancelled, error) { return m.Cancel(c, r, in) })
	handle(m, r, "git.conflict", func(c *ops.Call, r *Repo, in ConflictIn) (Conflict, error) { return m.Conflict(c, r, in.Path) })
	handle(m, r, "git.conflict-solve", func(c *ops.Call, r *Repo, in SolveIn) (Solved, error) { return m.Solve(c, r, in) })
	handle(m, r, "git.conflict-reopen", func(c *ops.Call, r *Repo, in ConflictIn) (None, error) { return None{}, m.Reopen(c, r, in.Path) })
	handle(m, r, "git.asides", func(c *ops.Call, r *Repo, _ Ref) ([]Aside, error) { return m.Asides(c, r) })
	handle(m, r, "git.aside", func(c *ops.Call, r *Repo, in AsideIn) (Aside, error) { return m.PutAside(c, r, in) })
	handle(m, r, "git.aside-files", func(c *ops.Call, r *Repo, in EntryIn) ([]File, error) { return m.AsideFiles(c, r, in.ID) })
	handle(m, r, "git.aside-diff", func(c *ops.Call, r *Repo, in EntryIn) (Diff, error) { return m.AsideDiff(c, r, in.ID, in.Path) })
	handle(m, r, "git.aside-bring", func(c *ops.Call, r *Repo, in BringIn) (Brought, error) { return m.Bring(c, r, in) })
	handle(m, r, "git.aside-remove", func(c *ops.Call, r *Repo, in EntryIn) (Discarded, error) {
		p, err := m.DropAside(c, r, in.ID, in.Days)
		return Discarded{Point: p}, err
	})
	handle(m, r, "git.undo-look", func(c *ops.Call, r *Repo, in UndoIn) (UndoLook, error) { return m.LookUndo(c, r, in) })
	handle(m, r, "git.undo", func(c *ops.Call, r *Repo, in UndoIn) (Undone, error) { return m.Undo(c, r, in) })
	handle(m, r, "git.formers", func(c *ops.Call, r *Repo, _ Ref) ([]Former, error) { return m.Formers(c, r) })
	handle(m, r, "git.origin", func(c *ops.Call, r *Repo, in OriginIn) (Origins, error) { return m.Origin(c, r, in) })
	handle(m, r, "git.origin-skip", func(c *ops.Call, r *Repo, in SkipIn) (None, error) { return None{}, m.Skip(c, r, in) })
	handle(m, r, "git.file-then", func(c *ops.Call, r *Repo, in ThenIn) (Then, error) { return m.FileThen(c, r, in) })
	handle(m, r, "git.ignore-look", func(c *ops.Call, r *Repo, in IgnoreLookIn) (IgnoreLook, error) { return m.LookIgnore(c, r, in) })
	handle(m, r, "git.ignore-set", func(c *ops.Call, r *Repo, in IgnoreSetIn) (IgnoreSet, error) { return m.SetIgnore(c, r, in) })
	handle(m, r, "git.ignore-why", func(c *ops.Call, r *Repo, in ConflictIn) (Why, error) { return m.WhyIgnored(c, r, in.Path) })
	handle(m, r, "git.secret-move", func(_ *ops.Call, r *Repo, in MoveIn) (MoveOut, error) { return m.Move(r, in) })
	handle(m, r, "git.branch-with", func(c *ops.Call, r *Repo, in BranchWithIn) (BranchMade, error) { return m.BranchWith(c, r, in) })
	stream(m, r, "git.scan", func(c *ops.Call, r *Repo, in ScanIn, step func(Step)) (Scanned, error) { return m.Scan(c, r, in, step) })
	stream(m, r, "git.deepen", func(c *ops.Call, r *Repo, in SyncIn, step func(Step)) (News, error) { return m.Deepen(c, r, in, step) })
	ops.Handle(r, "git.host-test", func(c *ops.Call, in TestIn) (TestOut, error) { return m.Test(c, in) })
	ops.Handle(r, "git.host-approve", func(c *ops.Call, in ApproveIn) (ApproveOut, error) { return m.Approve(c, in) })
	handle(m, r, "git.address-of", func(c *ops.Call, r *Repo, _ Ref) (AddressOf, error) {
		n, at := m.Host(c, r)
		return AddressOf{n, at}, nil
	})
	stream(m, r, "git.fetch", func(c *ops.Call, r *Repo, in SyncIn, step func(Step)) (News, error) { return m.Fetch(c, r, in, step) })
	stream(m, r, "git.receive", func(c *ops.Call, r *Repo, in ReceiveIn, step func(Step)) (Received, error) {
		return m.Receive(c, r, in, step)
	})
	stream(m, r, "git.send", func(c *ops.Call, r *Repo, in SendIn, step func(Step)) (Sent, error) {
		return m.Send(c, r, in, step)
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
