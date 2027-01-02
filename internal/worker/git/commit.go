package git

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Pick is a file, or single lines of it.
type Pick struct {
	Path safefs.Name `json:"path"`
	From safefs.Name `json:"from,omitempty"`
	// Old and New name lines by their numbers in the difference that was
	// shown; Version is the one of that difference.
	Part    bool   `json:"part,omitempty"`
	Old     []int  `json:"old,omitempty"`
	New     []int  `json:"new,omitempty"`
	Version string `json:"version,omitempty"`
}

type Author struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

var emailRule = regexp.MustCompile(`^[^\s<>@\x00-\x1f]+@[^\s<>@\x00-\x1f]+$`)

func (a Author) env() ([]string, error) {
	a.Name = strings.TrimSpace(a.Name)
	if a.Name == "" || len(a.Name) > 200 || strings.ContainsAny(a.Name, "<>\n\r\x00") || !emailRule.MatchString(a.Email) {
		return nil, fault.Spec("GIT-04-E2")
	}
	return []string{"GIT_AUTHOR_NAME=" + a.Name, "GIT_AUTHOR_EMAIL=" + a.Email, "GIT_COMMITTER_NAME=" + a.Name, "GIT_COMMITTER_EMAIL=" + a.Email}, nil
}

// Check says whether git can use the name.
func (a Author) Check() error {
	_, err := a.env()
	return err
}

type RecordIn struct {
	Ref
	All     bool     `json:"all,omitempty"`
	Files   []Pick   `json:"files,omitempty"`
	Message string   `json:"message"`
	Author  Author   `json:"author"`
	Amend   bool     `json:"amend,omitempty"`
	Skip    bool     `json:"skipChecks,omitempty"`
	Large   bool     `json:"large,omitempty"`  // large files are intended
	Marks   []string `json:"marks,omitempty"`  // findings that were marked as harmless
	Strict  string   `json:"strict,omitempty"` // warn, known, all
	// Prints recognise values of the secret store.
	Prints []redact.Prints `json:"prints,omitempty"`
	Path   []string        `json:"path,omitempty"` // of the runtimes, for the project's own checks
}

// Finding is a likely secret. The value itself is never returned.
type Finding struct {
	Path safefs.Name `json:"path"`
	Line int         `json:"line"`
	Kind string      `json:"kind"`
	Mark string      `json:"mark"`
	Sure bool        `json:"sure"` // a known form and not only a suspicious name
	// Where it was found in the history.
	Commit string    `json:"commit,omitempty"`
	At     time.Time `json:"at,omitzero"`
	Sent   bool      `json:"sent,omitempty"`
	Now    bool      `json:"now,omitempty"` // still there in the present state
}

type Recorded struct {
	Commit   string    `json:"commit"`
	Short    string    `json:"short"`
	Subject  string    `json:"subject"`
	Branch   string    `json:"branch"`
	Files    int       `json:"files"`
	Before   string    `json:"before,omitempty"`
	Warnings []Finding `json:"warnings"`
}

const largeFile = 50 << 20

// draft is a second index beside the real one. What is chosen gets in there,
// so a commit never disturbs what somebody has prepared in a terminal.
type draft struct {
	m    *Module
	r    *Repo
	file string
	// prints of stored values, which search looks for as well
	prints []redact.Prints
}

