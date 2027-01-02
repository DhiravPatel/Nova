package git

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Going back, asked as a wish: the last commit, one commit, one file, or
// everything since a point. What others have is never rewritten.

type UndoIn struct {
	Ref
	What   string      `json:"what"` // last, commit, file, since
	Commit string      `json:"commit,omitempty"`
	Path   safefs.Name `json:"path,omitempty"`
	// Message of the new commit; empty takes the prepared one.
	Message string   `json:"message,omitempty"`
	Author  Author   `json:"author"`
	Days    int      `json:"days,omitempty"`
	Bins    []string `json:"bins,omitempty"`
}

type UndoLook struct {
	// Way: take-back (the commit goes, its changes stay), reverse (a new
	// commit), file, or state (a new commit with the content of before).
	Way     string  `json:"way"`
	Commit  *Commit `json:"commit,omitempty"`
	Count   int     `json:"count"` // commits that are undone
	Sent    bool    `json:"sent"`
	Files   []File  `json:"files"` // that will change
	Message string  `json:"message,omitempty"`
	// Conflicts are files that later commits have changed, too.
	Conflicts []safefs.Name `json:"conflicts"`
	Known     bool          `json:"known"`
	From      string        `json:"from,omitempty"` // for the differences
	To        string        `json:"to,omitempty"`
}

type Undone struct {
	Way    string `json:"way"`
	Point  string `json:"point,omitempty"`
	Commit string `json:"commit,omitempty"`
	Files  int    `json:"files"`
	Open   int    `json:"open"` // conflicts that wait for a decision
}

func noCommit() error {
	return fault.New(404, "GIT-NO-VERSION", "This commit does not exist in the repository.", "Look at the history again.").With("field", "commit")
}

// LookUndo shows the result before anything is done.
func (m *Module) LookUndo(ctx context.Context, r *Repo, in UndoIn) (UndoLook, error) {
	out := UndoLook{Files: []File{}, Conflicts: []safefs.Name{}, Known: true}
	head := m.head(ctx, r)
	if head == "" {
		return out, fault.New(409, "GIT-NOTHING", "There is no commit yet.", "There is nothing to undo.")
	}
	if in.What == "last" {
		in.Commit = head
	}
	if !commitRule.MatchString(in.Commit) || m.tip(ctx, r, in.Commit) != in.Commit {
		return out, noCommit()
	}
	l, err := m.commits(ctx, r, "--max-count=1", in.Commit, "--")
	if err != nil {
		return out, err
	}
	if len(l) != 1 {
		return out, noCommit()
	}
	c := l[0]
	out.Commit = &c
	before := m.parentOf(ctx, r, c)
	switch in.What {
	case "last", "commit":
		if a, err := m.run(ctx, call{repo: r, args: []string{"merge-base", "--is-ancestor", c.ID, head}}); err != nil || a.code != 0 {
			return out, fault.New(409, "GIT-OTHER-BRANCH", "This commit does not belong to the present branch.", "Change to its branch first.")
		}
		out.Count, out.Sent = 1, m.sent(ctx, r, c.ID)
		if out.Way = "reverse"; c.ID == head && !out.Sent && in.What == "last" {
			out.Way = "take-back"
		}
		out.From, out.To = c.ID, before
		b, err := m.git(ctx, r, "diff-tree", "--no-ext-diff", "--no-textconv", "-r", "-z", "-M", "--name-status", c.ID, before, "--")
		if err != nil {
			return out, err
		}
		out.Files = nameStatus(b)
		if out.Way == "reverse" {
			out.Message = "Undo “" + c.Subject + "”\n\nThis reverses commit " + c.ID + "."
			out.Conflicts, out.Known, err = m.wouldClash(ctx, r, c.ID, head, before)
		}
		return out, err
	case "file":
		if err := checkPath(in.Path); err != nil {
			return out, err
		}
		if m.line(ctx, r, "ls-tree", "--name-only", "--full-tree", c.ID, "--", string(in.Path)) == "" {
			return out, fault.New(404, "GIT-NO-FILE", "This file did not exist in that commit.", "Choose another one from the history of the file.")
		}
		out.Way, out.Files = "file", []File{{Path: in.Path, Kind: "modified"}}
		out.From, out.To = head, c.ID
		return out, nil
	case "since":
		if c.ID == head {
			return out, fault.New(409, "GIT-NOTHING", "This is the present state already.", "Choose an earlier commit.")
		}
		out.Way = "state"
		out.Count, _ = strconv.Atoi(m.line(ctx, r, "rev-list", "--count", head, "^"+c.ID, "--"))
		out.Sent = m.sent(ctx, r, head)
		out.From, out.To = head, c.ID
		out.Message = "Return to “" + c.Subject + "”\n\nEverything is again as in commit " + c.ID + "."
		b, err := m.git(ctx, r, "diff-tree", "--no-ext-diff", "--no-textconv", "-r", "-z", "-M", "--name-status", head, c.ID, "--")
		out.Files = nameStatus(b)
		return out, err
	}
	return out, fault.Invalid("what", "Choose: the last commit, one commit, one file, or everything since a point.")
}

