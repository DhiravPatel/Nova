package git

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Repo is an opened repository.
type Repo struct {
	Dir     string
	Trusted bool
	off     [][2]string // settings of the repository that are switched off
	// git holds the state of this working copy, common what all copies of the
	// repository share. They differ only in a second working copy (branch.go).
	git, common string
}

// Ref names a repository; Trusted is decided by Core.
type Ref struct {
	Dir     safefs.Name `json:"dir"`
	Trusted bool        `json:"trusted"`
}

// Settings that change nothing but data. Everything that is not here and not
// in off is refused while the project is not trusted, so that a new setting of
// a later git is never let through by accident.
var harmless = regexp.MustCompile(`^(?:` + strings.Join([]string{
	`core\.(?:repositoryformatversion|filemode|logallrefupdates|ignorecase|precomposeunicode|symlinks|autocrlf|eol|safecrlf|quotepath|abbrev|compression|loosecompression|bigfilethreshold|sharedrepository|untrackedcache|splitindex|preloadindex|checkstat|trustctime|commentchar|whitespace|protecthfs|protectntfs|longpaths|multipackindex|commitgraph)`,
	`remote\.[^\x00]+\.(?:url|pushurl|fetch|push|tagopt|prune|prunetags|skipdefaultupdate|skipfetchall|promisor|partialclonefilter|mirror|gh-resolved)`, `remote\.pushdefault`,
	`branch\.[^\x00]+\.(?:remote|merge|rebase|pushremote|description|vscode-merge-base|gh-merge-base|github-pr-owner-number)`, `branch\.(?:autosetupmerge|autosetuprebase|sort)`,
	`submodule\.[^\x00]+\.(?:url|active|branch|ignore|shallow|fetchrecursesubmodules)`, `submodule\.active`,
	`user\.(?:name|email)`, `author\.(?:name|email)`, `committer\.(?:name|email)`,
	`extensions\.(?:objectformat|compatobjectformat|partialclone|refstorage|noop|preciousobjects)`,
	`push\.(?:default|autosetupremote|followtags)`, `pull\.(?:rebase|ff)`, `fetch\.(?:prune|prunetags|writecommitgraph|parallel)`, `merge\.(?:ff|conflictstyle|renames|renamelimit|log|stat)`,
	`rebase\.(?:autosquash|autostash|updaterefs)`, `diff\.[^\x00]+\.(?:xfuncname|funcname|wordregex|binary|cachetextconv)`, `diff\.(?:algorithm|renames|renamelimit|colormoved|context|mnemonicprefix|noprefix)`,
	`init\.defaultbranch`, `rerere\.(?:enabled|autoupdate)`, `status\.[a-z]+`, `color\.[^\x00]+`, `advice\.[a-z]+`, `index\.[a-z]+`, `pack\.[a-z]+`, `gc\.(?:auto|autodetach|autopacklimit|pruneexpire|reflogexpire|reflogexpireunreachable)`,
	`log\.[a-z]+`, `feature\.[a-z]+`, `lfs\.repositoryformatversion`, `lfs\.[^\x00]+\.(?:access|locksverify)`, `gui\.[a-z]+`, `vscode\.[^\x00]+`, `tag\.sort`,
}, "|") + `)$`)

// Settings that name a program or send access data somewhere, and the value
// that switches them off.
func switchOff(key string) (string, bool) {
	section, rest, _ := strings.Cut(key, ".")
	last := rest[strings.LastIndexByte(rest, '.')+1:]
	switch {
	case slices.Contains([]string{"core.fsmonitor", "core.hookspath", "core.pager", "commit.gpgsign", "tag.gpgsign", "gc.auto", "maintenance.auto"}, key):
		return "", true // set for every call anyway
	case slices.Contains([]string{"core.sshcommand", "core.askpass", "core.editor", "sequence.editor", "core.gitproxy", "core.alternaterefscommand", "diff.external", "core.excludesfile", "core.attributesfile"}, key):
		return "", true
	case section == "pager", section == "alias", section == "difftool", section == "mergetool", section == "gpg", section == "sendemail", section == "trailer", section == "man", section == "browser", section == "instaweb", section == "web", section == "maintenance", section == "guitool":
		return "", true
	case section == "credential":
		return "", true
	case section == "filter" && slices.Contains([]string{"clean", "smudge", "process"}, last):
		return "", true
	case section == "filter" && last == "required":
		return "false", true
	case section == "diff" && slices.Contains([]string{"textconv", "command"}, last) && strings.Contains(rest, "."):
		return "", true
	}
	return "", false
}

