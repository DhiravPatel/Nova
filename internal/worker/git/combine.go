package git

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Combining branches. Git does the work and keeps its own state, so a terminal
// can go on with what was begun here and the other way round. Two small files
// beside that state remember what git itself does not: that commits are being
// squashed, and which changes were put aside for the time in between.

const (
	squashMark = "nova-squash"
	asideMark  = "nova-aside"
	conflicts  = 1000
	sideMax    = 4 << 20
)

// Lists of exact versions. They are made anew and never combined by hand.
var locks = []string{"package-lock.json", "npm-shrinkwrap.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb", "poetry.lock", "uv.lock", "Pipfile.lock", "composer.lock", "Gemfile.lock", "go.sum", "Cargo.lock"}

type CombineIn struct {
	Ref
	Branch string `json:"branch"`
	How    string `json:"how"` // merge, on-top or squash
	// Aside: put changes that are not recorded aside and bring them back.
	Aside   bool     `json:"aside,omitempty"`
	Message string   `json:"message,omitempty"`
	Author  Author   `json:"author"`
	Days    int      `json:"days,omitempty"`
	Path    []string `json:"path,omitempty"`
}

type CombineLook struct {
	Branch  string   `json:"branch"`
	Into    string   `json:"into"`
	Commits []Commit `json:"commits"` // that would come
	Count   int      `json:"count"`
	Mine    int      `json:"mine"` // commits that the other side does not have
	// Conflicts are files with changes on both sides that do not fit. Known is
	// false if this git cannot tell it before.
	Conflicts []safefs.Name `json:"conflicts"`
	Known     bool          `json:"known"`
	Unsaved   int           `json:"unsaved"`
	// Sent: own commits are already at the host, so placing them on top would
	// rewrite what others have.
	Sent bool `json:"sent"`
}

type Combined struct {
	Before string `json:"before"`
	Commit string `json:"commit"`
	Branch string `json:"branch"` // that was combined
	Count  int    `json:"count"`
	Point  string `json:"point,omitempty"`
	// Open are conflicts that wait for a decision; then nothing is finished.
	Open   int  `json:"open"`
	Solved int  `json:"solved"`
	Stayed bool `json:"stayed,omitempty"` // the changes put aside did not fit and are still there
	// Locks are lists of versions that both sides have changed.
	Locks []safefs.Name `json:"locks"`
}

func how(s string) error {
	if !slices.Contains([]string{"merge", "on-top", "squash"}, s) {
		return fault.Invalid("how", "Choose: merge, place on top or squash into one.")
	}
	return nil
}

// Look tells what would happen. The working folder and the branches stay as
// they are.
func (m *Module) Look(ctx context.Context, r *Repo, in CombineIn) (CombineLook, error) {
	out := CombineLook{Branch: in.Branch, Into: m.current(ctx, r), Commits: []Commit{}, Conflicts: []safefs.Name{}}
	if in.Branch == "" {
		return out, fault.Invalid("branch", "Choose a branch.")
	}
	other, err := m.begin(ctx, r, in.Branch)
	if err != nil {
		return out, err
	}
	head := m.head(ctx, r)
	if head == "" {
		return out, fault.New(409, "GIT-NOTHING", "There is no commit yet.", "Record your changes first.")
	}
	if f := strings.Fields(m.line(ctx, r, "rev-list", "--left-right", "--count", head+"..."+other, "--")); len(f) == 2 {
		out.Mine, _ = strconv.Atoi(f[0])
		out.Count, _ = strconv.Atoi(f[1])
	}
	if out.Commits, err = m.commits(ctx, r, "--max-count=50", other, "^"+head, "--"); err != nil {
		return out, err
	}
	s, err := m.Status(ctx, r)
	if err != nil {
		return out, err
	}
	out.Unsaved = s.Total
	if out.Mine > 0 {
		first := m.line(ctx, r, "rev-list", "--reverse", head, "^"+other, "--")
		first, _, _ = strings.Cut(first, "\n")
		out.Sent = commitRule.MatchString(first) && m.sent(ctx, r, first)
	}
	// Since 2.38 git combines without touching a file.
	a, err := m.run(ctx, call{repo: r, args: []string{"merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", head, other}, limit: time.Minute})
	if err != nil {
		return out, err
	}
	if l := strings.Split(string(a.out), "\x00"); a.code <= 1 && commitRule.MatchString(l[0]) {
		out.Known = true
		for _, p := range l[1:] {
			if p == "" {
				break
			}
			if n := safefs.Name(p); !slices.Contains(out.Conflicts, n) && len(out.Conflicts) < 1000 {
				out.Conflicts = append(out.Conflicts, n)
			}
		}
	}
	return out, nil
}

