// Package gate decides for the web server whether a visitor of a protected
// address may pass (DOM-08), and counts the requests that the web server
// reports (DOM-12). It runs in the Preview Gate, which has no rights, and asks
// Core through core.Internal.
package gate

// Operations of Core for the gate.
const (
	OpAsk     = "gate.ask"     // AskIn -> Verdict: is this token still good for this site?
	OpEnter   = "gate.enter"   // EnterIn -> Entered: exchange a pass or a password for a token
	OpLeave   = "gate.leave"   // LeaveIn -> {}
	OpTraffic = "gate.traffic" // stream: the gate opens it with {} and sends Batch…
	OpSites   = "gate.sites"   // stream: {} -> Sites, and again after each change
)

type Sites struct {
	Sites   []Site   `json:"sites"`
	Traffic *Traffic `json:"traffic,omitempty"`
}
type Site struct {
	ID    string   `json:"id"`
	Names []string `json:"names"`
	Kind  string   `json:"kind"` // password, people
	// Home is where people sign in to NOVA: https://nova.example or http://localhost:8443
	Home string `json:"home"`
}
type Traffic struct {
	Port int    `json:"port"`
	Key  string `json:"key"`
}

type AskIn struct {
	Site  string `json:"site"`
	Token string `json:"token"`
	// Program: the token came in the field Nova-Gate-Token and belongs to a program.
	Program bool   `json:"program,omitempty"`
	Address string `json:"address"`
}
type Verdict struct {
	Pass bool `json:"pass"`
	// Name for the application, in ASCII letters.
	Name string `json:"name,omitempty"`
	// ForMs: how long the gate may answer by itself, at most 5000.
	ForMs int64 `json:"forMs"`
}

type EnterIn struct {
	Site     string `json:"site"`
	Pass     string `json:"pass,omitempty"`     // from domains.gate.pass, single use, 30 s
	Password string `json:"password,omitempty"` // kind password
	Address  string `json:"address"`
	Agent    string `json:"agent,omitempty"`
}
type Entered struct {
	Token string `json:"token"`
	Until string `json:"until"`
	To    string `json:"to"` // path on the site
}
type LeaveIn struct {
	Token string `json:"token"`
}

// Batch is what was counted since the last one. A minute may come several
// times; Core adds.
type Batch struct {
	Minutes []Minute `json:"minutes"`
	Pages   []Page   `json:"pages"`
	Origins []Origin `json:"origins"`
	// Ways divides the same requests by the port that answered.
	Ways []Way `json:"ways,omitempty"`
	// Lost are lines that did not fit into the limits or were no valid report.
	Lost int64 `json:"lost"`
}
type Minute struct {
	Site   string `json:"site"`
	At     int64  `json:"at"` // unix seconds, a whole minute
	People int64  `json:"people"`
	Robots int64  `json:"robots"`
	// Visitors are different addresses in this minute; 0 if they are not reported.
	Visitors int64    `json:"visitors"`
	Status   [5]int64 `json:"status"` // 1xx to 5xx
	Bytes    int64    `json:"bytes"`
	// Times: requests by duration, with the upper bounds TimeBounds and one more for the rest.
	Times [12]int64 `json:"times"`
}

// Way is what one port of this server answered in a minute; port 0 is the web
// server itself. A trial compares its two sides with it (DEP-07).
type Way struct {
	Site     string    `json:"site"`
	Port     int       `json:"port"`
	At       int64     `json:"at"` // as in Minute
	Requests int64     `json:"requests"`
	Failed   int64     `json:"failed"` // 5xx
	Times    [12]int64 `json:"times"`
}

// TimeBounds in milliseconds.
var TimeBounds = [11]int64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000, 10000}

// Page is a path without query. Paths beyond the limit of a batch are counted as "".
type Page struct {
	Site    string `json:"site"`
	Path    string `json:"path"`
	Count   int64  `json:"count"`
	Missing int64  `json:"missing"` // 404 and 410
	Failed  int64  `json:"failed"`  // 5xx
	TotalMs int64  `json:"totalMs"`
	MaxMs   int64  `json:"maxMs"`
}
type Origin struct {
	Site  string `json:"site"`
	Host  string `json:"host"` // only the name of the referring site
	Count int64  `json:"count"`
}
