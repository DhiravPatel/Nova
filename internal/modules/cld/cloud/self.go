package cloud

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/redact"
)

// where the description service of every provider of the list answers.
const service = "169.254.169.254:80"

const (
	selfTime = 900 * time.Millisecond
	selfMost = 256 << 10
)

var errSilent = errors.New("the description service does not answer")

// asker holds what tests replace.
type asker struct {
	service string // address of the description service
	base    map[string]string
	client  *http.Client
}

// selfClient connects to the description service and nowhere else, whatever
// an answer says.
func (a *asker) selfClient() *http.Client {
	t := &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 16 << 10, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		d := net.Dialer{Timeout: selfTime, Control: func(_, address string, _ syscall.RawConn) error {
			if address != a.service {
				return errSilent
			}
			return nil
		}}
		return d.DialContext(ctx, "tcp4", a.service)
	}}
	return &http.Client{Transport: t, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type selfAsk struct {
	c       *http.Client
	headers map[string]string
}

// get reads one of the fixed paths. found is false for 404.
func (s selfAsk) get(ctx context.Context, path string) (text string, found bool, err error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://169.254.169.254"+path, nil)
	if err != nil {
		return "", false, err
	}
	for k, v := range s.headers {
		r.Header.Set(k, v)
	}
	return s.do(r)
}

func (s selfAsk) do(r *http.Request) (string, bool, error) {
	a, err := s.c.Do(r)
	if err != nil {
		return "", false, errSilent
	}
	defer a.Body.Close()
	b, err := io.ReadAll(io.LimitReader(a.Body, selfMost+1))
	switch {
	case err != nil:
		return "", false, errSilent
	case a.StatusCode == http.StatusNotFound:
		return "", false, nil
	case a.StatusCode != http.StatusOK:
		return "", false, errors.New(a.Status)
	case len(b) > selfMost:
		return "", false, errors.New("the answer is too long")
	}
	return string(b), true, nil
}

var (
	word     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/+-]{0,120}$`)
	roleWord = regexp.MustCompile(`^[A-Za-z0-9+=,.@_-]{1,128}$`)
)

// safe keeps a short word of the provider, or nothing.
func safe(s string) string {
	if s = strings.TrimSpace(s); word.MatchString(s) {
		return s
	}
	return ""
}

func last(s string) string { return safe(s[strings.LastIndexByte(s, '/')+1:]) }

func (o *Self) address(s string, public bool) {
	a, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil || !a.IsValid() || a.IsUnspecified() {
		return
	}
	a = a.Unmap()
	l := &o.Private
	if public {
		l = &o.Public
	}
	if !slices.Contains(*l, a) && len(*l) < 20 {
		*l = append(*l, a)
	}
}

// startup looks for secrets in start-up data and keeps only their kinds.
func (o *Self) startup(text string, known bool) {
	o.StartupKnown = known
	if strings.TrimSpace(text) == "" {
		return
	}
	o.Startup = true
	s := redact.New(nil).Stream()
	for l := range strings.Lines(text) {
		if len(l) > 64<<10 {
			l = l[:64<<10]
		}
		_, kinds := s.Line(strings.TrimRight(l, "\r\n"))
		for _, k := range kinds {
			if !slices.Contains(o.Secrets, k) && len(o.Secrets) < 20 {
				o.Secrets = append(o.Secrets, k)
			}
		}
	}
	slices.Sort(o.Secrets)
}

func silent() error { return fault.Spec("CLD-01-E1").WithStatus(503) }

// Self asks the machine's description service in its protected form.
func (a *asker) Self(ctx context.Context, in SelfIn) (Self, error) {
	o := Self{Provider: in.Provider, Public: []netip.Addr{}, Private: []netip.Addr{}, Groups: []string{}, Scopes: []string{}, Secrets: []string{}, Older: "unknown"}
	ask := map[string]func(context.Context, selfAsk, *Self) error{AWS: selfAWS, Google: selfGoogle, Azure: selfAzure, Hetzner: selfHetzner, Ocean: selfOcean}[in.Provider]
	if ask == nil {
		return o, fault.Invalid("provider", "This provider is not one that NOVA knows.")
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	c := a.selfClient()
	defer c.CloseIdleConnections()
	if err := ask(ctx, selfAsk{c: c, headers: map[string]string{}}, &o); err != nil {
		return o, silent()
	}
	return o, nil
}

func selfAWS(ctx context.Context, s selfAsk, o *Self) error {
	r, err := http.NewRequestWithContext(ctx, http.MethodPut, "http://169.254.169.254/latest/api/token", nil)
	if err != nil {
		return err
	}
	r.Header.Set("X-aws-ec2-metadata-token-ttl-seconds", "60")
	token, found, err := s.do(r)
	if err != nil || !found || token == "" {
		return errSilent
	}
	// The same question without the step before tells whether a website that
	// is tricked could ask it. This path names only the kinds of answers.
	plain, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://169.254.169.254/latest/meta-data/", nil)
	if err != nil {
		return err
	}
	if a, err := s.c.Do(plain); err == nil {
		a.Body.Close()
		switch a.StatusCode {
		case http.StatusOK:
			o.Older = "yes"
		case http.StatusUnauthorized, http.StatusForbidden:
			o.Older = "no"
		}
	}
	s.headers["X-aws-ec2-metadata-token"] = token
	t, found, err := s.get(ctx, "/latest/dynamic/instance-identity/document")
	if err != nil || !found {
		return errSilent
	}
	var d struct {
		ID      string `json:"instanceId"`
		Kind    string `json:"instanceType"`
		Region  string `json:"region"`
		Zone    string `json:"availabilityZone"`
		Private string `json:"privateIp"`
	}
	if json.Unmarshal([]byte(t), &d) != nil {
		return errSilent
	}
	o.ID, o.Kind, o.Region, o.Zone = safe(d.ID), safe(d.Kind), safe(d.Region), safe(d.Zone)
	o.address(d.Private, false)
	if t, found, err := s.get(ctx, "/latest/meta-data/public-ipv4"); err == nil && found {
		o.address(t, true)
	}
	if t, found, err := s.get(ctx, "/latest/meta-data/ipv6"); err == nil && found {
		o.address(t, true)
	}
	if t, found, err := s.get(ctx, "/latest/meta-data/security-groups"); err == nil && found {
		for l := range strings.Lines(t) {
			if l = plainText(l, 255); l != "" && len(o.Groups) < 20 {
				o.Groups = append(o.Groups, l)
			}
		}
	}
	if t, found, err := s.get(ctx, "/latest/meta-data/block-device-mapping/"); err == nil && found {
		for l := range strings.Lines(t) {
			if strings.HasPrefix(l, "ebs") || strings.HasPrefix(l, "root") {
				o.Disks++
			}
		}
	}
	// The list of names; what lies below a name is a key and is never asked.
	if t, found, err := s.get(ctx, "/latest/meta-data/iam/security-credentials/"); err == nil {
		o.RoleKnown = true
		if first, _, _ := strings.Cut(strings.TrimSpace(t), "\n"); found && roleWord.MatchString(first) {
			o.Role = first
		}
	}
	t, _, err = s.get(ctx, "/latest/user-data")
	o.startup(t, err == nil)
	return nil
}

func selfGoogle(ctx context.Context, s selfAsk, o *Self) error {
	s.headers["Metadata-Flavor"] = "Google"
	o.Older = "no" // the header is always demanded
	one := func(p string) string { t, _, _ := s.get(ctx, "/computeMetadata/v1/instance/"+p); return t }
	id, found, err := s.get(ctx, "/computeMetadata/v1/instance/id")
	if err != nil || !found {
		return errSilent
	}
	o.ID, o.Kind, o.Zone = safe(id), last(one("machine-type")), last(one("zone"))
	if i := strings.LastIndexByte(o.Zone, '-'); i > 0 {
		o.Region = o.Zone[:i]
	}
	o.address(one("network-interfaces/0/ip"), false)
	o.address(one("network-interfaces/0/access-configs/0/external-ip"), true)
	var tags []string
	if json.Unmarshal([]byte(one("tags")), &tags) == nil {
		for _, t := range tags[:min(len(tags), 20)] {
			if t = safe(t); t != "" {
				o.Groups = append(o.Groups, t)
			}
		}
	}
	if t, found, err := s.get(ctx, "/computeMetadata/v1/instance/service-accounts/default/email"); err == nil {
		o.RoleKnown = true
		if t = strings.TrimSpace(t); found && roleWord.MatchString(t) {
			o.Role = t
		}
	}
	if o.Role != "" {
		for l := range strings.Lines(one("service-accounts/default/scopes")) {
			if l = last(l); l != "" && len(o.Scopes) < 50 {
				o.Scopes = append(o.Scopes, l)
			}
		}
	}
	all, known := "", true
	for _, p := range []string{"startup-script", "user-data"} {
		t, _, err := s.get(ctx, "/computeMetadata/v1/instance/attributes/"+p)
		known = known && err == nil
		all += t + "\n"
	}
	o.startup(all, known)
	return nil
}

func selfAzure(ctx context.Context, s selfAsk, o *Self) error {
	s.headers["Metadata"] = "true"
	o.Older = "no" // the header is always demanded
	t, found, err := s.get(ctx, "/metadata/instance?api-version=2021-02-01")
	if err != nil || !found {
		return errSilent
	}
	var d struct {
		Compute struct {
			ID       string `json:"vmId"`
			Kind     string `json:"vmSize"`
			Region   string `json:"location"`
			Zone     string `json:"zone"`
			UserData string `json:"userData"`
			Storage  struct {
				Data []struct{} `json:"dataDisks"`
			} `json:"storageProfile"`
		} `json:"compute"`
		Network struct {
			Cards []struct {
				V4 struct {
					Addresses []struct {
						Private string `json:"privateIpAddress"`
						Public  string `json:"publicIpAddress"`
					} `json:"ipAddress"`
				} `json:"ipv4"`
			} `json:"interface"`
		} `json:"network"`
	}
	if json.Unmarshal([]byte(t), &d) != nil || safe(d.Compute.ID) == "" {
		return errSilent
	}
	o.ID, o.Kind, o.Region, o.Zone = safe(d.Compute.ID), safe(d.Compute.Kind), safe(d.Compute.Region), safe(d.Compute.Zone)
	o.Disks = 1 + len(d.Compute.Storage.Data)
	for _, c := range d.Network.Cards {
		for _, a := range c.V4.Addresses {
			o.address(a.Private, false)
			o.address(a.Public, true)
		}
	}
	// Whether the machine has an identity is only told by asking for a key of
	// it. NOVA does not do that, so RoleKnown stays false.
	u, err := base64.StdEncoding.DecodeString(d.Compute.UserData)
	o.startup(string(u), err == nil)
	return nil
}

func selfHetzner(ctx context.Context, s selfAsk, o *Self) error {
	one := func(p string) string { t, _, _ := s.get(ctx, "/hetzner/v1/metadata/"+p); return t }
	id, found, err := s.get(ctx, "/hetzner/v1/metadata/instance-id")
	if err != nil || !found || safe(id) == "" {
		return errSilent
	}
	o.ID, o.Region, o.Zone = safe(id), safe(one("region")), safe(one("availability-zone"))
	o.address(one("public-ipv4"), true)
	o.RoleKnown = true // this provider has no identity for machines
	t, _, err := s.get(ctx, "/hetzner/v1/userdata")
	o.startup(t, err == nil)
	return nil
}

func selfOcean(ctx context.Context, s selfAsk, o *Self) error {
	t, found, err := s.get(ctx, "/metadata/v1.json")
	if err != nil || !found {
		return errSilent
	}
	type address struct {
		IP string `json:"ip_address"`
	}
	type card struct {
		V4 address `json:"ipv4"`
		V6 address `json:"ipv6"`
	}
	var d struct {
		ID     json.Number `json:"droplet_id"`
		Region string      `json:"region"`
		User   string      `json:"user_data"`
		Cards  struct {
			Public  []card `json:"public"`
			Private []card `json:"private"`
		} `json:"interfaces"`
	}
	if json.Unmarshal([]byte(t), &d) != nil || safe(d.ID.String()) == "" {
		return errSilent
	}
	o.ID, o.Region = safe(d.ID.String()), safe(d.Region)
	for _, c := range d.Cards.Public {
		o.address(c.V4.IP, true)
		o.address(c.V6.IP, true)
	}
	for _, c := range d.Cards.Private {
		o.address(c.V4.IP, false)
	}
	o.RoleKnown = true // this provider has no identity for machines
	o.startup(d.User, true)
	return nil
}

// plainText is a short text of a provider in one line without control signs.
func plainText(s string, most int) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || r >= 0x80 && r < 0xa0 || r >= 0x200b && r <= 0x200f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069 {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "?"))), " ")
	if r := []rune(s); len(r) > most {
		s = string(r[:most]) + "…"
	}
	return s
}
