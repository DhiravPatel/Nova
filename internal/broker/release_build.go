package broker

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/redact"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
)

const (
	prepareStep = "prepare"
	leastBuild  = 64 // MB
)

// Names that frameworks publish to every browser, so their values are none of
// the secrets, whatever they are called.
var published = []string{"NEXT_PUBLIC_", "NUXT_PUBLIC_", "VITE_", "REACT_APP_", "EXPO_PUBLIC_", "GATSBY_", "PUBLIC_", "VUE_APP_"}

func checkBuild(in *release.ImageIn) error {
	if err := checkIDs(in.App, in.Release); err != nil {
		return err
	}
	if err := in.Plan.Check(); err != nil {
		return err
	}
	if in.Plan.Style != release.Container || in.Plan.Method == release.Image {
		return fault.Invalid("method", "There is nothing to build for this application.")
	}
	if in.MemoryMB < leastBuild || in.MemoryMB > 1<<20 {
		return fault.Invalid("memoryMB", "Give a build at least 64 MB.")
	}
	if in.Limit < time.Second || in.Limit > 2*time.Hour {
		return fault.Invalid("limit", "Choose 1 to 120 minutes.")
	}
	size := 0
	for _, n := range sorted(in.Env) {
		v := in.Env[n]
		if size += len(n) + len(v); size > 256<<10 {
			return fault.Invalid("env", "These are too many values for a build.")
		}
		if !release.Variable(n) || strings.ContainsRune(v, 0) || strings.HasPrefix(strings.ToUpper(n), "BUILDKIT_") {
			return fault.Invalid("env", "This name cannot be used in a build: "+n+".")
		}
		// The image keeps build arguments for ever (DEP-R4). Core sends no
		// secrets; this is the second look.
		open := slices.ContainsFunc(published, func(p string) bool { return strings.HasPrefix(n, p) })
		if v != "" && !open && redact.SecretName(n) || redact.New(nil).Text(v) != v {
			return fault.New(422, "DEP-BUILD-SECRET", "The value "+n+" looks like a secret and would stay in the image.", "Give it to the running application instead of the build.").With("name", n)
		}
	}
	return nil
}

// imageBuild builds one image. Nothing of the server is mounted, no right is
// given, and no secret takes part.
//
// Limited: time; memory (see watch); the network is the engine's ordinary one,
// so a step reaches the internet and also the inner addresses of this server
// and its neighbours. Not limited, because the engine offers nothing for it:
// the number of processes, the processor, and the room on the disk.
func (b *broker) imageBuild(c *ops.Call, in release.ImageIn, s *rpc.Stream) error {
	if err := checkBuild(&in); err != nil {
		return err
	}
	e, err := b.ownEngine(c)
	if err != nil {
		return err
	}
	file := in.Plan.File
	if file == "" {
		file = "Dockerfile"
	}
	p, err := receive(s.Reader(), in.Size, in.Plan.Dir, file)
	if err != nil {
		return err
	}
	defer p.Close()
	t := newTeller(s, hider(nil))
	defer t.run(c)()
	t.begin(prepareStep)
	// Two builds wait for each other (CTR-13).
	done, err := b.turns.take(c, "build")
	if err != nil {
		t.abandon("stopped")
		return err
	}
	defer done()
	kit, err := e.buildKit(c)
	if err != nil {
		t.abandon("start")
		return e.plainly(err)
	}
	name, how := "classic", "each step gets at most %d MB"
	if kit {
		name, how = "buildkit", "each program gets at most %d MB, and the build is stopped if all together need more"
	}
	t.tell(release.News{Tools: e.tools(name)})
	t.line(prepareStep, fmt.Sprintf("%s %s builds this image: "+how+".", e.name, e.version, in.MemoryMB), false)
	t.line(prepareStep, "The engine cannot limit the processes, the disk and the network of a build.", false)
	t.end(prepareStep, 0, "")

	ctx, cancel := context.WithTimeoutCause(c, in.Limit, errTime)
	defer cancel()
	id, peak, failed, err := e.build(ctx, &in, p, kit, t)
	if err != nil {
		return b.buildFault(c, ctx, e, &in, t, failed, err)
	}
	x, err := e.image(c, id)
	if err != nil {
		return e.plainly(err)
	}
	if !x.ofApp(in.App) {
		return fault.New(502, "DEP-BUILD-FAILED", "The engine did not keep the image under the name of the release.", "Try again.")
	}
	t.tell(release.News{Built: &release.Built{Image: x.ID, Bytes: x.Size, PeakMB: int(peak >> 20)}})
	return nil
}