// Combine brings a branch into the present one. With conflicts it stops, and
// Solve and Finish go on, or Cancel goes back.
func (m *Module) Combine(ctx context.Context, r *Repo, in CombineIn) (Combined, error) {
	out := Combined{Branch: in.Branch, Locks: []safefs.Name{}}
	who, err := in.Author.env()
	if err != nil {
		return out, err
	}
	if err := how(in.How); err != nil {
		return out, err
	}
	other, err := m.begin(ctx, r, in.Branch)
	if in.Branch == "" || err != nil {
		if err == nil {
			err = fault.Invalid("branch", "Choose a branch.")
		}
		return out, err
	}
	s, err := m.Status(ctx, r)
	if err != nil {
		return out, err
	}
	switch {
	case s.Doing != "" || s.Open > 0:
		return out, unfinished(s.Doing)
	case s.Branch == "":
		return out, fault.New(409, "GIT-NO-BRANCH", "No branch is active in this repository.", "Change to a branch first.")
	case s.Head == "":
		return out, fault.New(409, "GIT-NOTHING", "There is no commit yet.", "Record your changes first.")
	}
	out.Before = s.Head
	out.Count, _ = strconv.Atoi(m.line(ctx, r, "rev-list", "--count", other, "^"+s.Head, "--"))
	if out.Count == 0 {
		out.Commit = s.Head
		return out, nil
	}
	if in.How == "on-top" {
		first, _, _ := strings.Cut(m.line(ctx, r, "rev-list", "--reverse", s.Head, "^"+other, "--"), "\n")
		if first != "" && m.sent(ctx, r, first) {
			return out, fault.New(409, "GIT-SENT", "Commits of this branch were already sent. Placing them on top would give everyone else a broken copy.", "Merge instead.")
		}
	}
	if s.Total > 0 {
		if !in.Aside {
			return out, fault.Spec("GIT-05-E3").With("files", changed(s))
		}
		a, err := m.PutAside(ctx, r, AsideIn{New: true, Author: in.Author, Name: "For combining with " + in.Branch[:min(len(in.Branch), 100)]})
		if err != nil && code409(err) != "GIT-NOTHING" {
			return out, err
		}
		if a.ID != "" {
			if err := os.WriteFile(filepath.Join(r.git, asideMark), []byte(a.ID+"\n"), 0o600); err != nil {
				return out, err
			}
		}
	}
	if out.Point, err = m.point(ctx, r, Point{Why: "combine", Name: in.Branch}, nil); err != nil {
		return out, err
	}
	text := strings.TrimSpace(in.Message)
	var args []string
	switch in.How {
	case "merge":
		if text == "" {
			text = "Merge branch '" + in.Branch + "' into " + s.Branch
		}
		args = []string{"merge", "--quiet", "--no-stat", "--no-gpg-sign", "--no-autostash", "--message=" + text, other}
	case "on-top":
		args = []string{"rebase", "--quiet", "--no-gpg-sign", "--no-autosquash", "--no-autostash", "--no-update-refs", other}
	case "squash":
		if text == "" {
			text = m.squashText(ctx, r, in.Branch, s.Head, other)
		}
		if err := os.WriteFile(filepath.Join(r.git, squashMark), []byte(text), 0o600); err != nil {
			return out, err
		}
		args = []string{"merge", "--quiet", "--squash", "--no-stat", "--no-autostash", other}
	}
	a, err := m.run(ctx, call{repo: r, args: args, env: who, hooks: true, path: in.Path, limit: 10 * time.Minute})
	if err != nil {
		_ = m.goBack(ctx, r)
		_, _ = m.asideAgain(ctx, r, in.Author)
		return out, err
	}
	if a.code != 0 {
		if open, err := m.open3(ctx, r); err == nil && len(open) > 0 {
			out.Open, out.Locks = len(open), lockFiles(open)
			return out, nil
		}
		if f := m.hookFailed(r, a); f != nil && in.How == "merge" && exists(filepath.Join(r.git, "MERGE_HEAD")) {
			return out, f // all is combined; only the check says no
		}
		_ = m.goBack(ctx, r)
		_, _ = m.asideAgain(ctx, r, in.Author)
		return out, say(a.msg)
	}
	return out, m.end(ctx, r, &out, in.Author, in.Path, in.Days)
}

