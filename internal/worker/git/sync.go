package git

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Step is progress in words of git.
type Step struct {
	Step    string `json:"step"` // counting, receiving, resolving, sending, modules, checkout
	Percent int    `json:"percent"`
	Text    string `json:"text,omitempty"`
}

var stepRule = regexp.MustCompile(`^(?:remote: )?(Counting|Compressing|Receiving|Resolving|Writing|Updating|Filtering)[a-z ]*:\s+(\d+)%(.*)$`)

var stepName = map[string]string{"Counting": "counting", "Compressing": "counting", "Receiving": "receiving", "Resolving": "resolving", "Writing": "sending", "Updating": "checkout", "Filtering": "checkout"}

func follow(step func(Step)) func(string) {
	last, at := Step{}, time.Time{}
	return func(l string) {
		m := stepRule.FindStringSubmatch(l)
		if m == nil || step == nil {
			return
		}
		n, _ := strconv.Atoi(m[2])
		s := Step{Step: stepName[m[1]], Percent: n, Text: strings.Trim(clean(m[3]), " ,.")}
		if s.Step == last.Step && time.Since(at) < 200*time.Millisecond && n < 100 {
			return
		}
		last, at = s, time.Now()
		step(s)
	}
}

type CloneIn struct {
	Address string `json:"address"`
	Parent  string `json:"parent"` // absolute, or below the home folder
	Name    string `json:"name"`
	Latest  bool   `json:"latest,omitempty"` // only the newest state
	Access  Access `json:"access"`
}

// Large is a file that only exists as a reference (Git LFS).
type Large struct {
	Path safefs.Name `json:"path"`
	Size int64       `json:"size"`
}

type Cloned struct {
	Path    safefs.Name `json:"path"`
	Address Address     `json:"address"`
	Branch  string      `json:"branch"`
	Empty   bool        `json:"empty"`
	Modules []string    `json:"modules"` // repositories inside that were fetched
	Left    []string    `json:"left"`    // and those that were not, because of their address
	Large   []Large     `json:"large"`
	LargeN  int         `json:"largeCount"`
	LargeB  int64       `json:"largeBytes"`
}

var nameRule = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

func (m *Module) Clone(ctx context.Context, in CloneIn, step func(Step)) (Cloned, error) {
	out := Cloned{Modules: []string{}, Left: []string{}, Large: []Large{}}
	at, err := ParseAddress(in.Address)
	if err != nil {
		return out, err
	}
	name := in.Name
	if name == "" {
		name = at.Name
	}
	if !nameRule.MatchString(name) {
		return out, fault.Invalid("name", "Use letters, digits and dashes.")
	}
	p := in.Parent
	if !filepath.IsAbs(p) {
		p = filepath.Join(m.Home, p)
	}
	parent := safefs.Name(filepath.Clean(p))
	if parent.CheckPath() != nil {
		return out, fault.Invalid("parent", "This is not a folder.")
	}
	if err := os.MkdirAll(string(parent), 0o755); err != nil {
		return out, safefs.Fault(err, parent)
	}
	d, err := safefs.Open(parent)
	if err != nil {
		return out, safefs.Fault(err, parent)
	}
	defer d.Close()
	real, err := d.Path()
	if err != nil {
		return out, err
	}
	n := safefs.Name(name)
	if i, err := d.Lstat(n); err == nil {
		full := true
		if i.Kind == safefs.Folder {
			if s, err := d.Sub(n, false); err == nil {
				empty, _ := s.Empty()
				full = !empty
				s.Close()
			}
		}
		if full {
			f := fault.Spec("GIT-01-E3").With("name", name)
			if free, err := d.FreeName(n); err == nil {
				f = f.With("suggestion", strings.Trim(tidy.ReplaceAllString(string(free), "-"), "-"))
			}
			return out, f
		}
	}
	tmp := safefs.TempName()
	whole := filepath.Join(string(real), string(tmp))
	done := false
	defer func() {
		if !done {
			_ = os.RemoveAll(whole)
		}
	}()
	door, env, err := m.door(at, in.Access)
	if err != nil {
		return out, err
	}
	ok := false
	defer func() { door.end(ok) }()
	args := []string{"clone", "--progress", "--template=", "--no-recurse-submodules", "--origin=origin", "--no-local"}
	if in.Latest {
		args = append(args, "--depth=1", "--no-shallow-submodules")
	}
	a, err := m.run(ctx, call{dir: string(real), args: append(args, "--", at.URL, whole), env: env, own: door.own(), conf: door.conf, limit: 4 * time.Hour, still: silent, line: follow(step)})
	if err != nil {
		return out, err
	}
	if a.code != 0 {
		if err := door.refused(a.msg); err != nil {
			return out, err
		}
		return out, say(a.msg)
	}
	ok = true
	r, err := m.open(ctx, Ref{Dir: safefs.Name(whole)})
	if err != nil {
		return out, err
	}
	out.Modules, out.Left, err = m.modules(ctx, r, door, env, step)
	if err != nil {
		return out, err
	}
	out.Address, out.Branch = at, m.line(ctx, r, "symbolic-ref", "--quiet", "--short", "HEAD")
	out.Empty = m.line(ctx, r, "rev-parse", "--verify", "--quiet", "HEAD^{commit}") == ""
	m.large(ctx, r, &out)
	_ = d.Rmdir(n) // an empty folder of this name gives way
	if err := d.Rename(tmp, d, n); err != nil {
		return out, safefs.Fault(err, n)
	}
	done = true
	out.Path = real.Join(n)
	return out, nil
}

