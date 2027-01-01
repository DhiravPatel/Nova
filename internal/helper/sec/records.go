package sec

import (
	"context"
	"encoding/json"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/ops"
)

const (
	journalctl = "/usr/bin/journalctl"
	lookBack   = 90 * 24 * time.Hour
	mostLines  = 50_000
	mostUses   = 5_000
)

// Only the SSH server itself writes these: the journal notes the account and
// the program of every line, which no other program can pretend.
var bySSH = []string{"_UID=0", "_COMM=sshd", "+", "_UID=0", "_COMM=sshd-session", "+", "_UID=0", "_COMM=sshd-auth"}

// The name of an account in these lines is whatever a stranger typed, also
// " from 192.0.2.1 port 1 ssh2". Therefore each form is tied to the end of the
// line, where the server itself writes the address.
var (
	accepted = regexp.MustCompile(`^Accepted ([a-z-]+(?:/[a-z]+)?) for (\S+) from ([0-9a-fA-F.:]+) port \d+ ssh2(?:: (\S+) (SHA256:[A-Za-z0-9+/]{43})(?: ID .*)?)?$`)
	failed   = regexp.MustCompile(`^Failed (?:password|keyboard-interactive/pam|keyboard-interactive) for (.*) from ([0-9a-fA-F.:]+) port (\d+) ssh2$`)
	ended    = regexp.MustCompile(`^(?:Connection (?:closed|reset) by|Disconnected from) (?:authenticating|invalid) user (.*) ([0-9a-fA-F.:]+) port (\d+) \[preauth\]$`)
)

type line struct {
	mark string
	at   time.Time
	text string
}

// journal reads lines of the SSH server.
func (h *helper) journal(ctx context.Context, words ...string) ([]line, error) {
	args := append([]string{journalctl, "--output=json", "--output-fields=MESSAGE", "--no-pager", "--quiet", "--lines=" + strconv.Itoa(mostLines)}, words...)
	out, err := h.run(ctx, "", append(args, bySSH...)...)
	// With a filter, journalctl ends with an error if nothing fits.
	if err != nil && strings.TrimSpace(out) == "" && strings.Contains(strings.Join(words, " "), "--grep") && !strings.Contains(strings.ToLower(said("", err)), "fail") {
		return nil, nil
	}
	if err != nil {
		return nil, fault.New(503, "SEC-NO-RECORDS", "The sign-in records of this server could not be read.", "Look at the details.").WithDetail(said(out, err))
	}
	var l []line
	for s := range strings.Lines(out) {
		var x struct {
			Cursor  string `json:"__CURSOR"`
			At      string `json:"__REALTIME_TIMESTAMP"`
			Message any    `json:"MESSAGE"`
		}
		if json.Unmarshal([]byte(s), &x) != nil {
			continue
		}
		n, _ := strconv.ParseInt(x.At, 10, 64)
		text, _ := x.Message.(string) // one with odd characters comes as numbers and is no form of ours
		l = append(l, line{x.Cursor, time.UnixMicro(n).UTC(), text})
	}
	return l, nil
}

func addUse(l []secapi.Use, at time.Time, text string) []secapi.Use {
	m := accepted.FindStringSubmatch(text)
	if m == nil {
		return l
	}
	from, err := netip.ParseAddr(m[3])
	if err != nil {
		return l
	}
	method, _, _ := strings.Cut(m[1], "/")
	u := secapi.Use{Account: m[2], Method: method, Fingerprint: m[5], From: from.Unmap(), Count: 1, First: at, Last: at}
	i := slices.IndexFunc(l, func(o secapi.Use) bool {
		return o.Account == u.Account && o.Method == u.Method && o.Fingerprint == u.Fingerprint && o.From == u.From
	})
	if i < 0 {
		if len(l) >= mostUses {
			return l
		}
		return append(l, u)
	}
	l[i].Count++
	if at.After(l[i].Last) {
		l[i].Last = at
	}
	if at.Before(l[i].First) {
		l[i].First = at
	}
	return l
}