var (
	errTime   = errors.New("the time is over")
	errMemory = errors.New("the build needs more memory than it may")
)

func (b *broker) buildFault(c *ops.Call, ctx context.Context, e *engine, in *release.ImageIn, t *teller, f *failure, err error) error {
	tooMuch := func(step string) error {
		x := fault.Spec("DEP-05-E1").With("memoryMB", in.MemoryMB).With("step", step)
		x.Message = fmt.Sprintf("The build was stopped, because it needed more than %d MB.", in.MemoryMB)
		return x
	}
	switch why := context.Cause(ctx); {
	case c.Err() != nil:
		t.abandon("stopped")
		return c.Err()
	case errors.Is(err, errMemory):
		return tooMuch(t.abandon("memory"))
	case errors.Is(why, errTime):
		n := int(max(in.Limit/time.Minute, 1))
		x := fault.Spec("DEP-05-E2").With("minutes", n).With("step", t.abandon("time"))
		x.Message = fmt.Sprintf("The build was stopped after %d minutes.", n)
		if n == 1 {
			x.Message = "The build was stopped after one minute."
		}
		return x
	}
	t.abandon("stopped")
	var said *buildError
	if f == nil {
		if errors.As(err, &said) {
			return fault.New(422, "DEP-BUILD-FAILED", "The image could not be built.", "Read the engine's own words in the details.").WithDetail(t.hide.Text(short(said.words)))
		}
		return e.plainly(err)
	}
	switch f.reason {
	case "memory":
		return tooMuch(f.step)
	case "disk":
		return fault.New(507, "DEP-BUILD-DISK", "The disk is full, so the build was stopped.", "Remove old releases or images, and try again.").With("step", f.step)
	}
	x := fault.Spec("CTR-13-E1").With("step", f.step).With("code", f.code)
	x.Message = fmt.Sprintf("A step failed: its command ended with the code %d.", f.code)
	if f.of > 0 {
		x.Message = fmt.Sprintf("Step %d of %d failed: its command ended with the code %d.", f.no, f.of, f.code)
		x = x.With("number", f.no).With("of", f.of)
	}
	x.Next = "Its output shows the reason."
	return x.WithDetail(t.hide.Text(short(f.name)))
}

func short(s string) string {
	if len(s) > 1000 {
		s = strings.ToValidUTF8(s[:1000], "") + "…"
	}
	return s
}

// buildKit asks the engine for its preferred builder.
func (e *engine) buildKit(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	res, err := e.send(ctx, http.MethodGet, "/_ping", nil)
	if err != nil {
		return false, err
	}
	return !e.podman && !onlyClassic && res.Header.Get("Builder-Version") == "2", res.Body.Close()
}

// onlyClassic lets the tests try the classic builder of a newer engine.
var onlyClassic bool

// buildError holds what the engine says about a build that failed.
type buildError struct{ words string }

func (b *buildError) Error() string { return "the build failed" }

// buildQuery is the whole wish to the builder, apart from the source. What is
// not in here does not happen: no network of the server, no outputs, no store
// of others.
func buildQuery(in *release.ImageIn, kit bool, file, session, run string) url.Values {
	args := map[string]string{}
	for k, v := range in.Env {
		args[k] = v
	}
	q := url.Values{"dockerfile": {file}, "t": {tagOf(in.App, in.Release)}, "networkmode": {"default"}, "rm": {"1"}, "forcerm": {"1"},
		"labels": {jsonText(map[string]string{api.LabelApp: in.App, api.LabelRelease: in.Release})}}
	memory := int64(in.MemoryMB) << 20
	if kit {
		// The folders that steps keep for later ones are separate for each
		// application. An image cannot name this itself.
		args["BUILDKIT_CACHE_MOUNT_NS"] = in.App
		q.Set("version", "2")
		q.Set("session", session)
		q.Set("buildid", run)
		q.Set("ulimits", jsonText([]map[string]any{{"Name": "data", "Soft": memory, "Hard": memory}}))
	} else {
		q.Set("version", "1")
		q.Set("memory", strconv.FormatInt(memory, 10))
		q.Set("memswap", strconv.FormatInt(memory, 10))
		q.Set("cpushares", "512") // half as much as others, if it is tight
	}
	q.Set("buildargs", jsonText(args))
	if in.Fresh {
		q.Set("nocache", "1")
		q.Set("pull", "1")
	}
	return q
}

