package cloud

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/alr/sender"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// The only places that access data are sent to.
var bases = map[string]string{
	Hetzner: "https://api.hetzner.cloud/v1",
	Ocean:   "https://api.digitalocean.com/v2",
	AWS:     "https://ec2.{region}.amazonaws.com/",
}

const (
	answerMost = 4 << 20
	mostRules  = 500
	mostGroups = 20
	askTime    = 20 * time.Second
)

// guard is one provider, opened for one question.
type guard interface {
	// read returns the groups of this machine.
	read(ctx context.Context) (Wall, error)
	// set replaces the rules that let something in.
	set(ctx context.Context, group string, rules []Rule) error
	// own replaces a shared group of this machine by a new one with its rules.
	own(ctx context.Context, group, name string) error
}

var (
	numberRule = regexp.MustCompile(`^[0-9]{1,20}$`)
	machine    = regexp.MustCompile(`^i-[0-9a-f]{8,20}$`)
	regionRule = regexp.MustCompile(`^[a-z]{2,4}(-[a-z]{2,12}){1,3}-[0-9]{1,2}$`)
	tokenRule  = regexp.MustCompile(`^[A-Za-z0-9_./+=-]{16,256}$`)
	keyRule    = regexp.MustCompile(`^[A-Z0-9]{16,128}$`)
	groupRule  = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	nameRule   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,60}$`)
	codeRule   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,80}$`)
)

// Check looks at the form of access data, here and in Core before they are kept.
func (x Access) Check() error {
	switch x.Provider {
	case Hetzner, Ocean:
		if !tokenRule.MatchString(x.Token) {
			return fault.Invalid("token", "This is not a token of the provider.")
		}
		if x.Key != "" || x.Secret != "" {
			return fault.Invalid("key", "This provider uses a token.")
		}
		if !numberRule.MatchString(x.Server) {
			return fault.Invalid("server", "Enter the number of this server at the provider.")
		}
	case AWS:
		if !keyRule.MatchString(x.Key) {
			return fault.Invalid("key", "This is not the ID of an access key.")
		}
		if !tokenRule.MatchString(x.Secret) || x.Token != "" {
			return fault.Invalid("secret", "This is not a secret access key.")
		}
		if !regionRule.MatchString(x.Region) {
			return fault.Invalid("region", "This is not a region.")
		}
		if !machine.MatchString(x.Server) {
			return fault.Invalid("server", "Enter the ID of this instance. It begins with i-.")
		}
	default:
		return fault.Invalid("provider", "NOVA cannot link this provider.")
	}
	return nil
}

func (a *asker) open(x Access) (guard, error) {
	if err := x.Check(); err != nil {
		return nil, err
	}
	w := web{c: a.client, base: strings.Replace(a.base[x.Provider], "{region}", x.Region, 1), token: x.Token}
	switch x.Provider {
	case Hetzner:
		return &hetzner{web: w, server: x.Server}, nil
	case Ocean:
		return &ocean{web: w, server: x.Server}, nil
	}
	if strings.HasPrefix(x.Region, "cn-") {
		w.base = strings.Replace(w.base, "amazonaws.com", "amazonaws.com.cn", 1)
	}
	return &amazon{web: w, access: x, now: time.Now}, nil
}

