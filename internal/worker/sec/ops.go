// Package sec holds operations that the Session Worker does as one account.
package sec

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
)

const OpHostKeys = "sec.host-keys"

// HostIn names an account at a code host.
type HostIn struct {
	Host string `json:"host"` // github, gitlab or codeberg
	User string `json:"user"`
}

// HostKey is one public key that this account has published there.
type HostKey struct {
	Key         string `json:"key"`
	Kind        string `json:"kind"`
	Fingerprint string `json:"fingerprint"`
}

// hosts is the closed list. All of them publish the keys of an account under
// /name.keys, without a sign-in.
var hosts = map[string]string{"github": "https://github.com", "gitlab": "https://gitlab.com", "codeberg": "https://codeberg.org"}

var userForm = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9._-]{0,98}[A-Za-z0-9_])?$`)

type asker struct {
	hosts  map[string]string
	client *http.Client
}

// Register adds the operations.
func Register(r *ops.Registry) {
	a := asker{hosts: hosts, client: &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 10 * time.Second}}}
	ops.Handle(r, OpHostKeys, func(c *ops.Call, in HostIn) ([]HostKey, error) { return a.keys(c, in) })
	s := newScanner()
	ops.Handle(r, OpScan, s.scan)
	ops.Handle(r, OpScanRights, s.rights)
}

func (a asker) keys(ctx context.Context, in HostIn) ([]HostKey, error) {
	base, ok := a.hosts[in.Host]
	if !ok {
		return nil, fault.Invalid("host", "Choose GitHub, GitLab or Codeberg.")
	}
	if !userForm.MatchString(in.User) || strings.Contains(in.User, "..") {
		return nil, fault.Invalid("user", "Enter the name of the account at the code host.")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+in.User+".keys", nil)
	if err != nil {
		return nil, err
	}
	c := *a.client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := c.Do(req)
	if err != nil {
		return nil, fault.New(502, "SEC-HOST-SILENT", "The code host did not answer.", "Try again later, or paste the key.").WithDetail(err.Error())
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		// Hosts answer a name that does not exist with 404 or with their sign-in.
		return nil, fault.New(404, "SEC-HOST-NOBODY", "The code host shows no keys for this name.", "Check the spelling.").With("field", "user")
	}
	out := []HostKey{}
	lines := bufio.NewScanner(io.LimitReader(res.Body, 1<<20))
	lines.Buffer(nil, 64<<10)
	for lines.Scan() {
		l := strings.TrimSpace(lines.Text())
		if l == "" {
			continue
		}
		k, _, options, _, err := ssh.ParseAuthorizedKey([]byte(l))
		if err != nil || len(options) > 0 {
			return nil, fault.New(502, "SEC-HOST-ODD", "The code host answered something that is not a list of keys.", "Paste the key instead.")
		}
		if out = append(out, HostKey{Key: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k))), Kind: k.Type(), Fingerprint: ssh.FingerprintSHA256(k)}); len(out) == 100 {
			break
		}
	}
	if err := lines.Err(); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return out, nil
}
