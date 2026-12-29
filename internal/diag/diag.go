// Package diag looks at the way from a browser to NOVA, link by link in the
// order of a request, and only reads. It serves both the page "Connection" and
// `nova doctor`, which also works when NOVA itself does not.
package diag

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/modules/prv/ports"
	"github.com/nova-desktop/nova/internal/paths"
)

type State string

const (
	OK      State = "ok"
	Warn    State = "warn"
	Broken  State = "broken"
	Unknown State = "unknown"
)

// Link is one part of the chain. Finding is a short fixed mark; the words for
// it belong to the page and to the command.
type Link struct {
	ID      string         `json:"id"`
	State   State          `json:"state"`
	Finding string         `json:"finding"`
	Data    map[string]any `json:"data"`
}

// First returns the first broken link and how many there are.
func First(list []Link) (first *Link, broken int) {
	for i := range list {
		if list[i].State == Broken {
			if broken++; first == nil {
				first = &list[i]
			}
		}
	}
	return first, broken
}

// Port is where the Front Door listens.
func Port() int {
	if n, err := strconv.Atoi(os.Getenv("NOVA_PORT")); err == nil && n > 0 && n < 65536 {
		return n
	}
	return 8443
}

// PreviewPort is where the Preview Gate listens.
func PreviewPort() int {
	if n, err := strconv.Atoi(os.Getenv("NOVA_PREVIEW_PORT")); err == nil && n > 0 && n < 65536 {
		return n
	}
	return 8444
}

type check func(context.Context) Link

// Run tests everything side by side. sshPort is the port that the person uses;
// address is what they typed into the browser, or "".
func Run(ctx context.Context, d paths.Dirs, sshPort int, address string) []Link {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	list := []check{}
	if address != "" {
		list = append(list, func(context.Context) Link { return Address(address, Port()) })
	}
	list = append(list,
		func(ctx context.Context) Link { return sshDoor(ctx, sshPort) },
		func(context.Context) Link { return forwarding("/etc/ssh/sshd_config") },
		func(ctx context.Context) Link { return frontDoor(ctx, Port()) },
		func(ctx context.Context) Link { return parts(ctx, d) },
		func(context.Context) Link { return disk(d.State) },
		func(ctx context.Context) Link { return clock(ctx) },
	)
	out := make([]Link, len(list))
	var wg sync.WaitGroup
	for i, fn := range list {
		wg.Go(func() {
			out[i] = fn(ctx)
			if out[i].Data == nil {
				out[i].Data = map[string]any{}
			}
		})
	}
	wg.Wait()
	return out
}

// Address judges what was typed. It opens nothing.
func Address(s string, port int) Link {
	l := Link{ID: "address", State: Broken, Data: map[string]any{"port": port}}
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || len(s) > 300 {
		l.Finding = "not-an-address"
		return l
	}
	h := strings.ToLower(u.Hostname())
	local := h == "localhost" || net.ParseIP(h).IsLoopback()
	switch {
	case !local:
		l.Finding = "not-local" // NOVA is only reached through the tunnel
	case u.Scheme == "https":
		l.Finding = "https"
	case u.Scheme != "http":
		l.Finding = "not-an-address"
	case u.Port() == "":
		l.Finding = "port-missing"
	case h != "localhost":
		l.State, l.Finding = Warn, "number"
	default:
		l.State, l.Finding = OK, "fits"
	}
	return l
}

func dial(ctx context.Context, network, addr string) error {
	d := net.Dialer{Timeout: 3 * time.Second}
	c, err := d.DialContext(ctx, network, addr)
	if err == nil {
		c.Close()
	}
	return err
}

// closed: this process may not use the network at all. Core has none.
func closed(err error) bool {
	return errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES)
}

// table is replaced in tests.
var table = ports.Table

// listens asks the kernel whether something waits at an inner address.
func listens(port int) (yes, known bool) {
	l, err := table()
	if err != nil {
		return false, false
	}
	return slices.ContainsFunc(l, func(x ports.Listener) bool {
		return x.Port == port && (x.Address.IsUnspecified() || x.Address.Unmap().IsLoopback())
	}), true
}

