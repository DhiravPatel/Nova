package git

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Branches: every name that comes from a repository or a person is used as a
// full reference or passes refRule, so it is never taken for an option.

const (
	heads    = "refs/heads/"
	remotes  = "refs/remotes/"
	showMost = 200
)

// Branch is one line of the list.
type Branch struct {
	Name    string    `json:"name"`
	Commit  string    `json:"commit"`
	At      time.Time `json:"at"`
	Author  string    `json:"author"`
	Subject string    `json:"subject"`
	Current bool      `json:"current,omitempty"`
	Main    bool      `json:"main,omitempty"`
	// There: only the code host has it. Changing to it fetches and follows it.
	There    bool        `json:"there,omitempty"`
	Upstream string      `json:"upstream,omitempty"`
	Ahead    int         `json:"ahead"`  // commits that the main branch does not have
	Behind   int         `json:"behind"` // commits of the main branch that are missing
	Counted  bool        `json:"counted"`
	Merged   bool        `json:"merged,omitempty"`
	Copy     safefs.Name `json:"copy,omitempty"` // another folder that shows it
}

type BranchesIn struct {
	Ref
	Search string `json:"search,omitempty"`
	Skip   int    `json:"skip,omitempty"`
}

type Branches struct {
	Branches []Branch `json:"branches"`
	Total    int      `json:"total"` // that fit the search
	All      int      `json:"all"`
	Main     string   `json:"main"`
	Current  string   `json:"current"`
	// Merged are names of branches that could be removed without a loss.
	Merged []string `json:"merged"`
}

