package broker

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// This file holds what all operations of releases share, and images: fetching,
// removing, counting. release_build.go builds them, release_trace.go
// understands BuildKit, release_source.go checks the source, release_run.go
// runs containers.
//
// NOVA's tag nova/<app>:<release> decides to whom an image belongs. Labels are
// only for people: every image can bring labels of its own.

const (
	ownImages = "nova/" // before the application's identity
	ownThings = "nova-" // containers, volumes and networks of applications
)

var fingerprint = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func tagOf(app, rel string) string { return ownImages + app + ":" + rel }

func checkIDs(app, rel string) error {
	if !release.IDRule.MatchString(app) {
		return fault.Invalid("app", "This is not the identity of an application.")
	}
	if !release.IDRule.MatchString(rel) {
		return fault.Invalid("release", "This is not the identity of a release.")
	}
	return nil
}

func checkUnit(u release.UnitIn) error {
	if err := checkIDs(u.App, u.Release); err != nil {
		return err
	}
	if !release.EnvRule.MatchString(u.Env) {
		return fault.Invalid("env", "This is not the name of an environment.")
	}
	return nil
}

func checkImage(s string) error {
	if !fingerprint.MatchString(s) {
		return fault.Invalid("image", "An image is named by its fingerprint here.")
	}
	return nil
}

// thingOf is the name of the container of a release in one environment. Only
// the environment may contain a dash, so two units never share a name.
func thingOf(u release.UnitIn) string { return ownThings + u.App + "-" + u.Env + "-" + u.Release }

const onceEnd = "-once"

// releaseOf tells whether a container belongs to a release. Labels alone do
// not prove it, because they come along with an image.
func releaseOf(x body) *api.Release {
	l := x.Config.Labels
	u := release.UnitIn{App: l[api.LabelApp], Env: l[api.LabelEnv], Release: l[api.LabelRelease]}
	if checkUnit(u) != nil || strings.TrimSuffix(x.Name, onceEnd) != thingOf(u) {
		return nil
	}
	return &api.Release{App: u.App, Env: u.Env, Release: u.Release}
}

// ownEngine is the one that runs releases: the first that is installed. One
// that is only stopped is not replaced by another.
func (b *broker) ownEngine(ctx context.Context) (*engine, error) {
	for _, p := range b.places {
		e, state, detail := p.connect(ctx)
		switch state {
		case api.Absent:
			continue
		case api.Works:
			return e, nil
		case api.Old:
			return nil, e.tooOld()
		}
		return nil, unusable(p, state, detail)
	}
	return nil, unusable(b.places[0], api.Absent, "")
}

// turns lets one after the other do what must not happen at the same time.
type turns struct {
	mu sync.Mutex
	m  map[string]*turn
}

type turn struct {
	free  chan struct{}
	users int
}

func (t *turns) take(ctx context.Context, key string) (done func(), err error) {
	t.mu.Lock()
	x := t.m[key]
	if x == nil {
		if t.m == nil {
			t.m = map[string]*turn{}
		}
		x = &turn{free: make(chan struct{}, 1)}
		t.m[key] = x
	}
	x.users++
	t.mu.Unlock()
	leave := func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if x.users--; x.users == 0 {
			delete(t.m, key)
		}
	}
	select {
	case x.free <- struct{}{}:
		return func() { <-x.free; leave() }, nil
	case <-ctx.Done():
		leave()
		return nil, ctx.Err()
	}
}

// ---- Secrets ---------------------------------------------------------------

// addSecret takes the fingerprints of a value, and of its lines, because a log
// shows a key of several lines one by one.
func addSecret(p *redact.Prints, name, v string) {
	p.Add(name, v)
	if strings.Contains(v, "\n") {
		for l := range strings.Lines(v) {
			if l = strings.TrimSpace(l); len(l) >= 8 {
				p.Add(name, l)
			}
		}
	}
}

// hider knows everything that a hand holds.
func hider(h *unit.Hand) *redact.Redactor {
	p := redact.NewPrints()
	if h != nil {
		for _, m := range []map[string]string{h.Env, h.Files} {
			for n, v := range m {
				addSecret(p, n, v)
			}
		}
		for _, v := range h.Hide {
			addSecret(p, "secret", v)
		}
	}
	return redact.New(nil, *p)
}