func (e *engine) build(ctx context.Context, in *release.ImageIn, p *parcel, kit bool, t *teller) (id string, peak int64, failed *failure, err error) {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	run, session := strings.ToLower(rand.Text()), ""
	if kit {
		var end func()
		if session, end, err = e.session(ctx); err != nil {
			return "", 0, nil, err
		}
		defer end()
		w := watch(steps, int64(in.MemoryMB)<<20, func() { stop(errMemory) })
		defer func() { peak = w() }()
	}
	r, w := io.Pipe()
	packed := make(chan struct{})
	go func() {
		out := bufio.NewWriterSize(w, 256<<10)
		err := p.pack(out)
		if err == nil {
			err = out.Flush()
		}
		_ = w.CloseWithError(err) // the reader gets to know it
		close(packed)
	}()
	defer func() { _ = r.Close(); <-packed }() // the file is closed after this
	query := buildQuery(in, kit, p.file, session, run)
	moreOf(ctx).query(query) // of a build for people (images.go)
	res, err := e.carry(ctx, http.MethodPost, "/build", query, "application/x-tar", r)
	if err == nil {
		defer res.Body.Close()
		id, failed, err = readBuild(res.Body, t)
	}
	if ctx.Err() != nil {
		// Closing the line ends the build. This says it once more, for an
		// engine that is still busy with something else.
		if kit {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			_ = e.post(ctx, "/build/cancel", url.Values{"id": {run}})
		}
		return "", 0, failed, context.Cause(ctx)
	}
	var no *refusal
	if errors.As(err, &no) {
		err = &buildError{no.message}
	}
	return id, 0, failed, err
}

func readBuild(r io.Reader, t *teller) (id string, failed *failure, err error) {
	s := newStory(t)
	d := json.NewDecoder(r)
	for {
		var m struct {
			ID, Stream, Error string
			Aux               json.RawMessage
		}
		if err := d.Decode(&m); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return "", s.failed, err
		}
		var trace string
		switch {
		case m.Error != "":
			if s.classic != nil {
				s.finish(s.classic, m.Error)
			}
			return "", s.failed, &buildError{m.Error}
		case m.ID == "moby.buildkit.trace" && json.Unmarshal(m.Aux, &trace) == nil:
			b, err := base64.StdEncoding.DecodeString(trace)
			if err == nil {
				err = s.trace(b)
			}
			if err != nil {
				return "", s.failed, errTrace
			}
		case len(m.Aux) > 0:
			var x struct{ ID string }
			if json.Unmarshal(m.Aux, &x) == nil && fingerprint.MatchString(x.ID) {
				id = x.ID
			}
		case m.Stream != "":
			s.words(m.Stream)
		}
	}
	if s.classic != nil {
		s.finish(s.classic, "")
	}
	if id == "" {
		return "", s.failed, &buildError{"the engine named no image"}
	}
	return id, s.failed, nil
}

// ---- Memory of BuildKit ------------------------------------------------------

// BuildKit takes no limit for the memory of a step, only one for each program
// (the ulimit "data"). So NOVA looks at the groups in which its steps run, and
// ends the build if they need too much together. Two gaps remain: what grows
// within one look, and a build that somebody else starts at the same moment,
// which cannot be told apart and counts as well.
var steps = func() []string {
	var out []string
	for _, p := range []string{"/sys/fs/cgroup/*/*:docker:*", "/sys/fs/cgroup/docker/buildkit/*"} {
		l, _ := filepath.Glob(p)
		out = append(out, l...)
	}
	return out
}

const lookEvery = 200 * time.Millisecond

// watch calls over once if the groups that are new since now need more than
// limit. The returned function ends it and tells the most that was needed.
func watch(groups func() []string, limit int64, over func()) func() int64 {
	before := groups()
	var peak atomic.Int64
	done, gone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(gone)
		k := time.NewTicker(lookEvery)
		defer k.Stop()
		for {
			select {
			case <-done:
				return
			case <-k.C:
			}
			sum := int64(0)
			for _, g := range groups() {
				if !slices.Contains(before, g) {
					sum += memoryOf(g)
				}
			}
			peak.Store(max(peak.Load(), sum))
			if sum > limit {
				over()
				return
			}
		}
	}()
	return func() int64 { close(done); <-gone; return peak.Load() }
}

// memoryOf counts without the files that the kernel can drop at any time.
func memoryOf(group string) int64 {
	b, err := os.ReadFile(filepath.Join(group, "memory.current"))
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	stat, _ := os.ReadFile(filepath.Join(group, "memory.stat"))
	for l := range strings.Lines(string(stat)) {
		if v, ok := strings.CutPrefix(l, "inactive_file "); ok {
			f, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			n -= f
		}
	}
	return max(n, 0)
}
