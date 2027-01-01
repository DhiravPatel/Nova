package core

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"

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

	// live replaces Grants while a stream is open: a change arrives there.
	live *atomic.Pointer[[]Grant]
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
}

func (s *Session) confirmed(a Action) bool {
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
	// Timeout of a wish; 30 seconds if empty. Streams have none.
	Timeout time.Duration

	stream bool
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
