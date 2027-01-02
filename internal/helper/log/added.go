package logs

import (
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/fil"
)

// Files that people with the right logs.manage have added (LOG-07). Core keeps
// their list, but the helper does not trust it: a file must lie where programs
// write logs and must be called like one. Nothing else is opened, whatever a
// request says.
var (
	allowedRoots = []string{"/var/log", "/srv", "/opt", "/home", "/var/www", "/var/lib", "/var/local", "/data", "/mnt", "/media"}
	logName      = regexp.MustCompile(`(?i)(^|[._-])(log|logs|out|err)([._-]|$)|(log|\.out|\.err)$`)
	logFolder    = regexp.MustCompile(`(?i)^(log|logs)$`)
	// These hold who signed in, from where and with which mistyped passwords.
	neverName = regexp.MustCompile(`^(wtmp|btmp|lastlog|faillog|tallylog|sudo-io)([.-].*)?$`)
	// keys and databases are no logs, however their name goes on.
	neverEnd = regexp.MustCompile(`(?i)\.(key|pem|p12|pfx|jks|kdbx|db|sqlite3?|env|conf|cnf|ini|ya?ml|json|sql|bak|dump|tar|tgz|zip)$`)
)

func refusedPath(why string) *fault.Fault {
	return fault.New(403, "LOG-REFUSED", "This file cannot be read as a log.", why)
}

// place judges the path of an added file. base may hold stars, its folder not.
func place(name string) (dir, base string, err error) {
	if len(name) > 1000 || !utf8.ValidString(name) || !path.IsAbs(name) || path.Clean(name) != name || name == "/" ||
		strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) }) {
		return "", "", fault.Invalid("name", "Enter the whole path of a file.")
	}
	dir, base = path.Split(name)
	dir = path.Clean(dir)
	if strings.ContainsAny(dir, `*?[\`) || strings.ContainsAny(base, `?[\`) || strings.Count(base, "*") > 2 || strings.Contains(base, "**") {
		return "", "", fault.Invalid("name", "Only the name of the file may contain a star.")
	}
	if len(strings.Trim(base, "*.-_")) < 2 {
		return "", "", fault.Invalid("name", "Name at least two letters of the file.")
	}
	for part := range strings.SplitSeq(name[1:], "/") {
		if strings.HasPrefix(part, ".") {
			return "", "", refusedPath("Hidden files and folders are left out.")
		}
	}
	if why := fil.Refused(name); why != "" {
		return "", "", refusedPath(why)
	}
	if strings.HasPrefix(name, "/var/log/sudo-io/") || strings.HasPrefix(name, "/var/log/private/nova") {
		return "", "", refusedPath("It holds what people have typed.")
	}
	if !slices.ContainsFunc(allowedRoots, func(r string) bool { return strings.HasPrefix(name, r+"/") }) {
		return "", "", refusedPath("Logs are read from /var, /srv, /opt, /home, /data, /mnt and /media.")
	}
	if neverName.MatchString(base) || neverEnd.MatchString(base) {
		return "", "", refusedPath("It is no log, or it holds more about people than a log may show.")
	}
	if !logName.MatchString(base) && !logFolder.MatchString(path.Base(dir)) && !strings.HasPrefix(name, "/var/log/") {
		return "", "", refusedPath("Its name or its folder must say that it is a log.")
	}
	return dir, base, nil
}
