// Package hook understands the messages with which a code host tells of a push
// (DEP-03): whether they are genuine, what they say, and whether a release
// follows from them. It reads and writes nothing itself.
//
// A message is only a hint to look. What is released is always fetched with
// the server's own access, so nothing here decides about foreign code.
package hook

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/release"
)

// Action is the public action of Core that takes messages.
const Action = "releases.hook"

const (
	// MaxBody is the largest message that is read.
	MaxBody = 1 << 20
	// SecretMin is the shortest secret that counts as one.
	SecretMin = 16

	maxHeader  = 300
	maxCommits = 2048 // as many as GitHub sends
	maxFiles   = 20000
	maxMessage = 2000
	maxAddress = 2000
)

// Kinds of code hosts.
const (
	GitHub = "github"
	GitLab = "gitlab"
	Gitea  = "gitea" // also Forgejo
)

// Headers are the only ones of a message that anybody looks at.
type Headers struct {
	Type      string `json:"type,omitempty"` // of the content
	GitHub    string `json:"github,omitempty"`
	GitLab    string `json:"gitlab,omitempty"`
	Gitea     string `json:"gitea,omitempty"`
	Signature string `json:"signature,omitempty"` // X-Hub-Signature-256: sha256=<hex>
	// GiteaSignature is the older form of Gitea: only <hex>.
	GiteaSignature string `json:"giteaSignature,omitempty"`
	Token          string `json:"token,omitempty"` // X-Gitlab-Token
}

// HeadersOf picks them with get, which is http.Header.Get.
func HeadersOf(get func(string) string) Headers {
	one := func(names ...string) string {
		for _, n := range names {
			if v := get(n); v != "" {
				if len(v) > maxHeader {
					return ""
				}
				return v
			}
		}
		return ""
	}
	return Headers{Type: one("Content-Type"), GitHub: one("X-GitHub-Event"), GitLab: one("X-Gitlab-Event"), Gitea: one("X-Forgejo-Event", "X-Gitea-Event"),
		Signature: one("X-Hub-Signature-256"), GiteaSignature: one("X-Forgejo-Signature", "X-Gitea-Signature"), Token: one("X-Gitlab-Token")}
}

// Kind of the host that sent it. Gitea also sets the header of GitHub, so it is
// asked first.
func (h Headers) Kind() string {
	switch {
	case h.Gitea != "":
		return Gitea
	case h.GitLab != "":
		return GitLab
	case h.GitHub != "":
		return GitHub
	}
	return ""
}

// In is the input of Action.
type In struct {
	ID      string  `json:"id"` // of the message address
	Headers Headers `json:"headers"`
	Body    []byte  `json:"body"`
}

func (in In) Check() error {
	if !release.IDRule.MatchString(in.ID) || len(in.Body) > MaxBody {
		return fault.NotFound()
	}
	return nil
}

// Verify tells whether a message was made by somebody who knows the secret. The
// time it takes says nothing about how much was right.
func Verify(secret string, h Headers, body []byte) bool {
	if len(secret) < SecretMin {
		return false // an empty secret would make everything genuine
	}
	switch h.Kind() {
	case GitHub:
		return signed(secret, h.Signature, body)
	case Gitea:
		if h.Signature != "" {
			return signed(secret, h.Signature, body)
		}
		return signed(secret, "sha256="+h.GiteaSignature, body)
	case GitLab:
		// It sends the secret itself. The sums have the same length, so
		// not even the length of the secret shows.
		a, b := sha256.Sum256([]byte(secret)), sha256.Sum256([]byte(h.Token))
		return subtle.ConstantTimeCompare(a[:], b[:]) == 1
	}
	return false
}

