package entrance

import (
	"slices"
	"strings"
)

// Kinds of answers of Match, by what gives them.
const (
	ByRoute    = "route"
	ByRedirect = "redirect"
	ByMain     = "main"    // another name leads to the main one
	ByHTTPS    = "https"   // port 80 leads to the encrypted address
	ByGate     = "gate"    // a page of the gate itself
	ByNotice   = "notice"  // the page instead of the site
	ByWaiting  = "waiting" // there is no certificate yet
	ByProof    = "proof"   // for the authority
	ByRefusal  = "refused" // no browser asks like this
	ByNothing  = "nothing" // no rule fits
	ByOther    = "other"   // the name does not belong to this site
	ByHook     = "hook"    // messages of a code host, for the gate
)

// Answer is what a request gets. The web servers do exactly the same.
type Answer struct {
	Kind string `json:"kind"`
	Rule string `json:"rule"` // Route.ID or Redirect.From
	// Status that the web server answers with by itself; 0 if somebody else decides.
	Status int `json:"status"`
	// Asks: the gate is asked first, and everything else here only follows after its yes.
	Asks bool `json:"asks"`
	// People: whoever is signed in at the gate gets the target of the route
	// instead of this notice.
	People   bool    `json:"people,omitempty"`
	Target   *Target `json:"target,omitempty"`
	Location string  `json:"location,omitempty"`
	// Path with query that the application receives, and the fields that the web
	// server sets. Empty ones depend on the visitor.
	Path   string            `json:"path,omitempty"`
	Fields map[string]string `json:"fields,omitempty"`
	// File that is looked for. If it is a folder, its index.html is shown.
	File string `json:"file,omitempty"`
}

// Match tells which rule answers for an address, as a browser would ask for
// it. Without a name it is a path on the main one.
func Match(s *Site, url string) (Answer, error) {
	url = strings.TrimSpace(url)
	secure, host, raw := true, s.Names[0], url
	if scheme, rest, ok := strings.Cut(url, "://"); ok && !strings.HasPrefix(url, "/") {
		switch strings.ToLower(scheme) {
		case "http":
			secure = false
		case "https":
		default:
			return Answer{}, wrong("url", "An address begins with https:// or http://.")
		}
		i := strings.IndexAny(rest, "/?#")
		if i < 0 {
			i = len(rest)
		}
		host, _, _ = strings.Cut(rest[:i], ":")
		if a, err := ASCII(host); err == nil {
			host = a
		}
		raw = rest[i:]
	}
	raw, _, _ = strings.Cut(raw, "#")
	if !strings.HasPrefix(raw, "/") {
		if raw != "" && raw[0] != '?' {
			return Answer{}, wrong("url", errPath.Error())
		}
		raw = "/" + raw
	}
	x, err := understandSite(s, 0)
	if err != nil {
		return Answer{}, err
	}
	return x.answer(secure, host, asBrowser(raw)), nil
}

// asBrowser encodes what a browser would encode.
func asBrowser(raw string) string {
	path, query, asks := strings.Cut(raw, "?")
	fix := func(s, more string) string {
		var b strings.Builder
		for i := range len(s) {
			if c := s[i]; c <= ' ' || c >= 0x7f || strings.IndexByte(more, c) >= 0 {
				b.WriteString(encode(s[i : i+1]))
			} else {
				b.WriteByte(c)
			}
		}
		return b.String()
	}
	path = fix(strings.ReplaceAll(path, "\\", "/"), "\"<>`{}^|")
	if asks {
		return path + "?" + fix(query, "\"<>")
	}
	return path
}

// answer decides about a request as it arrives: raw is the path and the query.
func (s *site) answer(secure bool, host, raw string) Answer {
	i := slices.Index(s.Names, host)
	if i < 0 {
		return Answer{Kind: ByOther}
	}
	p, ok := canon(raw)
	if !ok {
		return Answer{Kind: ByRefusal, Status: 400}
	}
	if s.ToMain {
		host = s.Names[0]
	}
	if !secure {
		switch {
		case strings.HasPrefix(p, ProofPath):
			return Answer{Kind: ByProof}
		case s.Certificate == "":
			return Answer{Kind: ByWaiting, Status: 503}
		}
		return Answer{Kind: ByHTTPS, Status: 301, Location: "https://" + host + raw}
	}
	switch {
	case s.Certificate == "":
		return Answer{Kind: ByWaiting}
	case s.ToMain && i > 0:
		return Answer{Kind: ByMain, Status: 301, Location: "https://" + host + raw}
	case s.Hooks && below(p, strings.TrimSuffix(HookPath, "/")):
		return Answer{Kind: ByHook, Path: raw}
	case s.Notice != nil:
		return Answer{Kind: ByNotice, Status: 503}
	case below(p, strings.TrimSuffix(GatePath, "/")):
		if s.Gate == nil && !s.asks() {
			return Answer{Kind: ByNothing, Status: 404}
		}
		return Answer{Kind: ByGate, Path: raw}
	}
	for _, l := range s.lanes {
		if l.matches(p) {
			if n := l.route.Notice; n != nil {
				return Answer{Kind: ByNotice, Rule: l.route.ID, Status: 503, People: n.People}
			}
			break
		}
	}
	return s.inside(host, raw, p)
}

// inside decides about a request that no notice holds back.
func (s *site) inside(host, raw, p string) Answer {
	var a Answer
	if s.Gate != nil {
		a.Asks = odd.MatchString(raw) || !slices.ContainsFunc(s.open, func(o rule) bool { return o.matches(p) })
	}
	_, query, _ := strings.Cut(raw, "?")
	if i, ok := s.table.find(p); ok {
		e := s.table.all[i]
		a.Kind, a.Rule, a.Status, a.Location = ByRedirect, e.text, status(e.permanent), e.to.at(e.from.rest(raw), query)
		return a
	}
	for _, l := range s.lanes {
		if !l.matches(p) {
			continue
		}
		a.Kind, a.Rule = ByRoute, l.route.ID
		target := l.route.Target
		a.Target = &target
		sent, whole := raw, p
		if l.route.Strip {
			if raw = "/" + l.rest(raw); query != "" {
				raw += "?" + query
			}
			p = "/" + strings.TrimPrefix(p[min(len(l.path), len(p)):], "/")
		}
		switch target.Kind {
		case Gone:
			a.Status = 410
		case Leads:
			a.Status, a.Location = status(target.Permanent), l.to.at(l.rest(sent), query)
		case Folder:
			if hidden(whole) {
				a.Status = 404
				return a
			}
			a.File = target.Folder + p
		case Ports:
			a.Path = raw
			a.Fields = map[string]string{"Host": host, "X-Forwarded-Host": host, "X-Forwarded-Proto": "https", "X-Forwarded-For": "", "X-Real-IP": ""}
			if s.Gate != nil && s.Gate.PassName && a.Asks {
				a.Fields[UserField] = ""
			}
		default:
			a.Kind, a.Status = ByNothing, 404
		}
		return a
	}
	a.Kind, a.Status = ByNothing, 404
	return a
}

func status(permanent bool) int {
	if permanent {
		return 301
	}
	return 302
}

// Names that begin with a dot are not shown, except /.well-known. The first
// expression that fits decides: hidden, shown, hidden.
const (
	hiddenWell = `^/[.]well-known/(?:.*/)?[.]`
	shownWell  = `^/[.]well-known(?:/|$)`
	hiddenDot  = `/[.]`
)

func hidden(p string) bool {
	if rest, ok := strings.CutPrefix(p, "/.well-known"); ok && (rest == "" || rest[0] == '/') {
		p = rest
	}
	return strings.Contains(p, "/.")
}
