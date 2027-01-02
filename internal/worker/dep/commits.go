package dep

import (
	"archive/tar"
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/release/hook"
	"github.com/nova-desktop/nova/internal/worker/git"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	refsMax    = 5000
	filesShown = 500
	sourceMax  = 8 << 30
)

// open treats every repository as that of a stranger. A release never runs a
// hook or a helper of the repository, so there is nothing that trust would add.
func (m *Module) open(ctx context.Context, dir safefs.Name) (*git.Repo, error) {
	return m.Git.Open(ctx, git.Ref{Dir: dir})
}

func access(a *release.Access) git.Access {
	if a == nil {
		return git.Access{}
	}
	if a.Key != "" {
		return git.Access{Key: a.Key, Host: a.For}
	}
	return git.Access{User: a.User, Secret: a.Secret, For: a.For}
}

// Refs lists branches and tags at the host, or those that are here.
func (m *Module) Refs(ctx context.Context, in release.RefsIn) (release.Refs, error) {
	out := release.Refs{Refs: []release.Ref{}}
	r, err := m.open(ctx, in.Dir)
	if err != nil {
		return out, err
	}
	var l []git.Named
	if in.Host {
		l, err = m.Git.Offered(ctx, r, access(in.Access))
	} else {
		l, err = m.Git.Here(ctx, r)
	}
	for _, x := range l[:min(len(l), refsMax)] {
		out.Refs = append(out.Refs, release.Ref{Name: x.Name, Tag: x.Tag, Commit: x.Commit})
	}
	return out, err
}

// Fetch makes sure that a version is here and tells its newest commits. With
// Offer the state of the host counts, without it that of this server.
func (m *Module) Fetch(ctx context.Context, in release.FetchIn) (release.Commits, error) {
	out := release.Commits{Commits: []release.CommitInfo{}, Files: []string{}}
	r, err := m.open(ctx, in.Dir)
	if err != nil {
		return out, err
	}
	var id string
	if in.Offer {
		id, err = m.Git.Get(ctx, r, in.Ref, in.Tag, access(in.Access))
	} else {
		id, err = m.Git.Find(ctx, r, in.Ref, in.Tag)
	}
	if err != nil {
		return out, err
	}
	return m.commits(ctx, r, release.CommitsIn{To: id, Limit: 50})
}

// Commits tells what lies between two commits.
func (m *Module) Commits(ctx context.Context, in release.CommitsIn) (release.Commits, error) {
	out := release.Commits{Commits: []release.CommitInfo{}, Files: []string{}}
	if in.From != "" && !release.Commit(in.From) {
		return out, fault.Invalid("from", "This is not a commit.")
	}
	if len(in.Paths) > 100 {
		return out, fault.Invalid("paths", "These are too many folders.")
	}
	for _, p := range in.Paths {
		if safefs.Name(p).CheckRelative() != nil {
			return out, fault.Invalid("paths", "A folder lies inside of the repository.")
		}
	}
	r, err := m.open(ctx, in.Dir)
	if err != nil {
		return out, err
	}
	to, err := m.Git.Find(ctx, r, in.To, false)
	if err != nil {
		if t, terr := m.Git.Find(ctx, r, in.To, true); terr == nil {
			to, err = t, nil
		}
	}
	if err != nil {
		return out, err
	}
	in.To = to
	return m.commits(ctx, r, in)
}