func exists(p string) bool { _, err := os.Lstat(p); return err == nil }

func (m *Module) hookFailed(r *Repo, a answer) error {
	if !r.Trusted || a.msg != "" && strings.Contains(a.msg, "fatal:") {
		return nil
	}
	return fault.Spec("GIT-04-E3").WithDetail(tail(string(a.out) + "\n" + a.msg))
}

func (m *Module) squashText(ctx context.Context, r *Repo, branch, head, other string) string {
	l, _ := m.commits(ctx, r, "--max-count=50", "--reverse", other, "^"+head, "--")
	var b strings.Builder
	fmt.Fprintf(&b, "Bring in %s\n", branch)
	for i, c := range l {
		if i == 0 {
			b.WriteByte('\n')
		}
		b.WriteString("- " + c.Subject + "\n")
	}
	return b.String()
}

// end records what is combined, when nothing is open any more.
func (m *Module) end(ctx context.Context, r *Repo, out *Combined, author Author, bins []string, days int) error {
	who, err := author.env()
	if err != nil {
		return err
	}
	if text, err := os.ReadFile(filepath.Join(r.git, squashMark)); err == nil {
		a, err := m.run(ctx, call{repo: r, args: []string{"commit", "--quiet", "--no-gpg-sign", "--no-status", "--cleanup=whitespace", "--file=-"}, stdin: bytes.NewReader(text), env: who, hooks: true, path: bins, limit: 10 * time.Minute})
		if err != nil {
			return err
		}
		if a.code != 0 && !strings.Contains(string(a.out)+a.msg, "nothing to commit") {
			if f := m.hookFailed(r, a); f != nil {
				return f
			}
			return say(a.msg)
		}
		_ = os.Remove(filepath.Join(r.git, squashMark))
		_ = os.Remove(filepath.Join(r.git, "SQUASH_MSG"))
	}
	out.Commit = m.head(ctx, r)
	out.Stayed, err = m.asideAgain(ctx, r, author)
	m.sweep(ctx, r, days)
	return err
}

// asideAgain brings back what was put aside at the beginning.
func (m *Module) asideAgain(ctx context.Context, r *Repo, author Author) (stayed bool, err error) {
	f := filepath.Join(r.git, asideMark)
	b, err := os.ReadFile(f)
	if err != nil {
		return false, nil //nolint:nilerr // nothing was put aside
	}
	_ = os.Remove(f)
	_, err = m.Bring(ctx, r, BringIn{ID: strings.TrimSpace(string(b)), Author: author})
	if c := code409(err); c == "GIT-08-E1" || c == "GIT-NO-ASIDE" || c == "GIT-IN-WAY" {
		return true, nil
	}
	return err != nil, err
}

// ---- Conflicts -----------------------------------------------------------------

// stages are the common origin, this side and the other side as git has them.
type stages [3]side

// open3 lists the files without a decision, in their order.
func (m *Module) open3(ctx context.Context, r *Repo) ([]safefs.Name, error) {
	l, _, err := m.unmerged(ctx, r)
	return l, err
}

func (m *Module) unmerged(ctx context.Context, r *Repo) ([]safefs.Name, map[safefs.Name]stages, error) {
	b, err := m.git(ctx, r, "ls-files", "-z", "--unmerged")
	if err != nil {
		return nil, nil, err
	}
	list, all := []safefs.Name{}, map[safefs.Name]stages{}
	for e := range strings.SplitSeq(string(b), "\x00") {
		head, p, ok := strings.Cut(e, "\t")
		f := strings.Fields(head)
		if !ok || len(f) != 3 {
			continue
		}
		n := safefs.Name(p)
		s, there := all[n]
		if !there {
			list = append(list, n)
		}
		if i, _ := strconv.Atoi(f[2]); i >= 1 && i <= 3 {
			s[i-1] = side{f[0], f[1]}
		}
		all[n] = s
	}
	return list, all, nil
}

func lockFiles(l []safefs.Name) []safefs.Name {
	out := []safefs.Name{}
	for _, n := range l {
		if slices.Contains(locks, path.Base(string(n))) {
			out = append(out, n)
		}
	}
	return out
}

