package scr

import (
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/redact"
)

func itoa(n int) string { return strconv.Itoa(n) }

// Kinds of secrets. The kind decides how it is changed.
var kinds = []string{"password", "key", "token", "certificate", "other"}

// origins are services whose values can be recognised. Only they can issue a
// new one, so NOVA cannot generate it (SCR-04-E2).
var origins = []struct {
	name, kind string
	form       *regexp.Regexp
}{
	{"Stripe", "key", regexp.MustCompile(`^(sk|rk|whsec)_(live_|test_)?[A-Za-z0-9]{16,}`)},
	{"GitHub", "token", regexp.MustCompile(`^(gh[pousr]_[A-Za-z0-9]{30,}|github_pat_)`)},
	{"GitLab", "token", regexp.MustCompile(`^gl(pat|dt|rt)-[A-Za-z0-9_-]{16,}`)},
	{"Amazon Web Services", "key", regexp.MustCompile(`^(AKIA|ASIA)[A-Z0-9]{16}$`)},
	{"Google", "key", regexp.MustCompile(`^AIza[A-Za-z0-9_-]{30,}`)},
	{"Slack", "token", regexp.MustCompile(`^xox[abeoprs]-`)},
	{"SendGrid", "key", regexp.MustCompile(`^SG\.[A-Za-z0-9_-]{16,}\.`)},
	{"Anthropic", "key", regexp.MustCompile(`^sk-ant-`)},
	{"OpenAI", "key", regexp.MustCompile(`^sk-(proj-)?[A-Za-z0-9_-]{30,}`)},
	{"npm", "token", regexp.MustCompile(`^npm_[A-Za-z0-9]{30,}`)},
}

// recognise guesses the kind of a value, the service it comes from and its end.
func recognise(name, value string) (kind, origin string, ends time.Time) {
	for _, o := range origins {
		if o.form.MatchString(value) {
			return o.kind, o.name, time.Time{}
		}
	}
	if strings.Contains(value, "PRIVATE KEY-----") {
		return "key", "", time.Time{}
	}
	if b, _ := pem.Decode([]byte(value)); b != nil {
		if b.Type == "CERTIFICATE" {
			if c, err := x509.ParseCertificate(b.Bytes); err == nil {
				ends = c.NotAfter.UTC()
			}
			return "certificate", "", ends
		}
		return "key", "", ends
	}
	if p := strings.Split(value, "."); len(p) == 3 && strings.HasPrefix(value, "ey") {
		var t struct {
			Exp float64 `json:"exp"`
		}
		if b, err := base64.RawURLEncoding.DecodeString(p[1]); err == nil && json.Unmarshal(b, &t) == nil {
			if t.Exp > 0 && t.Exp < 1e11 {
				ends = time.Unix(int64(t.Exp), 0).UTC()
			}
			return "token", "", ends
		}
	}
	n := strings.ToUpper(name)
	switch {
	case strings.Contains(n, "TOKEN"):
		return "token", "", ends
	case strings.Contains(n, "PASS") || strings.HasSuffix(n, "_PW"):
		return "password", "", ends
	case strings.Contains(n, "KEY") || strings.Contains(n, "SECRET"):
		return "key", "", ends
	}
	return "other", "", ends
}

// secretLooking decides for a line of an environment file. The person sees the
// result and corrects it.
func secretLooking(name, value string) bool {
	if value == "" {
		return false
	}
	if redact.SecretName(name) {
		return true
	}
	if u, err := url.Parse(value); err == nil && u.User != nil {
		_, has := u.User.Password()
		return has
	}
	return redact.New(nil).Text(value) != value
}

var filler = regexp.MustCompile(`(?i)^(<.*>|\$\{.*\}|x{3,}|\.{3,}|\*{3,}|todo|tbd|example|secret|password|test|foo|bar|none|null|undefined)$|change[-_ ]?(me|it|this)|replace[-_ ]?(me|this|with)|your[-_ ](own|key|secret|token|password|api)|insert[-_ ]|placeholder`)

func isExample(v string) bool { return filler.MatchString(strings.TrimSpace(v)) }

const letters = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"

// generate returns a value that no person has ever seen. It has only letters
// and digits, because those fit into every address and every settings file.
func generate(length int) string {
	b := make([]byte, length)
	for i := range b {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(letters))))
		if err != nil {
			panic(err) // the system has no random source
		}
		b[i] = letters[n.Int64()]
	}
	return string(b)
}

// daysLeft counts to the last working day before the end, because nobody who
// can renew it is there at the weekend.
func daysLeft(ends string, now time.Time) (int, bool) {
	t, err := time.Parse(time.RFC3339, ends)
	if err != nil {
		return 0, false
	}
	day := func(t time.Time) time.Time {
		t = t.Local()
		return time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, t.Location())
	}
	e := day(t)
	switch e.Weekday() { //nolint:exhaustive // the others are working days
	case time.Saturday:
		e = e.AddDate(0, 0, -1)
	case time.Sunday:
		e = e.AddDate(0, 0, -2)
	}
	n := int(e.Sub(day(now)).Round(24*time.Hour) / (24 * time.Hour))
	if n < 0 && now.Before(t) {
		n = 0
	}
	return n, true
}
