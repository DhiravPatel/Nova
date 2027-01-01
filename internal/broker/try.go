package broker

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Trying a health check before it is set (CTR-25). It runs inside of the
// container, exactly as the engine will run it: what a browser sees can differ.

const maxTries = 20

func (b *broker) try(c *ops.Call, in api.TryIn, s *rpc.Stream) error {
	if in.Times < 1 || in.Times > maxTries {
		return fault.Invalid("times", "Choose from 1 to 20 runs.")
	}
	if err := checkCheck(&in.Check); err != nil {
		return err
	}
	if in.Check.Kind == api.CheckNone || in.Check.Kind == api.CheckImage {
		return fault.Invalid("check", "Choose a check that can be tried.")
	}
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return err
	}
	x, _, err := e.changeable(c, in.Ref)
	if err != nil {
		return err
	}
	if x.State.Status != "running" {
		return fault.New(409, "CTR-NOT-RUNNING", "A check can only be tried in a running container.", "Start it first.")
	}
	hide := redact.New(nil, *secrets(x))
	line, limit := checkLine(in.Check), time.Duration(in.Check.TimeoutSec)*time.Second
	last, good := api.TryStep{}, 0
	for n := 1; n <= in.Times; n++ {
		last = e.probe(c, in.ID, line, limit)
		if c.Err() != nil {
			return c.Err()
		}
		if last.N = n; last.Good {
			good++
		}
		last.Output = hide.Text(last.Output)
		if err := s.Send(last); err != nil {
			return err
		}
		if last.Why == "no-shell" {
			break
		}
	}
	end := api.TryStep{N: good, Good: good == in.Times, Over: true, Why: last.Why}
	if good == 0 && end.Why == "" {
		e.diagnose(c, in.ID, in.Check, &end)
		end.Output, end.To = hide.Text(end.Output), hide.Text(end.To)
	}
	return s.Send(end)
}

// probe runs one line with the shell of the container.
func (e *engine) probe(ctx context.Context, id, line string, limit time.Duration) (t api.TryStep) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	out := &tail{most: 2000}
	begin := time.Now()
	err := e.exec(ctx, id, recipe.Command{Argv: []string{"/bin/sh", "-c", line}}, nil, out)
	t.TookMs, t.Output = time.Since(begin).Milliseconds(), strings.ToValidUTF8(strings.TrimSpace(string(out.b)), "")
	var x *exitError
	var r *refusal
	switch {
	case err == nil:
		t.Good = true
	case errors.Is(err, context.DeadlineExceeded):
		t.Code, t.Why = -1, "slow"
	case errors.As(err, &x):
		t.Code = x.code
		t.Output = strings.TrimSpace(t.Output + "\n" + x.said)
		switch {
		case strings.Contains(t.Output, "/bin/sh") && (strings.Contains(t.Output, "no such file") || strings.Contains(t.Output, "not found") && strings.Contains(t.Output, "exec")):
			t.Why = "no-shell"
		case x.code == 127, x.code == 126:
			t.Why = "no-tool"
		}
	case errors.As(err, &r):
		t.Code, t.Output = -1, short(r.message)
		if strings.Contains(r.message, "/bin/sh") {
			t.Why = "no-shell"
		}
	default:
		t.Code, t.Output = -1, "the engine did not answer"
	}
	return t
}

var (
	statusLine = regexp.MustCompile(`(?m)^\s*HTTP/[0-9.]+ ([1-5][0-9]{2})`)
	leadsTo    = regexp.MustCompile(`(?mi)^\s*location:\s*(\S{1,500})`)
)

// diagnose looks for the reason why a check never passes although people can
// use the service: a redirect, another host name, another port.
func (e *engine) diagnose(ctx context.Context, id string, c api.PlanCheck, t *api.TryStep) {
	if c.Kind == api.CheckPort {
		t.Why = "refused"
		return
	}
	if c.Kind != api.CheckWeb {
		return
	}
	u := "'http://127.0.0.1:" + strconv.Itoa(c.Port) + c.Path + "'"
	p := e.probe(ctx, id, "if command -v curl >/dev/null 2>&1; then curl -sS -D - -o /dev/null --max-time 5 "+u+" 2>&1; else wget -S -T 5 -O /dev/null "+u+" 2>&1; fi", 8*time.Second)
	if m := statusLine.FindStringSubmatch(p.Output); m != nil {
		t.Status, _ = strconv.Atoi(m[1])
	}
	if m := leadsTo.FindStringSubmatch(p.Output); m != nil {
		t.To = m[1]
	}
	low := strings.ToLower(p.Output)
	switch {
	case t.To != "":
		t.Why = "redirect"
	case t.Status == 400 || t.Status == 403 || t.Status == 404 || t.Status == 421:
		t.Why = "host" // many programs answer only to their public name
	case t.Status > 0:
		t.Why = "status"
	case strings.Contains(low, "refused"):
		t.Why = "refused"
	case strings.Contains(low, "wget: not found") || strings.Contains(low, "wget: command not found"):
		t.Why = "no-tool"
	case p.Why != "":
		t.Why = p.Why
	}
	if t.Output == "" {
		t.Output = p.Output
	}
}