func (m *Module) head(ctx context.Context, r *Repo) string {
	return m.line(ctx, r, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
}

func (m *Module) current(ctx context.Context, r *Repo) string {
	return m.line(ctx, r, "symbolic-ref", "--quiet", "--short", "HEAD")
}

func (m *Module) shallow(r *Repo) bool {
	st, err := os.Lstat(filepath.Join(r.common, "shallow"))
	return err == nil && st.Size() > 0
}

// mainBranch is the branch that the others are compared with: the one the host
// shows first, or one with a usual name.
func (m *Module) mainBranch(ctx context.Context, r *Repo) (name, ref string) {
	if host, _ := m.Host(ctx, r); host != "" {
		if s, ok := strings.CutPrefix(m.line(ctx, r, "symbolic-ref", "--quiet", remotes+host+"/HEAD"), remotes+host+"/"); ok && refRule.MatchString(s) {
			if m.tip(ctx, r, heads+s) != "" {
				return s, heads + s
			}
			if m.tip(ctx, r, remotes+host+"/"+s) != "" {
				return s, remotes + host + "/" + s
			}
		}
	}
	for _, s := range []string{"main", "master", "trunk", "develop"} {
		if m.tip(ctx, r, heads+s) != "" {
			return s, heads + s
		}
	}
	if s := m.current(ctx, r); s != "" && refRule.MatchString(s) && m.tip(ctx, r, heads+s) != "" {
		return s, heads + s
	}
	return "", ""
}

// tip is the commit of a full reference or of an id.
func (m *Module) tip(ctx context.Context, r *Repo, ref string) string {
	id := m.line(ctx, r, "rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}")
	if !commitRule.MatchString(id) {
		return ""
	}
	return id
}

func (m *Module) Branches(ctx context.Context, r *Repo, in BranchesIn) (Branches, error) {
	out := Branches{Branches: []Branch{}, Merged: []string{}, Current: m.current(ctx, r)}
	if len(in.Search) > 200 || in.Skip < 0 {
		return out, fault.Invalid("search", "This is too long to search for.")
	}
	host, _ := m.Host(ctx, r)
	var main string
	out.Main, main = m.mainBranch(ctx, r)
	args := []string{"for-each-ref", "--sort=-committerdate", "--format=%(refname)%00%(objectname)%00%(committerdate:iso-strict)%00%(authorname)%00%(contents:subject)%00%(upstream)%00%(worktreepath)%00%01", heads}
	if host != "" {
		args = append(args, remotes+host+"/")
	}
	b, err := m.git(ctx, r, args...)
	if err != nil {
		return out, err
	}
	merged := map[string]bool{}
	if main != "" {
		for l := range strings.Lines(m.line(ctx, r, "for-each-ref", "--format=%(refname)", "--merged="+main, heads)) {
			merged[strings.TrimSpace(l)] = true
		}
	}
	all, own, full := []Branch{}, map[string]bool{}, map[string]string{}
	for e := range strings.SplitSeq(string(b), "\x00\x01") {
		f := strings.Split(strings.TrimPrefix(e, "\n"), "\x00")
		if len(f) != 7 || !commitRule.MatchString(f[1]) {
			continue
		}
		x := Branch{Commit: f[1], Author: clean(f[3]), Subject: clean(f[4])}
		x.At, _ = time.Parse(time.RFC3339, f[2])
		if n, ok := strings.CutPrefix(f[0], heads); ok {
			x.Name, own[n] = n, true
			x.Upstream = strings.TrimPrefix(f[5], remotes)
			x.Current, x.Main = n == out.Current, n == out.Main
			if f[6] != "" && !x.Current {
				x.Copy = safefs.Name(f[6])
			}
			if x.Merged = merged[f[0]] && !x.Main; x.Merged && !x.Current && x.Copy == "" && refRule.MatchString(n) {
				out.Merged = append(out.Merged, n)
			}
		} else if n, ok := strings.CutPrefix(f[0], remotes+host+"/"); ok && n != "HEAD" {
			x.Name, x.There = n, true
		} else {
			continue
		}
		full[key(x)] = f[0]
		all = append(all, x)
	}
	all = slices.DeleteFunc(all, func(x Branch) bool { return x.There && own[x.Name] || !refRule.MatchString(x.Name) })
	out.All = len(all)
	if s := strings.ToLower(strings.TrimSpace(in.Search)); s != "" {
		all = slices.DeleteFunc(all, func(x Branch) bool {
			return !strings.Contains(strings.ToLower(x.Name), s) && !strings.Contains(strings.ToLower(x.Author), s)
		})
	}
	// The present one and the main one stand first, then the youngest.
	rank := func(x Branch) int {
		switch {
		case x.Current:
			return 0
		case x.Main:
			return 1
		}
		return 2
	}
	slices.SortStableFunc(all, func(a, b Branch) int { return rank(a) - rank(b) })
	out.Total = len(all)
	all = all[min(in.Skip, len(all)):]
	out.Branches = all[:min(len(all), showMost)]
	m.distances(ctx, r, out.Branches, full, main)
	return out, nil
}

func key(x Branch) string { return strconv.FormatBool(x.There) + x.Name }

// distances counts what each branch has more and less than the main one. Git
// does it in one go since 2.41; an older one is asked for the first few.
func (m *Module) distances(ctx context.Context, r *Repo, l []Branch, full map[string]string, main string) {
	if main == "" || len(l) == 0 {
		return
	}
	args, at := []string{"for-each-ref", "--format=%(ahead-behind:" + main + ") %(refname)"}, map[string]int{}
	for i, x := range l {
		at[full[key(x)]] = i
		args = append(args, full[key(x)])
	}
	set := func(i int, a, b string) {
		n, err := strconv.Atoi(a)
		k, err2 := strconv.Atoi(b)
		if err == nil && err2 == nil {
			l[i].Ahead, l[i].Behind, l[i].Counted = n, k, true
		}
	}
	if a, err := m.run(ctx, call{repo: r, args: args}); err == nil && a.code == 0 {
		for s := range strings.Lines(string(a.out)) {
			if f := strings.SplitN(strings.TrimSpace(s), " ", 3); len(f) == 3 {
				if i, ok := at[f[2]]; ok {
					set(i, f[0], f[1])
				}
			}
		}
		return
	}
	for i := range l[:min(len(l), 40)] {
		if f := strings.Fields(m.line(ctx, r, "rev-list", "--left-right", "--count", full[key(l[i])]+"..."+main, "--")); len(f) == 2 {
			set(i, f[0], f[1])
		}
	}
}

// ---- Names -------------------------------------------------------------------

var (
	unfit  = regexp.MustCompile(`[\x00-\x20\x7f~^:?*\[\]\\@{}'"<>|&;$()!` + "`" + `]+`)
	double = regexp.MustCompile(`[/.]{2,}`)
)

// fitting makes a usable name of what somebody typed.
func fitting(name string) string {
	s := unfit.ReplaceAllString(strings.TrimSpace(name), "-")
	s = double.ReplaceAllString(s, "-")
	s = strings.Trim(strings.ReplaceAll(strings.TrimSuffix(s, ".lock"), "/.", "/"), "-./")
	return s[:min(len(s), 100)]
}

// branchName refuses names that git or a shell would misunderstand.
func (m *Module) branchName(ctx context.Context, name string) error {
	ok := refRule.MatchString(name) && len(name) <= 200 && name != "HEAD" && name != "@" && !strings.HasPrefix(name, "refs/") && !commitRule.MatchString(name)
	if ok {
		a, err := m.run(ctx, call{dir: "/", args: []string{"check-ref-format", heads + name}})
		if err != nil {
			return err
		}
		ok = a.code == 0
	}
	if ok {
		return nil
	}
	f := fault.Spec("GIT-06-E1")
	if !strings.Contains(strings.TrimSpace(name), " ") {
		f.Message = "This is not possible as the name of a branch."
	}
	if s := fitting(name); s != "" && s != name && refRule.MatchString(s) {
		f.Next = "“" + s + "” would be possible."
		f = f.With("suggestion", s)
	}
	return f.With("field", "branch")
}

// ---- Changing to a branch ------------------------------------------------------

type SwitchIn struct {
	Ref
	Branch string `json:"branch"`
	New    bool   `json:"new,omitempty"`
	// From is where a new branch begins: empty for the present state, a branch
	// or a commit.
	From string `json:"from,omitempty"`
	// Changes that are not recorded: aside, take or stop.
	Changes string   `json:"changes,omitempty"`
	Author  Author   `json:"author"`
	Days    int      `json:"days,omitempty"`
	Path    []string `json:"path,omitempty"`
}

type Switched struct {
	Before string `json:"before"`
	Branch string `json:"branch"`
	Point  string `json:"point,omitempty"`
	// Aside is the name under which the changes were put aside.
	Aside string `json:"aside,omitempty"`
	// Waiting are changes put aside that belong to the branch.
	Waiting int `json:"waiting"`
	// Lists are files of dependencies and versions that differ.
	Lists []safefs.Name `json:"lists"`
}

// What tells which packages and which versions of a language a project needs.
var depends = []string{"package.json", "package-lock.json", "pnpm-lock.yaml", "yarn.lock", "bun.lock", "bun.lockb", "requirements.txt", "poetry.lock", "uv.lock", "Pipfile.lock", "pyproject.toml", "composer.lock", "Gemfile.lock", "go.sum", "Cargo.lock", ".nvmrc", ".node-version", ".python-version", ".tool-versions"}

// Where a branch is used already.
func elsewhere(name string, err string) error {
	f := fault.New(409, "GIT-ELSEWHERE", "“"+name+"” is open in another folder already.", "Open that folder, or choose another branch.")
	if x := regexp.MustCompile(`(?:at|by worktree at) '([^'\n]+)'`).FindStringSubmatch(err); x != nil {
		f = f.With("dir", safefs.Name(x[1]).Wire())
	}
	return f
}

func unfinished(doing string) error {
	return fault.New(409, "GIT-UNFINISHED", "Another step was begun in this repository and is not finished.", "Finish or cancel it first.").With("doing", doing)
}

func changed(s Status) []string {
	l := []string{}
	for _, f := range s.Files[:min(len(s.Files), 50)] {
		l = append(l, f.Path.Display())
	}
	return l
}

// begin finds the commit where something starts. names of branches win over
// everything else with the same text.
func (m *Module) begin(ctx context.Context, r *Repo, from string) (string, error) {
	id := ""
	switch {
	case from == "":
		id = m.head(ctx, r)
	case commitRule.MatchString(from):
		id = m.tip(ctx, r, from)
	case refRule.MatchString(from) && len(from) <= 250:
		if id = m.tip(ctx, r, heads+from); id == "" {
			if id = m.tip(ctx, r, remotes+from); id == "" {
				if host, _ := m.Host(ctx, r); host != "" {
					id = m.tip(ctx, r, remotes+host+"/"+from)
				}
			}
		}
	}
	if id == "" {
		return "", fault.New(404, "GIT-NO-VERSION", "This branch or commit does not exist in the repository.", "Look at the list again.").With("field", "from")
	}
	return id, nil
}

func (m *Module) Switch(ctx context.Context, r *Repo, in SwitchIn) (Switched, error) {
	out := Switched{Lists: []safefs.Name{}, Branch: in.Branch}
	if !slices.Contains([]string{"", "aside", "take", "stop"}, in.Changes) {
		return out, fault.Invalid("changes", "Choose: put aside, take along or cancel.")
	}
	if err := m.branchName(ctx, in.Branch); err != nil {
		return out, err
	}
	s, err := m.Status(ctx, r)
	if err != nil {
		return out, err
	}
	if s.Doing != "" || s.Open > 0 {
		return out, unfinished(s.Doing)
	}
	out.Before = s.Branch
	args := []string{"switch", "--quiet", "--no-guess"}
	exists := m.tip(ctx, r, heads+in.Branch) != ""
	stays := false // no file changes, so nothing is in the way
	switch {
	case in.New && exists:
		return out, fault.New(409, "GIT-BRANCH-EXISTS", "There is a branch “"+in.Branch+"” already.", "Change to it, or choose another name.").With("field", "branch")
	case in.New && s.Head == "": // before the first commit only the name changes
		_, err := m.git(ctx, r, "symbolic-ref", "HEAD", heads+in.Branch)
		return out, err
	case in.New:
		from, err := m.begin(ctx, r, in.From)
		if err != nil {
			return out, err
		}
		stays = from == s.Head
		args = append(args, "--no-track", "--create", in.Branch, from)
	case exists:
		if in.Branch == s.Branch {
			return out, nil
		}
		args = append(args, in.Branch)
	default:
		host, _ := m.Host(ctx, r)
		if host == "" || m.tip(ctx, r, remotes+host+"/"+in.Branch) == "" {
			return out, fault.New(404, "GIT-NO-VERSION", "The branch “"+in.Branch+"” does not exist.", "Look for news of the code host, or create it.").With("field", "branch")
		}
		args = append(args, "--track", "--create", in.Branch, remotes+host+"/"+in.Branch)
	}
	if out.Point, err = m.point(ctx, r, Point{Why: "switch"}, nil); err != nil {
		return out, err
	}
	aside := ""
	if s.Total > 0 && !stays {
		switch in.Changes {
		case "stop":
			return out, fault.New(409, "GIT-CHANGES", "There are changes that are not recorded.", "Record them, put them aside or take them along.").With("files", changed(s))
		case "", "aside":
			a, err := m.PutAside(ctx, r, AsideIn{New: true, Author: in.Author})
			if err != nil && code409(err) != "GIT-NOTHING" {
				return out, err
			}
			out.Aside, aside = a.Name, a.ID
		}
	}
	a, err := m.run(ctx, call{repo: r, args: args, hooks: true, path: in.Path, limit: 10 * time.Minute})
	if err == nil && a.code != 0 {
		switch {
		case strings.Contains(a.msg, "already checked out"), strings.Contains(a.msg, "already used by worktree"):
			err = elsewhere(in.Branch, a.msg)
		case inWay(a.msg):
			err = fault.New(409, "GIT-IN-WAY", "Your changes touch files that differ between the branches.", "Put them aside. They are found again under the name of the branch.").With("files", between(a.msg)).WithDetail(tail(a.msg))
		default:
			err = say(a.msg)
		}
	}
	// A check of the project after the change may fail, although all is done.
	if now := m.current(ctx, r); err != nil && now != in.Branch {
		if aside != "" {
			if _, e := m.Bring(ctx, r, BringIn{ID: aside, Author: in.Author}); e == nil {
				out.Aside = ""
			}
		}
		return out, err
	}
	m.sweep(ctx, r, in.Days)
	if s.Head != "" {
		b, err := m.git(ctx, r, "diff", "--name-only", "-z", "--no-renames", "--no-ext-diff", "--no-textconv", s.Head, "HEAD", "--")
		if err == nil {
			for p := range strings.SplitSeq(string(b), "\x00") {
				if slices.Contains(depends, path.Base(p)) && !strings.Contains("/"+p, "/node_modules/") && len(out.Lists) < 50 {
					out.Lists = append(out.Lists, safefs.Name(p))
				}
			}
		}
	}
	if l, err := m.Asides(ctx, r); err == nil {
		for _, x := range l {
			if x.Branch == in.Branch {
				out.Waiting++
			}
		}
	}
	return out, nil
}

// code409 is the code of a fault, or "" for anything else.
func code409(err error) string {
	var f *fault.Fault
	if errors.As(err, &f) {
		return f.Code
	}
	return ""
}

type RenameIn struct {
	Ref
	Branch string `json:"branch"`
	Name   string `json:"name"`
}

// Rename gives a branch another name. The code host keeps the former one.
func (m *Module) Rename(ctx context.Context, r *Repo, in RenameIn) error {
	if err := m.branchName(ctx, in.Name); err != nil {
		return err
	}
	if !refRule.MatchString(in.Branch) || m.tip(ctx, r, heads+in.Branch) == "" {
		return fault.New(404, "GIT-NO-VERSION", "This branch does not exist any more.", "Look at the list again.")
	}
	if m.tip(ctx, r, heads+in.Name) != "" {
		return fault.New(409, "GIT-BRANCH-EXISTS", "There is a branch “"+in.Name+"” already.", "Choose another name.").With("field", "name")
	}
	_, err := m.git(ctx, r, "branch", "--move", "--", in.Branch, in.Name)
	return err
}

type DropIn struct {
	Ref
	Branches []string `json:"branches"`
	Days     int      `json:"days,omitempty"`
}

type Dropped struct {
	Points []string `json:"points"`
}

// DropBranches removes branches on this server. A safety copy leads to the
// commits of each, so also those that were never merged come back.
func (m *Module) DropBranches(ctx context.Context, r *Repo, in DropIn) (Dropped, error) {
	out := Dropped{Points: []string{}}
	if len(in.Branches) == 0 || len(in.Branches) > 500 {
		return out, fault.Invalid("branches", "Choose at least one branch.")
	}
	now := m.current(ctx, r)
	main, _ := m.mainBranch(ctx, r)
	tips := []string{}
	for _, n := range in.Branches {
		if !refRule.MatchString(n) {
			return out, fault.Invalid("branches", "This is not a branch.")
		}
		switch n {
		case now:
			return out, fault.New(409, "GIT-CURRENT", "“"+n+"” is the branch you are on.", "Change to another one first.")
		case main:
			return out, fault.New(409, "GIT-MAIN", "“"+n+"” is the main branch. All others are compared with it.", "Remove other branches instead.")
		}
		id := m.tip(ctx, r, heads+n)
		if id == "" {
			return out, fault.New(404, "GIT-NO-VERSION", "“"+n+"” does not exist any more.", "Look at the list again.")
		}
		if at := m.line(ctx, r, "for-each-ref", "--format=%(worktreepath)", heads+n); at != "" {
			return out, elsewhere(n, "at '"+at+"'")
		}
		tips = append(tips, id)
	}
	for i, n := range in.Branches {
		up := strings.TrimPrefix(m.line(ctx, r, "for-each-ref", "--format=%(upstream)", heads+n), remotes)
		p, err := m.point(ctx, r, Point{Why: "branch", Branch: n, Commit: tips[i], Name: up}, nil)
		if err != nil {
			return out, err
		}
		if _, err := m.git(ctx, r, "branch", "--delete", "--force", "--quiet", "--", n); err != nil {
			return out, err
		}
		out.Points = append(out.Points, p)
	}
	m.sweep(ctx, r, in.Days)
	return out, nil
}

// branchBack restores a removed branch from its safety copy.
func (m *Module) branchBack(ctx context.Context, r *Repo, p Point) error {
	if err := m.branchName(ctx, p.Branch); err != nil {
		return err
	}
	if m.tip(ctx, r, heads+p.Branch) != "" {
		return fault.New(409, "GIT-BRANCH-EXISTS", "There is a branch “"+p.Branch+"” again.", "Rename it first, then bring back the former one.")
	}
	if _, err := m.git(ctx, r, "branch", "--no-track", "--", p.Branch, p.Commit); err != nil {
		return err
	}
	if p.Name != "" && refRule.MatchString(p.Name) && m.tip(ctx, r, remotes+p.Name) != "" {
		_, _ = m.git(ctx, r, "branch", "--quiet", "--set-upstream-to="+p.Name, "--", p.Branch)
	}
	return nil
}

type CompareIn struct {
	Ref
	Branch string `json:"branch"`
	With   string `json:"with,omitempty"` // empty: the main branch
}

type Compared struct {
	With   string   `json:"with"`
	Base   string   `json:"base"`   // the common origin
	Commit string   `json:"commit"` // tip of the branch
	Ahead  int      `json:"ahead"`
	Behind int      `json:"behind"`
	Mine   []Commit `json:"mine"`
	Theirs []Commit `json:"theirs"`
	Files  []File   `json:"files"` // that the branch has changed since the origin
}

func (m *Module) Compare(ctx context.Context, r *Repo, in CompareIn) (Compared, error) {
	out := Compared{With: in.With, Mine: []Commit{}, Theirs: []Commit{}, Files: []File{}}
	if out.With == "" {
		out.With, _ = m.mainBranch(ctx, r)
	}
	a, err := m.begin(ctx, r, in.Branch)
	if err != nil {
		return out, err
	}
	b, err := m.begin(ctx, r, out.With)
	if err != nil {
		return out, err
	}
	out.Commit = a
	if f := strings.Fields(m.line(ctx, r, "rev-list", "--left-right", "--count", a+"..."+b, "--")); len(f) == 2 {
		out.Ahead, _ = strconv.Atoi(f[0])
		out.Behind, _ = strconv.Atoi(f[1])
	}
	if out.Mine, err = m.commits(ctx, r, "--max-count=50", a, "^"+b, "--"); err != nil {
		return out, err
	}
	if out.Theirs, err = m.commits(ctx, r, "--max-count=50", b, "^"+a, "--"); err != nil {
		return out, err
	}
	if out.Base = m.line(ctx, r, "merge-base", a, b); !commitRule.MatchString(out.Base) {
		out.Base = ""
		return out, nil // no common origin
	}
	l, err := m.git(ctx, r, "diff-tree", "--no-ext-diff", "--no-textconv", "-r", "-z", "-M", "--name-status", out.Base, a, "--")
	out.Files = nameStatus(l)
	return out, err
}

// ---- A second working copy -------------------------------------------------------

type CopyIn struct {
	Ref
	Branch string `json:"branch"`
	New    bool   `json:"new,omitempty"`
	From   string `json:"from,omitempty"`
}

type CopyOut struct {
	Dir safefs.Name `json:"dir"`
}

// Copy opens a branch in a folder beside this one. Both share the history.
func (m *Module) Copy(ctx context.Context, r *Repo, in CopyIn) (CopyOut, error) {
	out := CopyOut{}
	if err := m.branchName(ctx, in.Branch); err != nil {
		return out, err
	}
	if m.head(ctx, r) == "" {
		return out, fault.New(409, "GIT-NOTHING", "There is no commit yet, so there is nothing to open a second time.", "Record your changes first.")
	}
	base := r.Dir
	if r.git != r.common { // from a copy, the name of the first folder counts
		base = filepath.Dir(r.common)
	}
	name := strings.Trim(tidy.ReplaceAllString(in.Branch, "-"), "-")
	if name == "" {
		name = "copy"
	}
	dir := base + "-" + name[:min(len(name), 60)]
	for i := 2; ; i++ {
		if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
			break
		} else if err != nil || i > 50 {
			return out, fault.New(409, "GIT-01-E3", "The folder “"+safefs.Name(dir).Display()+"” exists already.", "Rename or remove it first.")
		}
		dir = base + "-" + name[:min(len(name), 60)] + "-" + strconv.Itoa(i)
	}
	args := []string{"worktree", "add", "--quiet"}
	exists := m.tip(ctx, r, heads+in.Branch) != ""
	switch {
	case in.New && exists:
		return out, fault.New(409, "GIT-BRANCH-EXISTS", "There is a branch “"+in.Branch+"” already.", "Open it, or choose another name.").With("field", "branch")
	case in.New:
		from, err := m.begin(ctx, r, in.From)
		if err != nil {
			return out, err
		}
		args = append(args, "--no-track", "-b", in.Branch, "--", dir, from)
	case exists:
		args = append(args, "--", dir, in.Branch)
	default:
		host, _ := m.Host(ctx, r)
		if host == "" || m.tip(ctx, r, remotes+host+"/"+in.Branch) == "" {
			return out, fault.New(404, "GIT-NO-VERSION", "The branch “"+in.Branch+"” does not exist.", "Look at the list again.")
		}
		args = append(args, "--track", "-b", in.Branch, "--", dir, remotes+host+"/"+in.Branch)
	}
	a, err := m.run(ctx, call{repo: r, args: args, hooks: true, limit: 10 * time.Minute})
	if err != nil {
		return out, err
	}
	if a.code != 0 {
		if strings.Contains(a.msg, "already checked out") || strings.Contains(a.msg, "already used by worktree") {
			return out, elsewhere(in.Branch, a.msg)
		}
		return out, say(a.msg)
	}
	out.Dir = safefs.Name(dir)
	return out, nil
}