// parentOf is the state before a commit; for the first one the empty state.
func (m *Module) parentOf(ctx context.Context, r *Repo, c Commit) string {
	if len(c.Parents) > 0 {
		return c.Parents[0]
	}
	b, _ := m.must(ctx, call{repo: r, args: []string{"hash-object", "-w", "-t", "tree", "--stdin"}, stdin: strings.NewReader("")})
	return strings.TrimSpace(string(b))
}

// wouldClash asks which files of a reversal do not fit; git knows it since 2.40.
func (m *Module) wouldClash(ctx context.Context, r *Repo, base, head, before string) ([]safefs.Name, bool, error) {
	out := []safefs.Name{}
	a, err := m.run(ctx, call{repo: r, args: []string{"merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", "--merge-base=" + base, head, before}, limit: time.Minute})
	if err != nil {
		return out, false, err
	}
	l := strings.Split(string(a.out), "\x00")
	if a.code > 1 || !commitRule.MatchString(l[0]) {
		return out, false, nil
	}
	for _, p := range l[1:] {
		if p == "" {
			break
		}
		if n := safefs.Name(p); !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out, true, nil
}

// Undo carries the wish out, after a safety copy.
func (m *Module) Undo(ctx context.Context, r *Repo, in UndoIn) (Undone, error) {
	out := Undone{}
	look, err := m.LookUndo(ctx, r, in)
	if err != nil {
		return out, err
	}
	who, err := in.Author.env()
	if err != nil && look.Way != "take-back" && look.Way != "file" {
		return out, err
	}
	s, err := m.Status(ctx, r)
	if err != nil {
		return out, err
	}
	if s.Doing != "" || s.Open > 0 {
		return out, unfinished(s.Doing)
	}
	out.Way, out.Files = look.Way, len(look.Files)
	text := strings.TrimSpace(in.Message)
	if text == "" {
		text = look.Message
	}
	if len(text) > 64<<10 || strings.ContainsRune(text, 0) {
		return out, fault.Invalid("message", "This text is too long.")
	}
	c := look.Commit
	switch look.Way {
	case "take-back":
		if _, err = m.TakeBack(ctx, r, c.ID); err == nil {
			if l, e := m.Points(ctx, r); e == nil && len(l) > 0 {
				out.Point = l[0].ID
			}
		}
		return out, err
	case "file":
		d, err := m.draft(ctx, r)
		if err != nil {
			return out, err
		}
		defer d.drop()
		if err := d.present(ctx, []safefs.Name{in.Path}); err != nil {
			return out, err
		}
		if out.Point, err = m.point(ctx, r, Point{Why: "undo", Paths: []safefs.Name{in.Path}}, d); err != nil {
			return out, err
		}
		_, err = m.git(ctx, r, "restore", "--quiet", "--source="+c.ID, "--worktree", "--", string(in.Path))
		return out, err
	case "state":
		if out.Point, err = m.point(ctx, r, Point{Why: "undo", Name: clean(c.Subject)}, nil); err != nil {
			return out, err
		}
		b, err := m.must(ctx, call{repo: r, args: []string{"commit-tree", c.ID + "^{tree}", "-p", s.Head}, stdin: strings.NewReader(text), env: who})
		if err != nil {
			return out, err
		}
		id := strings.TrimSpace(string(b))
		// --keep refuses instead of losing a change that is not recorded.
		a, err := m.run(ctx, call{repo: r, args: []string{"reset", "--quiet", "--keep", id, "--"}, limit: 5 * time.Minute})
		if err == nil && a.code != 0 {
			err = fault.Spec("GIT-05-E3").WithDetail(tail(a.msg)).With("files", changed(s))
		}
		out.Commit = id
		m.sweep(ctx, r, in.Days)
		return out, err
	}
	// A new commit that reverses an old one.
	if out.Point, err = m.point(ctx, r, Point{Why: "undo", Name: clean(c.Subject)}, nil); err != nil {
		return out, err
	}
	args := []string{"revert", "--no-edit", "--no-gpg-sign"}
	if len(c.Parents) > 1 {
		args = append(args, "--mainline=1")
	}
	a, err := m.run(ctx, call{repo: r, args: append(args, c.ID), env: who, hooks: true, path: in.Bins, limit: 10 * time.Minute})
	if err != nil {
		return out, err
	}
	if a.code != 0 {
		both := string(a.out) + "\n" + a.msg
		if open, err := m.open3(ctx, r); err == nil && len(open) > 0 {
			out.Open = len(open)
			return out, os.WriteFile(filepath.Join(r.git, "MERGE_MSG"), []byte(text+"\n"), 0o600)
		}
		_ = m.goBack(ctx, r)
		switch {
		case inWay(both), strings.Contains(both, "would be overwritten"):
			return out, fault.Spec("GIT-05-E3").WithDetail(tail(a.msg)).With("files", changed(s))
		case strings.Contains(both, "nothing to commit"), strings.Contains(both, "no changes added"), strings.Contains(both, "nothing added to commit"):
			return out, fault.New(409, "GIT-NOTHING", "This commit is undone already.", "Nothing was changed.")
		}
		if f := m.hookFailed(r, a); f != nil {
			return out, f
		}
		return out, say(a.msg)
	}
	if out.Commit = m.head(ctx, r); out.Commit == s.Head {
		return out, fault.New(409, "GIT-NOTHING", "This commit is undone already.", "Nothing was changed.")
	}
	// Git has written its own message; the one that was shown counts.
	_, err = m.must(ctx, call{repo: r, args: []string{"commit", "--amend", "--only", "--allow-empty", "--quiet", "--no-verify", "--no-gpg-sign", "--no-status", "--cleanup=whitespace", "--file=-"}, stdin: strings.NewReader(text), env: who})
	out.Commit = m.head(ctx, r)
	m.sweep(ctx, r, in.Days)
	return out, err
}

// ---- States that git itself remembers ---------------------------------------------

// Former is an earlier state of the branch, for example before a reset in a
// terminal.
type Former struct {
	Commit
	What string    `json:"what"` // what was done then, in the words of git
	When time.Time `json:"when"`
	// Lost: no branch and no tag leads there any more.
	Lost bool `json:"lost"`
}

// Formers lists the states that git keeps of its own accord, without those
// that are simply part of the history.
func (m *Module) Formers(ctx context.Context, r *Repo) ([]Former, error) {
	list := []Former{}
	head := m.head(ctx, r)
	if head == "" {
		return list, nil
	}
	a, err := m.run(ctx, call{repo: r, args: []string{"log", "--walk-reflogs", "--no-show-signature", "--max-count=500", "--date=iso-strict", "--format=%H%x00%gd%x00%gs%x00%h%x00%an%x00%cI%x00%s%x00%x01", "HEAD", "--"}})
	if err != nil {
		return nil, err
	}
	if a.code != 0 {
		return list, nil // switched off
	}
	lost := map[string]bool{}
	b, err := m.run(ctx, call{repo: r, args: []string{"rev-list", "--walk-reflogs", "--max-count=500", "HEAD", "--not", "--branches", "--tags", "--remotes", "--"}})
	if err == nil && b.code == 0 {
		for l := range strings.Lines(string(b.out)) {
			lost[strings.TrimSpace(l)] = true
		}
	}
	seen := map[string]bool{head: true}
	for e := range strings.SplitSeq(string(a.out), "\x00\x01") {
		f := strings.Split(strings.TrimPrefix(e, "\n"), "\x00")
		if len(f) != 7 || !commitRule.MatchString(f[0]) || seen[f[0]] {
			continue
		}
		seen[f[0]] = true
		x := Former{Commit: Commit{ID: f[0], Short: f[3], Parents: []string{}, Author: clean(f[4]), Subject: clean(f[6]), Names: []string{}}, What: clean(f[2])}
		x.At, _ = time.Parse(time.RFC3339, f[5])
		if _, t, ok := strings.Cut(f[1], "@{"); ok {
			x.When, _ = time.Parse(time.RFC3339, strings.TrimSuffix(t, "}"))
		}
		if x.Lost = lost[f[0]] || m.unreachable(ctx, r, f[0], len(list)); len(list) < 100 {
			list = append(list, x)
		}
	}
	return list, nil
}

// unreachable looks at one commit alone, for the first ones of the list.
func (m *Module) unreachable(ctx context.Context, r *Repo, id string, n int) bool {
	if n >= 50 {
		return false
	}
	return m.line(ctx, r, "for-each-ref", "--count=1", "--contains="+id, "--format=%(refname)", heads, remotes, "refs/tags/") == ""
}
