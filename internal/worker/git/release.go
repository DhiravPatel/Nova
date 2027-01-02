package git

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// What releases need (internal/worker/dep): asking a host, fetching without
// touching a branch or tag of the person, and the exact content of a commit.
// The working files are never read or changed here.

// fetched holds what was fetched for releases. The person's own branches and
// tags stay as they are, also when a tag was moved at the host.
const fetched = "refs/nova/release/"

// Open prepares a repository, see check.go.
func (m *Module) Open(ctx context.Context, in Ref) (*Repo, error) { return m.open(ctx, in) }

// Read runs git without the network and returns its output.
func (m *Module) Read(ctx context.Context, r *Repo, args ...string) ([]byte, error) {
	return m.git(ctx, r, args...)
}

// Line is Read for one short answer; "" if git has none.
func (m *Module) Line(ctx context.Context, r *Repo, args ...string) string {
	return m.line(ctx, r, args...)
}

// Host is the code host of the present branch. The address has no access data.
func (m *Module) Host(ctx context.Context, r *Repo) (name string, at *Address) {
	return m.remote(ctx, r, m.line(ctx, r, "symbolic-ref", "--quiet", "--short", "HEAD"))
}

// Named is a branch or a tag with its commit.
type Named struct {
	Name   string
	Tag    bool
	Commit string
}

func noHost(name string) error {
	if name == "" {
		return fault.New(409, "GIT-NO-REMOTE", "This repository is not connected with a code host.", "Give the address of an empty repository there.")
	}
	return fault.New(409, "GIT-ADDRESS", "The address of the code host is not one that NOVA uses.", "Only https and SSH are possible.")
}

// Bound proves that a stored secret belongs to this host. Whoever can write
// the settings of a repository could otherwise lead it to a host of their own.
func (a Access) Bound(at Address) error {
	if a.Secret == "" || a.For != "" && strings.EqualFold(a.For, at.Host) {
		return nil
	}
	return fault.New(409, "DEP-HOST-CHANGED", "The repository leads to “"+at.Host+"” now, but the access was entered for another host. It was not sent.",
		"If the change is right, enter the access for this host again.").With("host", at.Host).With("for", a.For)
}

// talk runs one call with the host of a repository. at is the only place that
// ever gets the secret: the door compares it with each question of git, also
// after the settings were changed in the meantime or a host has sent git on to
// another one.
func (m *Module) talk(ctx context.Context, r *Repo, at Address, access Access, args ...string) (answer, error) {
	if err := access.Bound(at); err != nil {
		return answer{}, err
	}
	door, env, err := m.door(at, access)
	if err != nil {
		return answer{}, err
	}
	a, err := m.run(ctx, call{repo: r, args: args, env: env, own: door.own(), conf: door.conf, limit: time.Hour, still: silent})
	door.end(err == nil && a.code == 0)
	if err != nil {
		return a, err
	}
	if a.code != 0 {
		if err := door.refused(a.msg); err != nil {
			return a, err
		}
		return a, say(a.msg)
	}
	return a, nil
}

// Offered asks the host for its branches and tags.
func (m *Module) Offered(ctx context.Context, r *Repo, access Access) ([]Named, error) {
	name, at := m.Host(ctx, r)
	if at == nil {
		return nil, noHost(name)
	}
	a, err := m.talk(ctx, r, *at, access, "ls-remote", "--heads", "--tags", "--", name)
	if err != nil {
		return nil, err
	}
	out := []Named{}
	for l := range strings.Lines(string(a.out)) {
		id, ref, ok := strings.Cut(strings.TrimSpace(l), "\t")
		if !ok || !commitRule.MatchString(id) {
			continue
		}
		if t, ok := strings.CutPrefix(ref, "refs/tags/"); ok {
			// A tag with a text of its own is followed by the commit it means.
			if t, ok := strings.CutSuffix(t, "^{}"); ok {
				if n := len(out); n > 0 && out[n-1].Tag && out[n-1].Name == t {
					out[n-1].Commit = id
				}
				continue
			}
			out = append(out, Named{t, true, id})
		} else if b, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
			out = append(out, Named{b, false, id})
		}
	}
	return slices.DeleteFunc(out, func(n Named) bool { return !refRule.MatchString(n.Name) }), nil
}

