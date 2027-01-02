package preview

// Questions that the gate asks Core (core.Internal). No browser reaches them.
const (
	OpRedeem = "prv.redeem"
	OpCheck  = "prv.check"
)

// Names of the cookies on the preview's origin. Everything that begins with
// Reserved belongs to NOVA and never reaches an application.
const (
	Reserved     = "nova"
	cookieWindow = "nova_preview"
	cookieTab    = "nova_preview_tab"
	markWindow   = "nova_preview_mark"
	markTab      = "nova_preview_mark_tab"
)

// Prefix holds the gate's own pages on the preview's origin.
const Prefix = "/.nova-gate/"

const (
	Window = "window" // in a frame of the desktop
	Tab    = "tab"    // in a tab of its own

	NameLocal   = "local"   // the application sees "localhost"
	NameOutside = "outside" // the application sees the name in the browser
)

type RedeemIn struct {
	Grant string `json:"grant"`
	Host  string `json:"host"` // as the browser called it, with the port
	// Desktop tells that a sign-in of NOVA came along. For the border test
	// this is a way across.
	Desktop bool `json:"desktop"`
}

type CheckIn struct {
	Token string `json:"token"`
	Host  string `json:"host"`
}

// Pass is what the gate may do for one browser.
type Pass struct {
	ID    string `json:"id"`
	Token string `json:"token,omitempty"` // only in the answer to redeem
	Port  int    `json:"port"`
	// Address is an inner address, or "" while nothing listens.
	Address string `json:"address"`
	Host    string `json:"host"`    // the only name for requests, with the port
	Desktop string `json:"desktop"` // origin that may show the frame
	Where   string `json:"where"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Kind    string `json:"kind"` // what the program looks like
	// Owner is mixed into the mark of the origin's storage.
	Owner string `json:"owner"`
	// Look lets nothing through that could change something: only requests that
	// read, and no live connections (PRV-03).
	Look bool `json:"look,omitempty"`
	// Border serves the test page instead of an application.
	Border bool   `json:"border,omitempty"`
	Canary string `json:"canary,omitempty"`
}