func (m *Module) draft(ctx context.Context, r *Repo) (*draft, error) {
	real := m.line(ctx, r, "rev-parse", "--git-path", "index")
	if real == "" {
		return nil, fault.Spec("GIT-03-E1")
	}
	if !filepath.IsAbs(real) {
		real = filepath.Join(r.Dir, real)
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	d := &draft{m: m, r: r, file: filepath.Join(filepath.Dir(real), "nova-index-"+hex.EncodeToString(b[:]))}
	if f, err := os.Open(real); err == nil {
		w, err := os.OpenFile(d.file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_, err = io.Copy(w, f)
			w.Close()
			// Git trusts the times of files that are older than the index. A copy
			// with a later time would hide a change made in the same moment.
			if st, e := f.Stat(); e == nil && err == nil {
				err = os.Chtimes(d.file, st.ModTime(), st.ModTime())
			}
		}
		f.Close()
		if err != nil {
			d.drop()
			return nil, err
		}
	}
	args := []string{"read-tree", "--reset", "HEAD"}
	if m.line(ctx, r, "rev-parse", "--verify", "--quiet", "HEAD^{commit}") == "" {
		args = []string{"read-tree", "--empty"}
	}
	if _, err := d.git(ctx, nil, args...); err != nil {
		d.drop()
		return nil, err
	}
	return d, nil
}

func (d *draft) drop() {
	_ = os.Remove(d.file)
	_ = os.Remove(d.file + ".lock")
}

func (d *draft) env() []string { return []string{"GIT_INDEX_FILE=" + d.file} }

func (d *draft) git(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	return d.m.must(ctx, call{repo: d.r, args: args, stdin: bytes.NewReader(stdin), env: d.env(), limit: 2 * time.Minute})
}

func list(names []safefs.Name) []byte {
	var b bytes.Buffer
	for _, n := range names {
		b.WriteString(string(n))
		b.WriteByte(0)
	}
	return b.Bytes()
}

// take puts the chosen files and lines into the draft.
func (d *draft) take(ctx context.Context, files []Pick) error {
	whole := []safefs.Name{}
	for _, p := range files {
		if err := checkPath(p.Path); err != nil {
			return err
		}
		if p.Part {
			if err := d.lines(ctx, p, false); err != nil {
				return err
			}
			continue
		}
		whole = append(whole, p.Path)
		if p.From != "" {
			if err := checkPath(p.From); err != nil {
				return err
			}
			whole = append(whole, p.From)
		}
		if _, err := os.Lstat(filepath.Join(d.r.Dir, string(p.Path), ".git")); err == nil && d.m.line(ctx, d.r, "ls-files", "--", string(p.Path)) == "" {
			f := fault.New(409, "GIT-INNER", "“"+p.Path.Display()+"” is a repository of its own.", "Leave it out, or add it to the list of ignored files.")
			return f.With("path", p.Path)
		}
	}
	if len(whole) == 0 {
		return nil
	}
	_, err := d.git(ctx, list(whole), "add", "--all", "--pathspec-from-file=-", "--pathspec-file-nul")
	return err
}

// lines puts the last commit's text with some of the changes into the draft,
// or, with undo, the present text without them.
func (d *draft) lines(ctx context.Context, p Pick, undo bool) error {
	diff, err := d.m.Diff(ctx, d.r, DiffIn{Path: p.Path})
	if err != nil {
		return err
	}
	if diff.Version != p.Version {
		return fault.New(409, "GIT-CHANGED", "“"+p.Path.Display()+"” was changed in the meantime.", "Look at the difference again and choose once more.").With("path", p.Path)
	}
	if diff.Binary || diff.Cut || diff.Odd {
		return fault.New(409, "GIT-NO-LINES", "Single lines cannot be chosen in this file.", "Choose the whole file.")
	}
	base, err := d.m.base(ctx, d.r)
	if err != nil {
		return err
	}
	var old []byte
	mode := "100644"
	if e := d.m.line(ctx, d.r, "ls-tree", base, "--", string(p.Path)); e != "" {
		mode, _, _ = strings.Cut(e, " ")
		if old, err = d.m.git(ctx, d.r, "cat-file", "blob", base+":"+string(p.Path)); err != nil {
			return err
		}
	} else if st, err := os.Lstat(filepath.Join(d.r.Dir, string(p.Path))); err == nil && st.Mode()&0o111 != 0 {
		mode = "100755"
	}
	if mode != "100644" && mode != "100755" {
		return fault.New(409, "GIT-NO-LINES", "Single lines cannot be chosen in this file.", "Choose the whole file.")
	}
	pick := func(l Line) bool {
		in := l.K == "-" && slices.Contains(p.Old, l.O) || l.K == "+" && slices.Contains(p.New, l.N)
		return in != undo
	}
	text := apply(string(old), diff.Hunks, pick)
	id, err := d.git(ctx, []byte(text), "hash-object", "-w", "--stdin")
	if err != nil {
		return err
	}
	_, err = d.git(ctx, []byte(mode+" "+strings.TrimSpace(string(id))+"\t"+string(p.Path)+"\x00"), "update-index", "-z", "--index-info")
	return err
}

// apply makes the old text with those changes that pick accepts.
func apply(old string, hunks []Hunk, pick func(Line) bool) string {
	src := []string{}
	for l := range strings.Lines(old) {
		src = append(src, l)
	}
	var b strings.Builder
	open := false // the last line written has no line break
	write := func(l string) {
		if open {
			b.WriteByte('\n')
		}
		b.WriteString(l)
		open = !strings.HasSuffix(l, "\n")
	}
	at := 0
	for _, h := range hunks {
		start := h.Old
		if slices.ContainsFunc(h.Lines, func(l Line) bool { return l.K != "+" }) {
			start--
		}
		for ; at < start && at < len(src); at++ {
			write(src[at])
		}
		for _, l := range h.Lines {
			switch l.K {
			case "+":
				if pick(l) {
					t := l.T
					if !l.Bare {
						t += "\n"
					}
					write(t)
				}
			case "-":
				if !pick(l) && at < len(src) {
					write(src[at])
				}
				at++
			default:
				if at < len(src) {
					write(src[at])
				}
				at++
			}
		}
	}
	for ; at < len(src); at++ {
		write(src[at])
	}
	return b.String()
}

// loose kinds come from the name of a field and not from the form of a value.
var loose = map[string]bool{"password": true, "secret": true, "key": true, "token": true, "sign-in": true, "sign-in-token": true, "signature": true, "cookie": true, "session": true}

var secretFile = regexp.MustCompile(`^(?:\.env(?:\.(?:local|production|development|staging|test))?|id_(?:rsa|dsa|ecdsa|ed25519)|.*\.(?:pem|p12|pfx|jks|kdbx)|\.netrc|\.npmrc\.local|credentials\.json|service-account.*\.json)$`)

// search looks through everything that would be recorded, not at the files on
// the disk.
func (d *draft) search(ctx context.Context) (found []Finding, files int, err error) {
	found = []Finding{}
	common := []string{"diff-index", "--cached", "--no-ext-diff", "--no-textconv", "--no-renames", "--ignore-submodules=all"}
	base, err := d.m.base(ctx, d.r)
	if err != nil {
		return found, 0, err
	}
	// One file, one name, in the same order as the differences.
	out, err := d.git(ctx, nil, append(slices.Clone(common), "--name-status", "-z", base, "--")...)
	if err != nil {
		return found, 0, err
	}
	names := []safefs.Name{}
	p := strings.Split(string(out), "\x00")
	for i := 0; i+1 < len(p); i += 2 {
		names = append(names, safefs.Name(p[i+1]))
		if p[i] == "A" && secretFile.MatchString(path.Base(p[i+1])) {
			found = append(found, Finding{Path: names[len(names)-1], Kind: "secret-file", Mark: mark(p[i+1], ""), Sure: true})
		}
	}
	a, err := d.m.run(ctx, call{repo: d.r, env: d.env(), limit: time.Minute, max: 128 << 20, args: append(common, "-p", "-U0", "--no-color", "--submodule=short", "--src-prefix=a/", "--dst-prefix=b/", base, "--")})
	if err != nil {
		return found, 0, err
	}
	if a.code != 0 {
		return found, 0, say(a.msg)
	}
	if a.cut {
		return found, 0, fault.New(413, "GIT-MUCH", "This is too much for a single commit to be searched for secrets.", "Record it in several steps.")
	}
	w := &added{red: redact.New(nil, d.prints...), line: func(at, line int, text, kind string) {
		if at >= 0 && at < len(names) && len(found) < 200 {
			found = append(found, Finding{Path: names[at], Line: line, Kind: kind, Mark: mark(string(names[at]), text), Sure: !loose[kind]})
		}
	}}
	for l := range bytes.Lines(a.out) {
		w.next(l)
	}
	return found, len(names), nil
}

// added reads a difference without context and looks at every new line. Lines
// of the content are counted, so that none of them is taken for a heading.
type added struct {
	red              *redact.Redactor
	line             func(file, line int, text, kind string)
	head             func(l []byte) // everything that is no content
	st               *redact.Stream
	at, no           int
	oldLeft, newLeft int
	begun            bool
}

func (w *added) next(l []byte) {
	if !w.begun {
		w.begun, w.at, w.st = true, -1, w.red.Stream()
	}
	if w.oldLeft > 0 || w.newLeft > 0 {
		switch l[0] {
		case '-':
			w.oldLeft--
		case '+':
			w.newLeft--
			text := strings.TrimRight(string(l[1:]), "\r\n")
			if _, kinds := w.st.Line(text); len(kinds) > 0 {
				w.line(w.at, w.no, text, sharpest(w.red, text, kinds))
			}
			w.no++
		}
		return
	}
	if bytes.HasPrefix(l, []byte("diff --git ")) {
		w.at++
		w.st = w.red.Stream()
	} else if m := sizesRule.FindSubmatch(l); m != nil {
		w.oldLeft, w.newLeft = count(m[1]), count(m[3])
		w.no, _ = strconv.Atoi(string(m[2]))
		return
	}
	if w.head != nil {
		w.head(l)
	}
}

// sharpest prefers the known form of a value over the name in front of it: a
// token stays a token when somebody writes "password = " before it.
func sharpest(red *redact.Redactor, text string, kinds []string) string {
	for _, k := range kinds {
		if !loose[k] {
			return k
		}
	}
	for _, w := range strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(" \t\"'`=,;:()[]{}<>", r) }) {
		if _, l := red.Stream().Line(w); len(l) > 0 && !loose[l[0]] {
			return l[0]
		}
	}
	return kinds[0]
}