// Section is a part of the file: the same on both sides, or a conflict.
type Section struct {
	N      int    `json:"n"` // of the conflict, from 1; 0 for a part that fits
	Same   string `json:"same,omitempty"`
	Mine   string `json:"mine,omitempty"`
	Base   string `json:"base,omitempty"`
	Theirs string `json:"theirs,omitempty"`
}

// Side says who has changed the file last on that side.
type Side struct {
	Name    string    `json:"name"`
	Commit  string    `json:"commit,omitempty"`
	Short   string    `json:"short,omitempty"`
	Author  string    `json:"author,omitempty"`
	At      time.Time `json:"at,omitzero"`
	Subject string    `json:"subject,omitempty"`
}

type Conflict struct {
	Path safefs.Name `json:"path"`
	// Kind: text, whole (no text, or a link: one of both), mine-gone and
	// theirs-gone (removed on one side, changed on the other).
	Kind     string    `json:"kind"`
	Lock     bool      `json:"lock,omitempty"`
	Version  string    `json:"version"`
	Sections []Section `json:"sections"`
	Total    int       `json:"total"`
	Mine     Side      `json:"mine"`
	Theirs   Side      `json:"theirs"`
	Left     int       `json:"left"` // files that are still open, with this one
}

type ConflictIn struct {
	Ref
	Path safefs.Name `json:"path"`
}

// swapped: while commits are placed on top, git calls the other branch "ours".
func (m *Module) swapped(r *Repo) bool {
	return exists(filepath.Join(r.git, "rebase-merge")) || exists(filepath.Join(r.git, "rebase-apply"))
}

func (m *Module) Conflict(ctx context.Context, r *Repo, p safefs.Name) (Conflict, error) {
	c := Conflict{Path: p, Sections: []Section{}, Lock: slices.Contains(locks, path.Base(string(p)))}
	if err := checkPath(p); err != nil {
		return c, err
	}
	l, all, err := m.unmerged(ctx, r)
	if err != nil {
		return c, err
	}
	s, ok := all[p]
	if !ok {
		return c, fault.New(409, "GIT-SOLVED", "This file has no open conflict any more.", "Look at the next one.")
	}
	c.Left = len(l)
	c.Version = m.stageVersion(r, p, s)
	mine, theirs := s[1], s[2]
	a, b := "HEAD", m.otherSide(ctx, r)
	swap := m.swapped(r)
	if swap {
		mine, theirs, a, b = theirs, mine, b, a
	}
	c.Mine, c.Theirs = m.sideOf(ctx, r, a, p), m.sideOf(ctx, r, b, p)
	regular := func(x side) bool { return x.id == "" || strings.HasPrefix(x.mode, "100") }
	switch {
	case mine.id == "" && theirs.id == "": // both moved it away; nothing to choose
		c.Kind = "mine-gone"
	case mine.id == "":
		c.Kind = "mine-gone"
	case theirs.id == "":
		c.Kind = "theirs-gone"
	case !regular(mine) || !regular(theirs) || !regular(s[0]):
		c.Kind = "whole"
	default:
		sec, n, bin, err := m.sections(ctx, r, mine.id, s[0].id, theirs.id)
		if err != nil {
			return c, err
		}
		if c.Kind = "text"; bin || n > conflicts {
			c.Kind = "whole"
			return c, nil
		}
		c.Sections, c.Total = sec, n
	}
	return c, nil
}

func (m *Module) stageVersion(r *Repo, p safefs.Name, s stages) string {
	h := sha256.Sum256([]byte(s[0].id + s[1].id + s[2].id + m.version(r, p)))
	return hex.EncodeToString(h[:12])
}

// otherSide is the commit that is being brought in.
func (m *Module) otherSide(ctx context.Context, r *Repo) string {
	for _, f := range []string{"MERGE_HEAD", "REBASE_HEAD", "CHERRY_PICK_HEAD"} {
		if exists(filepath.Join(r.git, f)) {
			if id := m.tip(ctx, r, f); id != "" {
				return id
			}
		}
	}
	return ""
}

