package edt

import (
	"bytes"
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

// HealthIn asks how a service of the system is doing.
type HealthIn struct {
	Service string `json:"service"`
	// Hosts are names of sites that it should answer for.
	Hosts []string `json:"hosts"`
}

// Health is seen from outside, without any right on the service.
type Health struct {
	Active   string `json:"active"`
	Restarts int    `json:"restarts"`
	// Ports on which something of this server listens.
	Ports []int `json:"ports"`
	// Answers are the codes of the sites, 0 for none.
	Answers map[string]int `json:"answers"`
}

// Worse compares with an earlier look and names what is wrong now.
func (h Health) Worse(now Health) string {
	if h.Active == "active" && now.Active != "active" {
		return "The service is no longer running."
	}
	if now.Restarts > h.Restarts {
		return "The service started again by itself."
	}
	for _, p := range h.Ports {
		if !slices.Contains(now.Ports, p) {
			return "Nothing answers on port " + strconv.Itoa(p) + " any more."
		}
	}
	for at, was := range h.Answers {
		if is := now.Answers[at]; was > 0 && was < 500 && (is == 0 || is >= 500) {
			if is == 0 {
				return at + " does not answer any more."
			}
			return at + " answers with the error " + strconv.Itoa(is) + "."
		}
	}
	return ""
}

var serviceRule = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_.\\@-]{0,200}\.service$`)

func health(ctx context.Context, in HealthIn) (Health, error) {
	out := Health{Ports: []int{}, Answers: map[string]int{}}
	if !serviceRule.MatchString(in.Service) || len(in.Hosts) > 5 {
		return out, fault.Invalid("service", "This service does not exist.")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", "--property=ActiveState,NRestarts", "--", in.Service).Output()
	if err != nil {
		return out, fault.New(503, "EDT-NO-SYSTEMD", "The state of this service cannot be read.", "Look at it in Services.").WithDetail(err.Error())
	}
	for l := range strings.SplitSeq(string(b), "\n") {
		if v, ok := strings.CutPrefix(l, "ActiveState="); ok {
			out.Active = v
		} else if v, ok := strings.CutPrefix(l, "NRestarts="); ok {
			out.Restarts, _ = strconv.Atoi(v)
		}
	}
	// Ports of short-lived programs come and go, so only the usual ones below
	// 1024 count, and those of databases.
	out.Ports = listening(func(p int) bool { return p < 1024 || p == 3306 || p == 5432 || p == 6379 || p == 8080 || p == 8443 })
	for _, p := range []int{80, 443} {
		if !slices.Contains(out.Ports, p) {
			continue
		}
		for _, h := range append([]string{"localhost"}, in.Hosts...) {
			scheme := map[int]string{80: "http://", 443: "https://"}[p]
			out.Answers[scheme+h] = answers(ctx, scheme, h, p)
		}
	}
	return out, nil
}

// answers asks this server itself for a site. The name decides only which site
// is meant; nothing outside is ever asked.
func answers(ctx context.Context, scheme, host string, port int) int {
	t := &http.Transport{DisableKeepAlives: true, TLSClientConfig: &tls.Config{InsecureSkipVerify: true, ServerName: host}, //nolint:gosec // it is this computer, and only the code of the answer is used
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		}}
	c := http.Client{Transport: t, Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, scheme+host+"/", nil)
	if err != nil {
		return 0
	}
	r.Header.Set("User-Agent", "NOVA")
	a, err := c.Do(r)
	if err != nil {
		return 0
	}
	a.Body.Close()
	return a.StatusCode
}

func listening(want func(int) bool) []int {
	out := []int{}
	for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		b, _ := os.ReadFile(f)
		for l := range bytes.Lines(b) {
			w := strings.Fields(string(l))
			if len(w) < 4 || w[3] != "0A" {
				continue
			}
			_, hex, _ := strings.Cut(w[1], ":")
			n, err := strconv.ParseUint(hex, 16, 16)
			if p := int(n); err == nil && want(p) && !slices.Contains(out, p) {
				out = append(out, p)
			}
		}
	}
	slices.Sort(out)
	return out
}