// hiddenOf are the variables of a container that came from Secrets.
func hiddenOf(x body) map[string]bool {
	out := map[string]bool{}
	for _, n := range strings.Split(x.Config.Labels[api.LabelHidden], ",") {
		if n != "" {
			out[n] = true
		}
	}
	return out
}

// coverNamed covers these variables in the engine's own words. Values that are
// too short for a fingerprint would be seen otherwise.
func coverNamed(v any, hidden map[string]bool) any {
	top, _ := v.(map[string]any)
	config, _ := top["Config"].(map[string]any)
	env, _ := config["Env"].([]any)
	for i, x := range env {
		s, _ := x.(string)
		if n, _, has := strings.Cut(s, "="); has && hidden[n] {
			env[i] = n + "=" + covered
		}
	}
	return v
}

// ---- News ------------------------------------------------------------------

// teller sends News. Every line is cleaned and freed of secrets here, so that
// nothing can go around it.
type teller struct {
	s     *rpc.Stream
	hide  *redact.Redactor
	mu    sync.Mutex
	lines []release.Line
	size  int
	flows map[string]*redact.Stream
	open  []openStep
}

type openStep struct {
	id    string
	since time.Time
}

func newTeller(s *rpc.Stream, hide *redact.Redactor) *teller {
	return &teller{s: s, hide: hide, flows: map[string]*redact.Stream{}}
}

// run sends waiting lines now and then until stop is called.
func (t *teller) run(ctx context.Context) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		k := time.NewTicker(200 * time.Millisecond)
		defer k.Stop()
		for {
			select {
			case <-k.C:
				t.mu.Lock()
				err := t.flush()
				t.mu.Unlock()
				if err != nil {
					return // the caller is gone, which also ends his context
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return func() { cancel(); <-done; t.mu.Lock(); defer t.mu.Unlock(); _ = t.flush() }
}

func (t *teller) flush() error {
	if len(t.lines) == 0 {
		return nil
	}
	l := t.lines
	t.lines, t.size = nil, 0
	return t.s.Send(release.News{Lines: l})
}

func (t *teller) send(n release.News) {
	if t.flush() == nil {
		_ = t.s.Send(n)
	}
}

func (t *teller) tell(n release.News) { t.mu.Lock(); defer t.mu.Unlock(); t.send(n) }

func (t *teller) begin(step string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.open = append(t.open, openStep{step, time.Now()})
	t.send(release.News{Begin: step})
}

func (t *teller) line(step, text string, bad bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	key := step + strconv.FormatBool(bad)
	f := t.flows[key]
	if f == nil {
		f = t.hide.Stream()
		t.flows[key] = f
	}
	text, _ = f.Line(logline.Clean(text))
	text, cut := logline.Shorten(text)
	if cut > 0 {
		text += " …"
	}
	t.lines = append(t.lines, release.Line{Step: step, At: time.Now().UTC(), Bad: bad, Text: text})
	if t.size += len(text); len(t.lines) >= 200 || t.size > 256<<10 {
		_ = t.flush()
	}
}

func (t *teller) end(step string, code int, reason string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.close(step, code, reason)
}

func (t *teller) close(step string, code int, reason string) {
	i := slices.IndexFunc(t.open, func(o openStep) bool { return o.id == step })
	if i < 0 {
		return
	}
	ms := time.Since(t.open[i].since).Milliseconds()
	t.open = slices.Delete(t.open, i, i+1)
	t.send(release.News{End: &release.StepEnd{Step: step, Code: code, Reason: reason, Ms: ms}})
}

// abandon ends all steps that still run, and names the first of them.
func (t *teller) abandon(reason string) (first string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for len(t.open) > 0 {
		if first == "" {
			first = t.open[0].id
		}
		t.close(t.open[0].id, -1, reason)
	}
	return first
}

// liner cuts the output of a program into lines. What is longer than a line
// may be is dropped and not continued: a cut could go through a secret.
type liner struct {
	to  func(text string)
	buf []byte
}

const longest = logline.MaxLine + 2048 // Shorten takes the end away again

func (l *liner) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		i := slices.Index(p, '\n')
		part := p
		if i >= 0 {
			part = p[:i]
		}
		l.buf = append(l.buf, part[:min(len(part), longest-len(l.buf))]...)
		if i < 0 {
			break
		}
		l.to(string(l.buf))
		l.buf = l.buf[:0]
		p = p[i+1:]
	}
	return n, nil
}

