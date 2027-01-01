package broker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
)

// Versions of the engine's interface that NOVA knows, as 1.x. Docker Engine 25
// speaks 1.44; Podman offers 1.41.
const (
	oldest = 41
	newest = 52

	patience = 20 * time.Second // CTR-03-E1
	maxBody  = 32 << 20
)

// place is an engine that may exist on this server.
type place struct {
	kind, name, socket string
	programs           []string
}

type broker struct {
	places []place
	config string // settings file of Docker, only read
	turns  turns  // of releases
}

func here() *broker {
	b := &broker{config: "/etc/docker/daemon.json", places: []place{
		{api.Docker, "Docker", "/run/docker.sock", []string{"/usr/bin/dockerd", "/usr/sbin/dockerd", "/usr/local/bin/dockerd", "/snap/bin/docker"}},
		{api.Podman, "Podman", "/run/podman/podman.sock", []string{"/usr/bin/podman", "/usr/local/bin/podman"}},
	}}
	if s := os.Getenv("NOVA_ENGINE_SOCKET"); s != "" && os.Getenv("NOVA_DEV_ROOT") != "" {
		b.places[0].socket = s // development on a computer without an engine
	}
	return b
}

// engine is one connection with an agreed version.
type engine struct {
	place
	c       *http.Client
	version string // of the engine
	minor   int
	podman  bool
	old     bool
}

type versionBody struct {
	Version, ApiVersion, MinAPIVersion string //nolint:revive // the engine's spelling
	Components                         []struct{ Name, Version string }
}

func (b *broker) place(kind string) (place, error) {
	for _, p := range b.places {
		if p.kind == kind {
			return p, nil
		}
	}
	return place{}, fault.Invalid("engine", "Choose one of the engines that were found.")
}

// open connects and agrees on the version. This happens for every operation,
// because the engine may have been exchanged since the last one.
func (b *broker) open(ctx context.Context, kind string) (*engine, error) {
	p, err := b.place(kind)
	if err != nil {
		return nil, err
	}
	e, state, detail := p.connect(ctx)
	if state != api.Works && state != api.Old {
		return nil, unusable(p, state, detail)
	}
	return e, nil
}

func unusable(p place, state, detail string) error {
	f := fault.New(503, "CTR-ENGINE-"+strings.ToUpper(state), p.name+" cannot be used right now.", "Open the page of the container engine to see why.")
	switch state {
	case api.Stopped:
		f = fault.Spec("CTR-01-E1")
		f.Message = p.name + " is installed but not running."
	case api.Silent:
		f = fault.Spec("CTR-03-E1")
		f.Message = p.name + " has not answered for " + strconv.Itoa(int(patience.Seconds())) + " seconds."
	case api.Absent:
		f = fault.New(404, "CTR-NO-ENGINE", "No container engine is installed on this server.", "Install Docker or Podman to use containers.")
	case api.Denied:
		f = fault.New(403, "CTR-DENIED", "NOVA's engine broker may not open "+p.name+".", "Its account needs the group that owns the engine's socket.")
	}
	return f.WithStatus(503).With("engine", p.kind).With("state", state).WithDetail(detail)
}

func (p place) connect(ctx context.Context) (e *engine, state, detail string) {
	e = &engine{place: p}
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", p.socket)
	}
	// One connection after the other, none is kept: an operation is short.
	e.c = &http.Client{Transport: &http.Transport{DialContext: dial, DisableCompression: true, IdleConnTimeout: time.Second, MaxResponseHeaderBytes: 64 << 10},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var v versionBody
	if err := e.read(ctx, "/version", nil, &v); err != nil {
		return nil, p.why(err), err.Error()
	}
	e.version = v.Version
	for _, c := range v.Components {
		e.podman = e.podman || strings.HasPrefix(c.Name, "Podman")
	}
	most, least := minorOf(v.ApiVersion), minorOf(v.MinAPIVersion)
	e.minor = min(most, newest)
	switch {
	case most < oldest:
		return nil, api.TooOld, v.ApiVersion
	case least > newest:
		return nil, api.TooNew, v.MinAPIVersion
	}
	major, _, _ := strings.Cut(strings.TrimPrefix(v.Version, "v"), ".")
	n, _ := strconv.Atoi(major)
	if e.old = !e.podman && n < 25 || e.podman && n < 5; e.old {
		return e, api.Old, v.Version
	}
	return e, api.Works, ""
}

func (p place) why(err error) string {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return api.Denied
	case errors.Is(err, fs.ErrNotExist), errors.Is(err, syscall.ECONNREFUSED):
		for _, f := range p.programs {
			if _, err := os.Stat(f); err == nil {
				return api.Stopped
			}
		}
		if errors.Is(err, syscall.ECONNREFUSED) {
			return api.Stopped
		}
		return api.Absent
	}
	return api.Silent
}

func minorOf(v string) int {
	major, minor, _ := strings.Cut(v, ".")
	n, err := strconv.Atoi(minor)
	if major != "1" || err != nil {
		return 0
	}
	return n
}

// ---- Requests --------------------------------------------------------------

// refusal is an answer of the engine that is no success.
type refusal struct {
	status  int
	message string
}

func (r *refusal) Error() string { return strconv.Itoa(r.status) + " " + r.message }

// send and carry are, beside the open line in exec.go, the only places where a
// request leaves NOVA for the engine. path is always put together from fixed words and an identity that valid() checked.
func (e *engine) send(ctx context.Context, method, path string, q url.Values) (*http.Response, error) {
	return e.carry(ctx, method, path, q, "", nil)
}