func (m *Module) sideOf(ctx context.Context, r *Repo, rev string, p safefs.Name) Side {
	s := Side{}
	if rev == "" {
		return s
	}
	if rev == "HEAD" {
		s.Name = m.current(ctx, r)
	} else if n := m.line(ctx, r, "for-each-ref", "--count=1", "--points-at="+rev, "--format=%(refname:short)", heads, remotes); n != "" {
		s.Name = clean(n)
	}
	if l, err := m.commits(ctx, r, "--max-count=1", rev, "--", string(p)); err == nil && len(l) == 1 {
		s.Commit, s.Short, s.Author, s.At, s.Subject = l[0].ID, l[0].Short, l[0].Author, l[0].At, l[0].Subject
	}
	return s
}

// merge3 combines three contents. names stand at the marks; unique marks are
// longer than anything like them in the contents.
func (m *Module) merge3(ctx context.Context, r *Repo, mine, base, theirs string, names [3]string, unique bool) (text []byte, n int, bin bool, err error) {
	dir, err := os.MkdirTemp(m.scratch(), "three-")
	if err != nil {
		return nil, 0, false, err
	}
	defer os.RemoveAll(dir)
	size := 7
	for i, id := range []string{mine, base, theirs} {
		b := []byte{}
		if id != "" {
			a, err := m.run(ctx, call{repo: r, args: []string{"cat-file", "blob", id}, max: sideMax})
			if err != nil {
				return nil, 0, false, err
			}
			if a.code != 0 {
				return nil, 0, false, say(a.msg)
			}
			if b = a.out; a.cut || bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 || !utf8.Valid(b) {
				return nil, 0, true, nil
			}
		}
		if unique {
			run := 0
			for _, c := range b {
				if run++; c != '=' {
					run = 0
				}
				size = max(size, run+1)
			}
		}
		if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(i)), b, 0o600); err != nil {
			return nil, 0, false, err
		}
	}
	a, err := m.run(ctx, call{dir: dir, args: []string{"merge-file", "--stdout", "--diff3", "--marker-size=" + strconv.Itoa(size), "-L", names[0], "-L", names[1], "-L", names[2], "0", "1", "2"}, max: 3 * sideMax})
	if err != nil {
		return nil, 0, false, err
	}
	if a.code > 127 || a.cut {
		return nil, 0, true, nil // git does not see texts here
	}
	return a.out, a.code, false, nil
}

func (m *Module) scratch() string {
	_ = os.MkdirAll(m.State, 0o700)
	return m.State
}

// sections splits the combination at marks that cannot be part of the files,
// because their names are made up at this moment.
func (m *Module) sections(ctx context.Context, r *Repo, mine, base, theirs string) ([]Section, int, bool, error) {
	var b [12]byte
	_, _ = rand.Read(b[:])
	k := hex.EncodeToString(b[:])
	text, _, bin, err := m.merge3(ctx, r, mine, base, theirs, [3]string{k, k, k}, true)
	if err != nil || bin {
		return nil, 0, bin, err
	}
	out := []Section{}
	var now Section
	var part strings.Builder
	n, in, size := 0, 0, 0 // in: 0 the same, 1 mine, 2 origin, 3 theirs
	for l := range strings.Lines(string(text)) {
		t := strings.TrimRight(l, "\r\n")
		// Lines of marks are named by k; the one in the middle has no name, but
		// its length is its own.
		if size == 0 && strings.HasSuffix(t, " "+k) {
			size = len(t) - len(k) - 1
		}
		switch {
		case in == 0 && t == strings.Repeat("<", size)+" "+k:
			if part.Len() > 0 {
				out = append(out, Section{Same: part.String()})
			}
			n++
			now, in = Section{N: n}, 1
			part.Reset()
		case in == 1 && t == strings.Repeat("|", size)+" "+k:
			now.Mine, in = part.String(), 2
			part.Reset()
		case in == 2 && t == strings.Repeat("=", size):
			now.Base, in = part.String(), 3
			part.Reset()
		case in == 3 && t == strings.Repeat(">", size)+" "+k:
			now.Theirs, in = part.String(), 0
			part.Reset()
			out = append(out, now)
		default:
			part.WriteString(l)
		}
	}
	if part.Len() > 0 {
		out = append(out, Section{Same: part.String()})
	}
	return out, n, in != 0, nil
}

// Choice decides one section.
type Choice struct {
	N    int    `json:"n"`
	Take string `json:"take"` // mine, theirs, both or hand
	Text string `json:"text,omitempty"`
}

type SolveIn struct {
	Ref
	Path    safefs.Name `json:"path"`
	Version string      `json:"version"`
	// Take decides the whole file: mine, theirs, or hand for the file as it is
	// on the disk now. Empty: Choices has an answer for each section.
	Take    string   `json:"take,omitempty"`
	Choices []Choice `json:"choices,omitempty"`
}