// client never follows an answer to another place and never reaches this
// machine or its private networks.
func client() *http.Client {
	return &http.Client{Timeout: askTime, Transport: &http.Transport{DialContext: sender.Dialer(false).DialContext, TLSHandshakeTimeout: 10 * time.Second,
		MaxResponseHeaderBytes: 64 << 10, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// Handlers are the operations for the sender.
func Handlers() map[string]rpc.Handler {
	return (&asker{service: service, base: bases, client: client()}).handlers()
}

func (a *asker) handlers() map[string]rpc.Handler {
	return map[string]rpc.Handler{
		OpSelf: on(a.Self), OpWall: on(a.wall), OpChange: on(a.change), OpOwn: on(a.own), OpNewer: on(a.newer),
	}
}

func on[In, Out any](fn func(context.Context, In) (Out, error)) rpc.Handler {
	return func(ctx context.Context, _ rpc.Peer, r rpc.Request, _ *rpc.Stream) (any, error) {
		var in In
		if err := ops.Decode(r.Params, &in); err != nil {
			// The error of the decoder could repeat a part of the access data.
			return nil, fault.New(400, "CLD-FORM", "This question has a wrong form.", "")
		}
		return fn(ctx, in)
	}
}

func (a *asker) wall(ctx context.Context, x Access) (Wall, error) {
	g, err := a.open(x)
	if err != nil {
		return Wall{}, err
	}
	return look(ctx, g)
}

func look(ctx context.Context, g guard) (Wall, error) {
	w, err := g.read(ctx)
	if err != nil {
		return Wall{}, err
	}
	if len(w.Groups) > mostGroups {
		return Wall{}, odd()
	}
	if w.Groups == nil {
		w.Groups = []Group{}
	}
	for i := range w.Groups {
		r := &w.Groups[i]
		if len(r.Rules) > mostRules {
			return Wall{}, odd()
		}
		r.Name = plainText(r.Name, 100)
		if r.Rules == nil {
			r.Rules = []Rule{}
		}
		for j := range r.Rules {
			r.Rules[j].tidy()
		}
	}
	w.Layers, w.Unseen = append([]string{}, w.Layers...), append([]string{}, w.Unseen...)
	w.Mark = markOf(w.Groups)
	return w, nil
}

func (r *Rule) tidy() {
	r.Note = plainText(r.Note, 200)
	r.Sources, r.Others = append([]netip.Prefix{}, r.Sources...), append([]string{}, r.Others...)
	slices.SortFunc(r.Sources, netip.Prefix.Compare)
	for i := range r.Others {
		r.Others[i] = plainText(r.Others[i], 100)
	}
	slices.Sort(r.Others)
}

func markOf(l []Group) string {
	b, _ := json.Marshal(l)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:12])
}

// Check looks at a rule that a person wants.
func (r Rule) Check() error {
	if r.Proto != "tcp" && r.Proto != "udp" {
		return fault.Invalid("proto", "Choose TCP or UDP.")
	}
	if r.From < 1 || r.To > 65535 || r.From > r.To {
		return fault.Invalid("port", "Choose a port from 1 to 65535.")
	}
	if len(r.Sources) == 0 || len(r.Sources) > 50 || len(r.Others) > 0 {
		return fault.Invalid("from", "Enter 1 to 50 networks.")
	}
	for _, p := range r.Sources {
		if !p.IsValid() || p != p.Masked() || p.Addr().Zone() != "" || p.Addr().Is4In6() {
			return fault.Invalid("from", "This is not a network.")
		}
	}
	return nil
}

func same(a, b Rule) bool {
	a.tidy()
	b.tidy()
	return a.Proto == b.Proto && a.From == b.From && a.To == b.To && a.Note == b.Note && slices.Equal(a.Sources, b.Sources) && slices.Equal(a.Others, b.Others)
}

func (a *asker) change(ctx context.Context, in ChangeIn) (Wall, error) {
	g, err := a.open(in.Access)
	if err != nil {
		return Wall{}, err
	}
	old, err := seen(ctx, g, in.Group, in.Mark)
	if err != nil {
		return Wall{}, err
	}
	if len(in.Rules) > mostRules {
		return Wall{}, fault.Invalid("rules", "These are too many rules.")
	}
	for i := range in.Rules {
		// What exists may stay as it is, whatever it says. New rules are ours.
		if !slices.ContainsFunc(old.Rules, func(r Rule) bool { return same(r, in.Rules[i]) }) {
			if err := in.Rules[i].checkKept(old.Rules); err != nil {
				return Wall{}, err
			}
		}
		in.Rules[i].tidy()
	}
	if err := g.set(ctx, in.Group, in.Rules); err != nil {
		return Wall{}, err
	}
	return look(ctx, g)
}

// checkKept permits a rule that only lost some of its networks, also when it
// has sources that NOVA cannot make itself.
func (r Rule) checkKept(old []Rule) error {
	r.tidy()
	if len(r.Sources)+len(r.Others) > 0 && slices.ContainsFunc(old, func(o Rule) bool {
		o.tidy()
		return o.Proto == r.Proto && o.From == r.From && o.To == r.To && o.Note == r.Note && slices.Equal(o.Others, r.Others) &&
			!slices.ContainsFunc(r.Sources, func(p netip.Prefix) bool { return !slices.Contains(o.Sources, p) })
	}) {
		return nil
	}
	return r.Check()
}

func seen(ctx context.Context, g guard, group, mark string) (Group, error) {
	if !groupRule.MatchString(group) {
		return Group{}, fault.Invalid("group", "This group of rules does not exist.")
	}
	w, err := look(ctx, g)
	if err != nil {
		return Group{}, err
	}
	if w.Mark != mark {
		return Group{}, fault.New(409, "CLD-CHANGED", "Somebody has changed the rules at the provider meanwhile.", "Look at the rules again.")
	}
	i := slices.IndexFunc(w.Groups, func(x Group) bool { return x.ID == group })
	if i < 0 {
		return Group{}, fault.Invalid("group", "This group of rules does not belong to this server.")
	}
	return w.Groups[i], nil
}

func (a *asker) own(ctx context.Context, in OwnIn) (Wall, error) {
	g, err := a.open(in.Access)
	if err != nil {
		return Wall{}, err
	}
	if !nameRule.MatchString(in.Name) {
		return Wall{}, fault.Invalid("name", "Use 2 to 61 small letters, digits and dashes.")
	}
	if _, err := seen(ctx, g, in.Group, in.Mark); err != nil {
		return Wall{}, err
	}
	if err := g.own(ctx, in.Group, in.Name); err != nil {
		return Wall{}, err
	}
	return look(ctx, g)
}

func (a *asker) newer(ctx context.Context, x Access) (None, error) {
	g, err := a.open(x)
	if err != nil {
		return None{}, err
	}
	w, ok := g.(*amazon)
	if !ok {
		return None{}, fault.New(409, "CLD-NOT-HERE", "This provider has no such setting.", "")
	}
	return None{}, w.newer(ctx)
}

// ---- Asking ---------------------------------------------------------------------

func odd() error {
	return fault.New(502, "CLD-ODD", "The provider answered something that NOVA does not understand.", "Look at the rules in the console of the provider.")
}

func denied(what string) error {
	f := fault.New(403, "CLD-DENIED", "The provider does not allow this with the stored access.", "Check the rights of the access at the provider, or link it again.")
	if codeRule.MatchString(what) {
		f = f.With("missing", what).WithDetail(what)
	}
	return f
}

// status turns a refusal into words. Of the answer itself only a code is
// shown, because providers repeat parts of the question.
func status(n int, code, asked string) error {
	detail := strconv.Itoa(n)
	if codeRule.MatchString(code) {
		detail += " " + code
	}
	switch {
	case n == http.StatusUnauthorized || n == http.StatusForbidden:
		return denied(asked)
	case n == http.StatusNotFound:
		return fault.New(404, "CLD-GONE", "The provider does not know this server or this group of rules.", "Check whether the access belongs to the right project at the provider.").WithDetail(detail)
	case n == http.StatusTooManyRequests:
		return fault.New(429, "CLD-BUSY", "The provider takes no more questions at the moment.", "Try again in a few minutes.").WithDetail(detail)
	case n >= 500:
		return fault.New(502, "CLD-SILENT", "The provider has trouble at the moment.", "Try again later.").WithDetail(detail)
	}
	return fault.New(502, "CLD-REFUSED", "The provider has refused this.", "Nothing further was changed. Look at the rules in the console of the provider.").WithDetail(detail)
}

type web struct {
	c     *http.Client
	base  string
	token string
}

func (w web) send(r *http.Request) (int, []byte, error) {
	r.Header.Set("User-Agent", "NOVA")
	a, err := w.c.Do(r) //nolint:gosec // only the addresses of the providers above; the region is checked by regionRule
	if err != nil {
		if errors.Is(r.Context().Err(), context.Canceled) {
			return 0, nil, context.Canceled
		}
		return 0, nil, fault.New(502, "CLD-SILENT", "The provider does not answer.", "Try again later. Nothing is known about the outer firewall until then.")
	}
	defer a.Body.Close()
	b, err := io.ReadAll(io.LimitReader(a.Body, answerMost+1))
	if err != nil || len(b) > answerMost {
		return 0, nil, odd()
	}
	return a.StatusCode, b, nil
}

// json asks one address below the base.
func (w web) json(ctx context.Context, method, path string, body, into any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	r, err := http.NewRequestWithContext(ctx, method, w.base+path, rd)
	if err != nil {
		return odd()
	}
	r.Header.Set("Authorization", "Bearer "+w.token)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	n, b, err := w.send(r)
	if err != nil {
		return err
	}
	if n < 200 || n > 299 {
		var e struct {
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
			ID string `json:"id"`
		}
		_ = json.Unmarshal(b, &e)
		return status(n, cmp.Or(e.Error.Code, e.ID), "")
	}
	if into == nil {
		return nil
	}
	if json.Unmarshal(b, into) != nil {
		return odd()
	}
	return nil
}

// ports reads "80", "8000-9000" and the words for all.
func ports(s string) (from, to int, ok bool) {
	switch s {
	case "any", "all", "0":
		return 1, 65535, true
	}
	a, b, two := strings.Cut(s, "-")
	if !two {
		b = a
	}
	from, e1 := strconv.Atoi(a)
	to, e2 := strconv.Atoi(b)
	return from, to, e1 == nil && e2 == nil && from >= 1 && from <= to && to <= 65535
}

func portText(r Rule) string {
	if r.From == r.To {
		return strconv.Itoa(r.From)
	}
	return fmt.Sprintf("%d-%d", r.From, r.To)
}

// nets reads networks. One that cannot be read makes the whole answer
// unusable, because a rule without it would look narrower than it is.
func nets(l []string) ([]netip.Prefix, error) {
	out := []netip.Prefix{}
	for _, s := range l {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			a, e := netip.ParseAddr(s)
			if e != nil {
				return nil, odd()
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

func texts(l []netip.Prefix) []string {
	out := []string{}
	for _, p := range l {
		out = append(out, p.String())
	}
	return out
}
