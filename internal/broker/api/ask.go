package api

import (
	"slices"

	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/fault"
)

// Ask applies the verdicts about an existing container to a person. It returns
// what was allowed only because of a reason or an exception, for the record.
//
// The broker decides with it. Core asks it earlier as well, so that a person
// sees the question before a job begins; that answer opens nothing.
// mark is guard.Mark of the findings, which cannot be taken from a copy.
func Ask(l []guard.Finding, mark string, in ActIn) ([]guard.Finding, error) {
	refused, asks := guard.Stops(l, in.Admin, true)
	if slices.Contains(in.Except, mark) {
		return append(refused, asks...), nil
	}
	if len(refused) > 0 {
		return nil, fault.New(403, "CTR-GUARD-REFUSED", "The guard does not allow this container to run.", "An administrator can look at the reasons and allow it.").With("findings", refused)
	}
	critical := slices.ContainsFunc(asks, func(f guard.Finding) bool { return f.Critical })
	if critical || len(asks) > 0 && !in.Reason {
		return nil, fault.New(409, "CTR-GUARD-ASKS", "This container has rights over the server.", "Read what it may do, and give a reason if it shall run.").With("findings", asks).With("critical", critical)
	}
	return append([]guard.Finding{}, asks...), nil
}