// modules fetches the repositories inside, if their addresses are of the
// allowed kinds. Everything else stays an empty folder and is named.
func (m *Module) modules(ctx context.Context, r *Repo, door *door, env []string, step func(Step)) (got, left []string, err error) {
	got, left = []string{}, []string{}
	file := filepath.Join(r.Dir, ".gitmodules")
	if st, err := os.Lstat(file); err != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return got, left, nil //nolint:nilerr // most repositories have none
	}
	out, err := m.must(ctx, call{dir: "/", args: []string{"config", "--file", file, "--no-includes", "--null", "--get-regexp", `^submodule\..*\.(url|path)$`}})
	if err != nil {
		return got, left, nil //nolint:nilerr // the repository is complete without them
	}
	type mod struct{ url, path string }
	all := map[string]*mod{}
	names := []string{}
	for kv := range strings.SplitSeq(string(out), "\x00") {
		k, v, ok := strings.Cut(kv, "\n")
		if !ok {
			continue
		}
		k = strings.TrimPrefix(k, "submodule.")
		i := strings.LastIndexByte(k, '.')
		n := k[:i]
		if all[n] == nil {
			all[n], names = &mod{}, append(names, n)
		}
		if strings.EqualFold(k[i+1:], "url") {
			all[n].url = v
		} else {
			all[n].path = v
		}
	}
	paths := []safefs.Name{}
	for _, n := range names {
		x := all[n]
		show := safefs.Name(n).Display()
		_, bad := ParseAddress(x.url)
		if strings.HasPrefix(x.url, "./") || strings.HasPrefix(x.url, "../") {
			bad = nil // beside this repository, at the same host
		}
		if bad != nil || !strings.HasPrefix(x.url, "../") && !strings.HasPrefix(x.url, "./") && strings.HasPrefix(x.url, "http://") || safefs.Name(x.path).CheckRelative() != nil || strings.HasPrefix(n, "-") {
			left = append(left, show)
			continue
		}
		paths, got = append(paths, safefs.Name(x.path)), append(got, show)
	}
	if len(paths) == 0 {
		return got, left, nil
	}
	if step != nil {
		step(Step{Step: "modules"})
	}
	args := []string{"submodule", "update", "--init", "--recursive", "--checkout", "--progress", "--"}
	for _, p := range paths[:min(len(paths), 500)] {
		args = append(args, string(p))
	}
	a, err := m.run(ctx, call{repo: r, args: args, env: env, own: door.own(), conf: door.conf, limit: 4 * time.Hour, still: silent, line: follow(step)})
	if err != nil {
		return got, left, err
	}
	if a.code != 0 {
		// The repository itself is complete. What is missing is said.
		return []string{}, append(left, got...), nil
	}
	return got, left, nil
}