// carry sends a body as well. Only databases.go and release*.go use it, with
// bodies that are built there.
func (e *engine) carry(ctx context.Context, method, path string, q url.Values, kind string, body io.Reader) (*http.Response, error) {
	u := url.URL{Scheme: "http", Host: "engine", Path: path, RawQuery: q.Encode()}
	if e.minor != 0 {
		u.Path = "/v1." + strconv.Itoa(e.minor) + path
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", kind)
	}
	if l := loginOf(ctx); l != "" { // for a registry (registries.go)
		req.Header.Set("X-Registry-Auth", l)
	}
	res, err := e.c.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 && res.StatusCode != http.StatusNotModified {
		defer res.Body.Close()
		var m struct{ Message string }
		b, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		_ = json.Unmarshal(b, &m)
		return nil, &refusal{res.StatusCode, m.Message}
	}
	return res, nil
}

func (e *engine) read(ctx context.Context, path string, q url.Values, out any) error {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	res, err := e.send(ctx, http.MethodGet, path, q)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return err
	}
	if len(b) > maxBody {
		return errors.New("the answer of the engine is too large")
	}
	return json.Unmarshal(b, out)
}

// post waits for the engine as long as ctx allows; stopping takes time.
func (e *engine) post(ctx context.Context, path string, q url.Values) error {
	res, err := e.send(ctx, http.MethodPost, path, q)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, maxBody))
	return res.Body.Close()
}

// plainly turns an error of the engine into one for people.
func (e *engine) plainly(err error) error {
	var f *fault.Fault
	var r *refusal
	switch {
	case err == nil || errors.As(err, &f):
		return err
	case errors.As(err, &r) && r.status == http.StatusNotFound:
		f = fault.Spec("CTR-06-E1").WithStatus(404)
		f.Message, f.Next = "This container was removed meanwhile.", "Look for its successor in the list."
		return f
	case errors.As(err, &r):
		return fault.New(502, "CTR-ENGINE-REFUSED", e.name+" did not carry this out.", "Read the engine's own words in the details.").WithDetail(r.message)
	case errors.Is(err, context.Canceled):
		return err
	}
	return unusable(e.place, e.why(err), err.Error())
}

var identity = regexp.MustCompile(`^[0-9a-f]{64}$`)

func valid(id string) error {
	if !identity.MatchString(id) {
		return fault.Invalid("id", "This is not the identity of a container.")
	}
	return nil
}

// ---- Looking at the engines ------------------------------------------------

type nothing struct{}

func (b *broker) look(c *ops.Call, _ nothing) ([]api.Engine, error) {
	out := []api.Engine{}
	first := ""
	for _, p := range b.places {
		e, state, detail := p.connect(c)
		x := api.Engine{Kind: p.kind, Name: p.name, State: state, Detail: detail, Weak: []string{}, Missing: []string{}}
		real, err := filepath.EvalSymlinks(p.socket)
		if err == nil && real == first {
			x.State = api.TwoNames
		}
		if e != nil && x.State != api.TwoNames {
			first = real
			x.Version, x.API = e.version, "1."+strconv.Itoa(e.minor)
			if e.podman {
				x.Name = "Podman"
			}
			if err := b.examine(c, e, &x); err != nil {
				return nil, e.plainly(err)
			}
		}
		out = append(out, x)
	}
	return out, nil
}

// examine notes weaknesses that existed before NOVA.
func (b *broker) examine(ctx context.Context, e *engine, x *api.Engine) error {
	var i struct {
		Driver, LoggingDriver string
		LiveRestoreEnabled    bool
		SecurityOptions       []string
		Warnings              []string
		RegistryConfig        *struct {
			IndexConfigs map[string]struct{ Secure bool }
		}
	}
	if err := e.read(ctx, "/info", nil, &i); err != nil {
		return err
	}
	x.LogDriver, x.Storage = i.LoggingDriver, i.Driver
	options := strings.Join(i.SecurityOptions, "\n")
	x.Rootless = strings.Contains(options, "name=rootless")
	weak := func(on bool, code string) {
		if on {
			x.Weak = append(x.Weak, code)
		}
	}
	// The file of settings can be read by everybody on most servers.
	var file struct {
		Hosts   []string          `json:"hosts"`
		LogOpts map[string]string `json:"log-opts"`
	}
	if !e.podman {
		if raw, err := os.ReadFile(b.config); err == nil {
			_ = json.Unmarshal(raw, &file)
		}
	}
	open := strings.Contains(strings.Join(i.Warnings, "\n"), "API is accessible on")
	for _, h := range file.Hosts {
		open = open || strings.HasPrefix(h, "tcp://")
	}
	weak(open, "open-network")
	weak(!e.podman && !i.LiveRestoreEnabled, "no-live-restore")
	weak(i.LoggingDriver == "json-file" && file.LogOpts["max-size"] == "", "no-log-limit")
	weak(!strings.Contains(options, "name=seccomp"), "no-filter")
	if i.RegistryConfig != nil {
		insecure := false
		for _, r := range i.RegistryConfig.IndexConfigs {
			insecure = insecure || !r.Secure
		}
		weak(insecure, "insecure-registry")
	}
	if e.podman {
		x.Missing = append(x.Missing, "live-restore")
	}
	return nil
}