// DropCopy removes a second working copy. Git refuses while something in it is
// not recorded.
func (m *Module) DropCopy(ctx context.Context, r *Repo, dir safefs.Name) error {
	b, err := m.git(ctx, r, "worktree", "list", "--porcelain", "-z")
	if err != nil {
		return err
	}
	known := false
	for i, e := range bytes.Split(b, []byte("\x00\x00")) { // the first one is the repository itself
		first, _, _ := strings.Cut(strings.TrimPrefix(string(e), "\x00"), "\x00")
		known = known || i > 0 && first == "worktree "+string(dir)
	}
	if !known || string(dir) == r.Dir {
		return fault.New(404, "GIT-NO-COPY", "This folder is not a second working copy of the repository.", "Look at the branches again.")
	}
	a, err := m.run(ctx, call{repo: r, args: []string{"worktree", "remove", "--", string(dir)}, limit: 5 * time.Minute})
	if err == nil && a.code != 0 {
		if strings.Contains(a.msg, "modified or untracked") {
			return fault.New(409, "GIT-CHANGES", "There are changes in that folder that are not recorded.", "Open it, and record them or put them aside first.")
		}
		return say(a.msg)
	}
	return err
}

// ---- A branch with prepared files ---------------------------------------------------

// BranchWithIn makes a commit on a new branch without touching the working
// folder, for example with an upgrade of a package (RUN-08).
type BranchWithIn struct {
	Ref
	Branch  string     `json:"branch"`
	Files   []FileText `json:"files"`
	Message string     `json:"message"`
	Author  Author     `json:"author"`
}

