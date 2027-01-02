package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Secrets in commits (GIT-12). A finding holds the place and the kind. The
// value itself leaves this process only once: when it moves to the secret
// store, and then only to Core.

const findsMost = 500

// kindText says what a finding is, for the sentence that stops a commit.
var kindText = map[string]string{ //nolint:gosec // words for people, no secret
	"stripe-key": "a payment provider's key", "aws-key": "a cloud access key", "github-token": "a GitHub token", "gitlab-token": "a GitLab token",
	"google-key": "a Google key", "google-token": "a Google token", "slack-token": "a Slack token", "private-key": "a private key", "npm-token": "an npm token",
	"model-service-key": "the key of a language model service", "docker-token": "a Docker token", "nova-token": "a token of NOVA", "stored-secret": "a value from your secret store",
	"sign-in-token": "a sign-in token", "sign-in": "sign-in data", "password": "a password", "secret": "a secret", "key": "a key", "token": "a token",
}

func (f Finding) text() string {
	if f.Kind == "secret-file" {
		return "“" + f.Path.Display() + "” usually holds secrets."
	}
	k := kindText[f.Kind]
	if k == "" {
		k = "a secret (" + strings.ReplaceAll(f.Kind, "-", " ") + ")"
	}
	if f.Kind == "stripe-key" && f.Sure {
		return fmt.Sprintf("This is a payment provider's live key: line %d of “%s”.", f.Line, f.Path.Display())
	}
	return fmt.Sprintf("Line %d of “%s” looks like %s.", f.Line, f.Path.Display(), k)
}

// judge splits findings into those that only warn and those that stop, as an
// error.
func judge(found []Finding, strict string, marks []string, code string) ([]Finding, error) {
	stop, warn := []Finding{}, []Finding{}
	for _, f := range found {
		switch {
		case slices.Contains(marks, f.Mark):
		case strict == "all", strict != "warn" && f.Sure:
			stop = append(stop, f)
		default:
			warn = append(warn, f)
		}
	}
	if len(stop) == 0 {
		return warn, nil
	}
	f := fault.Spec(code).With("findings", stop)
	f.Message = stop[0].text()
	return warn, f
}

