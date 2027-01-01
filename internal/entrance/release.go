package entrance

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/nova-desktop/nova/internal/fault"
)

// What routes to releases need beyond other routes: the folder of a static
// release, how long browsers keep its files, a notice in front of one route,
// visitors who stay on one side of a trial, and messages of a code host.

const (
	// ReleasePath lies below the home of a project's account. Below it are
	// <application>/<release>; nothing else there is ever shown.
	ReleasePath = "/.local/share/nova/releases/"
	// HookPath + id takes messages of a code host at sites with Site.Hooks. The gate
	// answers, whatever protection or notice the site has.
	HookPath = "/.well-known/nova-hook/"
	// HookMax is the largest message in bytes.
	HookMax = 1 << 20
	// WayCookie keeps a visitor on one side of a trial. nginx reads no cookie
	// with a - in its name.
	WayCookie = "nova_way"

	maxAssets = 10

	keepLong = "public, max-age=31536000, immutable"
	keepNot  = "no-cache" // may be kept, but is asked for each time
)

var releaseRule = regexp.MustCompile(`^(/.+)/[.]local/share/nova/releases/[a-z0-9]{8,40}/[a-z0-9]{8,40}$`)

// HomeOfRelease returns the home below which a folder of a release lies. ok is
// false for every folder that is not exactly one of a release.
func HomeOfRelease(f string) (home string, ok bool) {
	m := releaseRule.FindStringSubmatch(f)
	if m == nil || path.Clean(f) != f || strings.Contains(m[1]+"/", "/./") || strings.Contains(m[1]+"/", "/../") {
		return "", false
	}
	return m[1], true
}

func checkRelease(t Target, r Rules) error {
	bad := func(m string) *fault.Fault { return wrong("folder", m).With("folder", clip(t.Folder, 300)) }
	home, ok := HomeOfRelease(t.Folder)
	if !ok || r.Homes != nil && !slices.Contains(r.Homes, home) {
		return bad("This is not the folder of a release.")
	}
	if err := plainFolder(home); err != nil {
		return err
	}
	if len(t.Assets) > maxAssets {
		return wrong("assets", "There can be at most "+strconv.Itoa(maxAssets)+" folders with a long life.")
	}
	for _, a := range t.Assets {
		if !AssetsFit(a) {
			return wrong("assets", "The name of this folder cannot be used here.").With("folder", clip(a, 300))
		}
	}
	return nil
}

// AssetsFit tells whether a folder can stand in Target.Assets.
func AssetsFit(a string) bool {
	if a == "" || strings.ContainsAny(a, "*%") || strings.HasPrefix(a, "/") || strings.HasSuffix(a, "/") || len(a) > maxRule {
		return false
	}
	_, err := readPath("/" + a)
	return err == nil
}

// Files that browsers may keep for a year: those below Assets, and those with a
// fingerprint in their name, which is at least eight digits and letters from a
// to f with both among them, so that a date is none. Pages never are. Without
// {n}, see path.go.
const (
	pageExpr  = `(?:/|[.][Hh][Tt][Mm][Ll]?)$`
	printExpr = `[._-](?:[0-9]+[a-f]|[a-f]+[0-9])[0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]*(?:[.][A-Za-z0-9]+)+$`
)

// keepExpr is for paths inside of the folder that pageExpr does not fit.
func (t Target) keepExpr() string {
	if len(t.Assets) == 0 {
		return printExpr
	}
	l := make([]string, len(t.Assets))
	for i, a := range t.Assets {
		l[i] = literal(a)
	}
	return "^/(?:" + strings.Join(l, "|") + ")/|" + printExpr
}

var pagePath = regexp.MustCompile(pageExpr)

// keeps is the same for one path. A file of this kind that is missing is an
// error and never the start page, which a browser would keep in its place.
func (t Target) keeps(p string) bool {
	return t.Release && !pagePath.MatchString(p) && regexp.MustCompile(t.keepExpr()).MatchString(p)
}

