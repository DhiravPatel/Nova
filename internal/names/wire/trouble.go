package wire

import (
	"context"
	"crypto/tls"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/mholt/acmez/v3/acme"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/names"
)

func proofFault(name, cause, said string) *fault.Fault {
	next := map[string]string{
		closed:    "Open port 80 in the firewall of this server and of the provider, then try again.",
		elsewhere: "Correct the record of the name so that it leads only to this server.",
		redirect:  "Remove the redirect for addresses below /.well-known/acme-challenge/.",
		wrong:     "Another web server or an application answers under this name. Let NOVA's entrance answer it.",
		noName:    "Check the records of the domain at its provider.",
	}[cause]
	if next == "" {
		next = "Look at the details and try again later."
	}
	return fault.New(http.StatusConflict, names.FaultProof, "The control over “"+name+"” could not be proven.", next).
		With("name", name).With("cause", cause).With("said", said)
}

func refusedFault(kind, said string) *fault.Fault {
	return fault.New(http.StatusConflict, names.FaultRefused, "The authority refuses this request.", "Look at the answer of the authority in the details.").
		With("type", kind).With("said", said).WithDetail(said)
}

func awayFault(said string) *fault.Fault {
	return fault.New(http.StatusServiceUnavailable, names.FaultAway, "The certificate authority does not answer properly.", "Try again later. Present certificates stay in use.").
		With("said", said).WithDetail(said)
}

func limitFault(again time.Time, said string) *fault.Fault {
	at := again.UTC().Format(time.RFC3339)
	return fault.New(http.StatusTooManyRequests, names.FaultLimit, "The authority has a limit for requests, and it is reached.", "NOVA tries again after "+at+". Present certificates stay in use.").
		With("again", at).With("said", said).WithDetail(said)
}

func forbidsFault(name string, records []names.CAA, allowed []string, said string) *fault.Fault {
	f := fault.New(http.StatusConflict, names.FaultForbids, "The records of “"+name+"” do not permit this authority.", "Change the CAA record of the domain, or choose the authority that it names.").
		With("name", name).With("said", said)
	if len(records) > 0 {
		f = f.With("records", records)
	}
	if len(allowed) > 0 {
		f = f.With("allowed", allowed)
	}
	return f
}

// problem finds the document of the authority inside of an error.
func problem(err error) (acme.Problem, bool) {
	var p acme.Problem
	if errors.As(err, &p) {
		return p, true
	}
	var q *acme.Problem // an order that failed carries it like this
	if errors.As(err, &q) && q != nil {
		return *q, true
	}
	return p, false
}

// after is how one large authority tells the time in words, besides the header.
var after = regexp.MustCompile(`retry after (\d{4}-\d\d-\d\d[ T]\d\d:\d\d:\d\d)(?: UTC|Z)`)

const (
	againMost = 32 * 24 * time.Hour // no limit of an authority lasts longer than a month
	againElse = time.Hour
)

func again(header time.Time, detail string) time.Time {
	now := time.Now()
	t := header
	if m := after.FindStringSubmatch(detail); m != nil {
		if x, err := time.Parse(time.DateTime, strings.Replace(m[1], "T", " ", 1)); err == nil && x.After(t) {
			t = x
		}
	}
	if t.Before(now) {
		return now.Add(againElse)
	}
	if t.After(now.Add(againMost)) {
		return now.Add(againMost)
	}
	return t
}

// fault turns an error of a conversation into one of the faults of the api.
// name is what was being proven, or "".
func (t *talk) fault(ctx context.Context, err error, name string) error {
	if ctx.Err() != nil && errors.Is(ctx.Err(), context.Canceled) {
		return fault.From(context.Canceled)
	}
	var f *fault.Fault
	if errors.As(err, &f) {
		return f
	}
	status, later := t.line.state()
	p, ok := problem(err)
	if !ok {
		var bad *tls.CertificateVerificationError
		switch {
		case errors.Is(err, errForbidden) || errors.Is(err, errPlain):
			return fault.Invalid("directory", "The authority leads to an address that NOVA does not open.").With("said", err.Error())
		case errors.As(err, &bad):
			return awayFault("its certificate is not trusted: " + printable(bad.Err.Error(), 300))
		case status == http.StatusTooManyRequests:
			return limitFault(again(later, ""), "HTTP 429")
		case ctx.Err() != nil || timedOut(err):
			return awayFault("no answer in time")
		}
		a := awayFault(printable(err.Error(), 300))
		if later.After(time.Now()) {
			a = a.With("again", again(later, "").UTC().Format(time.RFC3339))
		}
		return a
	}
	// Several names can fail for different reasons; the first one is told.
	kind, said := p.Type, p.Detail
	for _, s := range p.Subproblems {
		if s.Type != "" {
			kind = s.Type
			if s.Detail != "" {
				said = s.Detail
			}
			if s.Identifier.Value != "" {
				name = s.Identifier.Value
			}
			break
		}
	}
	kind, said = strings.TrimPrefix(kind, acme.ProblemTypeNamespace), printable(said, 500)
	name = printable(name, 253)
	switch acme.ProblemTypeNamespace + kind {
	case acme.ProblemTypeRateLimited:
		return limitFault(again(later, p.Detail+" "+said), said)
	case acme.ProblemTypeCAA:
		return forbidsFault(name, nil, nil, said)
	case acme.ProblemTypeDNS:
		return proofFault(name, noName, said)
	case acme.ProblemTypeConnection:
		return proofFault(name, closed, said)
	case acme.ProblemTypeTLS:
		return proofFault(name, redirect, said) // encryption only comes into it after a redirect
	case acme.ProblemTypeIncorrectResponse:
		return proofFault(name, wrong, said)
	case acme.ProblemTypeUnauthorized:
		if name == "" {
			return refusedFault(kind, said) // the account, not a proof
		}
		if strings.Contains(said, "from https://") {
			return proofFault(name, redirect, said)
		}
		return proofFault(name, wrong, said)
	case acme.ProblemTypeServerInternal:
		return awayFault(said)
	case acme.ProblemTypeUserActionRequired:
		return refusedFault(kind, said).With("terms", printable(p.Instance, 500))
	}
	if p.Status >= 500 {
		return awayFault(said)
	}
	if name != "" && t.proving {
		return proofFault(name, unknown, said)
	}
	return refusedFault(printable(kind, 60), said)
}
