package git

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

// Connections with code hosts (GIT-02): the smallest question that shows
// whether an access works, and the approval page of a host.

type TestIn struct {
	Address string `json:"address"`
	Write   bool   `json:"write"`
	Access  Access `json:"access"`
}

type TestOut struct {
	Address  Address `json:"address"`
	Branches int     `json:"branches"`
	// CanWrite: the host would accept commits with this access.
	CanWrite bool `json:"canWrite"`
}

// Test asks for the branches of one repository, and whether writing would be
// allowed. Nothing is stored at the host.
func (m *Module) Test(ctx context.Context, in TestIn) (TestOut, error) {
	out := TestOut{}
	at, err := ParseAddress(in.Address)
	if err != nil {
		return out, err
	}
	at.secret = ""
	out.Address = at
	ask := func(dir string, args ...string) (answer, error) {
		door, env, err := m.door(at, in.Access)
		if err != nil {
			return answer{}, err
		}
		a, err := m.run(ctx, call{dir: dir, args: args, env: env, own: door.own() || in.Access.Key != "", conf: door.conf, limit: time.Minute, still: 30 * time.Second})
		door.end(err == nil && a.code == 0)
		if err == nil && a.code != 0 {
			if err = door.refused(a.msg); err == nil {
				err = say(a.msg)
			}
		}
		return a, err
	}
	a, err := ask("/", "ls-remote", "--heads", "--", at.URL)
	if err != nil {
		return out, err
	}
	out.Branches = strings.Count(string(a.out), "\n")
	// A trial of sending, with a commit that exists only here. The host says
	// whether it would take it before anything is sent.
	dir, err := os.MkdirTemp(m.scratch(), "test-")
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(dir)
	if _, err := m.must(ctx, call{dir: dir, args: []string{"init", "--quiet", "--template="}}); err != nil {
		return out, err
	}
	who, _ := Author{"NOVA", "nova@localhost.invalid"}.env()
	tree, err := m.must(ctx, call{dir: dir, args: []string{"hash-object", "-w", "-t", "tree", "--stdin"}, stdin: strings.NewReader("")})
	if err != nil {
		return out, err
	}
	id, err := m.must(ctx, call{dir: dir, args: []string{"commit-tree", strings.TrimSpace(string(tree)), "-m", "test"}, env: who})
	if err != nil {
		return out, err
	}
	_, err = ask(dir, "push", "--dry-run", "--porcelain", "--no-signed", "--", at.URL, strings.TrimSpace(string(id))+":refs/heads/nova-access-test")
	out.CanWrite = err == nil
	if in.Write && err != nil {
		return out, fault.New(403, "GIT-NO-WRITE", "The access works, but it may only read.", "Allow writing at the host, or choose “Read” here.").With("host", at.Host).WithDetail(fault.From(err).Detail)
	}
	return out, nil
}

// ---- Approval at the host -------------------------------------------------------

// The host shows a page where the person approves, and this server asks now and
// then whether it was done (RFC 8628). No secret of an application is needed,
// and the page never has to reach this server.

type ApproveIn struct {
	Host   string `json:"host"`
	Kind   string `json:"kind"`   // github or gitlab
	Client string `json:"client"` // public number of the application at the host
	Write  bool   `json:"write"`
	CA     string `json:"ca,omitempty"`
	Code   string `json:"code,omitempty"`  // of a request that was begun
	Renew  string `json:"renew,omitempty"` // in exchange for a new token
}

type ApproveOut struct {
	State string `json:"state"` // open, waiting, slower, done, refused
	// For the person.
	Shown string `json:"shown,omitempty"`
	Page  string `json:"page,omitempty"`
	// For Core only.
	Code    string `json:"code,omitempty"`
	Every   int    `json:"every,omitempty"` // seconds
	Ends    int    `json:"ends,omitempty"`  // seconds from now
	Token   string `json:"token,omitempty"`
	Renew   string `json:"renew,omitempty"`
	Expires int    `json:"expires,omitempty"` // seconds; 0 never
}

type device struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
	AccessToken     string `json:"access_token"`
	RefreshToken    string `json:"refresh_token"`
	Error           string `json:"error"`
}