var sizesRule = regexp.MustCompile(`^@@ -\d+(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

func count(b []byte) int {
	if len(b) == 0 {
		return 1
	}
	n, _ := strconv.Atoi(string(b))
	return n
}

// mark names a finding without its content.
func mark(p, line string) string {
	h := sha256.Sum256([]byte(p + "\x00" + line))
	return hex.EncodeToString(h[:12])
}

func (m *Module) sent(ctx context.Context, r *Repo, commit string) bool {
	return m.line(ctx, r, "for-each-ref", "--count=1", "--contains", commit, "--format=%(refname)", "refs/remotes") != ""
}

func (m *Module) Record(ctx context.Context, r *Repo, in RecordIn) (Recorded, error) {
	out := Recorded{Warnings: []Finding{}}
	who, err := in.Author.env()
	if err != nil {
		return out, err
	}
	in.Message = strings.TrimSpace(strings.ReplaceAll(in.Message, "\r\n", "\n"))
	if in.Message == "" || len(in.Message) > 64<<10 || strings.ContainsRune(in.Message, 0) {
		return out, fault.Invalid("message", "Write a short line that says what was changed.")
	}
	s, err := m.Status(ctx, r)
	if err != nil {
		return out, err
	}
	out.Before = s.Head
	if s.Doing != "" && s.Doing != "merge" {
		return out, fault.New(409, "GIT-UNFINISHED", "Another step was begun in this repository and is not finished.", "Finish or cancel it first.").With("doing", s.Doing)
	}
	if in.Amend {
		if s.Head == "" {
			return out, fault.Invalid("amend", "There is no commit yet.")
		}
		if m.sent(ctx, r, s.Head) {
			return out, fault.New(409, "GIT-SENT", "The last commit was already sent, so it stays as it is.", "Make a new commit.")
		}
	}
	if s.Doing == "merge" {
		in.All = true
	}
	if in.All {
		if s.Total > len(s.Files) {
			return out, fault.New(409, "GIT-MANY", fmt.Sprintf("%d files have changed. That is more than NOVA records at once.", s.Total), "Put generated folders on the list of ignored files, or use a terminal.")
		}
		in.Files = nil
		for _, f := range s.Files {
			if f.Kind != "new" || !f.Module {
				in.Files = append(in.Files, Pick{Path: f.Path, From: f.From})
			}
		}
	}
	for _, f := range s.Files {
		if f.Kind == "conflict" && slices.ContainsFunc(in.Files, func(p Pick) bool { return p.Path == f.Path }) && marked(filepath.Join(r.Dir, string(f.Path))) {
			return out, fault.New(409, "GIT-CONFLICT", "“"+f.Path.Display()+"” still holds both versions of a conflict.", "Decide in the editor which lines stay, and remove the marks.").With("path", f.Path)
		}
	}
	if !in.Large {
		big := []string{}
		for _, p := range in.Files {
			if st, err := os.Lstat(filepath.Join(r.Dir, string(p.Path))); err == nil && st.Mode().IsRegular() && st.Size() > largeFile {
				big = append(big, p.Path.Display())
			}
		}
		if len(big) > 0 {
			return out, fault.New(409, "GIT-LARGE", "“"+big[0]+"” is very large. Most code hosts refuse such files, and it stays in the history for ever.", "Leave it out, or record it on purpose.").With("files", big)
		}
	}
	d, err := m.draft(ctx, r)
	if err != nil {
		return out, err
	}
	defer d.drop()
	d.prints = in.Prints
	if err := d.take(ctx, in.Files); err != nil {
		return out, err
	}
	found, files, err := d.search(ctx)
	if err != nil {
		return out, err
	}
	out.Files = files
	if files == 0 && !in.Amend && s.Doing == "" {
		return out, fault.New(409, "GIT-NOTHING", "Nothing is chosen that has changed.", "Choose at least one file.")
	}
	var stop error
	if out.Warnings, stop = judge(found, in.Strict, in.Marks, "GIT-04-E1"); stop != nil {
		return out, stop
	}
	if in.Amend {
		if _, err := m.point(ctx, r, Point{Why: "amend"}, nil); err != nil {
			return out, err
		}
	}
	env := append(d.env(), who...)
	args := []string{"commit", "--quiet", "--no-gpg-sign", "--no-status", "--cleanup=whitespace", "--file=-"}
	if in.Skip {
		args = append(args, "--no-verify")
	}
	if in.Amend {
		args = append(args, "--amend", "--allow-empty")
	}
	a, err := m.run(ctx, call{repo: r, args: args, env: env, stdin: strings.NewReader(in.Message), hooks: !in.Skip, path: in.Path, limit: 10 * time.Minute, max: 1 << 20})
	if err != nil {
		return out, err
	}
	now := m.line(ctx, r, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if a.code != 0 || now == s.Head {
		if r.Trusted && !in.Skip && len(s.Checks) > 0 {
			return out, fault.Spec("GIT-04-E3").WithDetail(tail(string(a.out)+"\n"+a.msg)).With("checks", s.Checks)
		}
		return out, say(a.msg)
	}
	// The real index follows for exactly these files.
	names := []safefs.Name{}
	for _, p := range in.Files {
		if names = append(names, p.Path); p.From != "" {
			names = append(names, p.From)
		}
	}
	if len(names) > 0 {
		if _, err := m.must(ctx, call{repo: r, args: []string{"reset", "--quiet", "--pathspec-from-file=-", "--pathspec-file-nul", "HEAD"}, stdin: bytes.NewReader(list(names)), limit: time.Minute}); err != nil {
			return out, err
		}
	}
	out.Commit, out.Branch = now, s.Branch
	out.Short, out.Subject = m.line(ctx, r, "rev-parse", "--short", now), clean(m.line(ctx, r, "log", "-1", "--no-show-signature", "--format=%s"))
	return out, nil
}

func marked(file string) bool {
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 16<<20 {
		return false
	}
	b, _ := os.ReadFile(file)
	return markedText(b)
}

func markedText(b []byte) bool {
	return bytes.HasPrefix(b, []byte("<<<<<<< ")) || bytes.Contains(b, []byte("\n<<<<<<< "))
}

type TakeBackIn struct {
	Ref
	Commit string `json:"commit"`
}

// TakeBack removes the last commit and keeps its content as changes.
func (m *Module) TakeBack(ctx context.Context, r *Repo, commit string) (Commit, error) {
	if !commitRule.MatchString(commit) || m.line(ctx, r, "rev-parse", "--verify", "--quiet", "HEAD^{commit}") != commit {
		return Commit{}, fault.New(409, "GIT-NOT-LAST", "This is not the last commit any more.", "Only the last one can be taken back.")
	}
	if m.sent(ctx, r, commit) {
		return Commit{}, fault.New(409, "GIT-SENT", "This commit was already sent, so it stays as it is.", "Make a new commit that corrects it.")
	}
	l, err := m.commits(ctx, r, "-1", commit, "--")
	if err != nil || len(l) != 1 {
		return Commit{}, err
	}
	if _, err := m.point(ctx, r, Point{Why: "take-back"}, nil); err != nil {
		return l[0], err
	}
	if len(l[0].Parents) == 0 {
		_, err = m.git(ctx, r, "update-ref", "-d", "HEAD", commit)
	} else {
		_, err = m.git(ctx, r, "reset", "--quiet", "--mixed", l[0].Parents[0], "--")
	}
	return l[0], err
}

// ---- Safety points ---------------------------------------------------------

// Point is a hidden copy that can be brought back.
type Point struct {
	ID string    `json:"id"`
	At time.Time `json:"at"`
	// Why: discard, receive, amend, take-back, restore, switch, combine, cancel,
	// undo and bring go back to a state or to files; branch and aside bring back
	// something that was removed.
	Why    string        `json:"why"`
	Branch string        `json:"branch"`
	Head   string        `json:"head"`
	Paths  []safefs.Name `json:"paths"` // of discarded files
	// Commit is what a removed branch or entry led to, Name its other name.
	Commit string `json:"commit,omitempty"`
	Name   string `json:"name,omitempty"`
}

const points = "refs/nova/safety/"

var pointRule = regexp.MustCompile(`^[0-9]{10}-[0-9a-f]{8}$`)

// point stores the present state. d holds the files that are about to change;
// without it only the commits are kept.
func (m *Module) point(ctx context.Context, r *Repo, p Point, d *draft) (string, error) {
	var b [4]byte
	_, _ = rand.Read(b[:])
	p.ID, p.At = fmt.Sprintf("%010d-%s", time.Now().Unix(), hex.EncodeToString(b[:])), time.Now().UTC()
	p.Head = m.line(ctx, r, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if p.Why != "branch" {
		p.Branch = m.line(ctx, r, "symbolic-ref", "--quiet", "--short", "HEAD")
	}
	if p.Paths == nil {
		p.Paths = []safefs.Name{}
	}
	var tree string
	if d != nil {
		out, err := d.git(ctx, nil, "write-tree")
		if err != nil {
			return "", err
		}
		tree = strings.TrimSpace(string(out))
	} else if p.Head == "" {
		return "", nil // there is nothing to keep
	} else {
		tree = m.line(ctx, r, "rev-parse", "HEAD^{tree}")
	}
	args := []string{"commit-tree", tree}
	if p.Head != "" {
		args = append(args, "-p", p.Head)
	}
	if p.Commit != "" && p.Commit != p.Head {
		args = append(args, "-p", p.Commit) // nothing it leads to is cleaned away
	}
	text, _ := json.Marshal(p)
	who, _ := Author{"NOVA", "nova@localhost.invalid"}.env()
	out, err := m.must(ctx, call{repo: r, args: args, stdin: bytes.NewReader(text), env: who})
	if err != nil {
		return "", err
	}
	_, err = m.git(ctx, r, "update-ref", points+p.ID, strings.TrimSpace(string(out)))
	return p.ID, err
}

func (m *Module) Points(ctx context.Context, r *Repo) ([]Point, error) {
	out, err := m.git(ctx, r, "for-each-ref", "--count=200", "--sort=-refname", "--format=%(refname)%00%(contents)%00%01", points)
	if err != nil {
		return nil, err
	}
	l := []Point{}
	for e := range strings.SplitSeq(string(out), "\x00\x01") {
		ref, text, ok := strings.Cut(strings.TrimPrefix(e, "\n"), "\x00")
		var p Point
		id := strings.TrimPrefix(ref, points)
		if ok && pointRule.MatchString(id) && json.Unmarshal([]byte(text), &p) == nil {
			p.ID = id
			l = append(l, p)
		}
	}
	return l, nil
}

// sweep removes points that are older than the kept time.
func (m *Module) sweep(ctx context.Context, r *Repo, days int) {
	if days <= 0 {
		return
	}
	before := time.Now().AddDate(0, 0, -days).Unix()
	for ref := range strings.Lines(m.line(ctx, r, "for-each-ref", "--format=%(refname)", points)) {
		ref = strings.TrimSpace(ref)
		id := strings.TrimPrefix(ref, points)
		if !pointRule.MatchString(id) {
			continue
		}
		if at, _ := strconv.ParseInt(id[:10], 10, 64); at < before {
			_, _ = m.git(ctx, r, "update-ref", "-d", ref)
		}
	}
}

type DiscardIn struct {
	Ref
	Files []Pick `json:"files"`
	Days  int    `json:"days,omitempty"`
}

type Discarded struct {
	Point string `json:"point"`
	Files int    `json:"files"`
}

// Discard throws changes away, after a copy of them was made.
func (m *Module) Discard(ctx context.Context, r *Repo, in DiscardIn) (Discarded, error) {
	var out Discarded
	if len(in.Files) == 0 {
		return out, fault.Invalid("files", "Choose at least one file.")
	}
	s, err := m.Status(ctx, r)
	if err != nil {
		return out, err
	}
	now := map[safefs.Name]File{}
	for _, f := range s.Files {
		now[f.Path] = f
	}
	paths, back, gone := []safefs.Name{}, []safefs.Name{}, []safefs.Name{}
	parts := []Pick{}
	for _, p := range in.Files {
		f, ok := now[p.Path]
		if !ok || f.Kind == "new" && f.Module {
			return out, fault.New(409, "GIT-CHANGED", "“"+p.Path.Display()+"” was changed in the meantime.", "Look at the changes again.").With("path", p.Path)
		}
		paths = append(paths, f.Path)
		switch {
		case p.Part:
			parts = append(parts, p)
		case f.Kind == "new":
			gone = append(gone, f.Path)
		default:
			back = append(back, f.Path)
			if f.From != "" {
				paths, back = append(paths, f.From), append(back, f.From)
			}
		}
	}
	copyOf, err := m.draft(ctx, r)
	if err != nil {
		return out, err
	}
	defer copyOf.drop()
	if _, err := copyOf.git(ctx, list(paths), "add", "--all", "--force", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
		return out, err
	}
	if out.Point, err = m.point(ctx, r, Point{Why: "discard", Paths: paths}, copyOf); err != nil {
		return out, err
	}
	for _, p := range parts {
		d, err := m.draft(ctx, r)
		if err != nil {
			return out, err
		}
		err = d.lines(ctx, p, true)
		if err == nil {
			_, err = d.git(ctx, list([]safefs.Name{p.Path}), "checkout-index", "--force", "-z", "--stdin")
		}
		d.drop()
		if err != nil {
			return out, err
		}
	}
	if len(back) > 0 {
		args := []string{"restore", "--quiet", "--source=HEAD", "--staged", "--worktree", "--pathspec-from-file=-", "--pathspec-file-nul"}
		if s.Head == "" {
			args = []string{"rm", "--quiet", "--force", "--pathspec-from-file=-", "--pathspec-file-nul"}
		}
		if _, err := m.must(ctx, call{repo: r, args: args, stdin: bytes.NewReader(list(back)), limit: time.Minute}); err != nil {
			return out, err
		}
	}
	for _, p := range gone {
		if err := unlink(r, p); err != nil && !missing(err) {
			return out, safefs.Fault(err, p)
		}
	}
	out.Files = len(in.Files)
	m.sweep(ctx, r, in.Days)
	return out, nil
}

// unlink removes one file and never goes through a link.
func unlink(r *Repo, p safefs.Name) error {
	d, err := safefs.Open(safefs.Name(r.Dir))
	if err != nil {
		return err
	}
	defer d.Close()
	base := p
	if i := strings.LastIndexByte(string(p), '/'); i > 0 {
		s, err := d.Walk(p[:i], nil)
		if err != nil {
			return err
		}
		defer s.Close()
		d, base = s, p[i+1:]
	}
	return d.Unlink(base)
}

type PointIn struct {
	Ref
	Point string `json:"point"`
}

// Restore brings a safety point back. The present state becomes one first, so
// that this can be undone as well.
func (m *Module) Restore(ctx context.Context, r *Repo, id string) (Discarded, error) {
	out := Discarded{}
	if !pointRule.MatchString(id) {
		return out, fault.NotFound()
	}
	all, err := m.Points(ctx, r)
	if err != nil {
		return out, err
	}
	i := slices.IndexFunc(all, func(p Point) bool { return p.ID == id })
	if i < 0 {
		return out, fault.New(404, "GIT-NO-POINT", "This safety point does not exist any more.", "They are kept for a limited time.")
	}
	p := all[i]
	if p.Commit != "" && !commitRule.MatchString(p.Commit) {
		return out, fault.Spec("GIT-03-E1")
	}
	switch p.Why {
	case "branch":
		return out, m.branchBack(ctx, r, p)
	case "aside":
		return out, m.asideBack(ctx, r, p)
	case "switch": // nothing was lost; only the branch is another one
		if p.Branch == "" || p.Branch == m.current(ctx, r) {
			return out, nil
		}
		x, err := m.Switch(ctx, r, SwitchIn{Branch: p.Branch, Changes: "aside", Author: Author{"NOVA", "nova@localhost.invalid"}})
		out.Point = x.Point
		return out, err
	}
	if s, err := m.Status(ctx, r); err != nil {
		return out, err
	} else if s.Doing != "" {
		return out, unfinished(s.Doing)
	}
	if len(p.Paths) == 0 {
		if p.Head == "" || p.Branch != m.line(ctx, r, "symbolic-ref", "--quiet", "--short", "HEAD") {
			return out, fault.New(409, "GIT-OTHER-BRANCH", "This safety point belongs to the branch “"+p.Branch+"”.", "Change to this branch first.")
		}
		if out.Point, err = m.point(ctx, r, Point{Why: "restore"}, nil); err != nil {
			return out, err
		}
		a, err := m.run(ctx, call{repo: r, args: []string{"reset", "--quiet", "--keep", p.Head, "--"}, limit: time.Minute})
		if err == nil && a.code != 0 {
			err = fault.Spec("GIT-05-E3").WithDetail(tail(a.msg))
		}
		return out, err
	}
	for _, n := range p.Paths {
		if err := checkPath(n); err != nil {
			return out, err
		}
	}
	d, err := m.draft(ctx, r)
	if err != nil {
		return out, err
	}
	defer d.drop()
	there := []safefs.Name{}
	known, err := m.must(ctx, call{repo: r, args: []string{"ls-files", "-z", "--cached", "--others"}, limit: time.Minute})
	if err != nil {
		return out, err
	}
	have := map[string]bool{}
	for n := range strings.SplitSeq(string(known), "\x00") {
		have[n] = true
	}
	for _, n := range p.Paths {
		if have[string(n)] {
			there = append(there, n)
		}
	}
	if len(there) > 0 {
		if _, err := d.git(ctx, list(there), "add", "--all", "--force", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return out, err
		}
	}
	if out.Point, err = m.point(ctx, r, Point{Why: "restore", Paths: p.Paths}, d); err != nil {
		return out, err
	}
	if _, err := d.git(ctx, nil, "read-tree", "--reset", points+id); err != nil {
		return out, err
	}
	in, err := d.git(ctx, nil, "ls-files", "-z")
	if err != nil {
		return out, err
	}
	kept := map[string]bool{}
	for n := range strings.SplitSeq(string(in), "\x00") {
		kept[n] = true
	}
	write := []safefs.Name{}
	for _, n := range p.Paths {
		if kept[string(n)] {
			write = append(write, n)
		} else if err := unlink(r, n); err != nil && !missing(err) {
			return out, safefs.Fault(err, n)
		}
	}
	if len(write) > 0 {
		if _, err := d.git(ctx, list(write), "checkout-index", "--force", "-z", "--stdin"); err != nil {
			return out, err
		}
	}
	out.Files = len(p.Paths)
	return out, nil
}

// ---- Beginning a repository ------------------------------------------------

type InitIn struct {
	Dir    safefs.Name `json:"dir"`
	Author Author      `json:"author"`
	// Message of the first commit; "" makes none.
	Message string `json:"message,omitempty"`
}

func (m *Module) Init(ctx context.Context, in InitIn) (Recorded, error) {
	out := Recorded{Warnings: []Finding{}}
	if err := in.Dir.CheckPath(); err != nil {
		return out, fault.Invalid("dir", "This is not a path.")
	}
	if _, err := os.Lstat(filepath.Join(string(in.Dir), ".git")); err == nil {
		return out, fault.New(409, "GIT-IS-REPOSITORY", "This folder is already under version control.", "Open its changes.")
	}
	if _, err := m.must(ctx, call{dir: string(in.Dir), args: []string{"init", "--quiet", "--template=", "--initial-branch=main"}}); err != nil {
		return out, err
	}
	if in.Message == "" {
		return out, nil
	}
	// Made by NOVA a moment ago, so its settings are known.
	r, err := m.open(ctx, Ref{Dir: in.Dir})
	if err != nil {
		return out, err
	}
	return m.Record(ctx, r, RecordIn{All: true, Message: in.Message, Author: in.Author})
}
