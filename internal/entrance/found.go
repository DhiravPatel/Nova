package entrance

import (
	"strconv"
	"strings"
)

// What reading the settings of a present web server finds (DOM-10). Reading
// never changes, reloads or runs anything.

// FoundSite is one address of a present web server.
type FoundSite struct {
	File  string   `json:"file"`
	Line  int      `json:"line"`
	Names []string `json:"names"`
	Ports []int    `json:"ports"`
	// Targets are for reading: "127.0.0.1:3000", "/var/www/shop".
	Targets []string `json:"targets"`
	// Certificate is the file with the certificate, if one is named.
	Certificate string `json:"certificate,omitempty"`
	// Key is the file with its private key, absolute like Certificate. Only the
	// helper uses it (entrance.take); it is never sent to Core.
	Key string `json:"-"`
	// Listens are the lines for single addresses ("192.0.2.7:443"), as
	// Layout.Addresses needs them; those for all addresses are left out.
	Listens []string `json:"-"`
	// As is the same address as NOVA would write it, without id and
	// certificate. It is nil if one rule is not understood completely
	// (DOM-10-E1); Special then names that rule and its line.
	As      *Site   `json:"as,omitempty"`
	Special *Unread `json:"special,omitempty"`
}

type Unread struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text"` // the rule, at most 200 characters, without values that look like secrets
}

// SiteKey names a website for the list of adopted things (INS-13). It stays the
// same when lines are added above it.
func SiteKey(kind, file string, names []string, ports []int) string {
	key := kind + ":" + file + ":" + strings.Join(names, ",")
	if (len(names) == 0 || names[0] == "*") && len(ports) > 0 {
		key += ":" + strconv.Itoa(ports[0])
	}
	return key
}