func (m *Module) commits(ctx context.Context, r *git.Repo, in release.CommitsIn) (release.Commits, error) {
	out := release.Commits{Commit: in.To, Commits: []release.CommitInfo{}, Files: []string{}}
	limit := in.Limit
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	span := in.To
	if in.From != "" {
		if m.Git.Line(ctx, r, "rev-parse", "--verify", "--quiet", in.From+"^{commit}") == "" {
			out.Gone = true
		} else {
			// The nearest common commit tells which side is older.
			base := m.Git.Line(ctx, r, "merge-base", in.From, in.To)
			switch {
			case in.From == in.To:
			case base == in.To:
				out.Back = true
			case base != in.From:
				out.Jump = true
			}
			span = in.From + ".." + in.To
			if out.Back {
				span = in.To + ".." + in.From // what is taken back
			}
		}
	}
	paths := append([]string{"--"}, in.Paths...)
	n, err := m.Git.Read(ctx, r, append([]string{"rev-list", "--count", span}, paths...)...)
	if err != nil {
		return out, err
	}
	out.Total, _ = strconv.Atoi(strings.TrimSpace(string(n)))
	b, err := m.Git.Read(ctx, r, append([]string{"--no-optional-locks", "log", "-z", "--no-show-signature", "--no-color", "--no-patch", "--max-count=" + strconv.Itoa(limit),
		"--format=%H%x00%an%x00%ae%x00%cI%x00%B", span}, paths...)...)
	if err != nil {
		return out, err
	}
	f := strings.Split(string(b), "\x00")
	for ; len(f) >= 5; f = f[5:] {
		at, _ := time.Parse(time.RFC3339, f[3])
		subject, _, _ := strings.Cut(strings.TrimSpace(f[4]), "\n")
		if len(subject) > 300 {
			subject = strings.ToValidUTF8(subject[:300], "") + "…"
		}
		out.Commits = append(out.Commits, release.CommitInfo{ID: f[0], Subject: logline.Clean(subject), Author: logline.Clean(f[1]), Email: logline.Clean(f[2]), At: at.UTC(), Skip: hook.Skip(f[4])})
	}
	if in.From != "" && !out.Gone {
		b, err := m.Git.Read(ctx, r, append([]string{"diff", "--name-only", "-z", "--no-ext-diff", "--no-textconv", "--no-renames", in.From, in.To}, paths...)...)
		if err != nil {
			return out, err
		}
		for p := range strings.SplitSeq(string(b), "\x00") {
			if p != "" && len(out.Files) < filesShown {
				out.Files = append(out.Files, safefs.Name(p).Display())
			}
		}
	}
	return out, nil
}

// Source writes the files of exactly one commit as tar. They come from the
// records of git and not from the working files, and no setting of the
// repository (export-ignore, line ends, filters) changes them.
func (m *Module) Source(ctx context.Context, in release.SourceIn, w io.Writer) error {
	if !release.Commit(in.Commit) {
		return fault.Invalid("commit", "This is not a commit.")
	}
	r, err := m.open(ctx, in.Dir)
	if err != nil {
		return err
	}
	at := m.Git.Line(ctx, r, "log", "-1", "--no-show-signature", "--format=%cI", in.Commit)
	when, err := time.Parse(time.RFC3339, at)
	if err != nil {
		return fault.New(404, "GIT-NO-VERSION", "This version does not exist in the repository.", "Fetch the news of the code host, or choose another version.")
	}
	all, _, err := m.Git.Tree(ctx, r, in.Commit)
	if err != nil {
		return err
	}
	size := int64(0)
	for _, b := range all {
		size += b.Size
	}
	if size > sourceMax {
		return fault.New(413, "GIT-TOO-MANY", "This commit has more content than one release can hold.", "Keep large files outside of the repository.").With("bytes", size)
	}
	// Before the first byte, so that nobody builds with half of the files.
	missing, err := m.Git.Pointers(ctx, all)
	if err != nil {
		return err
	}
	if n := len(missing); n > 0 {
		show := []string{}
		for _, p := range missing[:min(n, 20)] {
			show = append(show, p.Display())
		}
		return fault.New(409, "DEP-LARGE-FILES", fmt.Sprintf("%d files of this commit are only references to Git LFS, such as “%s”.", n, show[0]),
			"NOVA does not fetch their content. Keep these files in the repository itself, or in a store that the application asks.").With("files", show).With("count", n)
	}
	t := tar.NewWriter(w)
	err = m.Git.Contents(ctx, all, func(b git.Blob, r io.Reader) error {
		h := &tar.Header{Name: string(b.Path), Mode: int64(b.Mode & 0o777), Size: b.Size, ModTime: when, Typeflag: tar.TypeReg, Format: tar.FormatPAX}
		if b.Mode == 0o120000 {
			to, err := io.ReadAll(io.LimitReader(r, safefs.MaxPath))
			if err != nil {
				return err
			}
			h.Typeflag, h.Linkname, h.Size, h.Mode = tar.TypeSymlink, string(to), 0, 0o777
			return t.WriteHeader(h)
		}
		if err := t.WriteHeader(h); err != nil {
			return err
		}
		_, err := io.Copy(t, r)
		return err
	})
	if err != nil {
		return err
	}
	return t.Close()
}