func sshDoor(ctx context.Context, port int) Link {
	l := Link{ID: "ssh", State: OK, Finding: "answers", Data: map[string]any{"port": port}}
	if err := dial(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); err != nil {
		if yes, _ := listens(port); yes && closed(err) {
			return l
		}
		l.State, l.Finding = Warn, "silent"
	}
	return l
}

func frontDoor(ctx context.Context, port int) Link {
	l := Link{ID: "front-door", State: Broken, Data: map[string]any{"port": port}}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/api/v1/hello", nil)
	if err != nil {
		l.Finding = "silent"
		return l
	}
	c := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := c.Do(req)
	switch {
	case errors.Is(err, syscall.ECONNREFUSED):
		l.Finding = "refused"
		return l
	case closed(err):
		// Core cannot call the front door. Its question came in through it,
		// or from the console; then the kernel's list has to do.
		switch yes, known := listens(port); {
		case !known:
			l.State, l.Finding = Unknown, "no-right"
		case yes:
			l.State, l.Finding = OK, "answers"
		default:
			l.Finding = "refused"
		}
		return l
	case err != nil:
		l.Finding = "silent"
		return l
	}
	defer r.Body.Close()
	var h struct{ Version string }
	if json.NewDecoder(http.MaxBytesReader(nil, r.Body, 10000)).Decode(&h) != nil || r.StatusCode != 200 || h.Version == "" {
		// Either something else listens there, or Core is away.
		l.Finding = "wrong-answer"
		return l
	}
	l.State, l.Finding = OK, "answers"
	return l
}

func parts(ctx context.Context, d paths.Dirs) Link {
	l := Link{ID: "parts", State: OK, Finding: "answer", Data: map[string]any{}}
	missing := []string{}
	for _, p := range []struct{ name, sock string }{{"core", d.CoreSocket()}, {"helper", d.HelperSocket()}, {"broker", d.BrokerSocket()}} {
		err := dial(ctx, "unix", p.sock)
		if errors.Is(err, os.ErrPermission) {
			l.State, l.Finding = Unknown, "no-right"
			continue
		}
		if err != nil {
			missing = append(missing, p.name)
		}
	}
	if len(missing) > 0 {
		l.State, l.Finding, l.Data["missing"] = Broken, "missing", missing
	}
	return l
}

func disk(dir string) Link {
	l := Link{ID: "disk", State: OK, Finding: "space", Data: map[string]any{}}
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil || s.Blocks == 0 {
		l.State, l.Finding = Unknown, "unknown"
		return l
	}
	free := uint64(s.Bavail) * uint64(s.Bsize)
	l.Data["free"] = free
	switch {
	case free < 50<<20:
		l.State, l.Finding = Broken, "full"
	case free < 500<<20:
		l.State, l.Finding = Warn, "nearly-full"
	}
	return l
}

// forwarding looks for a rule of the SSH server that forbids tunnels. As in
// sshd, the first value counts. Rules for single accounts ("Match") are not
// judged.
func forwarding(file string) Link {
	l := Link{ID: "forwarding", State: OK, Finding: "allowed"}
	v, err := readForwarding(file, 0)
	switch {
	case err != nil:
		l.State, l.Finding = Unknown, "unknown"
	case v == "no" || v == "remote":
		l.State, l.Finding = Broken, "forbidden"
	}
	return l
}

func readForwarding(name string, depth int) (value string, err error) {
	f, err := os.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for s.Scan() {
		w := strings.FieldsFunc(s.Text(), func(r rune) bool { return r == ' ' || r == '\t' || r == '=' || r == '"' })
		if len(w) < 2 || strings.HasPrefix(w[0], "#") {
			continue
		}
		switch strings.ToLower(w[0]) {
		case "match":
			return "", nil
		case "allowtcpforwarding", "disableforwarding":
			v := strings.ToLower(w[1])
			if strings.EqualFold(w[0], "disableforwarding") {
				if v != "yes" {
					continue
				}
				v = "no"
			}
			return v, nil
		case "include":
			for _, p := range w[1:] {
				if !filepath.IsAbs(p) {
					p = filepath.Join(filepath.Dir(name), p)
				}
				list, _ := filepath.Glob(p)
				for _, x := range list {
					if depth > 4 {
						return "", errors.New("too many includes")
					}
					if v, err := readForwarding(x, depth+1); err != nil || v != "" {
						return v, err
					}
				}
			}
		}
	}
	return "", s.Err()
}
