package git

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// File is one changed file.
type File struct {
	Path safefs.Name `json:"path"`
	From safefs.Name `json:"from,omitempty"` // of a moved file
	// Kind: modified, added, deleted, moved, new (not known to git yet),
	// conflict, type (a link instead of a file), mode (only the rights).
	Kind   string `json:"kind"`
	Staged bool   `json:"staged,omitempty"` // chosen with git add, for example in a terminal
	Module bool   `json:"module,omitempty"` // a repository inside
	Size   int64  `json:"size,omitempty"`   // of new files
}

// Heap is a folder with very many new files.
type Heap struct {
	Folder safefs.Name `json:"folder"`
	Files  int         `json:"files"`
}

type Status struct {
	Branch   string   `json:"branch"` // "" when no branch is active
	Head     string   `json:"head"`   // "" before the first commit
	Subject  string   `json:"subject,omitempty"`
	Upstream string   `json:"upstream,omitempty"`
	Remote   string   `json:"remote,omitempty"`
	Address  *Address `json:"address,omitempty"`
	Ahead    int      `json:"ahead"`
	Behind   int      `json:"behind"`
	Unsent   int      `json:"unsent"` // commits that no code host has
	Files    []File   `json:"files"`
	Total    int      `json:"total"`
	Heaps    []Heap   `json:"heaps"`
	ModeOnly int      `json:"modeOnly"`
	Doing    string   `json:"doing,omitempty"` // merge, rebase, pick, revert: begun elsewhere and not finished
	Shallow  bool     `json:"shallow"`
	Trusted  bool     `json:"trusted"`
	Checks   []string `json:"checks"` // the project's own checks before a commit
	Version  string   `json:"version"`
	Aside    int      `json:"aside"`    // changes that were put aside
	AsideOld int      `json:"asideOld"` // of them older than 60 days
	Open     int      `json:"open"`     // conflicts without a decision
}

const (
	filesMax = 3000
	heapMin  = 500
)

func (m *Module) git(ctx context.Context, r *Repo, args ...string) ([]byte, error) {
	return m.must(ctx, call{repo: r, args: args})
}

func (m *Module) line(ctx context.Context, r *Repo, args ...string) string {
	a, err := m.run(ctx, call{repo: r, args: args})
	if err != nil || a.code != 0 {
		return ""
	}
	return strings.TrimSpace(string(a.out))
}