func signed(secret, signature string, body []byte) bool {
	s, ok := strings.CutPrefix(signature, "sha256=")
	got, err := hex.DecodeString(s)
	if !ok || err != nil || len(got) != sha256.Size {
		return false
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return hmac.Equal(m.Sum(nil), got)
}

// Push is what a message says.
type Push struct {
	Ref    string `json:"ref"`           // whole, such as refs/heads/main
	Tag    string `json:"tag,omitempty"` // name, if it is one
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"` // both empty where nothing was or is
	// Repository holds all addresses that the host names for it.
	Repository []string `json:"repository"`
	Author     string   `json:"author,omitempty"` // name of the account that pushed
	Forced     bool     `json:"forced,omitempty"` // only GitHub tells
	Deleted    bool     `json:"deleted,omitempty"`
	Commits    []Commit `json:"commits"` // in the order of the host
	// Partial: there may be more commits or files than the message names. Gitea
	// names five commits, GitLab twenty.
	Partial bool `json:"partial,omitempty"`
	Fork    bool `json:"fork,omitempty"` // the repository is itself a fork of another one
}

type Commit struct {
	ID      string   `json:"id"`
	Message string   `json:"message"`
	Skip    bool     `json:"skip,omitempty"` // the message asks for no release
	Files   []string `json:"files"`          // added, changed and removed
}

// Branch is the name of the branch, or "" for a tag.
func (p Push) Branch() string {
	b, _ := strings.CutPrefix(p.Ref, "refs/heads/")
	if p.Tag != "" {
		return ""
	}
	return b
}

// ErrOther says that a message is not about a push. The first one after a
// message address was created is of this kind: the host only greets.
var ErrOther = errors.New("not a push")

func unreadable() error {
	return fault.New(422, "DEP-MESSAGE", "The message of the code host could not be read.", "NOVA looks at the repository itself.")
}

type rawCommit struct {
	ID       string   `json:"id"`
	Message  string   `json:"message"`
	Added    []string `json:"added"`
	Modified []string `json:"modified"`
	Removed  []string `json:"removed"`
}

type rawPush struct {
	Ref     string      `json:"ref"`
	Before  string      `json:"before"`
	After   string      `json:"after"`
	Forced  bool        `json:"forced"`
	Deleted bool        `json:"deleted"`
	Commits []rawCommit `json:"commits"`
	Total   int         `json:"total_commits"`       // Gitea
	TotalGL int         `json:"total_commits_count"` // GitLab
	// GitHub and Gitea. GitLab uses this name for something older.
	Repository struct {
		HTML  string `json:"html_url"`
		Clone string `json:"clone_url"`
		SSH   string `json:"ssh_url"`
		Fork  bool   `json:"fork"`
	} `json:"repository"`
	Pusher struct {
		Name  string `json:"name"`
		Login string `json:"login"`
	} `json:"pusher"`
	Project struct { // GitLab
		Web  string `json:"web_url"`
		SSH  string `json:"git_ssh_url"`
		HTTP string `json:"git_http_url"`
	} `json:"project"`
	User string `json:"user_username"` // GitLab
}

// Read takes a message apart. Call Verify before.
func Read(h Headers, body []byte) (Push, error) {
	var p Push
	kind := h.Kind()
	switch {
	case kind == GitHub && h.GitHub == "push", kind == Gitea && h.Gitea == "push", kind == GitLab && (h.GitLab == "Push Hook" || h.GitLab == "Tag Push Hook"):
	default:
		return p, ErrOther
	}
	if len(body) > MaxBody {
		return p, unreadable()
	}
	if t, _, _ := strings.Cut(h.Type, ";"); strings.EqualFold(strings.TrimSpace(t), "application/x-www-form-urlencoded") {
		// The form that GitHub suggests to people who create it by hand.
		v, err := url.ParseQuery(string(body))
		if err != nil {
			return p, unreadable()
		}
		body = []byte(v.Get("payload"))
	}
	var r rawPush
	if json.Unmarshal(body, &r) != nil {
		return p, unreadable()
	}
	p.Ref = r.Ref
	if t, ok := strings.CutPrefix(r.Ref, "refs/tags/"); ok && refName(t) {
		p.Tag = t
	} else if b, ok := strings.CutPrefix(r.Ref, "refs/heads/"); !ok || !refName(b) {
		return Push{}, unreadable()
	}
	var ok, ok2 bool
	p.Before, ok = commitOrNone(r.Before)
	p.After, ok2 = commitOrNone(r.After)
	if !ok || !ok2 {
		return Push{}, unreadable()
	}
	p.Deleted = r.Deleted || p.After == ""
	p.Forced = r.Forced
	all := []string{r.Repository.HTML, r.Repository.Clone, r.Repository.SSH}
	p.Author, p.Fork = r.Pusher.Name, r.Repository.Fork
	switch kind {
	case GitLab:
		all = []string{r.Project.Web, r.Project.HTTP, r.Project.SSH}
		p.Author, p.Fork = r.User, false
	case Gitea:
		p.Author = r.Pusher.Login
	}
	p.Author = cut(strings.ReplaceAll(logline.Clean(p.Author), "\n", " "), 100)
	p.Repository = []string{}
	for _, a := range all {
		if _, ok := placeOf(a); ok {
			p.Repository = append(p.Repository, a)
		}
	}
	if len(p.Repository) == 0 {
		return Push{}, unreadable()
	}
	p.Commits = []Commit{}
	files := 0
	for i, c := range r.Commits {
		if i == maxCommits || files > maxFiles {
			p.Partial = true
			break
		}
		if !release.Commit(c.ID) {
			p.Partial = true
			continue
		}
		n := Commit{ID: c.ID, Skip: Skip(c.Message), Files: []string{}}
		n.Message = cut(logline.Clean(c.Message), maxMessage)
		for _, l := range [][]string{c.Added, c.Modified, c.Removed} {
			for _, f := range l {
				if files++; files > maxFiles {
					p.Partial = true
					break
				}
				n.Files = append(n.Files, f)
			}
		}
		p.Commits = append(p.Commits, n)
	}
	// A new branch or one that was set back names no commits at all.
	if max(r.Total, r.TotalGL) > len(p.Commits) || len(p.Commits) == 0 && p.Tag == "" && !p.Deleted {
		p.Partial = true
	}
	return p, nil
}

func commitOrNone(s string) (string, bool) {
	if !release.Commit(s) {
		return "", false
	}
	if strings.Trim(s, "0") == "" {
		return "", true
	}
	return s, true
}

// cut shortens a text without breaking a letter.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}

var badRef = regexp.MustCompile(`[\x00-\x20\x7f~^:?*\[\\]|\.\.|@\{|//|/\.|^\.|\.lock(/|$)|[/.]$|^/|^-|^@$`)

// refName tells whether git would accept the name of a branch or tag.
func refName(s string) bool { return s != "" && len(s) <= 255 && !badRef.MatchString(s) }