// large lists files whose content lies elsewhere.
func (m *Module) large(ctx context.Context, r *Repo, out *Cloned) {
	if b, err := os.ReadFile(filepath.Join(r.Dir, ".gitattributes")); err != nil || !bytes.Contains(b, []byte("filter=lfs")) {
		return
	}
	a, err := m.git(ctx, r, "ls-files", "-z", "--stage")
	if err != nil {
		return
	}
	root, err := os.OpenRoot(r.Dir)
	if err != nil {
		return
	}
	defer root.Close()
	for e := range strings.SplitSeq(string(a), "\x00") {
		_, p, ok := strings.Cut(e, "\t")
		if !ok || !strings.HasPrefix(e, "100") {
			continue
		}
		st, err := root.Lstat(p)
		if err != nil || !st.Mode().IsRegular() || st.Size() > 1024 || st.Size() < 60 {
			continue
		}
		f, err := root.OpenFile(p, os.O_RDONLY|unix.O_NONBLOCK, 0)
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(f, 1024))
		f.Close()
		if x := pointer.FindSubmatch(b); x != nil {
			n, _ := strconv.ParseInt(string(x[1]), 10, 64)
			out.LargeN, out.LargeB = out.LargeN+1, out.LargeB+n
			if len(out.Large) < 100 {
				out.Large = append(out.Large, Large{safefs.Name(p), n})
			}
		}
	}
}

var pointer = regexp.MustCompile(`^version https://git-lfs\.github\.com/spec/v1\n(?:.*\n)*?size (\d+)\n`)

// ---- Exchange --------------------------------------------------------------

type SyncIn struct {
	Ref
	Access Access `json:"access"`
}

// News is what each side has that the other does not.
type News struct {
	Branch   string   `json:"branch"`
	Remote   string   `json:"remote"`
	Target   string   `json:"target"` // the branch over there
	Address  *Address `json:"address,omitempty"`
	There    bool     `json:"there"` // the branch exists on the other side
	Ahead    int      `json:"ahead"`
	Behind   int      `json:"behind"`
	Mine     []Commit `json:"mine"`
	Theirs   []Commit `json:"theirs"`
	Shallow  bool     `json:"shallow"`
	Checked  bool     `json:"checked"` // fetched just now
	Upstream bool     `json:"upstream"`
}

// where finds the other side of the present branch.
func (m *Module) where(ctx context.Context, r *Repo) (News, Address, error) {
	n := News{Mine: []Commit{}, Theirs: []Commit{}}
	n.Branch = m.line(ctx, r, "symbolic-ref", "--quiet", "--short", "HEAD")
	if n.Branch == "" || !refRule.MatchString(n.Branch) {
		return n, Address{}, fault.New(409, "GIT-NO-BRANCH", "No branch is active in this repository.", "Change to a branch first.")
	}
	n.Remote, n.Address = m.remote(ctx, r, n.Branch)
	if n.Remote == "" {
		return n, Address{}, fault.New(409, "GIT-NO-REMOTE", "This repository is not connected with a code host.", "Give the address of an empty repository there.")
	}
	if n.Address == nil {
		return n, Address{}, fault.New(409, "GIT-ADDRESS", "The address of the code host is not one that NOVA uses.", "Only https and SSH are possible.")
	}
	n.Target = strings.TrimPrefix(m.line(ctx, r, "config", "--get", "branch."+n.Branch+".merge"), "refs/heads/")
	n.Upstream = n.Target != ""
	if n.Target == "" || !refRule.MatchString(n.Target) {
		n.Target, n.Upstream = n.Branch, false
	}
	n.Shallow = m.shallow(r)
	return n, *n.Address, nil
}

func (n News) ref() string { return "refs/remotes/" + n.Remote + "/" + n.Target }