func (m *Module) Status(ctx context.Context, r *Repo) (Status, error) {
	s := Status{Files: []File{}, Heaps: []Heap{}, Checks: []string{}, Trusted: r.Trusted}
	out, err := m.git(ctx, r, "--no-optional-locks", "status", "--porcelain=v2", "-z", "--branch", "--untracked-files=all", "--ignore-submodules=dirty", "--find-renames")
	if err != nil {
		return s, err
	}
	heaps := map[string]int{}
	parts := bytes.Split(out, []byte{0})
	for i := 0; i < len(parts); i++ {
		p := string(parts[i])
		if p == "" {
			continue
		}
		var f File
		switch p[0] {
		case '#':
			switch k, v, _ := strings.Cut(strings.TrimPrefix(p, "# "), " "); k {
			case "branch.oid":
				if v != "(initial)" {
					s.Head = v
				}
			case "branch.head":
				if v != "(detached)" {
					s.Branch = v
				}
			case "branch.upstream":
				s.Upstream = v
			case "branch.ab":
				a, b, _ := strings.Cut(v, " ")
				s.Ahead, _ = strconv.Atoi(strings.TrimPrefix(a, "+"))
				s.Behind, _ = strconv.Atoi(strings.TrimPrefix(b, "-"))
			}
			continue
		case '?':
			f = File{Path: safefs.Name(p[2:]), Kind: "new"}
			if strings.HasSuffix(p, "/") {
				f.Path, f.Module = safefs.Name(strings.TrimSuffix(p[2:], "/")), true
			}
			if j := strings.IndexByte(p[2:], '/'); j > 0 {
				heaps[p[2:2+j]]++
			}
		case '1', '2':
			n := 9
			if p[0] == '2' {
				n = 10
			}
			x := strings.SplitN(p, " ", n)
			if len(x) != n || len(x[1]) != 2 {
				continue
			}
			f = File{Path: safefs.Name(x[n-1]), Staged: x[1][0] != '.', Module: x[2][0] == 'S'}
			switch {
			case p[0] == '2':
				i++
				f.Kind = "moved"
				if i < len(parts) {
					f.From = safefs.Name(parts[i])
				}
			case strings.Contains(x[1], "D"):
				f.Kind = "deleted"
			case strings.Contains(x[1], "A"):
				f.Kind = "added"
			case strings.Contains(x[1], "T"):
				f.Kind = "type"
			case x[1] == ".M" && x[3] == x[4] && x[4] != x[5] && x[6] == x[7] && strings.HasPrefix(x[5], "100"):
				f.Kind = "mode" // confirmed below
			default:
				f.Kind = "modified"
			}
		case 'u':
			x := strings.SplitN(p, " ", 11)
			if len(x) != 11 {
				continue
			}
			f = File{Path: safefs.Name(x[10]), Kind: "conflict"}
		default:
			continue
		}
		s.Total++
		if f.Kind == "conflict" {
			s.Open++
		}
		if len(s.Files) < filesMax {
			s.Files = append(s.Files, f)
		}
	}
	for n, c := range heaps {
		if c >= heapMin {
			s.Heaps = append(s.Heaps, Heap{safefs.Name(n), c})
		}
	}
	slices.SortFunc(s.Heaps, func(a, b Heap) int { return b.Files - a.Files })
	m.modes(ctx, r, &s)
	root, err := os.OpenRoot(r.Dir)
	if err == nil {
		defer root.Close()
		for i := range s.Files {
			if f := &s.Files[i]; f.Kind == "new" && !f.Module && i < 500 {
				if st, err := root.Lstat(string(f.Path)); err == nil {
					f.Size = st.Size()
				}
			}
		}
	}
	if s.Head != "" {
		s.Subject = clean(m.line(ctx, r, "log", "-1", "--no-show-signature", "--format=%s"))
		if n, err := strconv.Atoi(m.line(ctx, r, "rev-list", "--count", "HEAD", "--not", "--remotes")); err == nil {
			s.Unsent = n
		}
	}
	s.Remote, s.Address = m.remote(ctx, r, s.Branch)
	has := func(n string) bool { _, err := os.Lstat(filepath.Join(r.git, n)); return err == nil }
	switch {
	case has(squashMark):
		s.Doing = "squash"
	case has("MERGE_HEAD"):
		s.Doing = "merge"
	case has("rebase-merge"), has("rebase-apply"):
		s.Doing = "rebase"
	case has("CHERRY_PICK_HEAD"):
		s.Doing = "pick"
	case has("REVERT_HEAD"):
		s.Doing = "revert"
	}
	s.Shallow = m.shallow(r)
	s.Aside, s.AsideOld = m.waiting(ctx, r)
	s.Checks = m.checks(ctx, r)
	s.Version = s.Head + " " + strconv.Itoa(s.Total)
	return s, nil
}

// modes finds out whether only the rights of a file have changed.
func (m *Module) modes(ctx context.Context, r *Repo, s *Status) {
	some := false
	for _, f := range s.Files {
		some = some || f.Kind == "mode"
	}
	if !some {
		return
	}
	content := map[safefs.Name]bool{}
	out, err := m.git(ctx, r, "--no-optional-locks", "diff", "--no-ext-diff", "--no-textconv", "--ignore-submodules=dirty", "--numstat", "-z")
	for l := range bytes.SplitSeq(out, []byte{0}) {
		if x := bytes.SplitN(l, []byte{'\t'}, 3); len(x) == 3 && string(x[0])+string(x[1]) != "00" {
			content[safefs.Name(x[2])] = true
		}
	}
	for i := range s.Files {
		if f := &s.Files[i]; f.Kind == "mode" {
			if err != nil || content[f.Path] {
				f.Kind = "modified"
			} else {
				s.ModeOnly++
			}
		}
	}
}