// Here lists the branches and tags of the repository on this server. A branch
// that only the host has counts as well, with its state of the last fetch.
func (m *Module) Here(ctx context.Context, r *Repo) ([]Named, error) {
	name, _ := m.Host(ctx, r)
	args := []string{"for-each-ref", "--format=%(refname)%00%(objectname)%00%(*objectname)%00%(objecttype)%00%(*objecttype)", "refs/heads", "refs/tags"}
	if name != "" {
		args = append(args, "refs/remotes/"+name)
	}
	b, err := m.git(ctx, r, args...)
	if err != nil {
		return nil, err
	}
	out, own := []Named{}, map[string]bool{}
	for l := range strings.Lines(string(b)) {
		f := strings.Split(strings.TrimRight(l, "\n"), "\x00")
		if len(f) != 5 {
			continue
		}
		id := f[1]
		if f[3] == "tag" {
			id, f[3] = f[2], f[4]
		}
		if f[3] != "commit" {
			continue
		}
		if n, ok := strings.CutPrefix(f[0], "refs/heads/"); ok {
			own[n], out = true, append(out, Named{n, false, id})
		} else if n, ok := strings.CutPrefix(f[0], "refs/tags/"); ok {
			out = append(out, Named{n, true, id})
		} else if n, ok := strings.CutPrefix(f[0], "refs/remotes/"+name+"/"); ok && n != "HEAD" && !own[n] {
			out = append(out, Named{n, false, id})
		}
	}
	return out, nil
}

// Find resolves a commit, a branch or a tag from what is on this server.
func (m *Module) Find(ctx context.Context, r *Repo, ref string, tag bool) (string, error) {
	gone := fault.New(404, "GIT-NO-VERSION", "This version does not exist in the repository.", "Fetch the news of the code host, or choose another version.").With("ref", clean(ref))
	try := func(l ...string) string {
		for _, s := range l {
			if id := m.line(ctx, r, "rev-parse", "--verify", "--quiet", "--end-of-options", s+"^{commit}"); commitRule.MatchString(id) {
				return id
			}
		}
		return ""
	}
	id := ""
	switch {
	case commitRule.MatchString(ref):
		id = try(ref)
	case ref == "HEAD" && !tag: // what the project shows now; no branch can have this name
		id = try("HEAD")
	case !refRule.MatchString(ref) || len(ref) > 250:
		return "", fault.Invalid("ref", "This is not the name of a branch or a tag.")
	case tag:
		id = try("refs/tags/"+ref, fetched+"tags/"+ref)
	default:
		l := []string{"refs/heads/" + ref}
		if name, _ := m.Host(ctx, r); name != "" {
			l = append(l, "refs/remotes/"+name+"/"+ref)
		}
		id = try(append(l, fetched+"heads/"+ref)...)
	}
	if id == "" {
		return "", gone
	}
	return id, nil
}

