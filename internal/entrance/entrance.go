// Package entrance is the model of the web server that receives visitors: which
// names it answers, where each path leads, and which certificate it shows. Core
// writes a State, the Privileged Helper checks it again (Check) and turns it
// into files of the web server (Render). There is no field for raw settings of
// a web server, so nobody can bring any in (docs/decisions/domains.md).
package entrance

// Kinds of web servers.
const (
	Caddy   = "caddy"
	Nginx   = "nginx"
	Apache  = "apache"
	Traefik = "traefik" // only looked at
)

// State is everything that NOVA wants from the web server. It always replaces
// the whole former one.
type State struct {
	Version int64    `json:"version"`
	Oldest  string   `json:"oldest"` // lowest version of TLS: 1.2 or 1.3
	Traffic *Traffic `json:"traffic,omitempty"`
	Sites   []Site   `json:"sites"`
}

// Traffic says where the web server reports each request (one JSON line in a
// datagram). Nothing waits for the receiver, so a stopped NOVA slows nobody.
type Traffic struct {
	Port     int    `json:"port"` // on 127.0.0.1
	Key      string `json:"key"`  // in every line; others on this server cannot invent requests
	Visitors string `json:"visitors"`
}

// How addresses of visitors are reported.
const (
	Full      = "full"
	Shortened = "shortened" // /24 and /48, by the web server itself
	NoVisitor = "none"
)

// Site is one address: a main name with others that lead to it or mean the same.
type Site struct {
	ID    string   `json:"id"`
	Names []string `json:"names"` // small letters, international ones as xn--; the first is the main one
	// ToMain: the other names lead to the main one with a permanent redirect.
	ToMain bool `json:"toMain,omitempty"`
	// Certificate is the id of a stored one. Without it only port 80 is open
	// and shows a page that says so, besides the proof for the authority.
	Certificate string     `json:"certificate,omitempty"`
	Routes      []Route    `json:"routes"`
	Redirects   []Redirect `json:"redirects"`
	Gate        *Gate      `json:"gate,omitempty"`
	Record      bool       `json:"record"` // report requests to Traffic
	// Headers: off, basic, strict (dom.standard-protection-headers).
	Headers string `json:"headers"`
	// Notice replaces every answer with a page and status 503.
	Notice *Notice `json:"notice,omitempty"`
	// Hooks: messages of a code host at HookPath go to the gate.
	Hooks bool `json:"hooks,omitempty"`
	// Port for HTTPS instead of 443. Only for the address of NOVA itself.
	Port int `json:"port,omitempty"`
}

type Notice struct {
	Title string `json:"title"`
	Text  string `json:"text"`
	Retry int    `json:"retry"` // seconds for Retry-After; 0: none
	// Until is the expected end (RFC 3339, UTC) and stands in Retry-After instead
	// of Retry. Only for the notice of a route, as is People: whoever is
	// signed in at the gate passes. Apache cannot ask it and shows the notice
	// to everybody.
	Until  string `json:"until,omitempty"`
	People bool   `json:"people,omitempty"`
}

// Route leads a part of the paths to a target. The longest match wins.
type Route struct {
	ID string `json:"id"`
	// Path is a beginning ("/", "/api": also /api/x, never /apixx) or a
	// pattern with * for any characters ("/files/*.pdf").
	Path   string `json:"path"`
	Strip  bool   `json:"strip"` // pass the path on without the beginning; not for patterns
	Target Target `json:"target"`
	// Notice is shown instead of the target, with status 503; programs that
	// ask for JSON get JSON.
	Notice *Notice `json:"notice,omitempty"`
}

// Kinds of targets for the web server. Applications and containers are
// resolved to ports by Core.
const (
	Ports  = "ports"
	Folder = "folder"
	Leads  = "redirect"
	Gone   = "gone" // answers with 410
	// Door leads to NOVA itself (DoorSocket); see door.go.
	Door = "door"
)

type Target struct {
	Kind  string    `json:"kind"`
	Ports []Backend `json:"ports,omitempty"`
	// Sticky: a visitor stays with one of Ports (see docs/decisions/domains.md).
	Sticky bool `json:"sticky,omitempty"`
	// Folder is absolute. Names that begin with a dot are never served, except
	// /.well-known. Whole: every missing path shows /index.html.
	Folder string `json:"folder,omitempty"`
	Whole  bool   `json:"whole,omitempty"`
	// Release: Folder is that of a static release (HomeOfRelease). Browsers
	// keep the files below Assets and those with a fingerprint in their name
	// for a year, and ask for all others each time.
	Release bool     `json:"release,omitempty"`
	Assets  []string `json:"assets,omitempty"`
	// To is a full address or a path on the same name.
	To        string `json:"to,omitempty"`
	Permanent bool   `json:"permanent,omitempty"`
}

type Backend struct {
	Address string `json:"address"` // of this server or of a container network
	Port    int    `json:"port"`
	Weight  int    `json:"weight"` // 1 to 100
}

// Redirect sends one path, or all paths that a pattern with one * at its end
// describes, somewhere else. {rest} in To is what * stood for. The query is kept.
type Redirect struct {
	From      string `json:"from"`
	To        string `json:"to"`
	Permanent bool   `json:"permanent"`
}

// Gate stands in front of the site. The web server asks NOVA's gate for each
// request (GateSocket) and passes nothing on without a yes.
type Gate struct {
	Open []string `json:"open"` // paths without protection, as in Route.Path
	// PassName: the application receives the name in the field Nova-User. That
	// field is removed from every incoming request of every site in any case.
	PassName bool `json:"passName"`
}

// Limits of Check.
const (
	MaxSites     = 500
	MaxNames     = 50
	MaxRoutes    = 100
	MaxRedirects = 50_000 // of one site
	MaxOpen      = 50
	MaxState     = 32 << 20
)

// Fixed places that the renderers, the helper, the gate and the part for names
// share.
const (
	Root       = "/etc/nova-entrance"     // versions, current, certificates; stays when NOVA is removed
	ProofRoot  = "/var/lib/nova-entrance" // ProofRoot + ProofPath + token holds proofs for the authority
	ProofPath  = "/.well-known/acme-challenge/"
	GateSocket = "/run/nova-gate/gate.sock"
	GatePath   = "/.nova-gate/" // never reaches an application
	GateCookie = "__Host-nova-gate"
	// LivePath under the name LiveName on port 80 answers with State.Version, so that
	// somebody can see from outside which state the running server uses.
	LiveName = "nova-entrance.invalid"
	LivePath = "/live"
	// UserField carries the name of the visitor to the application.
	UserField = "Nova-User"
)