// checks names the programs that would run before a commit.
func (m *Module) checks(ctx context.Context, r *Repo) []string {
	out := []string{}
	if !r.Trusted {
		// Named, so that a person knows what trust would switch on.
		for _, n := range []string{"pre-commit", "commit-msg", "prepare-commit-msg"} {
			if st, err := os.Lstat(filepath.Join(r.common, "hooks", n)); err == nil && st.Mode()&0o111 != 0 {
				out = append(out, n)
			}
		}
		return out
	}
	a, err := m.run(ctx, call{repo: r, hooks: true, args: []string{"rev-parse", "--git-path", "hooks"}})
	if err != nil || a.code != 0 {
		return out
	}
	dir := strings.TrimSpace(string(a.out))
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(r.Dir, dir)
	}
	for _, n := range []string{"pre-commit", "commit-msg", "prepare-commit-msg"} {
		if st, err := os.Stat(filepath.Join(dir, n)); err == nil && st.Mode()&0o111 != 0 {
			out = append(out, n)
		}
	}
	return out
}

var refRule = regexp.MustCompile(`^[^\x00-\x20\x7f~^:?*\[\\-][^\x00-\x20\x7f~^:?*\[\\]*$`)

// remote finds the code host of a branch.
func (m *Module) remote(ctx context.Context, r *Repo, branch string) (string, *Address) {
	name := ""
	if branch != "" {
		name = m.line(ctx, r, "config", "--get", "branch."+branch+".remote")
	}
	if name == "" || !refRule.MatchString(name) {
		all := strings.Fields(m.line(ctx, r, "remote"))
		switch {
		case slices.Contains(all, "origin"):
			name = "origin"
		case len(all) == 1 && refRule.MatchString(all[0]):
			name = all[0]
		default:
			return "", nil
		}
	}
	a, err := ParseAddress(m.line(ctx, r, "remote", "get-url", "--", name))
	if err != nil {
		return name, nil
	}
	a.secret = ""
	return name, &a
}

// ---- Differences -----------------------------------------------------------

type DiffIn struct {
	Ref
	Path   safefs.Name `json:"path"`
	From   safefs.Name `json:"from,omitempty"`
	Commit string      `json:"commit,omitempty"` // a commit against the one before
	Since  string      `json:"since,omitempty"`  // or against this one
	Spaces bool        `json:"ignoreSpaces,omitempty"`
	Around int         `json:"around,omitempty"` // lines around a change
}

// Line of a difference: K is " ", "-" or "+", O and N are its numbers in the
// old and the new file.
type Line struct {
	K string `json:"k"`
	T string `json:"t"`
	O int    `json:"o,omitempty"`
	N int    `json:"n,omitempty"`
	// Bare: the last line without a line break.
	Bare bool `json:"bare,omitempty"`
}

type Hunk struct {
	Old   int    `json:"old"`
	New   int    `json:"new"`
	About string `json:"about,omitempty"` // the function or section
	Lines []Line `json:"lines"`
}

type Diff struct {
	Path    safefs.Name `json:"path"`
	Binary  bool        `json:"binary,omitempty"`
	Cut     bool        `json:"cut,omitempty"` // too long, only the beginning
	OldMode string      `json:"oldMode,omitempty"`
	NewMode string      `json:"newMode,omitempty"`
	Hunks   []Hunk      `json:"hunks"`
	// Odd: some bytes are not text in UTF-8, so single lines cannot be chosen.
	Odd     bool   `json:"odd,omitempty"`
	Version string `json:"version"` // of the content that was compared
}

const (
	diffMax   = 2 << 20
	diffLines = 20_000
)

var commitRule = regexp.MustCompile(`^[0-9a-f]{40}(?:[0-9a-f]{24})?$`)

func checkPath(n safefs.Name) error {
	if err := n.CheckRelative(); err != nil || strings.HasPrefix(string(n)+"/", ".git/") {
		return fault.Invalid("path", "This is not a file of the repository.")
	}
	return nil
}

func (m *Module) base(ctx context.Context, r *Repo) (string, error) {
	if h := m.line(ctx, r, "rev-parse", "--verify", "--quiet", "HEAD^{commit}"); h != "" {
		return h, nil
	}
	out, err := m.must(ctx, call{repo: r, args: []string{"hash-object", "-t", "tree", "--stdin"}, stdin: strings.NewReader("")})
	return strings.TrimSpace(string(out)), err
}

