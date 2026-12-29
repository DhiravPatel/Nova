package git

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline"
)

// Address is a place of a repository, never with a password.
type Address struct {
	URL  string `json:"url"`
	Kind string `json:"kind"` // https or ssh
	Host string `json:"host"` // with a port if it is not the usual one
	Path string `json:"path"`
	Name string `json:"name"` // suggestion for the folder
	User string `json:"user,omitempty"`
	// secret was part of a pasted address and is only used in memory.
	secret string
}

var (
	hostRule = regexp.MustCompile(`^(?:[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]*[A-Za-z0-9])?)*\.?|\[[0-9A-Fa-f:.]+\])(?::[0-9]{1,5})?$`)
	userRule = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@+-]*$`)
	scpRule  = regexp.MustCompile(`^(?:([^@/:\s]+)@)?([^@/:\s]+):([^\s]+)$`)
	pathRule = regexp.MustCompile(`^[^\x00-\x20\x7f\\]+$`)
	tidy     = regexp.MustCompile(`[^A-Za-z0-9-]+`)
)

func badAddress(why string) error { return fault.Invalid("address", why) }

// ParseAddress understands web and SSH addresses, the short form of SSH, and
// what people copy from the address line of a browser.
func ParseAddress(s string) (Address, error) {
	var a Address
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 2000 || strings.HasPrefix(s, "-") || strings.Contains(s, "::") && !strings.Contains(s, "[") {
		return a, badAddress("Paste a web address or an SSH address of a repository.")
	}
	if !strings.Contains(s, "://") {
		if m := scpRule.FindStringSubmatch(s); m != nil {
			a = Address{Kind: "ssh", User: m[1], Host: strings.ToLower(m[2]), Path: m[3]}
			if a.User == "" {
				a.User = "git"
			}
			if strings.HasPrefix(a.Path, "~") || strings.HasPrefix(a.Path, "/") {
				a.URL = a.User + "@" + a.Host + ":" + a.Path
			}
			return finish(a)
		}
		s = "https://" + s // github.com/owner/name
	}
	u, err := url.Parse(s)
	if err != nil {
		return a, badAddress("This address cannot be read.")
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		a.Kind = "https"
	case "ssh", "git+ssh", "ssh+git":
		a.Kind, a.User = "ssh", "git"
	case "http":
		return a, badAddress("This address is not encrypted. Use the one that begins with https.")
	default:
		return a, badAddress("Only web addresses with https and SSH addresses are possible.")
	}
	if u.User != nil {
		a.User = u.User.Username()
		a.secret, _ = u.User.Password()
	}
	a.Host, a.Path = strings.ToLower(u.Host), strings.TrimPrefix(u.Path, "/")
	if a.Kind == "https" {
		a.Host = strings.TrimSuffix(a.Host, ":443")
	} else {
		a.Host = strings.TrimSuffix(a.Host, ":22")
		if p := a.Path; strings.HasPrefix(u.Path, "//") || strings.HasPrefix(p, "~") {
			a.URL = "ssh://" + a.User + "@" + a.Host + u.Path
		}
	}
	return finish(a)
}

// Parts of addresses that belong to the pages of a code host.
var pages = map[string]bool{"tree": true, "blob": true, "commits": true, "commit": true, "issues": true, "pull": true, "pulls": true, "releases": true, "actions": true, "src": true, "wiki": true, "branches": true, "tags": true, "raw": true, "settings": true, "compare": true}

func finish(a Address) (Address, error) {
	a.Path = strings.Trim(a.Path, "/")
	if a.Kind == "https" {
		if i := strings.Index(a.Path, "/-/"); i > 0 { // GitLab
			a.Path = a.Path[:i]
		}
		if p := strings.Split(a.Path, "/"); len(p) > 2 && pages[p[2]] && !strings.HasSuffix(a.Path, ".git") {
			a.Path = p[0] + "/" + p[1]
		}
	}
	if !hostRule.MatchString(a.Host) || a.User != "" && !userRule.MatchString(a.User) {
		return a, badAddress("This address has no usable name of a host.")
	}
	if a.Path == "" || !pathRule.MatchString(a.Path) || strings.HasPrefix(a.Path, "-") || strings.Contains("/"+a.Path+"/", "/../") {
		return a, badAddress("The address does not name a repository.")
	}
	if a.URL == "" {
		switch a.Kind {
		case "https":
			a.URL = "https://" + a.Host + "/" + (&url.URL{Path: a.Path}).EscapedPath()
		default:
			a.URL = "ssh://" + a.User + "@" + a.Host + "/" + a.Path
		}
	}
	if a.Kind == "ssh" {
		a.secret = "" // keys, not passwords
	}
	a.Name = a.Path[strings.LastIndexByte(a.Path, '/')+1:]
	a.Name = strings.Trim(tidy.ReplaceAllString(strings.TrimSuffix(a.Name, ".git"), "-"), "-")
	if a.Name = a.Name[:min(len(a.Name), 60)]; a.Name == "" {
		a.Name = "repository"
	}
	return a, nil
}

// clean makes a message safe to show: no control characters and no access data
// inside of addresses.
func clean(s string) string {
	l := strings.Split(s, "\n")
	for i := range l {
		l[i] = inAddress.ReplaceAllString(logline.Clean(l[i]), "$1")
	}
	return strings.Join(l, "\n")
}

var inAddress = regexp.MustCompile(`([a-z+]+://)[^/@\s]+@`)