func (m *Module) compare(ctx context.Context, r *Repo, n *News) error {
	n.There = m.line(ctx, r, "rev-parse", "--verify", "--quiet", n.ref()+"^{commit}") != ""
	head := m.line(ctx, r, "rev-parse", "--verify", "--quiet", "HEAD^{commit}") != ""
	switch {
	case !head && !n.There:
		return nil
	case !n.There:
		n.Ahead, _ = strconv.Atoi(m.line(ctx, r, "rev-list", "--count", "HEAD"))
	case !head:
		n.Behind, _ = strconv.Atoi(m.line(ctx, r, "rev-list", "--count", n.ref()))
	default:
		a, b, _ := strings.Cut(m.line(ctx, r, "rev-list", "--left-right", "--count", "HEAD..."+n.ref()), "\t")
		n.Ahead, _ = strconv.Atoi(a)
		n.Behind, _ = strconv.Atoi(b)
	}
	var err error
	if n.Ahead > 0 {
		args := []string{"--max-count=50", "HEAD"}
		if n.There {
			args = append(args, "^"+n.ref())
		}
		if n.Mine, err = m.commits(ctx, r, append(args, "--")...); err != nil {
			return err
		}
	}
	if n.Behind > 0 {
		args := []string{"--max-count=50", n.ref()}
		if head {
			args = append(args, "^HEAD")
		}
		n.Theirs, err = m.commits(ctx, r, append(args, "--")...)
	}
	return err
}

// Fetch looks for news. Nothing in the working folder changes.
func (m *Module) Fetch(ctx context.Context, r *Repo, in SyncIn, step func(Step)) (News, error) {
	n, at, err := m.where(ctx, r)
	if err != nil {
		return n, err
	}
	door, env, err := m.door(at, in.Access)
	if err != nil {
		return n, err
	}
	a, err := m.run(ctx, call{repo: r, args: []string{"fetch", "--progress", "--no-recurse-submodules", "--no-auto-maintenance", "--no-write-fetch-head", "--", n.Remote}, env: env, own: door.own(), conf: door.conf, limit: time.Hour, still: silent, line: follow(step)})
	door.end(err == nil && a.code == 0)
	if err != nil {
		return n, err
	}
	if a.code != 0 {
		if err := door.refused(a.msg); err != nil {
			return n, err
		}
		return n, say(a.msg)
	}
	n.Checked = true
	return n, m.compare(ctx, r, &n)
}

type ReceiveIn struct {
	SyncIn
	OnTop  bool   `json:"onTop,omitempty"` // place mine on top instead of combining
	Aside  bool   `json:"aside,omitempty"` // put unsaved changes aside and back
	Author Author `json:"author"`
	Days   int    `json:"days,omitempty"`
}

type Received struct {
	News
	Count int    `json:"count"`
	Point string `json:"point,omitempty"`
	// Stayed: the changes put aside did not fit any more and are kept.
	Stayed bool `json:"stayed,omitempty"`
}

// Receive brings in the commits of the others.
func (m *Module) Receive(ctx context.Context, r *Repo, in ReceiveIn, step func(Step)) (Received, error) {
	out := Received{}
	who, err := in.Author.env()
	if err != nil {
		return out, err
	}
	if out.News, err = m.Fetch(ctx, r, in.SyncIn, step); err != nil {
		return out, err
	}
	if out.Behind == 0 {
		return out, nil
	}
	s, err := m.Status(ctx, r)
	if err != nil {
		return out, err
	}
	if s.Doing != "" {
		return out, fault.New(409, "GIT-UNFINISHED", "Another step was begun in this repository and is not finished.", "Finish or cancel it first.").With("doing", s.Doing)
	}
	out.Count = out.Behind
	if out.Point, err = m.point(ctx, r, Point{Why: "receive"}, nil); err != nil {
		return out, err
	}
	args, undo := []string{"merge", "--quiet", "--no-stat", "--no-gpg-sign", "--no-edit"}, []string{"merge", "--abort"}
	switch {
	case out.Ahead == 0:
		args = append(args, "--ff-only")
	case in.OnTop:
		args, undo = []string{"rebase", "--quiet", "--no-gpg-sign", "--no-autosquash"}, []string{"rebase", "--abort"}
	}
	if in.Aside {
		args = append(args, "--autostash")
	} else {
		args = append(args, "--no-autostash")
	}
	a, err := m.run(ctx, call{repo: r, args: append(args, out.ref()), env: who, hooks: true, limit: 10 * time.Minute})
	if err != nil {
		return out, err
	}
	msg := string(a.out) + "\n" + a.msg
	if a.code != 0 {
		if inWay(msg) {
			f := fault.Spec("GIT-05-E3").WithDetail(tail(msg)).With("files", between(msg))
			if strings.Contains(msg, "untracked working tree files") {
				f.Next = "These files are not known to git yet. Record or move them first."
				f = f.With("new", true)
			}
			return out, f
		}
		conflicts := []string{}
		if s, err := m.Status(ctx, r); err == nil {
			for _, f := range s.Files {
				if f.Kind == "conflict" {
					conflicts = append(conflicts, f.Path.Display())
				}
			}
		}
		if _, err := m.git(ctx, r, undo...); err != nil && len(conflicts) > 0 {
			return out, err
		}
		if len(conflicts) > 0 {
			return out, fault.New(409, "GIT-CONFLICT", fmt.Sprintf("Both sides have changed the same lines in %d files.", len(conflicts)), "Nothing was changed here. Combine both lines and decide for each place.").With("files", conflicts)
		}
		return out, say(a.msg)
	}
	out.Stayed = strings.Contains(msg, "autostash resulted in conflicts")
	m.sweep(ctx, r, in.Days)
	return out, m.compare(ctx, r, &out.News)
}

