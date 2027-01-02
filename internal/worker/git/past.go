package git

import (
	"bytes"
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// The origin of lines, and files as they were.

// skipFile names commits that only changed the form of the text. It is the
// name that code hosts look for, too.
const skipFile = ".git-blame-ignore-revs"

func notCopied() error { return fault.Spec("GIT-09-E1") }

type OriginIn struct {
	Ref
	Path   safefs.Name `json:"path"`
	Commit string      `json:"commit,omitempty"` // empty: the file as it is now
	From   int         `json:"from,omitempty"`   // lines from 1
	To     int         `json:"to,omitempty"`
	All    bool        `json:"all,omitempty"` // also the commits that are left out otherwise
}

// Origin is a block of lines with the same commit.
type Origin struct {
	Line   int         `json:"line"`
	Count  int         `json:"count"`
	Commit string      `json:"commit"` // "" for lines that are not recorded yet
	Was    int         `json:"was"`    // the number of the first line then
	Path   safefs.Name `json:"path"`   // where the lines were then
}

type Origins struct {
	Blocks  []Origin          `json:"blocks"`
	Commits map[string]Commit `json:"commits"`
	Lines   []string          `json:"lines"`
	Skipped int               `json:"skipped"` // commits that the project leaves out
	Short   bool              `json:"short"`   // some lines lead to the end of a shortened history
	Cut     bool              `json:"cut"`
}

const originLines = 5000

var blameHead = regexp.MustCompile(`^([0-9a-f]{40}(?:[0-9a-f]{24})?) (\d+) (\d+)(?: (\d+))?$`)

// Origin tells for each line which commit changed it last, also when it came
// from another file.
func (m *Module) Origin(ctx context.Context, r *Repo, in OriginIn) (Origins, error) {
	out := Origins{Blocks: []Origin{}, Commits: map[string]Commit{}, Lines: []string{}}
	if err := checkPath(in.Path); err != nil {
		return out, err
	}
	if in.Commit != "" && !commitRule.MatchString(in.Commit) {
		return out, fault.Invalid("commit", "This is not a commit.")
	}
	if in.From <= 0 {
		in.From = 1
	}
	if in.To < in.From || in.To-in.From >= originLines {
		in.To = in.From + originLines - 1
	}
	args := []string{"--no-optional-locks", "blame", "--porcelain", "-M", "-C", "--no-textconv", "-L", strconv.Itoa(in.From) + "," + strconv.Itoa(in.To)}
	if !in.All {
		skip := m.skipped(ctx, r)
		out.Skipped = len(skip)
		for _, id := range skip {
			args = append(args, "--ignore-rev="+id)
		}
	}
	if in.Commit != "" {
		args = append(args, in.Commit)
	}
	a, err := m.run(ctx, call{repo: r, args: append(args, "--", string(in.Path)), max: 16 << 20, limit: time.Minute})
	if err != nil {
		return out, err
	}
	if a.code != 0 {
		switch {
		case strings.Contains(a.msg, "has only 0 lines"), strings.Contains(a.msg, "has only"):
			return out, nil
		case strings.Contains(a.msg, "no such path"), strings.Contains(a.msg, "No such file"), strings.Contains(a.msg, "cannot stat path"):
			return out, fault.New(404, "GIT-NO-FILE", "Git does not know this file.", "Record it first.")
		}
		return out, say(a.msg)
	}
	out.Cut = a.cut
	var now *Commit
	shallow := m.shallow(r)
	id, was, at := "", 0, 0
	path := map[string]safefs.Name{}
	for l := range strings.Lines(string(a.out)) {
		l = strings.TrimSuffix(l, "\n")
		if t, ok := strings.CutPrefix(l, "\t"); ok {
			if now != nil {
				out.Commits[id] = *now
				now = nil
			}
			show := id
			if strings.Trim(id, "0") == "" {
				show = ""
			}
			n := len(out.Blocks)
			if n > 0 && out.Blocks[n-1].Commit == show && out.Blocks[n-1].Line+out.Blocks[n-1].Count == at && out.Blocks[n-1].Was+out.Blocks[n-1].Count == was && out.Blocks[n-1].Path == path[id] {
				out.Blocks[n-1].Count++
			} else {
				out.Blocks = append(out.Blocks, Origin{at, 1, show, was, path[id]})
			}
			if !utf8.ValidString(t) {
				t = strings.ToValidUTF8(t, "\uFFFD")
			}
			out.Lines = append(out.Lines, t[:min(len(t), 4000)])
			continue
		}
		if h := blameHead.FindStringSubmatch(l); h != nil {
			id = h[1]
			was, _ = strconv.Atoi(h[2])
			at, _ = strconv.Atoi(h[3])
			if _, known := out.Commits[id]; !known {
				now = &Commit{ID: id, Short: id[:8], Parents: []string{}, Names: []string{}}
			}
			continue
		}
		k, v, _ := strings.Cut(l, " ")
		if k == "filename" {
			path[id] = unquote(v)
		}
		if now == nil {
			continue
		}
		switch k {
		case "author":
			now.Author = clean(v)
		case "author-mail":
			now.Email = clean(strings.Trim(v, "<>"))
		case "committer-time":
			s, _ := strconv.ParseInt(v, 10, 64)
			now.At = time.Unix(s, 0).UTC()
		case "summary":
			now.Subject = clean(v)
		case "previous": // the commit before, for a look further back
			if id, _, _ := strings.Cut(v, " "); commitRule.MatchString(id) {
				now.Parents = []string{id}
			}
		case "boundary":
			out.Short = out.Short || shallow
		}
	}
	delete(out.Commits, strings.Repeat("0", 40))
	return out, nil
}

// unquote reads a name that git has written in quotes, because it contains a
// line break or a quote.
func unquote(s string) safefs.Name {
	if strings.HasPrefix(s, `"`) {
		if u, err := strconv.Unquote(s); err == nil {
			return safefs.Name(u)
		}
	}
	return safefs.Name(s)
}

// skipped reads the list of the project. Only numbers of commits are taken
// from it; the file itself is never given to git.
func (m *Module) skipped(ctx context.Context, r *Repo) []string {
	out := []string{}
	d, err := safefs.Open(safefs.Name(r.Dir))
	if err != nil {
		return out
	}
	defer d.Close()
	b, err := readSmall(d, skipFile, 1<<20)
	if err != nil {
		return out
	}
	for l := range strings.Lines(string(b)) {
		l, _, _ = strings.Cut(l, "#")
		if l = strings.TrimSpace(l); commitRule.MatchString(l) && len(out) < 500 && !slices.Contains(out, l) && m.tip(ctx, r, l) == l {
			out = append(out, l)
		}
	}
	return out
}

func readSmall(d *safefs.Dir, n safefs.Name, most int64) ([]byte, error) {
	f, i, err := d.OpenFile(n)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if i.Size > most {
		return nil, fault.New(413, "GIT-LARGE-LIST", "“"+n.Display()+"” is too large.", "Look at it in the editor.")
	}
	b := make([]byte, most+1)
	k, err := readFull(f, b)
	if k > 0 || err != nil && strings.Contains(err.Error(), "EOF") {
		err = nil
	}
	return b[:k], err
}

type SkipIn struct {
	Ref
	Commit string `json:"commit"`
	Off    bool   `json:"off,omitempty"` // take it from the list again
}

// Skip puts a commit on the list of those that only changed the form.
func (m *Module) Skip(ctx context.Context, r *Repo, in SkipIn) error {
	if !commitRule.MatchString(in.Commit) || m.tip(ctx, r, in.Commit) != in.Commit {
		return noCommit()
	}
	return editList(r, "", skipFile, func(old string) string {
		var b strings.Builder
		found := false
		for l := range strings.Lines(old) {
			if id, _, _ := strings.Cut(l, "#"); strings.TrimSpace(id) == in.Commit {
				if found = true; in.Off {
					continue
				}
			}
			b.WriteString(l)
		}
		if !found && !in.Off {
			if s := b.String(); s != "" && !strings.HasSuffix(s, "\n") {
				b.WriteByte('\n')
			}
			b.WriteString(in.Commit + " # " + clean(m.line(ctx, r, "log", "-1", "--no-show-signature", "--format=%s", in.Commit, "--")) + "\n")
		}
		return b.String()
	})
}

// editList changes a small file of the repository and never follows a link.
func editList(r *Repo, sub string, name safefs.Name, fn func(string) string) error {
	at := r.Dir
	if sub != "" {
		at = r.common
	}
	d, err := safefs.Open(safefs.Name(at))
	if err != nil {
		return safefs.Fault(err, safefs.Name(at))
	}
	defer d.Close()
	if sub != "" {
		s, err := d.Sub(safefs.Name(sub), true)
		if err != nil {
			return safefs.Fault(err, safefs.Name(sub))
		}
		defer s.Close()
		d = s
	}
	o := safefs.WriteOptions{New: true}
	old, err := readSmall(d, name, 4<<20)
	if err == nil {
		i, err := d.Lstat(name)
		if err != nil {
			return safefs.Fault(err, name)
		}
		o = safefs.WriteOptions{IfVersion: i.Version()}
	} else if !missing(err) {
		return safefs.Fault(err, name)
	}
	text := fn(string(old))
	if text == string(old) {
		return nil
	}
	if _, err := d.WriteFile(name, bytes.NewReader([]byte(text)), o); err != nil {
		return safefs.Fault(err, name)
	}
	return nil
}

type ThenIn struct {
	Ref
	Path   safefs.Name `json:"path"`
	Commit string      `json:"commit"`
}

// Then is a file as it was.
type Then struct {
	Path   safefs.Name `json:"path"`
	Text   string      `json:"text"`
	Size   int64       `json:"size"`
	Binary bool        `json:"binary"`
	Cut    bool        `json:"cut"`
}

func (m *Module) FileThen(ctx context.Context, r *Repo, in ThenIn) (Then, error) {
	out := Then{Path: in.Path}
	if err := checkPath(in.Path); err != nil {
		return out, err
	}
	if !commitRule.MatchString(in.Commit) {
		return out, fault.Invalid("commit", "This is not a commit.")
	}
	if m.tip(ctx, r, in.Commit) == "" {
		if m.shallow(r) {
			return out, notCopied()
		}
		return out, noCommit()
	}
	f := strings.Fields(m.line(ctx, r, "ls-tree", "-l", "--full-tree", in.Commit, "--", string(in.Path)))
	if len(f) < 5 || f[1] != "blob" || !commitRule.MatchString(f[2]) {
		return out, fault.New(404, "GIT-NO-FILE", "This file did not exist in that commit.", "Choose another one from the history of the file.")
	}
	out.Size, _ = strconv.ParseInt(f[3], 10, 64)
	a, err := m.run(ctx, call{repo: r, args: []string{"cat-file", "blob", f[2]}, max: diffMax})
	if err != nil {
		return out, err
	}
	if a.code != 0 {
		return out, say(a.msg)
	}
	out.Cut = a.cut
	if bytes.IndexByte(a.out[:min(len(a.out), 8000)], 0) >= 0 {
		out.Binary = true
		return out, nil
	}
	out.Text = strings.ToValidUTF8(string(a.out), "\uFFFD")
	return out, nil
}

// Deepen fetches the history that was left out.
func (m *Module) Deepen(ctx context.Context, r *Repo, in SyncIn, step func(Step)) (News, error) {
	n, at, err := m.where(ctx, r)
	if err != nil {
		return n, err
	}
	if !n.Shallow {
		return n, nil
	}
	door, env, err := m.door(at, in.Access)
	if err != nil {
		return n, err
	}
	a, err := m.run(ctx, call{repo: r, args: []string{"fetch", "--unshallow", "--progress", "--no-recurse-submodules", "--no-auto-maintenance", "--no-write-fetch-head", "--", n.Remote}, env: env, own: door.own(), conf: door.conf, limit: 4 * time.Hour, still: silent, line: follow(step)})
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
	n.Shallow, n.Checked = m.shallow(r), true
	return n, m.compare(ctx, r, &n)
}
