package redact

import (
	"strings"
)

// token is a form with a fixed beginning.
type token struct {
	prefix string
	kind   string
	min    int  // characters after the beginning
	digit  bool // at least one digit, for beginnings that are also words
}

// tokens by their first character. Longer beginnings come first.
var tokens [256][]token

func init() {
	for _, t := range []token{
		{"nova_", "nova-token", 60, false}, {"github_pat_", "github-token", 22, false}, {"ghp_", "github-token", 36, false}, {"gho_", "github-token", 36, false}, {"ghu_", "github-token", 36, false}, {"ghs_", "github-token", 36, false}, {"ghr_", "github-token", 36, false},
		{"glpat-", "gitlab-token", 20, false}, {"gldt-", "gitlab-token", 20, false}, {"glrt-", "gitlab-token", 20, false}, {"glcbt-", "gitlab-token", 20, false}, {"glptt-", "gitlab-token", 20, false}, {"glsa_", "grafana-token", 32, false},
		{"AKIA", "aws-key", 16, false}, {"ASIA", "aws-key", 16, false},
		{"sk-ant-", "model-service-key", 20, false}, {"sk-proj-", "model-service-key", 20, false}, {"sk-svcacct-", "model-service-key", 20, false}, {"sk-or-", "model-service-key", 20, false}, {"sk-", "model-service-key", 32, true},
		{"xoxb-", "slack-token", 10, true}, {"xoxp-", "slack-token", 10, true}, {"xoxa-", "slack-token", 10, true}, {"xoxr-", "slack-token", 10, true}, {"xoxs-", "slack-token", 10, true}, {"xoxe-", "slack-token", 10, true}, {"xapp-", "slack-token", 10, true},
		{"sk_live_", "stripe-key", 16, false}, {"sk_test_", "stripe-key", 16, false}, {"rk_live_", "stripe-key", 16, false}, {"rk_test_", "stripe-key", 16, false}, {"whsec_", "stripe-key", 16, false},
		{"AIza", "google-key", 35, false}, {"ya29.", "google-token", 20, false}, {"GOCSPX-", "google-key", 24, false},
		{"npm_", "npm-token", 36, false}, {"pypi-", "pypi-token", 50, false}, {"dckr_pat_", "docker-token", 20, false}, {"dckr_oat_", "docker-token", 20, false}, {"hf_", "hugging-face-token", 30, false}, {"SG.", "sendgrid-key", 40, false},
		{"dop_v1_", "digitalocean-token", 64, false}, {"doo_v1_", "digitalocean-token", 64, false}, {"dor_v1_", "digitalocean-token", 64, false}, {"hvs.", "vault-token", 20, false}, {"hvb.", "vault-token", 20, false}, {"shpat_", "shopify-token", 32, false}, {"shpss_", "shopify-token", 32, false},
		{"NRAK-", "new-relic-key", 27, false}, {"tskey-", "tailscale-key", 20, false}, {"AGE-SECRET-KEY-1", "age-key", 58, false}, {"PMAK-", "postman-key", 50, false}, {"lin_api_", "linear-key", 32, false}, {"xkeysib-", "brevo-key", 64, false}, {"sntrys_", "sentry-token", 40, false}, {"ATATT3", "atlassian-token", 60, false},
	} {
		tokens[t.prefix[0]] = append(tokens[t.prefix[0]], t)
	}
	for c := range 256 {
		b := byte(c)
		letter := b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
		wordChar[c] = letter || b == '_' || b == '-'
		tokenChar[c] = wordChar[c] || b == '.' || b == '=' || b == '+' || b == '/' || b == '~' || b == '%'
	}
}

var wordChar, tokenChar [256]bool

// scan looks once at each word. Most words end the work after one comparison.
func scan(s string) (out []span) {
	for i := 0; i < len(s); {
		if !wordChar[s[i]] {
			i++
			continue
		}
		e := i + 1
		for e < len(s) && wordChar[s[e]] {
			e++
		}
		start := i
		for start < e && s[start] == '-' { // --password, -----BEGIN
			start++
		}
		if start == e {
			i = e
			continue
		}
		if x, ok := word(s, start, e); ok {
			out = append(out, x)
			i = max(x.to, e)
			continue
		}
		i = e
	}
	return out
}

