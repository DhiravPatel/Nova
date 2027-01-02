package core

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/fault"
)

// NewID returns a random identity that is never used again.
func NewID() string {
	b := make([]byte, 15)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return strings.ToLower(base32.StdEncoding.EncodeToString(b))
}

type Data = map[string]any

// Object names the target of a wish or the subject of an event.
type Object struct {
	Kind    string `json:"kind,omitempty"`
	ID      string `json:"id,omitempty"`
	Name    string `json:"name,omitempty"`
	Project string `json:"project,omitempty"`
	// Env names one environment of an application.
	Env string `json:"env,omitempty"`
}

type Person struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Account     string   `json:"account"` // Linux account
	State       string   `json:"state"`
	Roles       []string `json:"-"`
	FullControl bool     `json:"fullControl"` // the account can become root
	// Grants say what the person may do and where. nil means that the roles
	// count on the whole server; see rights.go.
	Grants []Grant `json:"-"`

	// Limit is set while a program acts for the person: a second list that has
	// to allow everything as well. What the person loses, the program loses.
	Limit []Grant `json:"-"`
	// Program is the access token behind a wish, for the records.
	Program *Program `json:"-"`

	// live replaces Grants while a stream is open: a change arrives there.
	live *atomic.Pointer[[]Grant]
}

// Program is an access token as the records name it. It never holds the secret.
type Program struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Session is one signed-in browser.
type Session struct {
	ID             string    `json:"id"`
	PersonID       string    `json:"-"`
	ConfirmedUntil time.Time `json:"confirmedUntil"` // fresh identity check
	// Confirms tells which actions the fresh check covers; nil covers all.
	Confirms func(Action) bool `json:"-"`
	// Once limits the fresh check to a single action.
	Once bool `json:"-"`
	// Program is set if an access token takes the place of a browser. Its
	// rights were chosen with a fresh check, which counts for all of its life
	// (IAM-05: a script performs the same action through the API).
	Program bool `json:"program,omitempty"`
	// Locked sessions reach nothing but the way back (IAM-07).
	Locked bool `json:"-"`
	// Display sessions only show things: no action above the class View
	// (IAM-07, a screen on a wall).
	Display bool `json:"-"`
}

func (s *Session) confirmed(a Action) bool {
	if s.Program {
		return true
	}
	return time.Now().Before(s.ConfirmedUntil) && (s.Confirms == nil || s.Confirms(a))
}

// Meta is what the Front Door knows about a request.
type Meta struct {
	IP     netip.Addr `json:"ip"`
	Agent  string     `json:"agent"`
	Origin string     `json:"origin"` // address in the browser, checked by the Front Door
	Host   string     `json:"host"`
	TLS    bool       `json:"tls"`
	Public bool       `json:"public"`           // not a tunnel or a local address
	Device string     `json:"device,omitempty"` // mark of a browser that signed in before
	// OldCookie is true if the session came on an encrypted way in a cookie
	// without the prefix "__Host-", which another name of the same domain can
	// plant. Only sessions from before the prefix may still use it.
	OldCookie bool `json:"oldCookie,omitempty"`
	// Program is true if the wish carries an access token instead of a cookie.
	Program bool `json:"program,omitempty"`
	// Idle is true for wishes that the page sends by itself. They do not count
	// as activity (IAM-08).
	Idle bool `json:"idle,omitempty"`
	// Live is true for what reaches the page through the live channel. It ends
	// when the screen is locked; a transfer of a file goes on.
	Live bool `json:"live,omitempty"`
}

// Identities is provided by the IAM module.
type Identities interface {
	// Authenticate returns the session and person behind a cookie value.
	Authenticate(ctx context.Context, token string, m Meta) (*Session, *Person, error)
	// Person loads somebody for work without a session, such as a job.
	Person(ctx context.Context, id string) (*Person, error)
	// UseConfirmation ends the fresh check after a critical action.
	UseConfirmation(ctx context.Context, sessionID string) error
}

type Risk int

const (
	View Risk = iota + 1
	Change
	Disrupt
	Destroy
	Critical
)

var riskNames = map[string]Risk{"View": View, "Change": Change, "Disrupt": Disrupt, "Destroy": Destroy, "Critical": Critical}

func (r Risk) String() string {
	for n, v := range riskNames {
		if v == r {
			return n
		}
	}
	return "Unknown"
}

const (
	// SignedIn allows an action to every signed-in person.
	SignedIn = "*signed-in"
	// Public allows an action before the sign-in.
	Public = "*public"
	// Local allows an action only to root on the server console (nova ctl).
	Local = "*local"
)

// Tri overrides a value from the catalogue.
type Tri int

const (
	FromFeature Tri = iota
	Yes
	No
)

// Action describes a wish. Empty fields come from the feature.
type Action struct {
	Name       string
	Feature    string
	Permission string
	Risk       Risk
	Fresh      Tri
	// Sensitive records also a View.
	Sensitive bool
	// Quiet leaves out the audit entry of a Change without weight, such as
	// moving a window.
	Quiet bool
	// NoConfirm is for actions that carry their own confirmation, with a
	// reason in the code beside it.
	NoConfirm bool
	// Finish carries a View through even if the browser leaves, for sign-ins
	// that keep their own record. Changes always are.
	Finish bool
	// Secret answers are not kept for a repeated wish.
	Secret bool
	// Programs tells whether access tokens reach the action. Without a word the
	// line "Through the interface for programs" of the feature decides, and
	// what every signed-in person may do needs the right SignedIn. Yes opens it
	// to every token.
	Programs Tri
	// WhenLocked lets a locked browser use the action (IAM-07).
	WhenLocked bool
	// Trial marks a function that may still change (API-07).
	Trial bool
	// Ends announces the end of a function at least a year ahead (API-07).
	Ends *Ending
	// Timeout of a wish; 30 seconds if empty. Streams have none.
	Timeout time.Duration

	stream bool
}

// Ending says when a function ends and what takes its place.
type Ending struct {
	Version string `json:"version"`         // main version in which it is gone
	After   string `json:"after,omitempty"` // earliest day, as 2028-01-31
	Use     string `json:"use,omitempty"`   // name of the function that replaces it
}

// ForPrograms tells whether an access token can reach the action at all.
func (a Action) ForPrograms() bool {
	if a.Permission == Local || a.Permission == Public && a.Programs != Yes || a.Programs == No {
		return false
	}
	return a.Programs == Yes || catalog.Features[a.Feature].API == "Yes"
}

type Confirm struct {
	Object string `json:"object,omitempty"`
}

// Targeted is implemented by inputs that name an object.
type Targeted interface{ Object() Object }

func errConfirm(a *Action, o Object) *fault.Fault {
	return fault.New(409, "CONFIRM", "This needs your confirmation.", "Read what will happen and confirm.").
		With("action", a.Name).With("risk", a.Risk.String()).With("object", o.Name).With("typed", a.Risk >= Destroy)
}

func errIdentity(a *Action) *fault.Fault {
	return fault.New(403, "IDENTITY", "Show that it is you before this action.", "Use your passkey or code.").With("action", a.Name)
}