// sticks: the visitors are divided, and each stays on one side.
func (t Target) sticks() bool { return t.Kind == Ports && t.Sticky && len(t.Ports) > 1 }

// mark names one side of a trial for the cookie. It says nothing about the
// port, and it is the same after each exchange.
func (s *site) mark(b Backend) string {
	h := sha256.Sum256([]byte(s.ID + " " + b.at()))
	return hex.EncodeToString(h[:5])
}

// ---- notice in front of one route --------------------------------------------------

func checkNotice(n *Notice, route bool) error {
	if !printable(n.Title, maxTitle) || !printable(n.Text, maxText) || strings.TrimSpace(n.Title) == "" {
		return wrong("notice", "The notice needs a title of at most "+strconv.Itoa(maxTitle)+" and a text of at most "+strconv.Itoa(maxText)+" letters.")
	}
	if n.Retry < 0 || n.Retry > maxRetry {
		return wrong("notice.retry", "The time for the next try is at most one week.")
	}
	if !route && (n.Until != "" || n.People) {
		return wrong("notice", "Only the notice of a route has an end or lets people through.")
	}
	if n.Until != "" {
		if t, err := time.Parse(time.RFC3339, n.Until); err != nil || t.UTC().Format(time.RFC3339) != n.Until || t.Year() < 2000 || t.Year() > 9999 {
			return wrong("notice.until", "The expected end is not a valid time.")
		}
	}
	return nil
}

// again is the value of Retry-After, or "". A time and not a number of
// seconds, because nothing writes the settings anew while it passes.
func (n *Notice) again() string {
	if t, err := time.Parse(time.RFC3339, n.Until); err == nil {
		return t.UTC().Format(http.TimeFormat)
	}
	if n.Retry > 0 {
		return strconv.Itoa(n.Retry)
	}
	return ""
}

func (n *Notice) page() string {
	end := ""
	if t, err := time.Parse(time.RFC3339, n.Until); err == nil {
		end = t.UTC().Format("2006-01-02 15:04") + " UTC"
	}
	return html(n.Title, n.Text, end)
}

// data is the notice for programs: JSON of ASCII letters in which everything
// that could mean something in settings is written as \uXXXX.
func (n *Notice) data() string {
	word := func(s string) string {
		var b strings.Builder
		b.WriteByte('"')
		for _, c := range s {
			if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune(" ,.:-", c) {
				b.WriteRune(c)
				continue
			}
			for _, u := range utf16.Encode([]rune{c}) {
				x := strconv.FormatUint(uint64(u), 16)
				b.WriteString(`\u` + strings.Repeat("0", 4-len(x)) + x)
			}
		}
		b.WriteByte('"')
		return b.String()
	}
	s := `{"status":503,"reason":"maintenance","title":` + word(n.Title) + `,"text":` + word(n.Text)
	if n.Until != "" {
		s += `,"until":` + word(n.Until)
	}
	return s + "}"
}

var dataRule = regexp.MustCompile(`^(?:[A-Za-z0-9 ,.:"{}-]|\\u[0-9a-f]{4})*$`)

// raw lets only a text of Notice.data through.
func (p *page) raw(s string) string {
	if !dataRule.MatchString(s) {
		p.fail("a notice has characters with a meaning: " + strconv.Quote(clip(s, 100)))
		return ""
	}
	return s
}

// Programs ask for JSON and not for a page.
const (
	wantsData = `application/(?:[^,;]*[+])?json`
	wantsPage = `text/html`
)

// noticed are the numbers of the routes with a notice.
func (s *site) noticed() (l []int) {
	for i, r := range s.lanes {
		if r.route.Notice != nil {
			l = append(l, i)
		}
	}
	return l
}

// asks: at least one notice lets people through.
func (s *Site) asks() bool {
	return slices.ContainsFunc(s.Routes, func(r Route) bool { return r.Notice != nil && r.Notice.People })
}

// NeedsGate tells whether the web server has to reach the gate for a site.
func (s *Site) NeedsGate() bool { return s.Gate != nil || s.Hooks || s.asks() }
