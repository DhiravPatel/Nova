package entrance

import (
	"errors"
	"net/netip"
	"regexp"
	"strings"

	"golang.org/x/net/idna"
)

var (
	idRule    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	labelRule = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	profile   = idna.New(idna.MapForLookup(), idna.BidiRule(), idna.StrictDomainName(true), idna.VerifyDNSLength(true))
)

// Names that never lead to a server from outside (RFC 6761, RFC 7686).
var nowhere = []string{"localhost", "invalid", "onion", "local"}

// ASCII turns a name in any writing into the form of State: "Bücher.example"
// becomes "xn--bcher-kva.example".
func ASCII(name string) (string, error) {
	name = strings.TrimSuffix(strings.TrimSpace(name), ".")
	if len(name) > 1000 {
		return "", errors.New("This name is too long.")
	}
	if _, err := netip.ParseAddr(strings.Trim(name, "[]")); err == nil {
		return "", errors.New("This is the address of a server and not a name.")
	}
	if strings.Contains(name, "*") {
		return "", errors.New("A name with * for all subdomains cannot be used.")
	}
	n, err := profile.ToASCII(name)
	if err != nil {
		return "", errors.New("This is not a full name such as shop.example.com.")
	}
	return n, nameFits(n)
}

// Unicode is the readable form of a name. A name that would be written in
// another way than it is stored stays as it is.
func Unicode(name string) string {
	s, err := profile.ToUnicode(name)
	if err != nil {
		return name
	}
	if back, err := profile.ToASCII(s); err != nil || back != name {
		return name
	}
	return s
}

// nameFits accepts only the form of State.
func nameFits(n string) error {
	labels := strings.Split(n, ".")
	last := labels[len(labels)-1]
	if len(n) > 253 || len(labels) < 2 {
		return errors.New("This is not a full name such as shop.example.com.")
	}
	for _, l := range labels {
		if !labelRule.MatchString(l) {
			return errors.New("A name has only letters, digits and dashes.")
		}
	}
	if last[0] >= '0' && last[0] <= '9' { // also 1.2.3.4 and 0x7f.1
		return errors.New("This is the address of a server and not a name.")
	}
	for _, x := range nowhere {
		if last == x {
			return errors.New("This name can never lead to this server.")
		}
	}
	if strings.Contains("."+n, ".xn--") {
		if back, err := profile.ToASCII(n); err != nil || back != n {
			return errors.New("The international part of this name is not valid.")
		}
	}
	return nil
}