func word(s string, i, e int) (span, bool) {
	for _, t := range tokens[s[i]] {
		if !strings.HasPrefix(s[i:], t.prefix) {
			continue
		}
		from := i + len(t.prefix)
		to := run(s, from, t.prefix)
		if n := to - from; (n >= t.min || to == len(s) && n >= 4 && len(t.prefix) >= 4) && (!t.digit || strings.ContainsAny(s[from:to], "0123456789")) {
			return span{from: i, to: to, kind: t.kind, part: n < t.min}, true
		}
	}
	if s[i] == 'e' && strings.HasPrefix(s[i:], "eyJ") {
		if to := jwt(s, i); to > 0 {
			return span{from: i, to: to, kind: "sign-in-token", open: to == len(s)}, true
		}
	}
	if e == len(s) {
		return span{}, false
	}
	switch c := s[e]; {
	case c == ':' && strings.HasPrefix(s[e:], "://"):
		return address(s, e+3)
	case c == ' ' || c == ':' || c == '=' || c == '"' || c == '\'' || c == '\\':
		if c == ' ' && s[i] == 'B' && e-i == 5 && s[i:e] == "BEGIN" {
			return privateKey(s, i, e)
		}
		if c == ' ' && !follows(s, i, e) {
			return span{}, false
		}
		if n := name(s[i:e]); n != nil {
			return value(s, i, e, n)
		}
	}
	return span{}, false
}

// follows is a quick look whether a value can come after a word and a space.
func follows(s string, i, e int) bool {
	k := e
	for k < len(s) && s[k] == ' ' {
		k++
	}
	return k < len(s) && (s[k] == '=' || s[k] == ':' || s[k] == '"' || s[k] == '\'' || s[k] == '`') || i > 0 && s[i-1] == '-' || e-i == 6 && s[i]|0x20 == 'b'
}

// run returns the end of a token.
func run(s string, from int, prefix string) int {
	dots := strings.HasSuffix(prefix, ".")
	to := from
	for to < len(s) && (wordChar[s[to]] || dots && s[to] == '.' || prefix == "ATATT3" && s[to] == '=') {
		to++
	}
	return to
}

func jwt(s string, i int) int {
	to, parts, size := i, 0, 0
	for to < len(s) {
		if c := s[to]; c == '.' {
			if size == 0 && parts != 1 {
				return 0
			}
			parts++
			size = 0
		} else if wordChar[c] || c == '=' {
			size++
		} else {
			break
		}
		to++
	}
	// Two parts are a token without a signature, or one that was cut.
	if parts >= 2 && to-i >= 30 || to == len(s) && to-i >= 20 && parts > 0 {
		return to
	}
	return 0
}

// address hides the password in scheme://person:password@place.
func address(s string, from int) (span, bool) {
	end := from + strings.IndexAny(s[from:]+" ", " \t\"'<>`|,")
	host := from + strings.IndexAny(s[from:end]+"/", "/?#")
	at := strings.LastIndexByte(s[from:host], '@')
	if at < 0 {
		// A password may contain a slash that nobody has encoded.
		c := strings.IndexByte(s[from:host], ':')
		if c < 0 || c+1 < host-from && s[from+c+1] >= '0' && s[from+c+1] <= '9' {
			return span{}, false
		}
		if at = strings.LastIndexByte(s[from:end], '@'); at < 0 {
			return span{}, false
		}
	}
	who := s[from : from+at]
	if c := strings.IndexByte(who, ':'); c >= 0 && c+1 < len(who) {
		return span{from: from + c + 1, to: from + at, kind: "password"}, true
	}
	if len(who) >= 20 && looksRandom(who) {
		return span{from: from, to: from + at, kind: "token"}, true
	}
	return span{}, false
}

func isKeyHead(s string) bool {
	h, _, ok := strings.Cut(strings.TrimPrefix(s, "-----"), "-----")
	return ok && strings.HasPrefix(h, "BEGIN ") && strings.Contains(h, "PRIVATE KEY")
}

// privateKey hides what follows -----BEGIN … PRIVATE KEY-----, also when the
// ends of lines are written as \n.
func privateKey(s string, i, e int) (span, bool) {
	if i < 5 || !isKeyHead(s[i-5:]) {
		return span{}, false
	}
	from := e + strings.Index(s[e:], "-----") + 5
	to := len(s)
	if n := strings.Index(s[from:], "-----END"); n >= 0 {
		to = from + n
	}
	if strings.TrimSpace(s[from:to]) == "" {
		return span{}, false
	}
	return span{from: from, to: to, kind: "private-key"}, true
}

