package git

import (
	"bytes"
	"context"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// The list of files that version control leaves out (GIT-16).

// template is what a stack leaves behind. There names files in the project
// that show that the stack is used.
type template struct {
	id      string
	there   []string
	entries []string
}

var templates = []template{
	{"node", []string{"package.json"}, []string{"node_modules/", "dist/", ".next/", ".nuxt/", ".output/", ".svelte-kit/", ".astro/", ".vite/", ".turbo/", ".parcel-cache/", "coverage/", "npm-debug.log*", "yarn-debug.log*", "yarn-error.log*", "*.tsbuildinfo"}},
	{"python", []string{"requirements.txt", "pyproject.toml", "setup.py", "Pipfile", "manage.py"}, []string{"__pycache__/", "*.py[cod]", ".venv/", "venv/", ".pytest_cache/", ".mypy_cache/", ".ruff_cache/", ".coverage", "htmlcov/", "*.egg-info/"}},
	{"php", []string{"composer.json"}, []string{"vendor/", ".phpunit.result.cache", ".phpunit.cache/"}},
	{"ruby", []string{"Gemfile"}, []string{".bundle/", "vendor/bundle/", "log/*.log", "tmp/"}},
	{"go", []string{"go.mod"}, []string{"*.test", "*.out"}},
	{"rust", []string{"Cargo.toml"}, []string{"target/"}},
	{"java", []string{"pom.xml", "build.gradle", "build.gradle.kts"}, []string{"target/", "build/", ".gradle/", "*.class"}},
	{"settings", nil, []string{".env", ".env.local", ".env.*.local"}},
	{"system", nil, []string{".DS_Store", "Thumbs.db", "*.log", "*.swp", "*~"}},
}

const personal = "exclude" // below info in the folder of git, never sent to anybody

type IgnoreEntry struct {
	Entry string `json:"entry"`
	Stack string `json:"stack,omitempty"`
	// Has: the list contains it already.
	Has     bool          `json:"has,omitempty"`
	Matches int           `json:"matches"` // files there that it would hide
	Some    []safefs.Name `json:"some"`
	// Recorded are files that are in version control in spite of it.
	Recorded int           `json:"recorded"`
	In       []safefs.Name `json:"in"`
	// Important are files that are probably meant to stay.
	Important []safefs.Name `json:"important"`
}

type IgnoreLookIn struct {
	Ref
	// Entries to judge; empty asks for suggestions.
	Entries []string `json:"entries,omitempty"`
}

type IgnoreLook struct {
	Stacks   []string      `json:"stacks"`
	Entries  []IgnoreEntry `json:"entries"`
	List     string        `json:"list"`
	Personal string        `json:"personal"`
	Lists    []safefs.Name `json:"lists"` // further lists in subfolders
}

// entryRule: one pattern on one line that hides something.
func checkEntry(s string) error {
	if s == "" || len(s) > 500 || s != strings.TrimSpace(s) || strings.ContainsAny(s, "\n\r\x00") || strings.HasPrefix(s, "#") || strings.Trim(s, "*/!") == "" {
		return fault.Invalid("entries", "An entry is one name or pattern, for example “*.log” or “build/”.")
	}
	return nil
}

func (m *Module) readList(r *Repo, mine bool) string {
	at, name := r.Dir, safefs.Name(".gitignore")
	if mine {
		at, name = filepath.Join(r.common, "info"), personal
	}
	d, err := safefs.Open(safefs.Name(at))
	if err != nil {
		return ""
	}
	defer d.Close()
	b, err := readSmall(d, name, 1<<20)
	if err != nil {
		return ""
	}
	return strings.ToValidUTF8(string(b), "\uFFFD")
}

func holds(list, entry string) bool {
	for l := range strings.Lines(list) {
		if t := strings.TrimSpace(l); t == entry || strings.TrimSuffix(strings.TrimPrefix(t, "/"), "/") == strings.TrimSuffix(strings.TrimPrefix(entry, "/"), "/") {
			return true
		}
	}
	return false
}

func (m *Module) LookIgnore(ctx context.Context, r *Repo, in IgnoreLookIn) (IgnoreLook, error) {
	out := IgnoreLook{Stacks: []string{}, Entries: []IgnoreEntry{}, Lists: []safefs.Name{}}
	out.List, out.Personal = m.readList(r, false), m.readList(r, true)
	if len(in.Entries) > 100 {
		return out, fault.Invalid("entries", "These are too many at once.")
	}
	tracked, err := m.names(ctx, r, "--cached")
	if err != nil {
		return out, err
	}
	for _, n := range tracked {
		if strings.HasSuffix(n, "/.gitignore") && len(out.Lists) < 50 {
			out.Lists = append(out.Lists, safefs.Name(n))
		}
	}
	for _, t := range templates {
		if t.there == nil || slices.ContainsFunc(t.there, func(f string) bool { return exists(filepath.Join(r.Dir, f)) }) {
			out.Stacks = append(out.Stacks, t.id)
		}
	}
	asked := len(in.Entries) > 0
	list := []IgnoreEntry{}
	if asked {
		for _, e := range in.Entries {
			if err := checkEntry(e); err != nil {
				return out, err
			}
			list = append(list, IgnoreEntry{Entry: e})
		}
	} else {
		for _, t := range templates {
			if slices.Contains(out.Stacks, t.id) {
				for _, e := range t.entries {
					list = append(list, IgnoreEntry{Entry: e, Stack: t.id})
				}
			}
		}
	}
	entries := []string{}
	for _, e := range list {
		entries = append(entries, e.Entry)
	}
	fresh, err := m.names(ctx, r, "--others", "--exclude-standard")
	if err != nil {
		return out, err
	}
	hitNew, err := m.matching(ctx, r, entries, fresh, !asked)
	if err != nil {
		return out, err
	}
	hitOld, err := m.matching(ctx, r, entries, tracked, !asked)
	if err != nil {
		return out, err
	}
	for i := range list {
		e := &list[i]
		e.Has = holds(out.List, e.Entry) || holds(out.Personal, e.Entry)
		e.Some, e.In, e.Important = []safefs.Name{}, []safefs.Name{}, []safefs.Name{}
		for _, n := range hitNew[i] {
			if e.Matches++; len(e.Some) < 20 {
				e.Some = append(e.Some, safefs.Name(n))
			}
		}
		for _, n := range hitOld[i] {
			if e.Recorded++; len(e.In) < 20 {
				e.In = append(e.In, safefs.Name(n))
			}
		}
		for _, l := range [][]string{hitOld[i], hitNew[i]} {
			for _, n := range l {
				if important(n) && len(e.Important) < 20 {
					e.Important = append(e.Important, safefs.Name(n))
				}
			}
		}
		// A suggestion is only useful for something that is there, except the
		// settings, which come later and then must not be recorded.
		if asked || !e.Has && (e.Matches > 0 || e.Recorded > 0 || e.Stack == "settings" && e.Entry == ".env" || e.Entry == "node_modules/") {
			out.Entries = append(out.Entries, *e)
		}
	}
	return out, nil
}

func (m *Module) names(ctx context.Context, r *Repo, args ...string) ([]string, error) {
	a, err := m.run(ctx, call{repo: r, args: append([]string{"--no-optional-locks", "ls-files", "-z"}, args...), limit: time.Minute, max: 64 << 20})
	if err != nil {
		return nil, err
	}
	if a.code != 0 {
		return nil, say(a.msg)
	}
	l := strings.Split(string(a.out), "\x00")
	return l[:len(l)-1], nil
}

// matching lets git itself decide which files an entry means, because its
// rules have corners that nobody should rebuild. Each entry is asked alone;
// joint asks once for all of them, and a file counts for the last that fits.
func (m *Module) matching(ctx context.Context, r *Repo, entries, files []string, joint bool) ([][]string, error) {
	out := make([][]string, len(entries))
	if len(files) == 0 || len(entries) == 0 {
		return out, nil
	}
	// A folder without a repository's own lists: a second index would still read
	// them, so an empty place stands for the repository.
	dir, err := os.MkdirTemp(m.scratch(), "ignore-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	if _, err := m.must(ctx, call{dir: dir, args: []string{"init", "--quiet", "--template="}}); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(dir, ".git", "info"), 0o700); err != nil {
		return nil, err
	}
	ask := func(list string) ([]string, error) {
		if err := os.WriteFile(filepath.Join(dir, ".git", "info", personal), []byte(list+"\n"), 0o600); err != nil {
			return nil, err
		}
		a, err := m.run(ctx, call{dir: dir, args: []string{"check-ignore", "--verbose", "-z", "--no-index", "--stdin"}, stdin: strings.NewReader("./" + strings.Join(files, "\x00./") + "\x00"), env: []string{patterns}, max: 64 << 20})
		if err != nil {
			return nil, err
		}
		if a.code > 1 {
			return nil, fault.Invalid("entries", "Git does not understand “"+clean(list)+"”.").WithDetail(tail(a.msg))
		}
		return strings.Split(string(a.out), "\x00"), nil // list, line, entry, file
	}
	if joint {
		f, err := ask(strings.Join(entries, "\n"))
		if err != nil {
			return nil, err
		}
		for ; len(f) >= 4; f = f[4:] {
			if n, _ := strconv.Atoi(f[1]); n >= 1 && n <= len(entries) {
				out[n-1] = append(out[n-1], strings.TrimPrefix(f[3], "./"))
			}
		}
		return out, nil
	}
	for i, e := range entries {
		if strings.HasPrefix(e, "!") {
			continue
		}
		f, err := ask(e)
		if err != nil {
			return nil, err
		}
		for ; len(f) >= 4; f = f[4:] {
			out[i] = append(out[i], strings.TrimPrefix(f[3], "./"))
		}
	}
	return out, nil
}

// Folders and endings whose content is made again at any time.
var made = []string{"node_modules", "dist", "build", "out", "target", "vendor", "coverage", "__pycache__", ".venv", "venv", ".next", ".nuxt", ".output", ".svelte-kit", ".astro", ".vite", ".turbo", ".parcel-cache", ".gradle", ".cache", "tmp", "temp", "logs", ".bundle", "htmlcov", ".pytest_cache", ".mypy_cache", ".ruff_cache"}

var sources = []string{".go", ".js", ".mjs", ".cjs", ".ts", ".tsx", ".jsx", ".vue", ".svelte", ".astro", ".py", ".rb", ".php", ".java", ".kt", ".rs", ".c", ".h", ".cc", ".cpp", ".cs", ".sh", ".sql", ".html", ".css", ".scss", ".md", ".yml", ".yaml", ".toml", ".json", ".xml", ".tf", ".proto", ".graphql"}

// important: most likely written by a person.
func important(n string) bool {
	parts := strings.Split(n, "/")
	for _, p := range parts[:len(parts)-1] {
		if slices.Contains(made, p) || strings.HasSuffix(p, ".egg-info") {
			return false
		}
	}
	base := parts[len(parts)-1]
	if secretFile.MatchString(base) {
		return false
	}
	return slices.Contains(sources, strings.ToLower(path.Ext(base))) || path.Ext(base) == "" && slices.Contains(parts[:len(parts)-1], "config") ||
		slices.Contains([]string{"Dockerfile", "Makefile", "Procfile", "Gemfile", "Rakefile", ".gitignore", ".editorconfig"}, base)
}

type IgnoreSetIn struct {
	Ref
	Add    []string `json:"add,omitempty"`
	Remove []string `json:"remove,omitempty"`
	// Mine writes the personal list, which stays on this server.
	Mine bool `json:"mine,omitempty"`
	// Recorded: what happens with files that are in version control already:
	// "" asks, leave, or remove (they stay on the disk).
	Recorded string `json:"recorded,omitempty"`
	Anyway   bool   `json:"anyway,omitempty"` // also if it hides important files
}

type IgnoreSet struct {
	Added   []string `json:"added"`
	Removed []string `json:"removed"`
	Dropped int      `json:"dropped"` // files taken out of version control
}

// SetIgnore changes the list and, if wanted, takes files out of version
// control. They stay on the disk; the next commit records the change.
func (m *Module) SetIgnore(ctx context.Context, r *Repo, in IgnoreSetIn) (IgnoreSet, error) {
	out := IgnoreSet{Added: []string{}, Removed: []string{}}
	if !slices.Contains([]string{"", "leave", "remove"}, in.Recorded) {
		return out, fault.Invalid("recorded", "Choose: leave them, or remove them from version control.")
	}
	if len(in.Add)+len(in.Remove) == 0 || len(in.Remove) > 100 {
		return out, fault.Invalid("entries", "Choose at least one entry.")
	}
	gone := []string{}
	if len(in.Add) > 0 {
		look, err := m.LookIgnore(ctx, r, IgnoreLookIn{Entries: in.Add})
		if err != nil {
			return out, err
		}
		for _, e := range look.Entries {
			if len(e.Important) > 0 && !in.Anyway && in.Recorded != "remove" {
				f := fault.Spec("GIT-16-E1").With("entry", e.Entry).With("files", display(e.Important))
				f.Message = "“" + clean(e.Entry) + "” would also hide “" + e.Important[0].Display() + "”."
				return out, f
			}
		}
		for _, e := range look.Entries {
			if e.Recorded > 0 && in.Recorded == "" {
				return out, fault.New(409, "GIT-RECORDED", strconv.Itoa(e.Recorded)+" files that “"+clean(e.Entry)+"” means are in version control already. The list alone does not change that.",
					"Take them out of version control, or leave them in. They stay on the disk either way.").With("entry", e.Entry).With("files", display(e.In)).With("count", e.Recorded)
			}
		}
		if in.Recorded == "remove" {
			tracked, err := m.names(ctx, r, "--cached")
			if err != nil {
				return out, err
			}
			hits, err := m.matching(ctx, r, in.Add, tracked, false)
			if err != nil {
				return out, err
			}
			for _, l := range hits {
				for _, n := range l {
					if !slices.Contains(gone, n) {
						gone = append(gone, n)
					}
				}
			}
		}
	}
	sub, name := "", safefs.Name(".gitignore")
	if in.Mine {
		sub, name = "info", personal
		_ = os.Mkdir(filepath.Join(r.common, "info"), 0o755) // usually there
	}
	err := editList(r, sub, name, func(old string) string {
		var b strings.Builder
		for l := range strings.Lines(old) {
			if t := strings.TrimSpace(l); slices.Contains(in.Remove, t) {
				out.Removed = append(out.Removed, t)
				continue
			}
			b.WriteString(l)
		}
		for _, e := range in.Add {
			s := b.String()
			if slices.ContainsFunc(strings.Split(s, "\n"), func(l string) bool { return strings.TrimSpace(l) == e }) {
				continue
			}
			if s != "" && !strings.HasSuffix(s, "\n") {
				b.WriteByte('\n')
			}
			b.WriteString(e + "\n")
			out.Added = append(out.Added, e)
		}
		return b.String()
	})
	if err != nil {
		return out, err
	}
	if len(gone) > 0 {
		l := []safefs.Name{}
		for _, n := range gone {
			l = append(l, safefs.Name(n))
		}
		if _, err := m.must(ctx, call{repo: r, args: []string{"rm", "--quiet", "--cached", "--force", "--pathspec-from-file=-", "--pathspec-file-nul"}, stdin: bytes.NewReader(list(l)), limit: time.Minute}); err != nil {
			return out, err
		}
		out.Dropped = len(gone)
	}
	return out, nil
}

// Why names the entry that decides about a file.
type Why struct {
	Ignored bool        `json:"ignored"`
	List    safefs.Name `json:"list,omitempty"`
	Line    int         `json:"line,omitempty"`
	Entry   string      `json:"entry,omitempty"`
	Mine    bool        `json:"mine,omitempty"` // a list of this person, not of the project
	// Recorded: git knows the file, so the list has no effect on it.
	Recorded bool `json:"recorded"`
}

func (m *Module) WhyIgnored(ctx context.Context, r *Repo, p safefs.Name) (Why, error) {
	out := Why{}
	if err := checkPath(p); err != nil {
		return out, err
	}
	b, err := m.git(ctx, r, "--no-optional-locks", "ls-files", "-z", "--cached", "--", string(p))
	if err != nil {
		return out, err
	}
	out.Recorded = len(b) > 0
	a, err := m.run(ctx, call{repo: r, args: []string{"check-ignore", "--verbose", "--no-index", "-z", "--stdin"}, stdin: strings.NewReader("./" + string(p) + "\x00"), env: []string{patterns}})
	if err != nil {
		return out, err
	}
	if a.code > 1 {
		return out, say(a.msg)
	}
	f := strings.Split(string(a.out), "\x00")
	if len(f) < 4 || f[0] == "" {
		return out, nil
	}
	out.List, out.Entry = safefs.Name(f[0]), clean(f[2])
	out.Line, _ = strconv.Atoi(f[1])
	out.Ignored = !strings.HasPrefix(f[2], "!")
	out.Mine = filepath.IsAbs(f[0]) || strings.HasPrefix(f[0], ".git/")
	return out, nil
}