func (m *Module) Approve(ctx context.Context, in ApproveIn) (ApproveOut, error) {
	out := ApproveOut{}
	if !hostRule.MatchString(in.Host) {
		return out, fault.Invalid("host", "This is not the name of a host.")
	}
	if in.Client == "" || len(in.Client) > 200 || strings.ContainsAny(in.Client, " \r\n\x00") {
		return out, fault.Invalid("client", "Enter the client ID that the host shows for the application.")
	}
	begin, token, scope := "", "", ""
	switch in.Kind {
	case "github":
		begin, token, scope = "/login/device/code", "/login/oauth/access_token", "repo" //nolint:gosec // paths at the host, no token
	case "gitlab":
		begin, token, scope = "/oauth/authorize_device", "/oauth/token", "read_repository" //nolint:gosec // paths at the host, no token
		if in.Write {
			scope = "write_repository"
		}
	default:
		return out, fault.Invalid("kind", "Only GitHub and GitLab have such an approval page.")
	}
	form := url.Values{"client_id": {in.Client}}
	to := token
	switch {
	case in.Renew != "":
		form.Set("grant_type", "refresh_token")
		form.Set("refresh_token", in.Renew)
	case in.Code != "":
		form.Set("grant_type", "urn:ietf:params:oauth:grant-type:device_code")
		form.Set("device_code", in.Code)
	default:
		to = begin
		form.Set("scope", scope)
	}
	d, err := m.post(ctx, "https://"+in.Host+to, form, in.CA)
	if err != nil {
		return out, err
	}
	switch {
	case d.AccessToken != "":
		return ApproveOut{State: "done", Token: d.AccessToken, Renew: d.RefreshToken, Expires: d.ExpiresIn}, nil
	case d.Error == "authorization_pending":
		out.State = "waiting"
	case d.Error == "slow_down":
		out.State = "slower"
	case d.Error == "access_denied", d.Error == "expired_token":
		out.State = "refused"
	case d.Error != "" || in.Code != "" || in.Renew != "":
		return out, fault.New(409, "GIT-NO-APPROVAL", "“"+in.Host+"” does not accept this application.", "Look at its client ID, and whether approval with a code (“device flow”) is switched on there.").WithDetail(clean(d.Error))
	default:
		page, err := url.Parse(d.VerificationURI)
		if err != nil || page.Scheme != "https" || !strings.EqualFold(page.Host, in.Host) || d.DeviceCode == "" || d.UserCode == "" {
			return out, fault.New(502, "GIT-NO-APPROVAL", "The answer of “"+in.Host+"” cannot be used.", "Use a key or a token instead.")
		}
		return ApproveOut{State: "open", Shown: clean(d.UserCode), Page: page.String(), Code: d.DeviceCode, Every: min(max(d.Interval, 5), 60), Ends: min(max(d.ExpiresIn, 60), 1800)}, nil
	}
	return out, nil
}

func (m *Module) post(ctx context.Context, to string, form url.Values, ca string) (device, error) {
	var d device
	host := strings.TrimPrefix(to, "https://")
	host, _, _ = strings.Cut(host, "/")
	conf := &tls.Config{MinVersion: tls.VersionTLS12}
	if ca != "" {
		if conf.RootCAs = x509.NewCertPool(); !conf.RootCAs.AppendCertsFromPEM([]byte(ca)) {
			return d, fault.Invalid("ca", "This is not a certificate.")
		}
	}
	c := http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSClientConfig: conf, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("the host leads elsewhere") }}
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, to, strings.NewReader(form.Encode()))
	if err != nil {
		return d, err
	}
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept", "application/json")
	r.Header.Set("User-Agent", "NOVA")
	a, err := c.Do(r)
	if err != nil {
		var u *url.Error
		if errors.As(err, &u) {
			err = u.Err // without the address, which holds nothing secret but is long
		}
		return d, fault.New(502, "GIT-NETWORK", "The connection to “"+host+"” failed.", "Try again in a moment.").WithDetail(clean(err.Error()))
	}
	defer a.Body.Close()
	b, err := io.ReadAll(io.LimitReader(a.Body, 64<<10))
	if err != nil || json.Unmarshal(b, &d) != nil {
		return d, fault.New(502, "GIT-NO-APPROVAL", "“"+host+"” has no approval with a code.", "Use a key or a token instead.")
	}
	return d, nil
}