// keyText hides pieces of a private key; the names of a program in front of
// each line stay.
func keyText(s string) (out []span) {
	base := func(c byte) bool { return tokenChar[c] && c != '.' && c != '-' && c != '~' && c != '%' && c != '_' }
	whole := strings.TrimSpace(s)
	for i := 0; i < len(s); {
		if !base(s[i]) {
			i++
			continue
		}
		e := i
		for e < len(s) && base(s[e]) {
			e++
		}
		if e-i >= 16 || e-i == len(whole) {
			out = append(out, span{from: i, to: e, kind: "private-key"})
		}
		i = e
	}
	return out
}

// ---- Names of fields -------------------------------------------------------

type field struct {
	end  string // in small letters and without separators
	kind string
	// prose: the word is also used in sentences, so after ": " the value has
	// to look like a key.
	prose bool
}

var fields = []field{
	{"password", "password", false}, {"passwd", "password", false}, {"passphrase", "password", false}, {"pwd", "password", false}, {"passwort", "password", false}, {"pgpass", "password", false},
	{"clientsecret", "secret", false}, {"secretkey", "secret", false}, {"secretaccesskey", "secret", false}, {"secretkeybase", "secret", false}, {"secret", "secret", true}, {"encryptionkey", "secret", false}, {"signingkey", "secret", false}, {"masterkey", "secret", false},
	{"apikey", "key", false}, {"accesskey", "key", false}, {"privatekey", "key", false}, {"authkey", "key", false}, {"apitoken", "token", false},
	{"token", "token", true}, {"credential", "secret", true}, {"credentials", "secret", true},
	{"authorization", "sign-in", false}, {"bearer", "token", true}, {"cookie", "cookie", false}, {"signature", "signature", true}, {"sessionid", "session", false},
}

// name decides whether a field with this name holds a secret.
func name(w string) *field {
	if len(w) < 3 || len(w) > 100 {
		return nil
	}
	// The last letter alone excludes most words.
	switch w[len(w)-1] | 0x20 {
	case 'd', 'e', 't', 's', 'y', 'n', 'l', 'r':
	default:
		return nil
	}
	var b [100]byte
	n := 0
	for i := range len(w) {
		if c := w[i]; c != '_' && c != '-' {
			if c >= 'A' && c <= 'Z' {
				c |= 0x20
			}
			b[n] = c
			n++
		}
	}
	t := string(b[:n]) // stays on the stack
	for i := range fields {
		if f := &fields[i]; strings.HasSuffix(t, f.end) {
			return f
		}
	}
	return nil
}

var harmless = map[string]bool{"true": true, "false": true, "null": true, "nil": true, "none": true, "undefined": true, "yes": true, "no": true, "on": true, "off": true, "required": true, "missing": true, "empty": true, "invalid": true,
	"incorrect": true, "changed": true, "expired": true, "ok": true, "set": true, "unset": true, "not": true, "is": true, "was": true, "has": true, "for": true, "redacted": true, "hidden": true, "masked": true, "failed": true, "wrong": true, "string": true, "optional": true, "mismatch": true, "prompt": true, "basic": true, "bearer": true}