type Solved struct {
	Left []safefs.Name `json:"left"`
}

func badChoice() error {
	return fault.Invalid("take", "Choose mine, theirs, both or by hand.")
}

// Solve writes the decision for one file.
func (m *Module) Solve(ctx context.Context, r *Repo, in SolveIn) (Solved, error) {
	out := Solved{Left: []safefs.Name{}}
	if !slices.Contains([]string{"", "mine", "theirs", "hand"}, in.Take) {
		return out, badChoice()
	}
	c, err := m.Conflict(ctx, r, in.Path)
	if err != nil {
		return out, err
	}
	if c.Version != in.Version && in.Take != "hand" {
		return out, fault.New(409, "GIT-CHANGED", "“"+in.Path.Display()+"” was changed in the meantime.", "Look at it again.").With("path", in.Path)
	}
	_, all, err := m.unmerged(ctx, r)
	if err != nil {
		return out, err
	}
	s := all[in.Path]
	mine, theirs := s[1], s[2]
	if m.swapped(r) {
		mine, theirs = theirs, mine
	}
	full := filepath.Join(r.Dir, string(in.Path))
	switch in.Take {
	case "hand":
		if marked(full) {
			return out, fault.New(409, "GIT-CONFLICT", "“"+in.Path.Display()+"” still holds both versions of a conflict.", "Decide in the editor which lines stay, and remove the marks.").With("path", in.Path)
		}
		if !exists(full) {
			err = m.settle(ctx, r, in.Path, side{})
		} else if st, e := os.Lstat(full); e != nil || st.IsDir() {
			err = fault.Invalid("path", "This is a folder now.")
		} else {
			_, err = m.must(ctx, call{repo: r, args: []string{"add", "--all", "--force", "--pathspec-from-file=-", "--pathspec-file-nul"}, stdin: bytes.NewReader(list([]safefs.Name{in.Path}))})
		}
	case "mine":
		err = m.settle(ctx, r, in.Path, mine)
	case "theirs":
		err = m.settle(ctx, r, in.Path, theirs)
	default:
		if c.Kind != "text" {
			return out, fault.Invalid("take", "Choose one of both versions for this file.")
		}
		text, e := compose(c, in.Choices)
		if e != nil {
			return out, e
		}
		id, e := m.must(ctx, call{repo: r, args: []string{"hash-object", "-w", "--stdin"}, stdin: strings.NewReader(text)})
		if e != nil {
			return out, e
		}
		err = m.settle(ctx, r, in.Path, side{mine.mode, strings.TrimSpace(string(id))})
	}
	if err != nil {
		return out, err
	}
	if !m.busy(r) { // after bringing back changes: they stay changes that are not chosen
		_, _ = m.must(ctx, call{repo: r, args: []string{"reset", "--quiet", "--pathspec-from-file=-", "--pathspec-file-nul", "HEAD"}, stdin: bytes.NewReader(list([]safefs.Name{in.Path}))})
	}
	out.Left, err = m.open3(ctx, r)
	return out, err
}

func (m *Module) busy(r *Repo) bool {
	for _, f := range []string{"MERGE_HEAD", "rebase-merge", "rebase-apply", "CHERRY_PICK_HEAD", "REVERT_HEAD", squashMark} {
		if exists(filepath.Join(r.git, f)) {
			return true
		}
	}
	return false
}

func compose(c Conflict, l []Choice) (string, error) {
	by := map[int]Choice{}
	for _, x := range l {
		if x.N < 1 || x.N > c.Total || !slices.Contains([]string{"mine", "theirs", "both", "hand"}, x.Take) {
			return "", badChoice()
		}
		by[x.N] = x
	}
	if left := c.Total - len(by); left > 0 {
		return "", stillOpen(left).With("sections", left)
	}
	var b strings.Builder
	add := func(s string) {
		if t := b.String(); s != "" && t != "" && !strings.HasSuffix(t, "\n") {
			b.WriteByte('\n')
		}
		b.WriteString(s)
	}
	for _, s := range c.Sections {
		if s.N == 0 {
			add(s.Same)
			continue
		}
		switch x := by[s.N]; x.Take {
		case "mine":
			add(s.Mine)
		case "theirs":
			add(s.Theirs)
		case "both":
			add(s.Mine)
			add(s.Theirs)
		default:
			if len(x.Text) > sideMax || strings.ContainsRune(x.Text, 0) {
				return "", fault.Invalid("text", "This text is too long.")
			}
			t := x.Text
			if t != "" && !strings.HasSuffix(t, "\n") {
				t += "\n"
			}
			add(t)
		}
	}
	return b.String(), nil
}