func (l *liner) flush() {
	if len(l.buf) > 0 {
		l.to(string(l.buf))
		l.buf = l.buf[:0]
	}
}

// ---- Images ----------------------------------------------------------------

type image struct {
	ID       string `json:"Id"`
	RepoTags []string
	Size     int64
	Config   struct {
		User   string
		Labels map[string]string
	}
}

// image reads one by its fingerprint, by NOVA's own tag or by a checked name.
func (e *engine) image(ctx context.Context, name string) (x image, err error) {
	if err = e.read(ctx, "/images/"+name+"/json", nil, &x); err == nil && !fingerprint.MatchString(x.ID) {
		err = errors.New("the engine names no fingerprint")
	}
	return x, err
}

// ofApp tells whether NOVA built or fetched the image for this application.
func (x image) ofApp(app string) bool {
	return slices.ContainsFunc(x.RepoTags, func(t string) bool { return strings.HasPrefix(ownTag(t), ownImages+app+":") })
}

// ownTag writes a tag as NOVA gives it. Podman puts a place before it.
func ownTag(t string) string {
	return strings.TrimPrefix(strings.TrimPrefix(t, "docker.io/"), "localhost/")
}

var imageName = regexp.MustCompile(`^(?:[a-z0-9]+(?:[.-][a-z0-9]+)*(?::[0-9]{1,5})?/)?[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*(?:/[a-z0-9]+(?:(?:\.|_|__|-+)[a-z0-9]+)*)*(?::[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})?(?:@sha256:[0-9a-f]{64})?$`)

// fullName writes a name with its registry and its tag. Nothing but letters,
// digits and single signs between them gets through, so no path can hide here.
func fullName(s string) (string, error) {
	if len(s) > 400 || !imageName.MatchString(s) {
		return "", fault.Invalid("image", "This is not the name of an image.")
	}
	reg, name := guard.ImageName(s)
	if reg == "docker.io" && strings.HasPrefix(name, ownImages) {
		return "", fault.Invalid("image", "This name belongs to NOVA's own images.")
	}
	out := reg + "/" + name
	if _, sum, ok := strings.Cut(s, "@"); ok {
		return out + "@" + sum, nil
	}
	tag := "latest"
	if i := strings.LastIndex(s, ":"); i > strings.LastIndex(s, "/") {
		tag = s[i+1:]
	}
	return out + ":" + tag, nil
}

const fetchStep = "fetch"

// imageFetch gets an image under a name that people write. One that is here
// already is taken as it is: its name may stand for something built here, which
// a stranger's image of the same name must not replace.
func (b *broker) imageFetch(c *ops.Call, in release.FetchImageIn, s *rpc.Stream) error {
	if err := checkIDs(in.App, in.Release); err != nil {
		return err
	}
	name, err := fullName(in.Image)
	if err != nil {
		return err
	}
	if err := origin(name, in.Rules); err != nil {
		return err
	}
	e, err := b.ownEngine(c)
	if err != nil {
		return err
	}
	done, err := b.turns.take(c, "fetch")
	if err != nil {
		return err
	}
	defer done()
	ctx, cancel := context.WithTimeout(c, pullLimit)
	defer cancel()
	t := newTeller(s, hider(nil))
	defer t.run(ctx)()
	t.tell(release.News{Tools: e.tools("")})
	t.begin(fetchStep)
	x, err := e.image(ctx, name)
	here := err == nil
	if absent(err) {
		if err = e.fetch(ctx, name, t); err == nil {
			x, err = e.image(ctx, name)
		}
	} else if here {
		t.line(fetchStep, "This image is on the server already and was not fetched again.", false)
	}
	if err == nil {
		err = e.tag(ctx, x.ID, in.App, in.Release)
	}
	if err != nil {
		reason := "exit"
		switch {
		case c.Err() != nil:
			reason = "stopped"
		case ctx.Err() != nil:
			reason = "time"
		}
		t.end(fetchStep, -1, reason)
		return e.plainly(err)
	}
	if !here {
		// Only NOVA's tag holds it now. Otherwise it would stay for ever, and
		// the name would never lead to a newer image.
		if err := e.drop(ctx, "/images/"+name, nil); err != nil {
			c.Log.Warn("the name of a fetched image was left", "err", err)
		}
	}
	t.end(fetchStep, 0, "")
	t.tell(release.News{Built: &release.Built{Image: x.ID, Bytes: x.Size}})
	return nil
}