// Get fetches a branch or a tag of the host and returns its commit. A commit
// is only given out if a branch or tag of this very repository leads to it:
// hosts also hand over the commits of strangers' forks (DEP-R5).
func (m *Module) Get(ctx context.Context, r *Repo, ref string, tag bool, access Access) (string, error) {
	name, at := m.Host(ctx, r)
	if at == nil {
		return "", noHost(name)
	}
	one := commitRule.MatchString(ref)
	if !one && (!refRule.MatchString(ref) || len(ref) > 250) {
		return "", fault.Invalid("ref", "This is not the name of a branch or a tag.")
	}
	args := []string{"fetch", "--progress", "--no-tags", "--no-recurse-submodules", "--no-auto-maintenance", "--no-write-fetch-head"}
	to := fetched + "heads/" + ref
	switch {
	case one:
		args = append(args, "--prune", "--", name, "+refs/heads/*:"+fetched+"heads/*", "+refs/tags/*:"+fetched+"tags/*")
	case tag:
		to = fetched + "tags/" + ref
		args = append(args, "--", name, "+refs/tags/"+ref+":"+to)
	default:
		args = append(args, "--", name, "+refs/heads/"+ref+":"+to)
	}
	a, err := m.talk(ctx, r, *at, access, args...)
	if err != nil && !one && strings.Contains(a.msg, "cannot lock ref") {
		// "a" became "a/b" at the host: what is gone there gives way first.
		all := append(slices.Clone(args[:6]), "--prune", "--", name, "+refs/heads/*:"+fetched+"heads/*", "+refs/tags/*:"+fetched+"tags/*")
		a, err = m.talk(ctx, r, *at, access, all...)
	}
	if err != nil {
		if strings.Contains(a.msg, "couldn't find remote ref") {
			return "", fault.New(404, "GIT-NO-VERSION", "The code host does not have “"+clean(ref)+"” any more.", "Choose another version.").With("ref", clean(ref))
		}
		return "", err
	}
	if !one {
		id := m.line(ctx, r, "rev-parse", "--verify", "--quiet", to+"^{commit}")
		if id == "" {
			return "", fault.New(409, "GIT-NO-VERSION", "“"+clean(ref)+"” does not lead to a commit.", "Choose another version.")
		}
		return id, nil
	}
	b, err := m.run(ctx, call{repo: r, args: []string{"for-each-ref", "--count=1", "--format=%(refname)", "--contains", ref, fetched}})
	if err != nil {
		return "", err
	}
	if b.code != 0 || len(bytes.TrimSpace(b.out)) == 0 {
		return "", fault.New(409, "GIT-NOT-OURS", "This commit belongs to no branch and no tag of the repository.", "Only commits of the repository itself are released, never those of a copy by somebody else.").With("commit", ref)
	}
	return ref, nil
}

// ---- The content of a commit -------------------------------------------------

// Blob is one file or link of a commit.
type Blob struct {
	Path safefs.Name
	Mode uint32 // 0o100644, 0o100755 or 0o120000
	Size int64
	id   string
	from *Repo
	git  string // folder of a repository inside
}

const (
	treeMax  = 300_000
	treeSize = 256 << 20 // of the list itself
	depthMax = 5         // of repositories inside of others
)

// Tree lists all files of a commit, with those of the repositories inside.
// empty names repositories inside whose content was never fetched to this
// server; git shows an empty folder there.
func (m *Module) Tree(ctx context.Context, r *Repo, commit string) (all []Blob, empty []string, err error) {
	if !commitRule.MatchString(commit) {
		return nil, nil, fault.Invalid("commit", "This is not a commit.")
	}
	err = m.tree(ctx, r, "", commit, "", 0, &all, &empty)
	return all, empty, err
}

func (m *Module) tree(ctx context.Context, r *Repo, inner, commit, at string, depth int, all *[]Blob, empty *[]string) error {
	a, err := m.run(ctx, inside(call{repo: r, args: []string{"ls-tree", "-r", "-z", "-l", "--full-tree", "--end-of-options", commit}, max: treeSize, limit: 2 * time.Minute}, inner))
	if err != nil {
		return err
	}
	if a.code != 0 {
		return say(a.msg)
	}
	if a.cut {
		return tooMany()
	}
	type link struct{ path, id string }
	links, list := []link{}, ""
	for e := range strings.SplitSeq(string(a.out), "\x00") {
		head, p, ok := strings.Cut(e, "\t")
		f := strings.Fields(head)
		if !ok || len(f) != 4 || !commitRule.MatchString(f[2]) {
			continue
		}
		full := p
		if at != "" {
			full = at + "/" + p
		}
		// git refuses such names when it writes files. Here nothing is written,
		// so they are refused by name.
		if safefs.Name(full).CheckRelative() != nil || dotGit(p) {
			return fault.New(409, "GIT-BAD-NAME", "The commit contains a file name that is not safe: “"+safefs.Name(full).Display()+"”.", "Remove this file from the repository.").With("path", safefs.Name(full).Wire())
		}
		if f[1] == "commit" {
			links = append(links, link{p, f[2]})
			continue
		}
		mode, err := strconv.ParseUint(f[0], 8, 32)
		size, err2 := strconv.ParseInt(f[3], 10, 64)
		if err != nil || err2 != nil || f[1] != "blob" {
			return fault.Spec("GIT-03-E1")
		}
		if mode != 0o120000 {
			mode = 0o100644 | mode&0o111 // old repositories also have 100664
		}
		if p == ".gitmodules" {
			list = f[2]
		}
		if *all = append(*all, Blob{safefs.Name(full), uint32(mode), size, f[2], r, inner}); len(*all) > treeMax {
			return tooMany()
		}
	}
	if len(links) == 0 {
		return nil
	}
	names := m.moduleNames(ctx, r, inner, list)
	for _, l := range links {
		full := l.path
		if at != "" {
			full = at + "/" + l.path
		}
		sub, git, err := m.within(ctx, r, inner, l.path, names[l.path])
		if err != nil {
			return err
		}
		if sub == nil || depth >= depthMax {
			*empty = append(*empty, safefs.Name(full).Display())
			continue
		}
		a, err := m.run(ctx, inside(call{repo: sub, args: []string{"cat-file", "-e", l.id + "^{commit}"}}, git))
		if err != nil {
			return err
		}
		if a.code != 0 {
			return fault.New(409, "GIT-MODULE-OLD", "The repository inside at “"+safefs.Name(full).Display()+"” does not have the version that this commit needs.", "Fetch it in a terminal with “git submodule update --init”, and try again.").With("path", safefs.Name(full).Wire())
		}
		if err := m.tree(ctx, sub, git, l.id, full, depth+1, all, empty); err != nil {
			return err
		}
	}
	return nil
}

