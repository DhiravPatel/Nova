package gate

import (
	"net/url"
	"strings"
	"unicode/utf8"
)

// hidden stands for a part of a path that looked like a secret or like
// something personal. It also joins the pages that differ only there.
const hidden = "[hidden]"

const (
	maxPath  = 200
	maxParts = 20
)

// telling are parts of paths after which a code follows, such as
// /reset/8fk2 or /invite/K7Q2PX.
var telling = map[string]bool{
	"reset": true, "reset-password": true, "password-reset": true, "password_reset": true, "password": true, "forgot": true, "recover": true, "recovery": true,
	"token": true, "tokens": true, "invite": true, "invites": true, "invitation": true, "invitations": true, "join": true, "verify": true, "verification": true,
	"confirm": true, "confirmation": true, "activate": true, "activation": true, "unsubscribe": true, "magic": true, "magic-link": true, "login": true,
	"signin": true, "sign-in": true, "auth": true, "oauth": true, "callback": true, "otp": true, "code": true, "key": true, "keys": true, "apikey": true, "api-key": true,
	"secret": true, "secrets": true, "session": true, "sessions": true, "share": true, "shared": true, "s": true, "webhook": true, "webhooks": true, "hook": true, "hooks": true,
}

// cover returns a path without its query and without the parts that look
// like secrets. It prefers to hide too much: a hidden name costs a line in a
// list, a shown token may cost an account.
func cover(path string) string {
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		path = path[:i]
	}
	if !strings.HasPrefix(path, "/") {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(path), maxPath) + len(hidden))
	last, n := "", 0
	for part := range strings.SplitSeq(path[1:], "/") {
		if n++; n > maxParts || b.Len() > maxPath {
			b.WriteString("/…")
			break
		}
		b.WriteByte('/')
		plain := part
		if strings.IndexByte(part, '%') >= 0 {
			p, err := url.PathUnescape(part)
			// Also what was written in signs twice.
			if p2, err2 := url.PathUnescape(p); err == nil && err2 == nil {
				p = p2
			}
			if err != nil || !utf8.ValidString(p) {
				b.WriteString(hidden)
				last = ""
				continue
			}
			plain = p
		}
		b.WriteString(coverPart(part, plain, last))
		last = strings.ToLower(plain)
	}
	return strings.Clone(b.String())
}

// coverPart judges what stands between two slashes. raw is shown, plain is
// the same without percent signs.
func coverPart(raw, plain, before string) string {
	if len(plain) > 100 || strings.Contains(plain, "@") || strings.ContainsFunc(plain, func(r rune) bool { return r < ' ' || r == 0x7f || r == utf8.RuneError }) {
		return hidden
	}
	// Base64 may end with equals signs.
	if t := strings.TrimRight(plain, "="); t != plain && random(t) {
		return hidden
	}
	// /page;jsessionid=…, /token=…
	if i := strings.IndexByte(raw, '='); i >= 0 {
		name := raw[:i]
		if j := strings.LastIndexByte(name, ';'); j >= 0 {
			return coverPart(name[:j], name[:j], before) + ";" + hidden
		}
		return coverPart(name, name, "") + "=" + hidden
	}
	if telling[before] && strings.ContainsFunc(plain, func(r rune) bool { return r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' }) {
		return hidden
	}
	if strings.HasPrefix(plain, "eyJ") && len(plain) > 20 {
		return hidden
	}
	if strings.IndexByte(plain, '.') < 0 {
		if random(plain) {
			return hidden
		}
		return raw
	}
	// A code in the name of a file: main.3f2a….js
	parts := strings.Split(plain, ".")
	found := false
	for i, p := range parts {
		if random(p) {
			parts[i], found = hidden, true
		}
	}
	switch {
	case !found:
		return raw
	case raw != plain:
		return hidden // the pieces no longer fit to what is shown
	}
	return strings.Join(parts, ".")
}

// random tells whether a word looks as if nobody had chosen it. Long rows of
// digits or hexadecimal signs do, and words that change between small
// letters, capitals and digits all the time. Titles of articles have long
// words between their hyphens and do not.
func random(s string) bool {
	if len(s) < 12 {
		return false
	}
	digits, letters, hexes, joints, changes, run, longest := 0, 0, 0, 0, 0, 0, 0
	kind := byte(0)
	for i := range len(s) {
		c := s[i]
		k := byte(0)
		switch {
		case c >= '0' && c <= '9':
			k = 'd'
			digits++
			hexes++
		case c >= 'a' && c <= 'z':
			k = 'a'
			letters++
			if c <= 'f' {
				hexes++
			}
		case c >= 'A' && c <= 'Z':
			k = 'A'
			letters++
			if c <= 'F' {
				hexes++
			}
		case c >= 0x80:
			return false // words of other languages
		default:
			joints++
			run = 0
			continue
		}
		if kind != 0 && k != kind {
			changes++
		}
		kind = k
		run++
		longest = max(longest, run)
	}
	n := digits + letters
	switch {
	case n == 0:
		return false
	case letters == 0:
		return digits >= 12 // numbers of cards, telephones and accounts
	case hexes == n && digits > 0 && n >= 16:
		return true // also with hyphens, as in a UUID
	case n >= 16 && changes*5 >= n:
		return true
	case longest >= 32 && joints == 0:
		return true
	}
	return false
}