// scanPast looks at every line that commits have added. revs name the commits.
func (m *Module) scanPast(ctx context.Context, r *Repo, prints []redact.Prints, step func(done int), revs ...string) (found []Finding, commits int, err error) {
	found = []Finding{}
	if m.head(ctx, r) == "" {
		return found, 0, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var now Finding // commit and day
	var file string
	seen := map[string]bool{}
	w := &added{red: redact.New(nil, prints...)}
	add := func(f Finding) {
		f.Commit, f.At = now.Commit, now.At
		if !seen[f.Mark] && len(found) < findsMost { // the youngest commit with this line counts
			seen[f.Mark] = true
			found = append(found, f)
		}
	}
	w.line = func(_, line int, text, kind string) {
		add(Finding{Path: safefs.Name(file), Line: line, Kind: kind, Mark: mark(file, text), Sure: !loose[kind]})
	}
	fresh := false
	w.head = func(l []byte) {
		s := strings.TrimSuffix(string(l), "\n")
		switch {
		case strings.HasPrefix(s, "\x01"):
			if f := strings.SplitN(s[1:], " ", 2); len(f) == 2 && commitRule.MatchString(f[0]) {
				now.Commit = f[0]
				now.At, _ = time.Parse(time.RFC3339, f[1])
				if commits++; step != nil && commits%50 == 0 {
					step(commits)
				}
			}
		case strings.HasPrefix(s, "diff --git "):
			file, fresh = "", false
		case strings.HasPrefix(s, "new file mode "):
			fresh = true
		case strings.HasPrefix(s, "+++ "):
			// Git ends names with a space in them by a tab.
			file = strings.TrimPrefix(string(unquote(strings.TrimSuffix(s[4:], "\t"))), "b/")
			if fresh && secretFile.MatchString(path.Base(file)) {
				add(Finding{Path: safefs.Name(file), Kind: "secret-file", Mark: mark(file, ""), Sure: true})
			}
		}
	}
	pr, pw := io.Pipe()
	type ended struct {
		a   answer
		err error
	}
	done := make(chan ended, 1)
	go func() {
		a, err := m.run(ctx, call{repo: r, to: pw, limit: 30 * time.Minute, args: append([]string{"--no-optional-locks", "log", "--no-show-signature", "--no-color", "--no-ext-diff", "--no-textconv", "--no-renames", "--first-parent", "-m", "-p", "-U0", "--ignore-submodules=all", "--submodule=short", "--src-prefix=a/", "--dst-prefix=b/", "--format=%x01%H %cI"}, append(revs, "--")...)})
		pw.CloseWithError(errors.Join(err, io.EOF))
		done <- ended{a, err}
	}()
	err = eachLine(pr, w.next)
	pr.CloseWithError(io.ErrClosedPipe)
	e := <-done
	if e.err != nil {
		return found, commits, e.err
	}
	if e.a.code != 0 {
		return found, commits, say(e.a.msg)
	}
	return found, commits, err
}

// eachLine gives every line to fn. The rest of a line beyond 1 MiB is a line
// of its own without a sign in front, so it is only looked at in part.
func eachLine(r io.Reader, fn func([]byte)) error {
	const most = 1 << 20
	buf, keep := make([]byte, 64<<10), []byte{}
	long := false
	for {
		n, err := r.Read(buf)
		b := buf[:n]
		for len(b) > 0 {
			i := bytes.IndexByte(b, '\n')
			part, rest := b, []byte(nil)
			if i >= 0 {
				part, rest = b[:i+1], b[i+1:]
			}
			if b = rest; !long {
				keep = append(keep, part...)
			}
			if i >= 0 {
				if !long {
					fn(keep)
				}
				keep, long = keep[:0], false
			} else if !long && len(keep) > most {
				keep = append(keep[:most], '\n')
				fn(keep)
				keep, long = keep[:0], true
			}
		}
		if errors.Is(err, io.EOF) {
			if len(keep) > 0 && !long {
				fn(append(keep, '\n'))
			}
			return nil
		}
		if err != nil {
			return err
		}
	}
}

type ScanIn struct {
	Ref
	Prints []redact.Prints `json:"prints,omitempty"`
}

type Scanned struct {
	Findings []Finding `json:"findings"`
	Commits  int       `json:"commits"`
	Full     bool      `json:"full"`  // the whole history is on this server
	Whole    bool      `json:"whole"` // and nothing was left out because there is too much
}

// Scan looks through the whole history of all branches.
func (m *Module) Scan(ctx context.Context, r *Repo, in ScanIn, step func(Step)) (Scanned, error) {
	out := Scanned{Findings: []Finding{}, Full: !m.shallow(r)}
	total, _ := strconv.Atoi(m.line(ctx, r, "rev-list", "--count", "--branches", "--remotes", "--tags", "HEAD", "--"))
	var err error
	out.Findings, out.Commits, err = m.scanPast(ctx, r, in.Prints, func(n int) {
		step(Step{Step: "counting", Percent: min(99, 100*n/max(total, 1)), Text: strconv.Itoa(n)})
	}, "--branches", "--remotes", "--tags", "HEAD")
	if err != nil {
		return out, err
	}
	out.Whole = len(out.Findings) < findsMost
	sent := map[string]bool{}
	for i := range out.Findings {
		f := &out.Findings[i]
		known, ok := sent[f.Commit]
		if !ok {
			known = m.sent(ctx, r, f.Commit)
			sent[f.Commit] = known
		}
		f.Sent = known
		f.Now = m.stillThere(ctx, r, *f)
	}
	return out, nil
}

func (m *Module) stillThere(ctx context.Context, r *Repo, f Finding) bool {
	if checkPath(f.Path) != nil {
		return false
	}
	a, err := m.run(ctx, call{repo: r, args: []string{"cat-file", "blob", "HEAD:" + string(f.Path)}, max: 16 << 20})
	if err != nil || a.code != 0 {
		return false
	}
	if f.Kind == "secret-file" {
		return true
	}
	for l := range strings.Lines(string(a.out)) {
		if mark(string(f.Path), strings.TrimRight(l, "\r\n")) == f.Mark {
			return true
		}
	}
	return false
}

// ---- To the secret store ------------------------------------------------------

type MoveIn struct {
	Ref
	Path safefs.Name `json:"path"`
	Mark string      `json:"mark"` // of the finding
	Name string      `json:"name"` // under which programs receive it
	// Write replaces the value by a reference; without it only the value is read.
	Write  bool            `json:"write,omitempty"`
	Prints []redact.Prints `json:"prints,omitempty"`
}

// MoveOut goes to Core and never further.
type MoveOut struct {
	Value     string `json:"value,omitempty"`
	Reference string `json:"reference"`
	Line      int    `json:"line"`
	// Needs is a line that the program has to have for the reference.
	Needs string `json:"needs,omitempty"`
}

var (
	variable = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,99}$`)
	inQuotes = regexp.MustCompile("\"[^\"\\\\]{4,}\"|'[^'\\\\]{4,}'|`[^`$\\\\]{4,}`")
)

// reference is how a program of this kind reads a variable. quoted tells that
// the value with its quotes is replaced.
func reference(file, name string) (text string, quoted bool, needs string) {
	switch strings.ToLower(path.Ext(file)) {
	case ".js", ".mjs", ".cjs", ".ts", ".mts", ".cts", ".jsx", ".tsx", ".vue", ".svelte", ".astro":
		return "process.env." + name, true, ""
	case ".py":
		return `os.environ["` + name + `"]`, true, "import os"
	case ".php":
		return "getenv('" + name + "')", true, ""
	case ".rb":
		return `ENV["` + name + `"]`, true, ""
	case ".go":
		return `os.Getenv("` + name + `")`, true, `import "os"`
	case ".java", ".kt":
		return `System.getenv("` + name + `")`, true, ""
	case ".cs":
		return `Environment.GetEnvironmentVariable("` + name + `")`, true, ""
	}
	return "${" + name + "}", false, ""
}

// Move takes one value out of a file. The place is found by its mark, so a
// file that has changed in the meantime is not touched.
func (m *Module) Move(r *Repo, in MoveIn) (MoveOut, error) {
	out := MoveOut{}
	if err := checkPath(in.Path); err != nil {
		return out, err
	}
	if !variable.MatchString(in.Name) {
		return out, fault.Invalid("name", "Use letters, digits and underscores, and begin with a letter.")
	}
	d, base, err := safefs.Locate(safefs.Name(r.Dir).Join(in.Path))
	if err != nil {
		return out, safefs.Fault(err, in.Path)
	}
	defer d.Close()
	b, err := readSmall(d, base, 4<<20)
	if err != nil {
		return out, safefs.Fault(err, in.Path)
	}
	i, err := d.Lstat(base)
	if err != nil {
		return out, safefs.Fault(err, in.Path)
	}
	red := redact.New(nil, in.Prints...)
	lines := slices.Collect(strings.Lines(string(b)))
	at := slices.IndexFunc(lines, func(l string) bool { return mark(string(in.Path), strings.TrimRight(l, "\r\n")) == in.Mark })
	if at < 0 {
		return out, fault.New(409, "GIT-CHANGED", "“"+in.Path.Display()+"” was changed in the meantime.", "Try the commit again.").With("path", in.Path)
	}
	line := strings.TrimRight(lines[at], "\r\n")
	end := lines[at][len(line):]
	from, to := valueIn(red, line)
	if from < 0 {
		return out, fault.New(409, "GIT-NO-VALUE", "NOVA cannot tell where the value begins and ends in this line.", "Store it in Secrets by hand, and write the reference into the file.")
	}
	out.Value, out.Line = line[from:to], at+1
	ref, quoted, needs := reference(string(in.Path), in.Name)
	out.Reference = ref
	if needs != "" && !regexp.MustCompile(`(?m)^\s*(?:import\s+.*\bos\b|"os"$|from os\b)`).Match(b) {
		out.Needs = needs
	}
	if quoted {
		if from > 0 && to < len(line) && strings.ContainsRune("\"'`", rune(line[from-1])) && line[to] == line[from-1] {
			from, to = from-1, to+1
		} else {
			return out, fault.New(409, "GIT-NO-VALUE", "The value is a part of a longer text.", "Store it in Secrets by hand, and write the reference into the file.")
		}
	}
	if !in.Write {
		return out, nil
	}
	out.Value = ""
	lines[at] = line[:from] + ref + line[to:] + end
	if _, err := d.WriteFile(base, strings.NewReader(strings.Join(lines, "")), safefs.WriteOptions{IfVersion: i.Version()}); err != nil {
		return out, safefs.Fault(err, in.Path)
	}
	return out, nil
}

// valueIn finds the ends of the value: the part that would be hidden if the
// line were shown.
func valueIn(red *redact.Redactor, line string) (from, to int) {
	hidden := red.Text(line)
	if hidden == line {
		return -1, -1
	}
	const open = "[hidden: "
	i := strings.Index(hidden, open)
	if i < 0 || strings.Count(hidden, open) != 1 {
		return -1, -1 // more than one place
	}
	j := strings.IndexByte(hidden[i:], ']')
	if j < 0 || !strings.HasPrefix(line, hidden[:i]) || !strings.HasSuffix(line, hidden[i+j+1:]) {
		return -1, -1
	}
	from, to = i, len(line)-len(hidden[i+j+1:])
	// A whole text in quotes is the value, also if only its end was recognised.
	for _, q := range inQuotes.FindAllStringIndex(line, -1) {
		if q[0] < from && to < q[1] || q[0]+1 == from && q[1]-1 == to {
			return q[0] + 1, q[1] - 1
		}
	}
	if to-from < 6 || strings.ContainsAny(line[from:to], " \t") {
		return -1, -1
	}
	return from, to
}
