package git

import (
	"bytes"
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

// Changes that were put aside are ordinary entries of git stash, so a terminal
// shows the same list. They are brought back file by file: what would happen
// is known before the working folder is touched.

const (
	asideMost = 200
	asideOld  = 60 * 24 * time.Hour
	stash     = "refs/stash"
)

type AsideIn struct {
	Ref
	Name   string `json:"name,omitempty"`
	New    bool   `json:"new"` // with files that git does not know yet
	Author Author `json:"author"`
}

// Aside is one entry.
type Aside struct {
	ID     string        `json:"id"`
	At     time.Time     `json:"at"`
	Name   string        `json:"name"`
	Branch string        `json:"branch"`
	Gone   bool          `json:"gone,omitempty"` // the branch was removed
	Old    bool          `json:"old,omitempty"`
	Files  []safefs.Name `json:"files"` // the first ones
	Total  int           `json:"total"`
}

func (m *Module) waiting(ctx context.Context, r *Repo) (n, old int) {
	for l := range strings.Lines(m.line(ctx, r, "log", "--walk-reflogs", "--format=%ct", "--max-count=1000", stash, "--")) {
		at, err := strconv.ParseInt(strings.TrimSpace(l), 10, 64)
		if err != nil {
			continue
		}
		if n++; time.Since(time.Unix(at, 0)) > asideOld {
			old++
		}
	}
	return n, old
}

// Asides lists what was put aside, the youngest first.
func (m *Module) Asides(ctx context.Context, r *Repo) ([]Aside, error) {
	list := []Aside{}
	if m.tip(ctx, r, stash) == "" {
		return list, nil
	}
	b, err := m.git(ctx, r, "log", "--walk-reflogs", "--no-show-signature", "--first-parent", "-m", "--name-only", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", "--max-count=1000", "--format=%x01%H%x00%cI%x00%gs%x00%P%x00", stash, "--")
	if err != nil {
		return nil, err
	}
	for i, e := range strings.Split(string(b), "\x01") {
		f := strings.SplitN(e, "\x00", 5)
		if i == 0 || len(f) != 5 || !commitRule.MatchString(f[0]) {
			continue
		}
		a := Aside{ID: f[0], Files: []safefs.Name{}}
		a.At, _ = time.Parse(time.RFC3339, f[1])
		a.Old = time.Since(a.At) > asideOld
		a.Branch, a.Name = asideName(f[2])
		names := strings.Split(strings.Trim(f[4], "\n\x00"), "\x00")
		if p := strings.Fields(f[3]); len(p) == 3 && i <= 50 && commitRule.MatchString(p[2]) { // new files are kept beside
			if x, err := m.git(ctx, r, "ls-tree", "-r", "-z", "--name-only", "--full-tree", p[2]); err == nil {
				names = append(names, strings.Split(strings.Trim(string(x), "\x00"), "\x00")...)
			}
		}
		for _, n := range names {
			if n = strings.Trim(n, "\n"); n == "" {
				continue
			}
			if a.Total++; len(a.Files) < 20 {
				a.Files = append(a.Files, safefs.Name(n))
			}
		}
		if a.Branch != "" {
			a.Gone = !refRule.MatchString(a.Branch) || m.tip(ctx, r, heads+a.Branch) == ""
		}
		list = append(list, a)
	}
	return list, nil
}

// asideName reads "On main: text" and "WIP on main: 1234567 text".
func asideName(s string) (branch, name string) {
	head, name, ok := strings.Cut(s, ": ")
	if !ok {
		return "", clean(s)
	}
	head = strings.TrimPrefix(head, "WIP ")
	if b, ok := strings.CutPrefix(strings.Replace(head, "On ", "on ", 1), "on "); ok && b != "(no branch)" {
		branch = b
	}
	return clean(branch), clean(name)
}

// PutAside stores all changes under a name and leaves a clean folder.
func (m *Module) PutAside(ctx context.Context, r *Repo, in AsideIn) (Aside, error) {
	out := Aside{Files: []safefs.Name{}}
	who, err := in.Author.env()
	if err != nil {
		return out, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if len(in.Name) > 200 || clean(in.Name) != in.Name || strings.Contains(in.Name, "\n") {
		return out, fault.Invalid("name", "Use one short line.")
	}
	s, err := m.Status(ctx, r)
	if err != nil {
		return out, err
	}
	n := 0
	for _, f := range s.Files {
		if !f.Module && (f.Kind != "new" || in.New) {
			n++
		}
	}
	switch {
	case s.Doing != "" || s.Open > 0:
		return out, unfinished(s.Doing)
	case s.Head == "":
		return out, fault.New(409, "GIT-FIRST", "There is no commit yet, so there is no state to go back to.", "Record your changes first.")
	case n == 0:
		return out, fault.New(409, "GIT-NOTHING", "There are no changes to put aside.", "Change something first, or include the new files.")
	case s.Aside >= asideMost:
		return out, fault.New(409, "GIT-ASIDE-FULL", "200 entries are put aside already.", "Bring some back or remove them.")
	}
	if in.Name == "" {
		in.Name = time.Now().UTC().Format("2006-01-02 15:04")
		if s.Branch != "" {
			in.Name += " " + s.Branch
		}
	}
	args := []string{"stash", "push", "--quiet", "--message=" + in.Name}
	if in.New {
		args = append(args, "--include-untracked")
	}
	// Git itself uses a pattern for "everything" here; no path is given.
	if _, err := m.must(ctx, call{repo: r, args: args, env: append(who, patterns), limit: 5 * time.Minute}); err != nil {
		return out, err
	}
	l, err := m.Asides(ctx, r)
	if err != nil || len(l) == 0 {
		return out, err
	}
	return l[0], nil
}

type BringIn struct {
	Ref
	ID string `json:"id"`
	// Files to bring back; empty for all of them.
	Files []safefs.Name `json:"files,omitempty"`
	// Conflicts: go on although lines do not fit. They are decided one by one.
	Conflicts bool   `json:"conflicts,omitempty"`
	Keep      bool   `json:"keep,omitempty"`
	Author    Author `json:"author"`
	Days      int    `json:"days,omitempty"`
}

type Brought struct {
	Point     string        `json:"point,omitempty"`
	Files     int           `json:"files"`
	Conflicts []safefs.Name `json:"conflicts"`
	Kept      bool          `json:"kept"` // the entry is still on the list
}

// side is a file in one state; a missing one has no id.
type side struct{ mode, id string }

func (m *Module) sides(ctx context.Context, r *Repo, tree string) (map[string]side, error) {
	a, err := m.run(ctx, call{repo: r, args: []string{"ls-tree", "-r", "-z", "--full-tree", tree}, max: treeSize, limit: time.Minute})
	if err != nil {
		return nil, err
	}
	if a.code != 0 {
		return nil, say(a.msg)
	}
	out := map[string]side{}
	for e := range strings.SplitSeq(string(a.out), "\x00") {
		head, p, ok := strings.Cut(e, "\t")
		if f := strings.Fields(head); ok && len(f) == 3 && f[1] == "blob" {
			out[p] = side{f[0], f[2]}
		}
	}
	return out, nil
}

// pairs reads the two sides of each file that differs between two trees.
func (m *Module) pairs(ctx context.Context, r *Repo, a, b string) (map[string][2]side, error) {
	x, err := m.git(ctx, r, "diff-tree", "-r", "-z", "--no-renames", "--no-ext-diff", "--raw", "--no-abbrev", a, b, "--")
	if err != nil {
		return nil, err
	}
	out, l := map[string][2]side{}, strings.Split(string(x), "\x00")
	for i := 0; i+1 < len(l); i += 2 {
		f := strings.Fields(strings.TrimPrefix(l[i], ":"))
		if len(f) != 5 || f[0] == "160000" || f[1] == "160000" {
			continue
		}
		p := [2]side{{f[0], f[2]}, {f[1], f[3]}}
		for j := range p {
			if p[j].mode == "000000" {
				p[j] = side{}
			}
		}
		out[l[i+1]] = p
	}
	return out, nil
}

func (m *Module) entry(ctx context.Context, r *Repo, id string) (Aside, int, error) {
	if commitRule.MatchString(id) {
		l, err := m.Asides(ctx, r)
		if err != nil {
			return Aside{}, 0, err
		}
		if i := slices.IndexFunc(l, func(a Aside) bool { return a.ID == id }); i >= 0 {
			return l[i], i, nil
		}
	}
	return Aside{}, 0, fault.New(404, "GIT-NO-ASIDE", "These changes are not on the list any more.", "Look at the list again, or under the safety copies.")
}

// inside of an entry: before and after of every file, with the new ones.
func (m *Module) content(ctx context.Context, r *Repo, id string) (map[string][2]side, error) {
	all, err := m.pairs(ctx, r, id+"^1", id)
	if err != nil {
		return nil, err
	}
	if m.tip(ctx, r, id+"^3") != "" {
		fresh, err := m.sides(ctx, r, id+"^3")
		if err != nil {
			return nil, err
		}
		for p, s := range fresh {
			all[p] = [2]side{{}, s}
		}
	}
	return all, nil
}

// AsideFiles lists everything in an entry.
func (m *Module) AsideFiles(ctx context.Context, r *Repo, id string) ([]File, error) {
	if _, _, err := m.entry(ctx, r, id); err != nil {
		return nil, err
	}
	all, err := m.content(ctx, r, id)
	if err != nil {
		return nil, err
	}
	l := []File{}
	for p, s := range all {
		f := File{Path: safefs.Name(p), Kind: "modified"}
		switch {
		case s[0].id == "":
			f.Kind = "new"
		case s[1].id == "":
			f.Kind = "deleted"
		}
		l = append(l, f)
	}
	slices.SortFunc(l, func(a, b File) int { return strings.Compare(string(a.Path), string(b.Path)) })
	return l[:min(len(l), filesMax)], nil
}

// AsideDiff shows one file of an entry.
func (m *Module) AsideDiff(ctx context.Context, r *Repo, id string, p safefs.Name) (Diff, error) {
	if err := checkPath(p); err != nil {
		return Diff{}, err
	}
	if _, _, err := m.entry(ctx, r, id); err != nil {
		return Diff{}, err
	}
	if m.tip(ctx, r, id+"^3") != "" && m.line(ctx, r, "ls-tree", "--name-only", "--full-tree", id+"^3", "--", string(p)) != "" {
		return m.Diff(ctx, r, DiffIn{Path: p, Commit: m.tip(ctx, r, id+"^3")})
	}
	return m.Diff(ctx, r, DiffIn{Path: p, Commit: id})
}

// Bring applies an entry to the present files.
func (m *Module) Bring(ctx context.Context, r *Repo, in BringIn) (Brought, error) {
	out := Brought{Conflicts: []safefs.Name{}}
	a, _, err := m.entry(ctx, r, in.ID)
	if err != nil {
		return out, err
	}
	if s, err := m.Status(ctx, r); err != nil {
		return out, err
	} else if s.Doing != "" || s.Open > 0 {
		return out, unfinished(s.Doing)
	}
	all, err := m.content(ctx, r, a.ID)
	if err != nil {
		return out, err
	}
	if len(in.Files) > 0 {
		some := map[string][2]side{}
		for _, f := range in.Files {
			x, ok := all[string(f)]
			if !ok {
				return out, fault.Invalid("files", "This file is not part of the entry.")
			}
			some[string(f)] = x
		}
		all = some
	}
	out.Conflicts, out.Files, out.Point, err = m.apply3(ctx, r, all, "bring", in.Conflicts)
	if err != nil {
		if code409(err) == "GIT-08-E1" {
			err = fault.From(err).With("id", a.ID)
		}
		return out, err
	}
	if out.Kept = in.Keep || len(in.Files) > 0 || len(out.Conflicts) > 0; !out.Kept {
		_, err = m.DropAside(ctx, r, a.ID, in.Days)
	}
	return out, err
}

// apply3 changes files from a first to a second state, over the present one.
// Files where that does not fit are named before anything is touched; with
// conflicts they are written with both versions and wait for a decision.
func (m *Module) apply3(ctx context.Context, r *Repo, all map[string][2]side, why string, conflicts bool) (left []safefs.Name, files int, point string, err error) {
	left = []safefs.Name{}
	paths := []safefs.Name{}
	for p := range all {
		if err := checkPath(safefs.Name(p)); err != nil || dotGit(p) {
			return left, 0, "", fault.New(409, "GIT-BAD-NAME", "The changes contain a file name that is not safe: “"+safefs.Name(p).Display()+"”.", "Choose the other files.")
		}
		paths = append(paths, safefs.Name(p))
	}
	slices.Sort(paths)
	d, err := m.draft(ctx, r)
	if err != nil {
		return left, 0, "", err
	}
	defer d.drop()
	if err := d.present(ctx, paths); err != nil {
		return left, 0, "", err
	}
	now, err := d.sides(ctx, paths)
	if err != nil {
		return left, 0, "", err
	}
	var index bytes.Buffer // what the files become
	var open bytes.Buffer  // the three versions of a conflict
	write, gone := []safefs.Name{}, []safefs.Name{}
	zero := strings.Repeat("0", 40)
	for _, p := range paths {
		base, theirs, mine := all[string(p)][0], all[string(p)][1], now[string(p)]
		if mine == theirs || base == theirs {
			continue
		}
		to, ok := theirs, mine == base
		if !ok && mine.id == base.id && mine.id != "" { // only the rights differ
			ok = true
		}
		if !ok && mine.id != "" && theirs.id != "" && strings.HasPrefix(mine.mode, "100") && strings.HasPrefix(theirs.mode, "100") {
			text, n, bin, err := m.merge3(ctx, r, mine.id, base.id, theirs.id, [3]string{"now", "before", "put aside"}, false)
			if err != nil {
				return left, 0, "", err
			}
			if ok = n == 0 && !bin; !bin {
				id, err := d.git(ctx, text, "hash-object", "-w", "--stdin")
				if err != nil {
					return left, 0, "", err
				}
				to = side{mine.mode, strings.TrimSpace(string(id))}
			} else {
				to = mine
			}
		} else if !ok && to.id == "" {
			to = mine // removed there, changed here: the file stays until it is decided
		}
		files++
		if !ok {
			left = append(left, p)
			open.WriteString("0 " + zero + "\t" + string(p) + "\x00")
			for i, s := range []side{base, mine, theirs} {
				if s.id != "" {
					open.WriteString(s.mode + " " + s.id + " " + strconv.Itoa(i+1) + "\t" + string(p) + "\x00")
				}
			}
		}
		if to.id == "" {
			gone = append(gone, p)
			continue
		}
		write = append(write, p)
		index.WriteString(to.mode + " " + to.id + "\t" + string(p) + "\x00")
	}
	if len(left) > 0 && !conflicts {
		names := []string{}
		for _, p := range left {
			names = append(names, p.Display())
		}
		return left, 0, "", fault.Spec("GIT-08-E1").With("files", names)
	}
	if point, err = m.point(ctx, r, Point{Why: why, Paths: paths}, d); err != nil {
		return left, 0, "", err
	}
	if index.Len() > 0 {
		if _, err := d.git(ctx, index.Bytes(), "update-index", "-z", "--index-info"); err != nil {
			return left, 0, point, err
		}
		if _, err := d.git(ctx, list(write), "checkout-index", "--force", "-z", "--stdin"); err != nil {
			return left, 0, point, err
		}
	}
	for _, p := range gone {
		if err := unlink(r, p); err != nil && !missing(err) {
			return left, 0, point, safefs.Fault(err, p)
		}
	}
	if open.Len() > 0 {
		if _, err := m.must(ctx, call{repo: r, args: []string{"update-index", "-z", "--index-info"}, stdin: bytes.NewReader(open.Bytes())}); err != nil {
			return left, files, point, err
		}
	}
	return left, files, point, nil
}

// present puts the files as they are on the disk into the draft.
func (d *draft) present(ctx context.Context, paths []safefs.Name) error {
	there, gone := []safefs.Name{}, bytes.Buffer{}
	for _, p := range paths {
		st, err := os.Lstat(filepath.Join(d.r.Dir, string(p)))
		switch {
		case err == nil && (st.Mode().IsRegular() || st.Mode()&os.ModeSymlink != 0):
			there = append(there, p)
		case err == nil:
			return fault.New(409, "GIT-IN-WAY", "“"+p.Display()+"” is a folder now.", "Move it away first.").With("files", []string{p.Display()})
		default:
			gone.WriteString("0 " + strings.Repeat("0", 40) + "\t" + string(p) + "\x00")
		}
	}
	if gone.Len() > 0 {
		if _, err := d.git(ctx, gone.Bytes(), "update-index", "-z", "--index-info"); err != nil {
			return err
		}
	}
	if len(there) == 0 {
		return nil
	}
	_, err := d.git(ctx, list(there), "add", "--all", "--force", "--pathspec-from-file=-", "--pathspec-file-nul")
	return err
}

// sides reads what the draft holds for some paths.
func (d *draft) sides(ctx context.Context, paths []safefs.Name) (map[string]side, error) {
	b, err := d.git(ctx, nil, "ls-files", "-z", "--stage")
	if err != nil {
		return nil, err
	}
	want, out := map[string]bool{}, map[string]side{}
	for _, p := range paths {
		want[string(p)] = true
	}
	for e := range strings.SplitSeq(string(b), "\x00") {
		head, p, ok := strings.Cut(e, "\t")
		if f := strings.Fields(head); ok && want[p] && len(f) == 3 {
			out[p] = side{f[0], f[1]}
		}
	}
	return out, nil
}

// DropAside removes an entry. It can be brought back from the safety copies.
func (m *Module) DropAside(ctx context.Context, r *Repo, id string, days int) (string, error) {
	a, n, err := m.entry(ctx, r, id)
	if err != nil {
		return "", err
	}
	title := a.Name
	if a.Branch != "" {
		title = "On " + a.Branch + ": " + a.Name
	}
	p, err := m.point(ctx, r, Point{Why: "aside", Commit: a.ID, Name: title}, nil)
	if err != nil {
		return "", err
	}
	if _, err := m.git(ctx, r, "stash", "drop", "--quiet", "stash@{"+strconv.Itoa(n)+"}"); err != nil {
		return p, err
	}
	m.sweep(ctx, r, days)
	return p, nil
}

func (m *Module) asideBack(ctx context.Context, r *Repo, p Point) error {
	if _, _, err := m.entry(ctx, r, p.Commit); err == nil {
		return nil // it is on the list
	}
	who, _ := Author{"NOVA", "nova@localhost.invalid"}.env()
	_, err := m.must(ctx, call{repo: r, args: []string{"stash", "store", "--quiet", "--message=" + clean(strings.ReplaceAll(p.Name, "\n", " ")), p.Commit}, env: who})
	return err
}