type FileText struct {
	Path safefs.Name `json:"path"`
	Text string      `json:"text"`
}

type BranchMade struct {
	Branch string `json:"branch"`
	Commit string `json:"commit"`
}

func (m *Module) BranchWith(ctx context.Context, r *Repo, in BranchWithIn) (BranchMade, error) {
	out := BranchMade{Branch: in.Branch}
	if err := m.branchName(ctx, in.Branch); err != nil {
		return out, err
	}
	who, err := in.Author.env()
	if err != nil {
		return out, err
	}
	head := m.head(ctx, r)
	if head == "" {
		return out, fault.New(409, "GIT-NOTHING", "There is no commit yet.", "Record your changes first.")
	}
	if len(in.Files) == 0 || strings.TrimSpace(in.Message) == "" {
		return out, fault.Invalid("files", "There is nothing to record.")
	}
	for i, base := 2, out.Branch; m.tip(ctx, r, heads+out.Branch) != ""; i++ {
		if out.Branch = base + "-" + strconv.Itoa(i); i > 50 {
			return out, fault.New(409, "GIT-BRANCH-EXISTS", "There is a branch “"+base+"” already.", "Remove it first.")
		}
	}
	d, err := m.draft(ctx, r)
	if err != nil {
		return out, err
	}
	defer d.drop()
	now, err := d.sides(ctx, func() (l []safefs.Name) {
		for _, f := range in.Files {
			l = append(l, f.Path)
		}
		return l
	}())
	if err != nil {
		return out, err
	}
	var index bytes.Buffer
	for _, f := range in.Files {
		if err := checkPath(f.Path); err != nil || dotGit(string(f.Path)) {
			return out, fault.Invalid("files", "This is not a file of the repository.")
		}
		id, err := d.git(ctx, []byte(f.Text), "hash-object", "-w", "--stdin")
		if err != nil {
			return out, err
		}
		mode := "100644"
		if s := now[string(f.Path)]; strings.HasPrefix(s.mode, "100") {
			mode = s.mode
		}
		index.WriteString(mode + " " + strings.TrimSpace(string(id)) + "\t" + string(f.Path) + "\x00")
	}
	if _, err := d.git(ctx, index.Bytes(), "update-index", "-z", "--index-info"); err != nil {
		return out, err
	}
	tree, err := d.git(ctx, nil, "write-tree")
	if err != nil {
		return out, err
	}
	b, err := m.must(ctx, call{repo: r, args: []string{"commit-tree", strings.TrimSpace(string(tree)), "-p", head}, stdin: strings.NewReader(in.Message), env: who})
	if err != nil {
		return out, err
	}
	out.Commit = strings.TrimSpace(string(b))
	_, err = m.git(ctx, r, "update-ref", heads+out.Branch, out.Commit, strings.Repeat("0", len(out.Commit)))
	return out, err
}

var dots = regexp.MustCompile(`[^A-Za-z0-9.-]+|\.{2,}`)

// Plain makes a part of a branch name out of any text.
func Plain(s string) string {
	s = strings.Trim(dots.ReplaceAllString(s, "-"), "-.")
	return strings.TrimSuffix(s[:min(len(s), 60)], ".lock")
}