func tooMany() error {
	return fault.New(413, "GIT-TOO-MANY", "This commit has more files than one release can hold.", "Leave out generated files and packages; they are made while building.")
}

func dotGit(p string) bool {
	for s := range strings.SplitSeq(p, "/") {
		if strings.EqualFold(s, ".git") {
			return true
		}
	}
	return false
}

// inside lets a call work with the folder of a repository that has no working
// files beside it, as git keeps those of the repositories inside.
func inside(c call, git string) call {
	if git != "" {
		// Its settings name a working folder. This one wins, and nothing is
		// ever written there.
		c.args = append([]string{"--git-dir=" + git, "--work-tree=" + git}, c.args...)
	}
	return c
}

// moduleNames reads .gitmodules of the commit, not of the working files.
func (m *Module) moduleNames(ctx context.Context, r *Repo, inner, blob string) map[string]string {
	out := map[string]string{}
	if blob == "" {
		return out
	}
	a, err := m.run(ctx, inside(call{repo: r, args: []string{"config", "--blob", blob, "--no-includes", "--null", "--get-regexp", `^submodule\..*\.path$`}}, inner))
	if err != nil || a.code != 0 {
		return out
	}
	for kv := range strings.SplitSeq(string(a.out), "\x00") {
		if k, v, ok := strings.Cut(kv, "\n"); ok {
			out[v] = strings.TrimSuffix(strings.TrimPrefix(k, "submodule."), ".path")
		}
	}
	return out
}

// within finds a repository inside: beside the settings of the outer one, or
// with a .git of its own at its place. Every folder on the way is opened
// without following links. nil: it was never fetched.
func (m *Module) within(ctx context.Context, r *Repo, inner, path, name string) (*Repo, string, error) {
	base := inner
	if base == "" {
		base = r.common
	}
	look := func(root, rel string) (string, bool) {
		d, err := safefs.Open(safefs.Name(root))
		if err != nil {
			return "", false
		}
		defer d.Close()
		s, err := d.Walk(safefs.Name(rel), nil)
		if err != nil {
			return "", false
		}
		defer s.Close()
		i, err := s.Lstat("HEAD")
		return filepath.Join(root, rel), err == nil && i.Kind == safefs.File
	}
	if name != "" && safefs.Name(name).CheckRelative() == nil {
		if g, ok := look(base, "modules/"+name); ok {
			c, err := m.judge(ctx, g, r.Trusted)
			return c, g, err
		}
	}
	if inner == "" {
		if _, ok := look(r.Dir, path+"/.git"); ok {
			c, err := m.open(ctx, Ref{Dir: safefs.Name(filepath.Join(r.Dir, path)), Trusted: r.Trusted})
			return c, "", err
		}
	}
	return nil, "", nil
}