// settle makes one version the decision, on the disk and in the index.
func (m *Module) settle(ctx context.Context, r *Repo, p safefs.Name, s side) error {
	line := "0 " + strings.Repeat("0", 40) + "\t" + string(p) + "\x00"
	if s.id != "" {
		line += s.mode + " " + s.id + "\t" + string(p) + "\x00"
	}
	if _, err := m.must(ctx, call{repo: r, args: []string{"update-index", "-z", "--index-info"}, stdin: strings.NewReader(line)}); err != nil {
		return err
	}
	if s.id == "" {
		if err := unlink(r, p); err != nil && !missing(err) {
			return safefs.Fault(err, p)
		}
		return nil
	}
	_, err := m.must(ctx, call{repo: r, args: []string{"checkout-index", "--force", "--index", "-z", "--stdin"}, stdin: bytes.NewReader(list([]safefs.Name{p}))})
	return err
}

func stillOpen(n int) *fault.Fault {
	f := fault.Spec("GIT-07-E1").With("count", n)
	if f.Message = fmt.Sprintf("%d conflicts are still open.", n); n == 1 {
		f.Message = "One conflict is still open."
	}
	return f
}

type FinishIn struct {
	Ref
	Author Author   `json:"author"`
	Days   int      `json:"days,omitempty"`
	Path   []string `json:"path,omitempty"`
}

// Finish records the decisions. Commits that are placed on top one by one may
// bring the next conflict.
func (m *Module) Finish(ctx context.Context, r *Repo, in FinishIn) (Combined, error) {
	out := Combined{Locks: []safefs.Name{}}
	who, err := in.Author.env()
	if err != nil {
		return out, err
	}
	s, err := m.Status(ctx, r)
	if err != nil {
		return out, err
	}
	out.Before = s.Head
	if l, err := m.Points(ctx, r); err == nil { // the newest comes first
		if i := slices.IndexFunc(l, func(p Point) bool { return p.Why == "combine" || p.Why == "undo" }); i >= 0 {
			out.Point = l[i].ID
		}
	}
	open, err := m.open3(ctx, r)
	if err != nil {
		return out, err
	}
	if len(open) > 0 {
		return out, stillOpen(len(open)).With("files", display(open))
	}
	if s.Doing == "" {
		return out, fault.New(409, "GIT-NOTHING", "There is nothing to finish.", "Look at the changes again.")
	}
	// Somebody may have added a file with its marks in a terminal.
	b, err := m.git(ctx, r, "ls-files", "-z", "--resolve-undo")
	if err != nil {
		return out, err
	}
	bad, seen, ids := []safefs.Name{}, map[string]bool{}, map[string][]string{}
	for e := range strings.SplitSeq(string(b), "\x00") {
		if f, p, ok := strings.Cut(e, "\t"); ok {
			if x := strings.Fields(f); len(x) == 3 {
				ids[p] = append(ids[p], x[1])
			}
		}
	}
	// A file about conflicts holds such marks on its own.
	always := func(p string) bool {
		return slices.ContainsFunc(ids[p], func(id string) bool {
			b, err := m.git(ctx, r, "cat-file", "blob", id)
			return err == nil && markedText(b)
		})
	}
	for e := range strings.SplitSeq(string(b), "\x00") {
		_, p, ok := strings.Cut(e, "\t")
		if n := safefs.Name(p); ok && !seen[p] && checkPath(n) == nil {
			if seen[p] = true; marked(filepath.Join(r.Dir, p)) && !always(p) {
				bad = append(bad, n)
			} else {
				out.Solved++
			}
		}
	}
	if len(bad) > 0 {
		return out, stillOpen(len(bad)).With("files", display(bad)).With("marks", true)
	}
	args := []string{"commit", "--quiet", "--no-gpg-sign", "--no-status", "--no-edit", "--cleanup=strip"}
	switch s.Doing {
	case "squash":
		return out, m.end(ctx, r, &out, in.Author, in.Path, in.Days)
	case "rebase":
		args = []string{"rebase", "--continue"}
	}
	a, err := m.run(ctx, call{repo: r, args: args, env: who, hooks: true, path: in.Path, limit: 10 * time.Minute})
	if err != nil {
		return out, err
	}
	if a.code != 0 {
		if open, err := m.open3(ctx, r); err == nil && len(open) > 0 {
			out.Open, out.Locks, out.Commit = len(open), lockFiles(open), m.head(ctx, r)
			return out, nil
		}
		if f := m.hookFailed(r, a); f != nil {
			return out, f
		}
		return out, say(a.msg)
	}
	return out, m.end(ctx, r, &out, in.Author, in.Path, in.Days)
}

