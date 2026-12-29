package broker

import (
	"context"
	"net/url"
	"strconv"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
)

// verbs is everything that this part can do to a container. The value tells
// whether the guard is asked: a container begins or goes on to run.
var verbs = map[string]bool{"start": true, "restart": true, "unpause": true, "stop": false, "pause": false}

const maxTimeout = 600

func (b *broker) act(c *ops.Call, in api.ActIn) (out api.ActOut, err error) {
	out.Findings = []guard.Finding{}
	asked, known := verbs[in.Verb]
	if !known {
		return out, fault.Invalid("verb", "This cannot be done with a container.")
	}
	q, wait := url.Values{}, 10
	if t := in.TimeoutSec; t != nil {
		if *t < 0 || *t > maxTimeout {
			return out, fault.Invalid("timeoutSec", "Choose a time from 0 to 600 seconds.")
		}
		if in.Verb == "stop" || in.Verb == "restart" {
			q.Set("t", strconv.Itoa(*t))
			wait = *t
		}
	}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return out, err
	}
	if e.old {
		f := fault.Spec("CTR-01-E2")
		f.Message, f.Next = "This "+e.name+" version no longer gets security updates.", "Looking works. Upgrade the engine to change containers here."
		return out, f
	}
	x, raw, err := e.same(c, in.Ref)
	if err != nil {
		return out, err
	}
	if t := toolOf(x.Config.Labels); t != "" {
		return out, fault.New(409, "CTR-OTHER-TOOL", "This container is managed by "+t+".", "Change it there, so that two programs do not work against each other.").With("tool", t)
	}
	if asked {
		// The settings of an existing container cannot change between here and
		// the request. Links in its folders can: see the note in guard.Facts.
		l := e.scene(c, in.Rules).judge(x, raw)
		if out.Findings, err = api.Ask(l, guard.Mark(l), in); err != nil {
			return out, err
		}
	}
	if x.Config.StopTimeout != nil && in.TimeoutSec == nil {
		wait = *x.Config.StopTimeout
	}
	// The engine answers when it is done.
	ctx, cancel := context.WithTimeout(c, time.Duration(min(max(wait, 0), maxTimeout)+30)*time.Second)
	defer cancel()
	return out, e.plainly(e.post(ctx, "/containers/"+in.ID+"/"+in.Verb, q))
}
