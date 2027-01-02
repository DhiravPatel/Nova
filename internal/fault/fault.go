// Package fault is the one form of error that people see: what happened, what
// about my work, what can I do, and a number to look it up.
package fault

import (
	"context"
	"errors"
	"net/http"

	"github.com/nova-desktop/nova/internal/catalog"
)

type Fault struct {
	Code    string         `json:"code"`
	Status  int            `json:"status"`
	Message string         `json:"message"`
	Work    string         `json:"work,omitempty"`
	Next    string         `json:"next,omitempty"`
	Detail  string         `json:"detail,omitempty"`
	Data    map[string]any `json:"data,omitempty"`
}

func (f *Fault) Error() string {
	if f.Detail != "" {
		return f.Code + ": " + f.Message + " (" + f.Detail + ")"
	}
	return f.Code + ": " + f.Message
}

// Spec returns an error of the specification with its fixed wording.
func Spec(code string) *Fault {
	e, ok := catalog.Errors[code]
	if !ok {
		return New(500, code, "Something went wrong that NOVA has no description for.", "Open the details and report the number.")
	}
	return &Fault{Code: code, Status: http.StatusConflict, Message: e.Says, Next: e.Next}
}

func New(status int, code, message, next string) *Fault {
	return &Fault{Code: code, Status: status, Message: message, Next: next}
}

func Invalid(field, message string) *Fault {
	return New(422, "INVALID", message, "Correct the value and try again.").With("field", field)
}

// NotFound is also the answer for objects a person may not see.
func NotFound() *Fault {
	return New(404, "NOT-FOUND", "This does not exist, or you do not have access to it.", "Check the name, or ask an administrator.")
}

func Forbidden(permission string) *Fault {
	return New(403, "NO-PERMISSION", "Your role does not allow this.", "Ask an administrator for access.").With("permission", permission)
}

func SignedOut() *Fault {
	return New(401, "SIGNED-OUT", "You are signed out.", "Sign in again. Typed text is kept.")
}

func Unsupported(what string) *Fault {
	return New(501, "UNSUPPORTED", what+" is not available on this system.", "Use a supported Linux server.")
}

func Unavailable(part string) *Fault {
	return New(503, "PART-UNAVAILABLE", part+" does not answer right now.", "Try again in a few seconds. Your projects keep running.")
}

// CoreAway is Unavailable for Core itself. What only follows the state of the
// server is asked again by the page as soon as Core is back.
func CoreAway() *Fault { return Unavailable("NOVA's core").With("part", "core") }

func (f *Fault) clone() *Fault {
	n := *f
	n.Data = make(map[string]any, len(f.Data)+1)
	for k, v := range f.Data {
		n.Data[k] = v
	}
	return &n
}

func (f *Fault) With(key string, value any) *Fault { n := f.clone(); n.Data[key] = value; return n }
func (f *Fault) WithDetail(d string) *Fault        { n := f.clone(); n.Detail = d; return n }
func (f *Fault) WithWork(w string) *Fault          { n := f.clone(); n.Work = w; return n }
func (f *Fault) WithStatus(s int) *Fault           { n := f.clone(); n.Status = s; return n }

// Is lets errors.Is compare by code.
func (f *Fault) Is(target error) bool {
	t, ok := target.(*Fault)
	return ok && t.Code == f.Code
}

// From turns any error into a fault. Unknown errors do not show their text as
// the message; it is only available as a detail.
func From(err error) *Fault {
	if err == nil {
		return nil
	}
	var f *Fault
	if errors.As(err, &f) {
		return f
	}
	if errors.Is(err, context.Canceled) {
		return New(499, "STOPPED", "This was stopped.", "Start it again when you need it.")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return New(504, "TOO-SLOW", "This took too long and was stopped.", "Try again. If it happens repeatedly, look at the load of the server.")
	}
	return New(500, "INTERNAL", "Something went wrong and the cause is not known.", "Try again, and open the details if it stays.").WithDetail(err.Error())
}