// origin asks the guard whether images may come from there.
func origin(name string, r api.Rules) error {
	body, _ := json.Marshal(map[string]string{"Image": name})
	for _, f := range guard.Check(body, guard.Facts{Policy: r.Policy, Production: r.Production}) {
		if (f.Rule == guard.Origin || f.Rule == guard.NoFingerprint) && f.Others == guard.Refused {
			return fault.New(403, "CTR-GUARD-REFUSED", "The guard does not allow this image.", "An administrator can look at the reasons and change the rules.").With("findings", []guard.Finding{f})
		}
	}
	return nil
}

func (e *engine) tools(builder string) []release.Runtime {
	l := []release.Runtime{{Lang: strings.ToLower(e.name), Version: e.version}}
	if builder != "" {
		l = append(l, release.Runtime{Lang: "builder", Version: builder})
	}
	return l
}

func (e *engine) tag(ctx context.Context, id, app, rel string) error {
	return e.post(ctx, "/images/"+id+"/tag", url.Values{"repo": {ownImages + app}, "tag": {rel}})
}

func (e *engine) fetch(ctx context.Context, name string, t *teller) error {
	failed := func(detail string) error {
		return fault.New(502, "DEP-FETCH", "The image could not be fetched.", "Check its name, and whether it can be read without signing in.").WithDetail(t.hide.Text(detail)).With("image", name)
	}
	res, err := e.send(ctx, http.MethodPost, "/images/create", url.Values{"fromImage": {name}})
	var r *refusal
	if errors.As(err, &r) {
		return failed(r.message)
	} else if err != nil {
		return err
	}
	defer res.Body.Close()
	var l layers
	d := json.NewDecoder(res.Body)
	last, said := time.Now(), ""
	progress := func() {
		if s := l.step(); s.Total > 0 {
			if n := megabytes(s.Done) + " of " + megabytes(s.Total) + " MB"; n != said {
				said = n
				t.line(fetchStep, n, false)
			}
		}
	}
	for {
		var m pulled
		if err := d.Decode(&m); errors.Is(err, io.EOF) {
			progress()
			return nil
		} else if ctx.Err() != nil {
			return ctx.Err()
		} else if err != nil {
			return failed(err.Error())
		}
		if m.Error != "" {
			return failed(m.Error)
		}
		if l.add(m); time.Since(last) > 2*time.Second {
			last = time.Now()
			progress()
		}
	}
}

func megabytes(n int64) string { return strconv.FormatInt((n+1<<19)>>20, 10) }