// uses are the successful sign-ins of the last 90 days, and how far back the
// records go.
func (h *helper) uses(ctx context.Context) (l []secapi.Use, since time.Time, err error) {
	from := h.now().Add(-lookBack)
	lines, err := h.journal(ctx, "--since=@"+strconv.FormatInt(from.Unix(), 10), "--grep=^Accepted ")
	if err != nil {
		return nil, since, err
	}
	l = []secapi.Use{}
	for _, x := range lines {
		l = addUse(l, x.at, x.text)
	}
	since = h.now()
	if out, err := h.run(ctx, "", journalctl, "--output=json", "--output-fields=MESSAGE", "--no-pager", "--quiet", "--lines=+1"); err == nil {
		var x struct {
			At string `json:"__REALTIME_TIMESTAMP"`
		}
		if json.Unmarshal([]byte(out), &x) == nil {
			if n, err := strconv.ParseInt(x.At, 10, 64); err == nil {
				since = time.UnixMicro(n).UTC()
			}
		}
	}
	if since.Before(from) {
		since = from
	}
	for _, u := range l {
		if u.First.Before(since) {
			since = u.First
		}
	}
	return l, since.UTC().Truncate(time.Second), nil
}

var markForm = regexp.MustCompile(`^[a-z]=[0-9a-f]+(;[a-z]=[0-9a-f]+)*$`)

// attempts sums up what has happened since a mark.
func (h *helper) attempts(c *ops.Call, in secapi.AttemptsIn) (out secapi.Attempts, err error) {
	out.Failures, out.Uses, out.Mark = []secapi.Failure{}, []secapi.Use{}, in.After
	var words []string
	switch {
	case in.After != "":
		if len(in.After) > 400 || !markForm.MatchString(in.After) {
			return out, fault.Invalid("after", "This mark is not one of the records.")
		}
		words = append(words, "--after-cursor="+in.After)
	case in.Since.IsZero() || h.now().Sub(in.Since) > lookBack:
		return out, fault.Invalid("since", "Choose a time within the last 90 days.")
	default:
		words = append(words, "--since=@"+strconv.FormatInt(in.Since.Unix(), 10))
	}
	l, err := h.journal(c, words...)
	if err != nil {
		return out, err
	}
	out.Cut = len(l) >= mostLines
	out.Failures, out.Uses = count(l)
	if len(l) > 0 {
		out.Mark = l[len(l)-1].mark
	}
	return out, nil
}

// count sums up failures by address. A connection that ends without success
// counts once, and every wrong password counts.
func count(l []line) ([]secapi.Failure, []secapi.Use) {
	uses := []secapi.Use{}
	type origin struct {
		secapi.Failure
		names map[string]bool
	}
	by := map[netip.Addr]*origin{}
	words := map[string]bool{} // connections with a wrong password
	add := func(addr, name string, at time.Time) {
		a, err := netip.ParseAddr(addr)
		if err != nil {
			return
		}
		a = a.Unmap()
		o := by[a]
		if o == nil {
			if len(by) >= 20_000 {
				return
			}
			o = &origin{Failure: secapi.Failure{From: a}, names: map[string]bool{}}
			by[a] = o
		}
		if o.At = append(o.At, at); len(o.At) > 60 {
			o.At = o.At[1:]
		}
		if len(o.names) < 100 {
			o.names[strings.TrimPrefix(name, "invalid user ")] = true
		}
	}
	for _, x := range l {
		if m := failed.FindStringSubmatch(x.text); m != nil {
			words[m[2]+" "+m[3]] = true
			add(m[2], m[1], x.at)
		} else if m := ended.FindStringSubmatch(x.text); m != nil {
			if !words[m[2]+" "+m[3]] {
				add(m[2], m[1], x.at)
			}
		} else {
			uses = addUse(uses, x.at, x.text)
		}
	}
	out := []secapi.Failure{}
	for _, o := range by {
		o.Accounts = len(o.names)
		out = append(out, o.Failure)
	}
	slices.SortFunc(out, func(a, b secapi.Failure) int { return a.From.Compare(b.From) })
	return out, uses
}