// value finds what follows the name of a field: name=v, name: v, "name":"v",
// \"name\":\"v\", --name v, name 'v'.
func value(s string, start, e int, f *field) (span, bool) {
	i := e
	quotedName := false
	if i < len(s) && s[i] == '\\' {
		i++
	}
	if i < len(s) && (s[i] == '"' || s[i] == '\'') {
		i++
		quotedName = true
	}
	spaces := i
	for i < len(s) && s[i] == ' ' {
		i++
	}
	sep := byte(' ')
	if i < len(s) && (s[i] == '=' || s[i] == ':') {
		sep = s[i]
		i++
		if i < len(s) && sep == ':' && s[i] == '=' {
			i++
		}
		for i < len(s) && s[i] == ' ' {
			i++
		}
	} else if i == spaces {
		return span{}, false
	}
	if i >= len(s) {
		return span{}, false
	}
	flag := start >= 2 && s[start-1] == '-' && s[start-2] == '-'
	bearer := f.end == "bearer"
	// Quoted: up to the same quote.
	esc := s[i] == '\\' && i+1 < len(s)
	q := s[i]
	if esc {
		q = s[i+1]
	}
	if q == '"' || q == '\'' || q == '`' {
		from := i + 1
		if esc {
			from++
		}
		to := from
		for to < len(s) && s[to] != q {
			if s[to] == '\\' && to+1 < len(s) {
				if esc && s[to+1] == q {
					break
				}
				to++
			}
			to++
		}
		to = min(to, len(s))
		if sep == ' ' && !flag && f.kind != "password" {
			return span{}, false
		}
		if skip(s[from:to]) || to == from {
			return span{}, false
		}
		return span{from: from, to: to, kind: f.kind, open: to == len(s)}, true
	}
	if sep == ' ' && !flag && !bearer || quotedName && sep == ' ' {
		return span{}, false
	}
	if f.kind == "cookie" && sep == ':' {
		to := i + strings.IndexAny(s[i:]+"\"", "\"'")
		return span{from: i, to: to, kind: f.kind}, true
	}
	to := i
	for to < len(s) && !strings.ContainsRune(" \t\"'`,;&<>)]}|\\", rune(s[to])) {
		to++
	}
	v := s[i:to]
	if f.kind == "sign-in" {
		// Basic, Bearer, Digest and others name the method first.
		if len(v) <= 12 && to < len(s) && s[to] == ' ' && !strings.ContainsAny(v, "0123456789=/+") {
			i = to + 1
			for to = i; to < len(s) && !strings.ContainsRune("\"'`", rune(s[to])) && (s[to] != ' ' || s[to-1] == ','); to++ {
			}
			v = s[i:to]
		}
		if v == "" || skip(v) {
			return span{}, false
		}
		return span{from: i, to: to, kind: f.kind, open: to == len(s)}, true
	}
	if v == "" || skip(v) || s[start:e] == "PWD" && v[0] == '/' || strings.HasSuffix(s[start:e], "OLDPWD") {
		return span{}, false
	}
	ends := strings.TrimSpace(s[to:]) == ""
	switch {
	case f.prose && (sep != '=' || strings.HasPrefix(s[to:], " ") && !strings.ContainsAny(v, "0123456789")) && !flag:
		if len(v) < 8 || !looksRandom(v) {
			return span{}, false
		}
	case f.prose && number(v): // token=512
		return span{}, false
	case sep == ':' && !f.prose && !quotedName && letters(v) && !ends: // "password: incorrect for …"
		return span{}, false
	}
	return span{from: i, to: to, kind: f.kind, open: to == len(s)}, true
}

// skip: words that say something about a secret, places for one, and marks.
func skip(v string) bool {
	if harmless[strings.ToLower(strings.TrimRight(v, ".:,!)"))] || strings.HasPrefix(v, "[hidden") || strings.HasPrefix(v, "${") || strings.HasPrefix(v, "$(") || strings.HasPrefix(v, "{{") || strings.HasPrefix(v, "<") || strings.HasPrefix(v, "%s") || strings.HasPrefix(v, "%v") {
		return true
	}
	return strings.Trim(v, "*•xX.") == ""
}

func number(v string) bool { return len(v) < 10 && strings.Trim(v, "0123456789.") == "" }

func letters(v string) bool {
	for i := range len(v) {
		if v[i] < 'a' || v[i] > 'z' {
			return false
		}
	}
	return true
}

// looksRandom: one word of key characters that mixes kinds of characters and
// is no date, path or number.
func looksRandom(v string) bool {
	var lower, upper, digit, other, turns int
	last := 0
	for i := range len(v) {
		c, k := v[i], 0
		switch {
		case c >= 'a' && c <= 'z':
			lower++
			k = 1
		case c >= 'A' && c <= 'Z':
			upper++
			k = 2
		case c >= '0' && c <= '9':
			digit++
			k = 3
		case tokenChar[c]:
			other++
		default:
			return false
		}
		if k != 0 && last != 0 && k != last {
			turns++
		}
		if k != 0 {
			last = k
		}
	}
	if len(v) < 8 || digit == 0 || lower+upper == 0 || other*4 > len(v) {
		return false
	}
	if len(v) >= 10 && v[4] == '-' && v[7] == '-' { // 2026-12-27T…
		return false
	}
	return turns >= 3 || digit >= 3 && turns >= 2 && len(v) >= 16
}