func (m *Module) Diff(ctx context.Context, r *Repo, in DiffIn) (Diff, error) {
	d := Diff{Path: in.Path, Hunks: []Hunk{}}
	if err := checkPath(in.Path); err != nil {
		return d, err
	}
	paths := []string{string(in.Path)}
	if in.From != "" {
		if err := checkPath(in.From); err != nil {
			return d, err
		}
		paths = append(paths, string(in.From))
	}
	args := []string{"--no-optional-locks", "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--find-renames", "--submodule=short", "--ignore-submodules=dirty", "--no-indent-heuristic", "--diff-algorithm=histogram",
		"--src-prefix=a/", "--dst-prefix=b/", "-U" + strconv.Itoa(min(max(in.Around, 3), 100_000))}
	if in.Spaces {
		args = append(args, "--ignore-all-space")
	}
	if in.Commit != "" {
		if !commitRule.MatchString(in.Commit) {
			return d, fault.Invalid("commit", "This is not a commit.")
		}
		if in.Since != "" && !commitRule.MatchString(in.Since) {
			return d, fault.Invalid("since", "This is not a commit.")
		}
		parent := in.Since
		if parent == "" {
			parent = m.line(ctx, r, "rev-parse", "--verify", "--quiet", in.Commit+"^1")
		}
		if parent == "" {
			out, err := m.must(ctx, call{repo: r, args: []string{"hash-object", "-t", "tree", "--stdin"}, stdin: strings.NewReader("")})
			if err != nil {
				return d, err
			}
			parent = strings.TrimSpace(string(out))
		}
		args = append(args, parent, in.Commit)
	} else {
		known, err := m.git(ctx, r, "--no-optional-locks", "ls-files", "-z", "--", string(in.Path))
		if err != nil {
			return d, err
		}
		base, err := m.base(ctx, r)
		if err != nil {
			return d, err
		}
		inHead := m.line(ctx, r, "ls-tree", "--name-only", base, "--", string(in.Path)) != ""
		if len(known) == 0 && !inHead {
			return m.fresh(r, d)
		}
		args = append(args, base)
	}
	a, err := m.run(ctx, call{repo: r, args: append(append(args, "--"), paths...), max: diffMax})
	if err != nil {
		return d, err
	}
	if a.code != 0 {
		return d, say(a.msg)
	}
	d.Cut = a.cut
	parse(&d, string(a.out))
	d.Version = m.version(r, in.Path)
	return d, nil
}

// version changes with the file on the disk.
func (m *Module) version(r *Repo, p safefs.Name) string {
	d, base, err := safefs.Locate(safefs.Name(r.Dir).Join(p))
	if err != nil {
		return "gone"
	}
	defer d.Close()
	i, err := d.Lstat(base)
	if err != nil {
		return "gone"
	}
	return i.Version()
}

// fresh shows a new file as added.
func (m *Module) fresh(r *Repo, d Diff) (Diff, error) {
	dir, base, err := safefs.Locate(safefs.Name(r.Dir).Join(d.Path))
	if err != nil {
		return d, safefs.Fault(err, d.Path)
	}
	defer dir.Close()
	i, err := dir.Lstat(base)
	if err != nil {
		return d, safefs.Fault(err, d.Path)
	}
	d.Version = i.Version()
	if i.Kind == safefs.Link {
		to, _ := dir.Readlink(base)
		d.NewMode, d.Hunks = "120000", []Hunk{{New: 1, Lines: []Line{{K: "+", T: to.Display(), N: 1, Bare: true}}}}
		return d, nil
	}
	f, _, err := dir.OpenFile(base)
	if err != nil {
		if errors.Is(err, safefs.ErrSpecial) || i.Kind == safefs.Folder {
			d.Binary = true
			return d, nil
		}
		return d, safefs.Fault(err, d.Path)
	}
	defer f.Close()
	b := make([]byte, diffMax)
	n, _ := readFull(f, b)
	b, d.Cut = b[:n], i.Size > diffMax
	if bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 {
		d.Binary = true
		return d, nil
	}
	d.Odd = !utf8.Valid(b)
	h := Hunk{New: 1, Lines: []Line{}}
	for l := range strings.Lines(string(b)) {
		if len(h.Lines) >= diffLines {
			d.Cut = true
			break
		}
		h.Lines = append(h.Lines, Line{K: "+", T: strings.TrimSuffix(l, "\n"), N: len(h.Lines) + 1, Bare: !strings.HasSuffix(l, "\n")})
	}
	if len(h.Lines) > 0 {
		d.Hunks = []Hunk{h}
	}
	return d, nil
}