// open prepares a repository. For a project that is not trusted it reads the
// settings of the repository first, with a git that follows nothing.
func (m *Module) open(ctx context.Context, in Ref) (*Repo, error) {
	if err := in.Dir.CheckPath(); err != nil {
		return nil, fault.Invalid("dir", "This is not a path.")
	}
	r := &Repo{Dir: string(in.Dir), Trusted: in.Trusted}
	r.git = filepath.Join(r.Dir, ".git")
	r.common = r.git
	st, err := os.Lstat(r.git)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, fault.New(404, "GIT-NO-REPOSITORY", "This folder is not under version control.", "You can start with a first commit.")
	case err != nil:
		return nil, safefs.Fault(err, in.Dir)
	case r.Trusted && st.IsDir():
		return r, nil
	case !st.IsDir():
		// A link or a file sends git to another place. A second working copy is
		// the one case that proves itself: both sides name each other.
		if own, main, ok := copyOf(r.Dir); ok {
			r.git, r.common = own, main
		} else if !r.Trusted {
			return nil, suspicious([]string{".git"})
		} else if g := m.line(ctx, r, "rev-parse", "--absolute-git-dir"); g != "" {
			r.git, r.common = g, g
		}
		if r.Trusted {
			return r, nil
		}
	}
	bad, off, err := m.settings(ctx, r.common, false)
	if err != nil {
		return nil, err
	}
	if len(bad) > 0 {
		return nil, suspicious(bad)
	}
	r.off = off
	return r, nil
}

// copyOf finds the repository of a second working copy. Its .git is a file
// with a path; the folder at that path has to name this copy as well.
func copyOf(dir string) (own, main string, ok bool) {
	small := func(p string) string {
		st, err := os.Lstat(p)
		if err != nil || !st.Mode().IsRegular() || st.Size() > 8192 {
			return ""
		}
		b, _ := os.ReadFile(p)
		return strings.TrimSpace(string(b))
	}
	own, found := strings.CutPrefix(small(filepath.Join(dir, ".git")), "gitdir: ")
	if !found || !filepath.IsAbs(own) || filepath.Clean(own) != own || filepath.Base(filepath.Dir(own)) != "worktrees" {
		return "", "", false
	}
	main = filepath.Dir(filepath.Dir(own))
	if st, err := os.Lstat(main); err != nil || !st.IsDir() || filepath.Base(main) != ".git" {
		return "", "", false
	}
	here, err := os.Lstat(filepath.Join(dir, ".git"))
	there, err2 := os.Lstat(small(filepath.Join(own, "gitdir")))
	return own, main, err == nil && err2 == nil && os.SameFile(here, there)
}

// settings judges the settings in the folder of a repository. inner: it belongs
// to a repository inside of another one, whose settings name its working
// folder; every call has to replace that.
func (m *Module) settings(ctx context.Context, git string, inner bool) (bad []string, off [][2]string, err error) {
	bad = []string{}
	for _, f := range []string{"commondir", "config.worktree"} {
		if _, err := os.Lstat(filepath.Join(git, f)); err == nil {
			bad = append(bad, ".git/"+f)
		}
	}
	cfg := filepath.Join(git, "config")
	if st, err := os.Lstat(cfg); errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fault.Spec("GIT-03-E1")
	} else if err != nil || !st.Mode().IsRegular() || st.Size() > 1<<20 {
		return []string{".git/config"}, nil, nil //nolint:nilerr // told as a setting that is not trusted
	}
	out, err := m.must(ctx, call{dir: "/", args: []string{"config", "--file", cfg, "--no-includes", "--null", "--list"}})
	if err != nil {
		return nil, nil, err
	}
	for kv := range strings.SplitSeq(string(out), "\x00") {
		if kv == "" {
			continue
		}
		k, v, _ := strings.Cut(kv, "\n")
		lower := lowerKey(k)
		if lower == "core.bare" && v == "false" || lower == "core.worktree" && (v == "" || inner) || harmless.MatchString(lower) {
			continue
		}
		if to, ok := switchOff(lower); ok {
			off = append(off, [2]string{k, to})
			continue
		}
		if !slices.Contains(bad, k) {
			bad = append(bad, k)
		}
	}
	return bad, off, nil
}

// lowerKey: section and name are the same in any case, the middle is not.
func lowerKey(k string) string {
	a, b := strings.IndexByte(k, '.'), strings.LastIndexByte(k, '.')
	if a < 0 {
		return strings.ToLower(k)
	}
	return strings.ToLower(k[:a]) + k[a:b] + strings.ToLower(k[b:])
}

func suspicious(keys []string) error {
	show := []string{}
	for _, k := range keys[:min(len(keys), 20)] {
		show = append(show, safefs.Name(k).Display())
	}
	return fault.New(409, "GIT-NOT-TRUSTED", "This repository brings its own settings that could run programs or lead elsewhere: "+strings.Join(show[:min(3, len(show))], ", ")+".",
		"Look at .git/config. Trust the project if you know where it comes from.").With("settings", show)
}
