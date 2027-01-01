package wire

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/entrance"
)

const (
	openTime = 5 * time.Second
	hopsMax  = 4
)

// token is a file name and comes from the authority, so nothing but the
// characters of RFC 8555 is let through.
var token = regexp.MustCompile(`^[A-Za-z0-9_-]{16,256}$`)

// proofs is the folder from which the web server shows proofs.
type proofs struct{ root string }

func (p proofs) dir() string { return strings.Trim(entrance.ProofPath, "/") }

// open makes the folders below the root. The web server runs under another
// account, so modes are set and do not depend on the mask of this process.
func (p proofs) open() (*os.Root, error) {
	r, err := os.OpenRoot(p.root)
	if err != nil {
		return nil, err
	}
	at := ""
	for part := range strings.SplitSeq(p.dir(), "/") {
		at = strings.TrimPrefix(at+"/"+part, "/")
		if err := r.Mkdir(at, 0o755); err != nil && !errors.Is(err, os.ErrExist) {
			r.Close()
			return nil, err
		}
		if err := r.Chmod(at, 0o755); err != nil {
			r.Close()
			return nil, err
		}
	}
	return r, nil
}

// put shows a proof until remove is called.
func (p proofs) put(name, text string) (remove func(), err error) {
	if !token.MatchString(name) {
		return nil, errors.New("the token has characters that are not permitted")
	}
	r, err := p.open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	path := p.dir() + "/" + name
	f, err := r.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Chmod(0o644), f.Close()); err != nil {
		_ = r.Remove(path)
		return nil, err
	}
	return func() {
		if r, err := os.OpenRoot(p.root); err == nil {
			_ = r.Remove(path)
			r.Close()
		}
	}, nil
}

// sweep removes what a crash has left. It runs before the first wish, when no
// proof can be in use.
func (p proofs) sweep() error {
	r, err := p.open()
	if err != nil {
		return err
	}
	defer r.Close()
	d, err := r.Open(p.dir())
	if err != nil {
		return err
	}
	defer d.Close()
	l, err := d.Readdirnames(-1)
	for _, n := range l {
		err = errors.Join(err, r.RemoveAll(p.dir()+"/"+n))
	}
	return err
}

func random() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Causes of names.FaultProof.
const (
	closed    = "closed"
	elsewhere = "elsewhere"
	redirect  = "redirect"
	wrong     = "wrong"
	noName    = "dns"
	unknown   = "unknown"
)

// miss says why a proof was not seen.
type miss struct{ cause, said string }

// fetchProof opens the proof as an authority does: over port 80, and it follows
// redirects as long as they stay with the names of the order. But it always
// connects to the address at, wherever a redirect points.
func (p *Part) fetchProof(ctx context.Context, at netip.Addr, name, path, want string, order []string) *miss {
	ctx, cancel := context.WithTimeout(ctx, openTime)
	defer cancel()
	c := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: &http.Transport{
			DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10,
			DialContext: func(ctx context.Context, _, to string) (net.Conn, error) {
				_, port, _ := net.SplitHostPort(to)
				if port == "80" {
					port = p.webPort
				}
				var d net.Dialer
				return d.DialContext(ctx, "tcp", net.JoinHostPort(at.String(), port))
			},
			// Authorities do not check it here either: a new address has none yet.
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // see above; the text of the proof is compared
		},
	}
	host := name
	if x, err := netip.ParseAddr(name); err == nil && x.Is6() {
		host = "[" + name + "]"
	}
	u := &url.URL{Scheme: "http", Host: host, Path: path}
	for range hopsMax {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		if err != nil {
			return &miss{redirect, printable(u.String(), 300)}
		}
		req.Header.Set("User-Agent", "NOVA")
		res, err := c.Do(req)
		if err != nil {
			var op *net.OpError
			if u.Scheme == "https" {
				return &miss{redirect, u.Hostname() + " by https: " + dialled(err)}
			}
			if errors.As(err, &op) && op.Op != "dial" || !errors.As(err, &op) && ctx.Err() == nil {
				return &miss{wrong, "something answers, but no web server"}
			}
			return &miss{closed, dialled(err)}
		}
		b, _ := io.ReadAll(io.LimitReader(res.Body, int64(len(want))+64))
		res.Body.Close()
		if res.StatusCode >= 300 && res.StatusCode < 400 && res.Header.Get("Location") != "" {
			next, err := u.Parse(res.Header.Get("Location"))
			said := printable(res.Header.Get("Location"), 300)
			if err != nil || next.Scheme != "http" && next.Scheme != "https" || next.Port() != "" && next.Port() != "80" && next.Port() != "443" ||
				!slices.Contains(order, strings.ToLower(next.Hostname())) {
				return &miss{redirect, said}
			}
			u = next
			continue
		}
		if res.StatusCode == http.StatusOK && strings.TrimSpace(string(b)) == want {
			return nil
		}
		if res.StatusCode != http.StatusOK {
			return &miss{wrong, "HTTP " + res.Status[:min(len(res.Status), 3)]}
		}
		return &miss{wrong, "another text"}
	}
	return &miss{redirect, "too many redirects"}
}

func dialled(err error) string {
	if timedOut(err) || errors.Is(err, context.DeadlineExceeded) {
		return "no answer in time"
	}
	var op *net.OpError
	if errors.As(err, &op) {
		return printable(op.Err.Error(), 200)
	}
	return "no connection"
}