func readFull(f *os.File, b []byte) (n int, err error) {
	for n < len(b) && err == nil {
		var k int
		k, err = f.Read(b[n:])
		n += k
	}
	return n, err
}

var hunkRule = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@ ?(.*)$`)

// parse reads the form of git for a single file.
func parse(d *Diff, text string) {
	var h *Hunk
	o, n, count := 0, 0, 0
	for l := range strings.Lines(text) {
		l = strings.TrimSuffix(l, "\n")
		if m := hunkRule.FindStringSubmatch(l); m != nil {
			o, _ = strconv.Atoi(m[1])
			n, _ = strconv.Atoi(m[2])
			d.Hunks = append(d.Hunks, Hunk{Old: o, New: n, About: m[3], Lines: []Line{}})
			h = &d.Hunks[len(d.Hunks)-1]
			continue
		}
		if h == nil {
			switch k, v, _ := strings.Cut(l, " mode "); k {
			case "old", "deleted file":
				d.OldMode = v
			case "new", "new file":
				d.NewMode = v
			}
			if strings.HasPrefix(l, "Binary files ") {
				d.Binary = true
			}
			continue
		}
		if l == "" || count >= diffLines {
			d.Cut = d.Cut || count >= diffLines
			continue
		}
		x := Line{K: l[:1], T: l[1:]}
		d.Odd = d.Odd || !utf8.ValidString(x.T)
		switch l[0] {
		case ' ':
			x.O, x.N = o, n
			o, n = o+1, n+1
		case '-':
			x.O = o
			o++
		case '+':
			x.N = n
			n++
		case '\\':
			if k := len(h.Lines); k > 0 {
				h.Lines[k-1].Bare = true
			}
			continue
		default:
			// A second file begins, for example after a change of the type.
			h = nil
			continue
		}
		h.Lines = append(h.Lines, x)
		count++
	}
}

// ---- History ---------------------------------------------------------------

type Commit struct {
	ID      string    `json:"id"`
	Short   string    `json:"short"`
	Parents []string  `json:"parents"`
	Author  string    `json:"author"`
	Email   string    `json:"email,omitempty"`
	At      time.Time `json:"at"`
	Subject string    `json:"subject"`
	Body    string    `json:"body,omitempty"`
	Names   []string  `json:"names"` // branches and tags
}

type HistoryIn struct {
	Ref
	Search string `json:"search,omitempty"` // in the messages
	Skip   int    `json:"skip,omitempty"`
	Limit  int    `json:"limit,omitempty"`
	Author string `json:"author,omitempty"`
	// Since and Until are days; Path one file, also under its former names.
	Since string      `json:"since,omitempty"`
	Until string      `json:"until,omitempty"`
	Path  safefs.Name `json:"path,omitempty"`
	// Every: all branches, and not only what leads to the present state.
	Every bool `json:"every,omitempty"`
}

type History struct {
	Commits []Commit `json:"commits"`
	More    bool     `json:"more"`
	// Short: this is the end only because older history was not fetched.
	Short bool `json:"short"`
}

const commitForm = "--format=%H%x00%h%x00%P%x00%an%x00%ae%x00%cI%x00%D%x00%s%x00%b%x00%x01"

func (m *Module) commits(ctx context.Context, r *Repo, args ...string) ([]Commit, error) {
	out, err := m.git(ctx, r, append([]string{"--no-optional-locks", "log", "--no-show-signature", "--no-color", "--decorate=short", "--decorate-refs-exclude=refs/nova/", commitForm}, args...)...)
	if err != nil {
		return nil, err
	}
	list := []Commit{}
	for e := range strings.SplitSeq(string(out), "\x00\x01") {
		f := strings.Split(strings.TrimPrefix(e, "\n"), "\x00")
		if len(f) != 9 {
			continue
		}
		c := Commit{ID: f[0], Short: f[1], Parents: strings.Fields(f[2]), Author: clean(f[3]), Email: clean(f[4]), Subject: clean(f[7]), Body: clean(strings.TrimSpace(f[8])), Names: []string{}}
		c.At, _ = time.Parse(time.RFC3339, f[5])
		for n := range strings.SplitSeq(f[6], ", ") {
			if n = strings.TrimPrefix(strings.TrimPrefix(n, "HEAD -> "), "tag: "); n != "" && n != "HEAD" {
				c.Names = append(c.Names, n)
			}
		}
		if len(c.Body) > 8000 {
			c.Body = c.Body[:8000] + "…"
		}
		list = append(list, c)
	}
	return list, nil
}

func (m *Module) History(ctx context.Context, r *Repo, in HistoryIn) (History, error) {
	h := History{Commits: []Commit{}}
	if m.line(ctx, r, "rev-parse", "--verify", "--quiet", "HEAD^{commit}") == "" {
		return h, nil
	}
	n := min(max(in.Limit, 1), 200)
	args := []string{"--skip=" + strconv.Itoa(max(in.Skip, 0)), "--max-count=" + strconv.Itoa(n+1)}
	if s := strings.TrimSpace(in.Search); s != "" {
		if len(s) > 200 || strings.ContainsAny(s, "\x00\n") {
			return h, fault.Invalid("search", "This is too long to search for.")
		}
		args = append(args, "--fixed-strings", "--regexp-ignore-case", "--grep="+s)
	}
	if s := strings.TrimSpace(in.Author); s != "" {
		if len(s) > 200 || strings.ContainsAny(s, "\x00\n") {
			return h, fault.Invalid("author", "This is too long to search for.")
		}
		args = append(args, "--fixed-strings", "--regexp-ignore-case", "--author="+s)
	}
	for _, x := range [][3]string{{"since", in.Since, "T00:00:00"}, {"until", in.Until, "T23:59:59"}} {
		if x[1] == "" {
			continue
		}
		if _, err := time.Parse(time.DateOnly, x[1]); err != nil {
			return h, fault.Invalid(x[0], "This is not a day.")
		}
		args = append(args, "--"+x[0]+"="+x[1]+x[2])
	}
	start := []string{"HEAD"}
	if in.Every {
		start = append(start, "--branches", "--remotes", "--tags")
	}
	args = append(args, start...)
	if args = append(args, "--"); in.Path != "" {
		if err := checkPath(in.Path); err != nil {
			return h, err
		}
		if !in.Every {
			args = append([]string{"--follow"}, args...)
		}
		args = append(args, string(in.Path))
	}
	l, err := m.commits(ctx, r, args...)
	if err != nil {
		return h, err
	}
	if h.More = len(l) > n; h.More {
		l = l[:n]
	}
	h.Short = !h.More && m.shallow(r)
	h.Commits = l
	return h, nil
}

type CommitIn struct {
	Ref
	Commit string `json:"commit"`
}

// Changed lists the files of a commit.
func (m *Module) Changed(ctx context.Context, r *Repo, commit string) ([]File, error) {
	if !commitRule.MatchString(commit) {
		return nil, fault.Invalid("commit", "This is not a commit.")
	}
	args := []string{"diff-tree", "--no-ext-diff", "--no-textconv", "--root", "--no-commit-id", "-r", "-z", "-M", "--name-status", "-m", "--first-parent", commit}
	out, err := m.git(ctx, r, args...)
	if err != nil {
		return nil, err
	}
	return nameStatus(out), nil
}

// nameStatus reads --name-status -z.
func nameStatus(out []byte) []File {
	list := []File{}
	p := strings.Split(string(out), "\x00")
	for i := 0; i+1 < len(p) && len(list) < filesMax; i += 2 {
		if p[i] == "" {
			break
		}
		f := File{Path: safefs.Name(p[i+1])}
		switch p[i][0] {
		case 'A':
			f.Kind = "added"
		case 'D':
			f.Kind = "deleted"
		case 'R', 'C':
			if i+2 >= len(p) {
				return list
			}
			f.Kind, f.From, f.Path = "moved", safefs.Name(p[i+1]), safefs.Name(p[i+2])
			i++
		case 'T':
			f.Kind = "type"
		default:
			f.Kind = "modified"
		}
		list = append(list, f)
	}
	return list
}

func missing(err error) bool { return errors.Is(err, fs.ErrNotExist) }