// imageRemove takes NOVA's tag away. The engine then removes the image itself
// if nothing else holds it, so an image of somebody else always stays.
func (b *broker) imageRemove(c *ops.Call, in release.ImageRemoveIn) (out nothing, err error) {
	if err := checkIDs(in.App, in.Release); err != nil {
		return out, err
	}
	if err := checkImage(in.Image); err != nil {
		return out, err
	}
	e, err := b.ownEngine(c)
	if err != nil {
		return out, err
	}
	// No container of this application begins between the look and the removal.
	done, err := b.turns.take(c, "app:"+in.App)
	if err != nil {
		return out, err
	}
	defer done()
	tag := tagOf(in.App, in.Release)
	x, err := e.image(c, tag)
	if absent(err) {
		return out, nil // a removal that was cut off can be repeated
	} else if err != nil {
		return out, e.plainly(err)
	}
	if x.ID != in.Image {
		return out, fault.New(409, "DEP-IMAGE-OTHER", "This release has another image now.", "Look at the list again and repeat the action.")
	}
	used := fault.New(409, "DEP-IMAGE-USED", "This image is used by a container.", "Stop the release in every environment first.")
	var l []struct {
		ImageID string
		Names   []string
		Labels  map[string]string
	}
	if err := e.read(c, "/containers/json", url.Values{"all": {"1"}}, &l); err != nil {
		return out, e.plainly(err)
	}
	for _, y := range l {
		if y.ImageID == x.ID || y.Labels[api.LabelApp] == in.App && y.Labels[api.LabelRelease] == in.Release && y.Labels[api.LabelEnv] != "" {
			if len(y.Names) > 0 {
				used = used.With("container", strings.TrimPrefix(y.Names[0], "/"))
			}
			return out, used
		}
	}
	err = e.drop(c, "/images/"+tag, nil)
	var r *refusal
	if errors.As(err, &r) && r.status == http.StatusConflict {
		return out, used.WithDetail(r.message)
	}
	if absent(err) {
		return out, nil
	}
	return out, e.plainly(err)
}

// slowly reads what the engine has to count first.
func (e *engine) slowly(ctx context.Context, path string, q url.Values, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	res, err := e.send(ctx, http.MethodGet, path, q)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	return json.NewDecoder(io.LimitReader(res.Body, maxBody)).Decode(out)
}

// imageUsage counts what removing one release frees: only what no other image
// on this server shares. Two releases that share layers with each other free
// more together. Total counts the largest shared part once, so it is the least
// that the application takes. The builder's store belongs to all applications
// and is not in here.
func (b *broker) imageUsage(c *ops.Call, in release.AppIn) (out release.Usage, err error) {
	out.Releases, out.Kept = map[string]int64{}, map[string]int64{}
	if in.App != "" && !release.IDRule.MatchString(in.App) {
		return out, fault.Invalid("app", "This is not the identity of an application.")
	}
	e, err := b.ownEngine(c)
	if err != nil {
		return out, err
	}
	var l []struct {
		RepoTags         []string
		Size, SharedSize int64
	}
	if err := e.slowly(c, "/images/json", url.Values{"shared-size": {"1"}}, &l); err != nil {
		return out, e.plainly(err)
	}
	shared := map[string]int64{}
	for _, x := range l {
		common := min(max(x.SharedSize, 0), x.Size) // -1: this engine does not count it
		first := true
		for _, t := range x.RepoTags {
			t, ok := strings.CutPrefix(ownTag(t), ownImages)
			app, rel, _ := strings.Cut(t, ":")
			if !ok || checkIDs(app, rel) != nil || in.App != "" && app != in.App {
				continue
			}
			shared[app] = max(shared[app], common)
			out.Releases[rel] = 0
			if len(x.RepoTags) == 1 { // a second name would keep it
				out.Releases[rel] = x.Size - common
			}
			if first {
				out.Total += x.Size - common
				first = false
			}
		}
	}
	for _, n := range shared {
		out.Total += n
	}
	type vol struct {
		Labels    map[string]string
		UsageData *struct{ Size int64 }
	}
	var df struct {
		Volumes     []vol
		VolumeUsage struct{ Items []vol } // since version 1.52
	}
	if err := e.slowly(c, "/system/df", url.Values{"type": {"volume"}, "verbose": {"1"}}, &df); err != nil {
		return out, e.plainly(err)
	}
	for _, v := range append(df.Volumes, df.VolumeUsage.Items...) {
		if a := v.Labels[api.LabelApp]; a != "" && (in.App == "" || a == in.App) && v.UsageData != nil {
			out.Kept[v.Labels[api.LabelEnv]] += max(v.UsageData.Size, 0)
		}
	}
	var i struct{ DockerRootDir string }
	if err := e.read(c, "/info", nil, &i); err != nil {
		return out, e.plainly(err)
	}
	var st syscall.Statfs_t
	if i.DockerRootDir != "" && syscall.Statfs(i.DockerRootDir, &st) == nil {
		out.Free = int64(uint64(st.Bavail) * uint64(st.Bsize)) //nolint:unconvert // the types differ between systems
	}
	return out, nil
}