func inWay(msg string) bool {
	for _, s := range []string{"would be overwritten by merge", "would be overwritten by checkout", "cannot rebase: You have unstaged changes", "cannot rebase: Your index contains uncommitted changes", "Please commit or stash"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

func between(msg string) []string {
	out := []string{}
	for l := range strings.Lines(msg) {
		if strings.HasPrefix(l, "\t") && len(out) < 50 {
			out = append(out, clean(strings.TrimSpace(l)))
		}
	}
	return out
}

type Sent struct {
	News
	Count int    `json:"count"`
	Head  string `json:"head"`
}

// Send gives the own commits to the code host. It never overwrites anything
// there.
func (m *Module) Send(ctx context.Context, r *Repo, in SendIn, step func(Step)) (Sent, error) {
	path := in.Path
	out := Sent{}
	n, at, err := m.where(ctx, r)
	if err != nil {
		return out, err
	}
	out.News = n
	if err := m.compare(ctx, r, &out.News); err != nil {
		return out, err
	}
	out.Count, out.Head = out.Ahead, m.line(ctx, r, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if out.Head == "" {
		return out, fault.New(409, "GIT-NOTHING", "There is no commit to send yet.", "Record your changes first.")
	}
	// What was recorded in a terminal was not looked at yet.
	found, _, err := m.scanPast(ctx, r, in.Prints, nil, "HEAD", "--not", "--remotes")
	if err != nil {
		return out, err
	}
	if _, stop := judge(found, in.Strict, in.Marks, "GIT-12-E1"); stop != nil {
		return out, stop
	}
	door, env, err := m.door(at, in.Access)
	if err != nil {
		return out, err
	}
	args := []string{"push", "--porcelain", "--progress", "--no-signed", "--recurse-submodules=no", "--no-follow-tags"}
	if !n.Upstream {
		args = append(args, "--set-upstream")
	}
	quiet := silent
	if r.Trusted { // the project's own check may work for long without a word
		quiet = 0
	}
	a, err := m.run(ctx, call{repo: r, args: append(args, "--", n.Remote, "refs/heads/"+n.Branch+":refs/heads/"+n.Target), env: env, own: door.own(), conf: door.conf, hooks: true, path: path, limit: time.Hour, still: quiet, line: follow(step)})
	door.end(err == nil && a.code == 0)
	if err != nil {
		return out, err
	}
	if a.code != 0 {
		return out, m.notSent(ctx, r, in.SyncIn, door, n, string(a.out), a.msg)
	}
	out.Upstream, out.Checked = true, true
	return out, m.compare(ctx, r, &out.News)
}

// notSent translates the refusal of a host into its meaning.
func (m *Module) notSent(ctx context.Context, r *Repo, in SyncIn, d *door, n News, out, msg string) error {
	both := out + "\n" + msg
	low := strings.ToLower(both)
	has := func(s ...string) bool {
		for _, x := range s {
			if strings.Contains(low, x) {
				return true
			}
		}
		return false
	}
	switch {
	case has("(fetch first)", "(non-fast-forward)", "(stale info)"):
		f := fault.Spec("GIT-05-E1").With("branch", n.Target)
		if x, err := m.Fetch(ctx, r, in, nil); err == nil && x.Behind > 0 {
			who := x.Theirs[0].Author
			for _, c := range x.Theirs {
				if c.Author != who {
					who = "others"
				}
			}
			f = f.With("count", x.Behind).With("from", who)
			f.Message = fmt.Sprintf("%d commits from %s are on the server that you do not have.", x.Behind, who)
			if x.Behind == 1 {
				f.Message = fmt.Sprintf("One commit from %s is on the server that you do not have.", who)
			}
		}
		return f
	case has("gh001", "large files detected", "exceeds github's file size", "larger than", "file size limit", "exceeds the maximum"):
		f := fault.New(409, "GIT-TOO-LARGE", "The code host refuses a very large file.", "Take back the commits that contain it, put the file on the list of ignored files, and record again.").WithDetail(tail(msg))
		if x := regexp.MustCompile(`(?i)file (\S+) is [\d.]+ ?[KMG]B`).FindStringSubmatch(both); x != nil {
			f.Message = "The code host refuses “" + clean(x[1]) + "”, because it is too large."
			f = f.With("path", clean(x[1]))
		}
		return f
	case has("push protection", "cannot contain secrets", "secret detected"):
		return fault.New(409, "GIT-HOST-REFUSED", "The code host found a secret in these commits and refuses them.", "Change the secret, and take back the commit that contains it.").WithDetail(tail(msg))
	case has("protected branch", "gh006", "gh013", "not allowed to push", "pre-receive hook declined") && has("remote rejected", "protected"):
		f := fault.Spec("GIT-05-E2").With("branch", n.Target).WithDetail(tail(msg))
		f.Message = "You cannot send directly to “" + n.Target + "”."
		return f
	}
	if err := d.refused(msg); err != nil {
		return err
	}
	if has("[remote rejected]") {
		return fault.New(409, "GIT-HOST-REFUSED", "The code host has refused these commits.", "Open the details; they name its reason.").WithDetail(tail(both))
	}
	if r.Trusted && has("pre-push") || r.Trusted && !has("[rejected]", "remote:") && msg == "" {
		return fault.Spec("GIT-04-E3").WithDetail(tail(both))
	}
	return say(msg)
}

type RemoteIn struct {
	Ref
	Address string `json:"address"`
}

// Connect gives a repository its code host. Access data in the address are
// left out.
func (m *Module) Connect(ctx context.Context, r *Repo, address string) (Address, error) {
	at, err := ParseAddress(address)
	if err != nil {
		return at, err
	}
	name, _ := m.remote(ctx, r, m.line(ctx, r, "symbolic-ref", "--quiet", "--short", "HEAD"))
	args := []string{"remote", "add", "--", "origin", at.URL}
	if name != "" {
		args = []string{"remote", "set-url", "--", name, at.URL}
	}
	_, err = m.git(ctx, r, args...)
	at.secret = ""
	return at, err
}

type IgnoreIn struct {
	Ref
	Path   safefs.Name `json:"path"`
	Folder bool        `json:"folder,omitempty"`
}

// Ignore puts one name on the list of ignored files.
func (m *Module) Ignore(r *Repo, in IgnoreIn) error {
	if err := checkPath(in.Path); err != nil {
		return err
	}
	if strings.ContainsAny(string(in.Path), "\n\r") {
		return fault.Invalid("path", "This name cannot be written into the list.")
	}
	l := "/" + regexp.MustCompile(`([\\*?\[\]!# ])`).ReplaceAllString(string(in.Path), `\$1`)
	if in.Folder {
		l += "/"
	}
	d, err := safefs.Open(safefs.Name(r.Dir))
	if err != nil {
		return err
	}
	defer d.Close()
	old, o := []byte{}, safefs.WriteOptions{New: true}
	if f, i, err := d.OpenFile(".gitignore"); err == nil {
		old, err = io.ReadAll(io.LimitReader(f, 4<<20))
		f.Close()
		if err != nil {
			return err
		}
		o = safefs.WriteOptions{IfVersion: i.Version()}
	} else if !missing(err) {
		return safefs.Fault(err, ".gitignore")
	}
	if len(old) > 0 && old[len(old)-1] != '\n' {
		old = append(old, '\n')
	}
	_, err = d.WriteFile(".gitignore", bytes.NewReader(append(old, l+"\n"...)), o)
	if err != nil {
		return safefs.Fault(err, ".gitignore")
	}
	return nil
}