// judge is open for the folder of a repository inside.
func (m *Module) judge(ctx context.Context, git string, trusted bool) (*Repo, error) {
	r := &Repo{Dir: git, Trusted: trusted, git: git, common: git}
	if trusted {
		return r, nil
	}
	bad, off, err := m.settings(ctx, git, true)
	if err != nil {
		return nil, err
	}
	if len(bad) > 0 {
		return nil, suspicious(bad)
	}
	r.off = off
	return r, nil
}

// Largest pointer of Git LFS and the smallest one.
const pointerMin, pointerMax = 60, 1024

// Pointers names files of a commit whose content lies elsewhere (Git LFS).
func (m *Module) Pointers(ctx context.Context, all []Blob) ([]safefs.Name, error) {
	uses, small := []Blob{}, []Blob{}
	for _, b := range all {
		if b.Path.Base() == ".gitattributes" && b.Mode != 0o120000 && b.Size < 1<<20 {
			uses = append(uses, b)
		} else if b.Mode != 0o120000 && b.Size >= pointerMin && b.Size <= pointerMax {
			small = append(small, b)
		}
	}
	lfs := false
	err := m.Contents(ctx, uses, func(_ Blob, r io.Reader) error {
		b, err := io.ReadAll(r)
		lfs = lfs || bytes.Contains(b, []byte("filter=lfs"))
		return err
	})
	if err != nil || !lfs {
		return nil, err
	}
	out := []safefs.Name{}
	err = m.Contents(ctx, small, func(x Blob, r io.Reader) error {
		b, err := io.ReadAll(r)
		if pointer.Match(b) {
			out = append(out, x.Path)
		}
		return err
	})
	return out, err
}

// Contents calls fn with the content of each file, in this order. What fn does
// not read is skipped.
func (m *Module) Contents(ctx context.Context, all []Blob, fn func(Blob, io.Reader) error) error {
	for len(all) > 0 {
		n := 1
		for n < len(all) && all[n].from == all[0].from && all[n].git == all[0].git {
			n++
		}
		if err := m.batch(ctx, all[:n], fn); err != nil {
			return err
		}
		all = all[n:]
	}
	return nil
}

var headRule = regexp.MustCompile(`^([0-9a-f]+) blob (\d+)\n$`)

func (m *Module) batch(ctx context.Context, all []Blob, fn func(Blob, io.Reader) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var ids strings.Builder
	for _, b := range all {
		ids.WriteString(b.id + "\n")
	}
	pr, pw := io.Pipe()
	type ended struct {
		a   answer
		err error
	}
	done := make(chan ended, 1)
	go func() {
		a, err := m.run(ctx, inside(call{repo: all[0].from, args: []string{"cat-file", "--batch"}, stdin: strings.NewReader(ids.String()), to: pw, limit: time.Hour}, all[0].git))
		pw.CloseWithError(errors.Join(err, io.ErrUnexpectedEOF))
		done <- ended{a, err}
	}()
	err := func() error {
		in := bufio.NewReaderSize(pr, 64<<10)
		for _, b := range all {
			l, err := in.ReadString('\n')
			if err != nil {
				return err
			}
			h := headRule.FindStringSubmatch(l)
			if h == nil || h[1] != b.id || h[2] != strconv.FormatInt(b.Size, 10) {
				return fmt.Errorf("git: missing blob %s", b.id)
			}
			c := io.LimitReader(in, b.Size)
			if err := fn(b, c); err != nil {
				return err
			}
			if _, err := io.Copy(io.Discard, c); err != nil {
				return err
			}
			if x, err := in.ReadByte(); err != nil || x != '\n' {
				return errors.Join(err, io.ErrUnexpectedEOF)
			}
		}
		return nil
	}()
	if err == nil {
		_, _ = io.Copy(io.Discard, pr)
	} else {
		pr.CloseWithError(err)
		cancel()
	}
	e := <-done
	var f *fault.Fault
	switch {
	case err == nil:
		return nil
	case errors.As(e.err, &f):
		return e.err
	case e.a.code != 0 && e.a.msg != "" && !errors.Is(e.err, context.Canceled):
		return say(e.a.msg)
	}
	if strings.HasPrefix(err.Error(), "git: missing blob") {
		return say(err.Error())
	}
	return err
}
