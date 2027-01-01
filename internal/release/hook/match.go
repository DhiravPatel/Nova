package hook

import (
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
)

// What starts a release.
const (
	OnPush   = "push"
	OnTag    = "tag"
	OnChecks = "checks" // a push, after the checks of the host have passed
)

// Trigger is the part of an environment's trigger that decides about a push.
type Trigger struct {
	When   string   `json:"when"`
	Branch string   `json:"branch,omitempty"`
	Tags   string   `json:"tags,omitempty"` // pattern such as v*, "" for all
	Paths  []string `json:"paths"`          // folders or files, empty for all
	How    string   `json:"how"`            // message, ask
}

// Check refuses what could never match, and brings the folders into one form.
func (t *Trigger) Check() error {
	switch t.When {
	case OnPush, OnChecks:
		if !refName(t.Branch) {
			return fault.Invalid("branch", "Enter the name of a branch.")
		}
	case OnTag:
		if _, err := path.Match(t.Tags, ""); err != nil || len(t.Tags) > 100 || strings.ContainsAny(t.Tags, "\x00\r\n\t ") {
			return fault.Invalid("tags", "Write a pattern such as v*.")
		}
	default:
		return fault.Invalid("when", "Choose a push, a new tag, or a push after the checks of the host.")
	}
	if t.How != "message" && t.How != "ask" {
		return fault.Invalid("how", "Choose messages of the host or regular asking.")
	}
	if len(t.Paths) > 50 {
		return fault.Invalid("paths", "These are too many folders.")
	}
	l := []string{}
	for _, p := range t.Paths {
		c := path.Clean(strings.TrimSuffix(strings.TrimSpace(p), "/"))
		if p == "" || len(p) > 1000 || c == "." || strings.HasPrefix(c, "/") || c == ".." || strings.HasPrefix(c, "../") || strings.ContainsAny(c, "\x00\r\n") {
			return fault.Invalid("paths", "Enter folders inside of the project.")
		}
		if !slices.Contains(l, c) {
			l = append(l, c)
		}
	}
	t.Paths = l
	return nil
}

// Verdict about a push.
type Verdict struct {
	OK bool `json:"ok"`
	// Why not: deleted, kind (a tag instead of a branch or the reverse),
	// branch, tag, skip, paths.
	Why string `json:"why,omitempty"`
	// Look: the message does not tell everything. The commits themselves
	// decide about folders and marks after they were fetched.
	Look bool `json:"look,omitempty"`
}

// Matches tells whether a push is one for which the trigger waits.
func Matches(t Trigger, p Push) Verdict {
	if p.Deleted {
		return Verdict{Why: "deleted"}
	}
	if (t.When == OnTag) != (p.Tag != "") {
		return Verdict{Why: "kind"}
	}
	if t.When == OnTag {
		// Who sets a tag wants this version, whatever the message of its commit says.
		if ok, err := path.Match(t.Tags, p.Tag); t.Tags != "" && (!ok || err != nil) {
			return Verdict{Why: "tag"}
		}
		return Verdict{OK: true, Look: len(t.Paths) > 0}
	}
	if p.Branch() != t.Branch || t.Branch == "" {
		return Verdict{Why: "branch"}
	}
	why := "skip"
	for _, c := range p.Commits {
		if c.Skip {
			continue
		}
		if Touches(t.Paths, c.Files) {
			return Verdict{OK: true}
		}
		why = "paths"
	}
	if p.Partial || p.Forced {
		return Verdict{OK: true, Look: true}
	}
	return Verdict{Why: why}
}

// Touches tells whether one of the files lies in one of the folders. Without
// folders everything counts.
func Touches(folders, files []string) bool {
	if len(folders) == 0 {
		return true
	}
	return slices.ContainsFunc(files, func(f string) bool {
		return slices.ContainsFunc(folders, func(d string) bool {
			d = strings.TrimSuffix(d, "/")
			return d != "" && (f == d || strings.HasPrefix(f, d+"/"))
		})
	})
}

var skipRule = regexp.MustCompile(`(?i)\[(?:(?:skip|no)[ -](?:release|deploy|nova|ci)|(?:release|deploy|nova|ci)[ -]skip)\]`)

// Skip tells whether the message of a commit asks for no release:
// [skip release], [no deploy], [ci skip] and the like.
func Skip(message string) bool { return skipRule.MatchString(message) }

// place is an address of a repository without its spelling.
// The port is left out: it differs between the ways of access, and the settings
// of SSH can hide it.
type place struct{ host, path string }

// Names under which the large hosts also answer.
var sameHost = map[string]string{"www.github.com": "github.com", "ssh.github.com": "github.com", "www.gitlab.com": "gitlab.com", "altssh.gitlab.com": "gitlab.com", "altssh.bitbucket.org": "bitbucket.org"}

var hostRule = regexp.MustCompile(`^(?:[a-z0-9_](?:[a-z0-9_.-]*[a-z0-9_])?|[0-9a-f:.]+)$`)

func placeOf(s string) (p place, ok bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > maxAddress {
		return p, false
	}
	if !strings.Contains(s, "://") {
		// The short form of SSH: git@host:owner/name
		head, rest, found := strings.Cut(s, ":")
		if i := strings.Index(s, "]:"); i > 0 {
			head, rest, found = s[:i+1], s[i+2:], true
		}
		if !found || strings.Contains(head, "/") {
			return p, false
		}
		p.host, p.path = head[strings.LastIndexByte(head, '@')+1:], rest
		p.host = strings.TrimSuffix(strings.TrimPrefix(p.host, "["), "]")
	} else {
		u, err := url.Parse(s)
		if err != nil || u.RawQuery != "" || u.Fragment != "" || strings.Contains(strings.ToLower(u.RawPath), "%2f") {
			return p, false
		}
		if !slices.Contains([]string{"https", "http", "git", "ssh", "git+ssh", "ssh+git"}, u.Scheme) {
			return p, false
		}
		p.host, p.path = u.Hostname(), u.Path
	}
	p.host = strings.TrimSuffix(lower(p.host), ".")
	if n := sameHost[p.host]; n != "" {
		p.host = n
	}
	p.path = strings.TrimSuffix(strings.Trim(lower(p.path), "/"), ".git")
	if !hostRule.MatchString(p.host) || p.path == "" || strings.ContainsAny(p.path, "\\?#") {
		return p, false
	}
	for i := range len(p.path) {
		if p.path[i] <= ' ' || p.path[i] == 0x7f {
			return p, false
		}
	}
	for x := range strings.SplitSeq(p.path, "/") {
		if x == "" || x == "." || x == ".." {
			return p, false
		}
	}
	return p, true
}

// lower changes only the letters A to Z. Others have small forms that look like
// those, and would make two names one.
func lower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}

// SameRepository tells whether a push is about the repository behind remote, in
// whatever way both are written. A fork has another address, so it never is.
func SameRepository(remote string, p Push) bool {
	a, ok := placeOf(remote)
	if !ok {
		return false
	}
	return slices.ContainsFunc(p.Repository, func(s string) bool {
		b, ok := placeOf(s)
		return ok && a == b
	})
}