func display(l []safefs.Name) []string {
	out := []string{}
	for _, n := range l[:min(len(l), 50)] {
		out = append(out, n.Display())
	}
	return out
}

type Cancelled struct {
	Point  string `json:"point,omitempty"`
	Stayed bool   `json:"stayed,omitempty"`
}

// Cancel returns to the state before. What was decided so far is kept in a
// safety copy.
func (m *Module) Cancel(ctx context.Context, r *Repo, in FinishIn) (Cancelled, error) {
	out := Cancelled{}
	s, err := m.Status(ctx, r)
	if err != nil {
		return out, err
	}
	if s.Doing == "" && s.Open == 0 {
		return out, fault.New(409, "GIT-NOTHING", "There is nothing to cancel.", "Look at the changes again.")
	}
	paths := []safefs.Name{}
	for _, f := range s.Files {
		if !f.Module && f.Kind != "new" {
			paths = append(paths, f.Path)
		}
	}
	if len(paths) > 0 {
		d, err := m.draft(ctx, r)
		if err != nil {
			return out, err
		}
		defer d.drop()
		if err := d.present(ctx, paths); err != nil {
			return out, err
		}
		if out.Point, err = m.point(ctx, r, Point{Why: "cancel", Paths: paths}, d); err != nil {
			return out, err
		}
	}
	if s.Doing == "" { // conflicts after bringing back changes: this side stays
		open, all, err := m.unmerged(ctx, r)
		if err != nil {
			return out, err
		}
		for _, p := range open {
			if err := m.settle(ctx, r, p, all[p][1]); err != nil {
				return out, err
			}
		}
		_, err = m.must(ctx, call{repo: r, args: []string{"reset", "--quiet", "--pathspec-from-file=-", "--pathspec-file-nul", "HEAD"}, stdin: bytes.NewReader(list(open))})
		return out, err
	}
	if err := m.goBack(ctx, r); err != nil {
		return out, err
	}
	who := in.Author
	if who.Check() != nil {
		who = Author{"NOVA", "nova@localhost.invalid"}
	}
	out.Stayed, err = m.asideAgain(ctx, r, who)
	return out, err
}

// goBack ends whatever git is in the middle of.
func (m *Module) goBack(ctx context.Context, r *Repo) error {
	has := func(n string) bool { return exists(filepath.Join(r.git, n)) }
	var args []string
	switch {
	case has(squashMark):
		_ = os.Remove(filepath.Join(r.git, squashMark))
		_ = os.Remove(filepath.Join(r.git, "SQUASH_MSG"))
		args = []string{"reset", "--quiet", "--merge"}
	case has("MERGE_HEAD"):
		args = []string{"merge", "--abort"}
	case has("rebase-merge"), has("rebase-apply"):
		args = []string{"rebase", "--abort"}
	case has("REVERT_HEAD"):
		args = []string{"revert", "--abort"}
	case has("CHERRY_PICK_HEAD"):
		args = []string{"cherry-pick", "--abort"}
	default:
		return nil
	}
	_, err := m.must(ctx, call{repo: r, args: args, limit: 5 * time.Minute})
	return err
}

// Reopen asks the question of a decided file again.
func (m *Module) Reopen(ctx context.Context, r *Repo, p safefs.Name) error {
	if err := checkPath(p); err != nil {
		return err
	}
	a, err := m.run(ctx, call{repo: r, args: []string{"checkout", "--quiet", "--merge", "--", string(p)}})
	if err == nil && a.code != 0 {
		return fault.New(409, "GIT-SOLVED", "This decision cannot be taken back alone.", "Cancel the whole step, or edit the file.").WithDetail(tail(a.msg))
	}
	return err
}
