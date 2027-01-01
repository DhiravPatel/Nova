package dep

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/builder"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dom"
	"github.com/nova-desktop/nova/internal/modules/prj"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// ---- the result: fetch, build, store ----------------------------------------------------

// result finds the release that was asked for or makes it.
func (x *course) result() error {
	m, r := x.m, x.run
	if r.Kind != kindRelease && r.Kind != kindTrial {
		rel, err := m.release(x, r.Want.Version.Value)
		if err != nil {
			return err
		}
		if rel.State != stored || rel.App != x.a.ID {
			return fault.Spec("DEP-10-E1")
		}
		x.rel, r.Release, r.Want.Commit = rel, rel.ID, rel.Commit
		x.save()
		return nil
	}
	p := x.a.Plan
	x.rel = &Release{ID: core.NewID(), App: x.a.ID, State: building, CreatedAt: core.Now(), Plan: p, Tools: slices.Clone(p.Runtimes)}
	if x.rel.Tools == nil {
		x.rel.Tools = []release.Runtime{}
	}
	if p.Method == release.Image {
		x.rel.Image, x.rel.Ref = p.Image, p.Image
		if r.Want.Version.Kind == "image" {
			x.rel.Image, x.rel.Ref = r.Want.Version.Value, r.Want.Version.Value
		}
	} else if err := x.step("fetch", x.fetch); err != nil {
		return err
	}
	hand, prints, err := x.forBuild()
	if err != nil {
		return err
	}
	x.rel.Built = prints
	if done := x.alreadyBuilt(); done != nil {
		x.book.begin("fetch")
		x.book.say("This commit was already built with the same plan. The finished result is used.")
		done.Ref = or(x.rel.Ref, done.Ref)
		x.rel = done
		r.Release = done.ID
		for _, s := range r.Steps {
			if s.Kind == "build" || s.Kind == "store" {
				x.skip(s.ID)
			}
		}
		return nil
	}
	x.fresh, r.Release = true, x.rel.ID
	if err := m.saveRelease(x, x.rel); err != nil {
		return err
	}
	x.save()
	start := time.Now()
	if err := x.m.room(x.Ctx, x.a, r.Want.may("disk")); err != nil {
		return err
	}
	err = x.make(hand)
	ms := time.Since(start).Milliseconds()
	if x.rel.BuiltMs = ms; err == nil {
		x.rel.State = stored
	}
	x.EmitFor("build.finished", m.object(x.a, x.e.Name), core.Data{"app": x.a.Name, "commit": x.rel.Commit, "ok": err == nil, "ms": ms, "release": x.rel.ID})
	_ = m.k.Audit.System(context.WithoutCancel(x), "releases.build", "DEP-05", m.object(x.a, x.e.Name), core.Data{"commit": x.rel.Commit, "ok": err == nil, "ms": ms, "digest": x.rel.Digest, "image": x.rel.Image})
	if err != nil {
		return x.buildFault(err)
	}
	return m.saveRelease(x, x.rel)
}

// fetch resolves the version to exactly one commit and gets it.
func (x *course) fetch() error {
	r, v := x.run, x.run.Want.Version
	w := x.WorkerOf(x.at.Account)
	if r.Want.Commit != "" { // known already, for example from the push
		v = Version{"commit", r.Want.Commit}
	}
	id, err := x.m.resolve(x.Ctx, x.a, x.at, v)
	if err != nil {
		return err
	}
	if !release.Commit(id) {
		return errors.New("the worker named no commit")
	}
	x.rel.Commit, r.Want.Commit = id, id
	v = r.Want.Version
	if v.Kind != "commit" {
		x.rel.Ref = v.Value
	} else {
		x.rel.Ref = r.Want.Ref
	}
	from := ""
	if f := x.former(); f != "" {
		if old, err := x.m.release(x, f); err == nil {
			from = old.Commit
		}
	}
	l, err := core.Call[release.Commits](x.Ctx, w, release.OpCommits, release.CommitsIn{Dir: x.at.Dir, From: from, To: id, Limit: 200})
	if err != nil {
		return err
	}
	if len(l.Commits) == 0 || l.Commits[0].ID != id { // the same or an older one
		if one, err := core.Call[release.Commits](x.Ctx, w, release.OpCommits, release.CommitsIn{Dir: x.at.Dir, To: id, Limit: 1}); err == nil && len(one.Commits) > 0 {
			x.name(one.Commits[0])
		}
	} else {
		x.name(l.Commits[0])
	}
	if from == "" && len(l.Commits) > 20 {
		l.Commits = l.Commits[:20] // the first release has no "since"
	}
	r.Changes = append([]release.CommitInfo{}, l.Commits...)
	if l.Jump || l.Gone {
		r.Warnings = append(r.Warnings, "jump")
		x.book.say("The branch was rewritten since the last release. The present state is used.")
	}
	x.book.say("Commit %s: %s", id[:12], x.rel.Subject)
	return nil
}

func (x *course) name(i release.CommitInfo) {
	x.rel.Subject, x.rel.Author, x.rel.Email = i.Subject, i.Author, i.Email
}

// forBuild are the values that were named for the build and nothing else.
func (x *course) forBuild() (*unit.Hand, map[string]string, error) {
	h, prints := &unit.Hand{Env: map[string]string{}}, map[string]string{}
	names := x.a.Build.Variables
	if len(names) == 0 || x.a.Plan.Method == release.Image || x.a.Plan.Method == release.Plain {
		return h, prints, nil
	}
	ps, err := x.m.projects()
	if err != nil {
		return nil, nil, err
	}
	all, now, _, err := ps.Hand(x, x.a.Project, x.e.Values, x.a.programs(), nil)
	if err != nil {
		return nil, nil, err
	}
	for _, n := range names {
		v, ok := all.Env[n]
		if !ok {
			return nil, nil, fault.New(409, "DEP-BUILD-VALUE", "The build needs “"+n+"”, which has no value in "+x.e.Values+".", "Add it to the variables of the project, or take it off the list for the build.").With("names", []string{n})
		}
		secret := slices.Contains(all.Hide, v)
		if _, s := now.Secrets[n]; s {
			secret = true
		}
		if secret && x.a.Plan.Style == release.Container {
			// Arguments of an image build stay readable in the image.
			return nil, nil, fault.New(409, "DEP-SECRET-IN-IMAGE", "“"+n+"” is a secret and would stay readable in the image.", "Take it off the list for the build. The program receives it when it starts.").With("names", []string{n})
		}
		h.Env[n] = v
		if secret {
			h.Hide = append(h.Hide, v)
		}
		s := sha256.Sum256([]byte(x.a.ID + "\x00" + n + "\x00" + v))
		prints[n] = hex.EncodeToString(s[:8])
	}
	return h, prints, nil
}

// alreadyBuilt is a stored release of the same commit, plan and values.
func (x *course) alreadyBuilt() *Release {
	if x.rel.Commit == "" {
		return nil
	}
	l, err := x.m.releases(x, `WHERE app=? AND commit_id=? AND state=? ORDER BY created_at DESC`, x.a.ID, x.rel.Commit, stored)
	if err != nil {
		return nil
	}
	want := planPrint(x.rel.Plan)
	for _, r := range l {
		if planPrint(r.Plan) == want && maps.Equal(r.Built, x.rel.Built) {
			return r
		}
	}
	return nil
}

// planPrint covers what changes the result. How it is started does not.
func planPrint(p release.Plan) string {
	p.Start, p.Port, p.MemoryMB, p.Kept, p.Store, p.Single = "", 0, 0, nil, false, false
	b, _ := json.Marshal(p)
	return string(b)
}

func (x *course) make(h *unit.Hand) error {
	p := x.a.Plan
	if p.Method != release.Plain {
		done, err := x.m.turn(x, func(n int) { x.book.say("Waiting: %d other builds are running.", n) })
		if err != nil {
			return err
		}
		defer done()
	}
	switch {
	case p.Method == release.Image:
		if err := x.step("build", func() error {
			return x.image(release.OpImageFetch, release.FetchImageIn{App: x.a.ID, Release: x.rel.ID, Image: x.rel.Image, Rules: x.m.imageRules(x)}, nil)
		}); err != nil {
			return err
		}
		return x.step("store", func() error { x.book.say("Kept as %s", x.rel.Image); return nil })
	case p.Style == release.Container:
		if err := x.step("build", func() error { return x.buildImage(h) }); err != nil {
			return err
		}
		return x.step("store", func() error { x.book.say("Kept as %s", x.rel.Image); return nil })
	case p.Method == release.Plain:
		return x.step("store", x.plain)
	}
	return x.buildFolder(h)
}

// source opens the files of exactly the chosen commit.
func (x *course) source(ctx context.Context) (*rpc.Call, error) {
	return core.Open(x.With(ctx), x.WorkerOf(x.at.Account), release.OpSource, release.SourceIn{Dir: x.at.Dir, Commit: x.rel.Commit})
}

// copyCall copies the raw bytes of a call and also returns the fault with
// which the other side ended.
func copyCall(to io.Writer, call *rpc.Call) (int64, error) {
	n, err := io.CopyBuffer(struct{ io.Writer }{to}, struct{ io.Reader }{call.Reader()}, make([]byte, 256<<10))
	if err != nil {
		return n, err
	}
	_, err = call.Result()
	return n, err
}

// buildFolder has the Builder make the result, and has it stored while it
// arrives.
func (x *course) buildFolder(h *unit.Hand) error {
	first := "build"
	if len(x.a.Plan.Steps) > 0 {
		first = "build-" + x.a.Plan.Steps[0].ID
	}
	if err := x.Err(); err != nil {
		return err
	}
	mem, limit := x.m.buildLimits(x.a)
	in := release.BuildIn{Release: x.rel.ID, Plan: x.a.Plan, Hand: h, MemoryMB: mem, Limit: limit, DiskMB: x.m.buildDisk(x.a), Packages: x.a.Build.Packages}
	from := builder.Sources{Source: x.archive(release.OpSource, release.SourceIn{Dir: x.at.Dir, Commit: x.rel.Commit}), Runtimes: map[string]builder.Opener{}}
	for _, rt := range x.a.Plan.Runtimes {
		from.Runtimes[rt.Lang] = x.archive(release.OpRuntime, rt)
	}
	var kept *late
	var store io.Writer
	if x.a.Plan.Store {
		in.KeepMB = storeMB
		from.Store = x.archive(release.OpCache, release.CacheIn{App: x.a.ID, Do: "give"})
		kept = &late{open: func() (*rpc.Call, error) {
			return core.Open(x.Ctx, x.WorkerOf(x.at.Account), release.OpCache, release.CacheIn{App: x.a.ID, Do: "take", MaxMB: storeMB})
		}, mild: true}
		store = kept
		defer kept.close()
	}
	result := &late{open: func() (*rpc.Call, error) {
		x.leave(x.run.Step, nil)
		x.enter("store")
		return x.openStore()
	}}
	defer result.close()
	x.enter(first)
	x.book.say("Limits: %d MB of memory, %d minutes", mem, int(limit.Minutes()))
	var failed, broken error
	b, err := builder.Build(x, x.m.build, in, from, func(n release.News) {
		if e := x.news(n, true); e != nil && broken == nil {
			broken = e
		}
		if n.End != nil && (n.End.Code != 0 || n.End.Reason != "") && failed == nil {
			failed = &stepError{*n.End, x.titleOf(n.End.Step)}
		}
	}, result, store)
	switch {
	case x.Err() != nil:
		err = x.Err()
	case failed != nil:
		err = failed // it says more than the end of the call
	case err != nil && result.call != nil:
		err = endedBy(result.call, err)
	case err == nil:
		err = broken
	}
	if err == nil && result.call == nil {
		err = errors.New("the builder sent no result")
	}
	if err == nil {
		x.rel.State = built
		x.book.say("%d files, at most %d MB of memory used", b.Files, b.PeakMB)
		err = x.stored(result.call)
	}
	if err == nil && kept != nil && kept.call != nil {
		if e := kept.finish(); e != nil {
			x.book.say("The store of packages was not kept, so the next build takes longer.")
		}
	}
	x.leave(x.run.Step, err)
	return err
}

const storeMB = 2048 // of packages, for each application

// archive opens an archive of the worker when the Builder can take it.
func (x *course) archive(op string, in any) builder.Opener {
	return func(ctx context.Context) (io.ReadCloser, int64, error) {
		call, err := core.Open(x.With(ctx), x.WorkerOf(x.at.Account), op, in)
		if err != nil {
			return nil, 0, err
		}
		return &whole{call: call, r: call.Reader()}, -1, nil
	}
}

// whole reads the bytes of a call and fails if the other side did, so that half
// an archive is never taken for a whole one.
type whole struct {
	call *rpc.Call
	r    io.Reader
}

func (w *whole) Read(p []byte) (int, error) {
	n, err := w.r.Read(p)
	if errors.Is(err, io.EOF) {
		if _, e := w.call.Result(); e != nil {
			return n, e
		}
	}
	return n, err
}

func (w *whole) Close() error { w.call.Close(); return nil }

// late opens a call with the first bytes for it.
type late struct {
	open func() (*rpc.Call, error)
	call *rpc.Call
	// mild: nothing depends on it, so a failure only throws the bytes away.
	mild bool
	err  error
}

func (l *late) Write(p []byte) (int, error) {
	if l.call == nil && l.err == nil {
		l.call, l.err = l.open()
	}
	if l.err == nil {
		_, l.err = l.call.Write(p)
	}
	if l.err != nil && !l.mild {
		return 0, l.err
	}
	return len(p), nil
}

func (l *late) finish() error {
	if l.err != nil {
		return l.err
	}
	if err := l.call.CloseSend(); err != nil {
		return err
	}
	_, err := l.call.Result()
	return err
}

func (l *late) close() {
	if l.call != nil {
		l.call.Close()
	}
}

func (x *course) titleOf(step string) string {
	if s := x.run.step("build-" + step); s != nil {
		return s.Title
	}
	if s := x.run.step(step); s != nil {
		return s.Title
	}
	return step
}

type stepError struct {
	release.StepEnd
	title string
}

func (e *stepError) Error() string {
	return fmt.Sprintf("step %s ended with %s %d", e.Step, e.Reason, e.Code)
}

// buildFault says in words why a build failed.
func (x *course) buildFault(err error) error {
	var s *stepError
	if !errors.As(err, &s) {
		return err
	}
	mem, limit := x.m.buildLimits(x.a)
	var f *fault.Fault
	switch s.Reason {
	case "stopped":
		return context.Canceled
	case "memory":
		f = fault.Spec("DEP-05-E1").With("memoryMB", mem)
		f.Message = fmt.Sprintf("The build was stopped, because it needed more than %d MB.", mem)
		return f
	case "time":
		f = fault.Spec("DEP-05-E2").With("minutes", int(limit.Minutes())).With("step", s.title)
		f.Message = fmt.Sprintf("The build was stopped after %d minutes.", int(limit.Minutes()))
		return f
	case "disk":
		return fault.New(507, "DEP-BUILD-DISK", "The build needed more room on the disk than it may use.", "Clean up releases or make room, then build again.").With("step", s.title)
	}
	if x.run.Kind == kindTrial {
		f = fault.Spec("DEP-01-E2").With("run", x.run.ID).With("step", s.title)
		f.Message = "The trial build failed in the step “" + s.title + "”."
		return f
	}
	return fault.New(422, "DEP-BUILD-FAILED", "The build failed in the step “"+s.title+"”.", "The log opens at the line that looks like the cause. The present version keeps running.").
		With("run", x.run.ID).With("step", s.title).With("code", s.Code)
}

func (x *course) openStore() (*rpc.Call, error) {
	return core.Open(x.Ctx, x.WorkerOf(x.at.Account), release.OpStore, release.StoreIn{App: x.a.ID, Release: x.rel.ID, Plan: x.a.Plan, Former: x.former()})
}

// plain stores the files as they are in the commit.
func (x *course) plain() error {
	to, err := x.openStore()
	if err != nil {
		return err
	}
	defer to.Close()
	src, err := x.source(x)
	if err != nil {
		return err
	}
	defer src.Close()
	if _, err := copyCall(to, src); err != nil {
		return endedBy(to, err)
	}
	return x.stored(to)
}

// stored ends the archive and takes what the worker says about the result.
func (x *course) stored(to *rpc.Call) error {
	if err := to.CloseSend(); err != nil {
		return endedBy(to, err)
	}
	raw, err := lastMessage(to)
	if err != nil {
		return err
	}
	var s release.Stored
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	if s.Digest == "" {
		return errors.New("the worker named no fingerprint")
	}
	r := x.rel
	r.Files, r.Size, r.Digest, r.Folder, r.Single, r.Packages = s.Files, s.Bytes, s.Digest, string(s.Folder), s.Single || r.Plan.Single, s.Packages
	x.book.say("%d files, %d KB, fingerprint %.16s", s.Files, s.Bytes>>10, s.Digest)
	if len(s.Left) > 0 {
		x.run.Warnings = append(x.run.Warnings, "left-out")
		x.book.say("Left out, because such files hold secrets: %v", s.Left)
	}
	return nil
}

// lastMessage is the last message of a stream, or its result.
func lastMessage(c *rpc.Call) (json.RawMessage, error) {
	var last json.RawMessage
	for {
		f, err := c.Recv()
		if errors.Is(err, io.EOF) {
			if last == nil {
				return c.Result()
			}
			return last, nil
		}
		if err != nil {
			return nil, err
		}
		if f.Message != nil {
			last = f.Message
		}
	}
}

// endedBy prefers the reason with which the other side ended a stream.
func endedBy(c *rpc.Call, err error) error {
	if _, e := c.Result(); e != nil {
		if f := (*fault.Fault)(nil); errors.As(e, &f) {
			return e
		}
	}
	return err
}

// buildImage hands the files to the engine. It has to know their size before,
// so they wait in a file of Core for a moment.
func (x *course) buildImage(h *unit.Hand) error {
	p := filepath.Join(x.m.logDir(x.run.ID), "source.tar")
	f, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer os.Remove(p)
	defer f.Close()
	src, err := x.source(x)
	if err != nil {
		return err
	}
	defer src.Close()
	n, err := copyCall(f, src)
	if err != nil {
		return err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	mem, limit := x.m.buildLimits(x.a)
	x.book.say("Limits: %d MB of memory, %d minutes", mem, int(limit.Minutes()))
	return x.image(release.OpImageBuild, release.ImageIn{App: x.a.ID, Release: x.rel.ID, Plan: x.a.Plan, Env: h.Env, Size: n, MemoryMB: mem, Limit: limit, Fresh: !x.a.Plan.Store}, f)
}

// image has the engine build or fetch one.
func (x *course) image(op string, in any, files io.Reader) error {
	call, err := core.Open(x.Ctx, x.Broker(), op, in)
	if err != nil {
		return err
	}
	defer call.Close()
	if files != nil {
		if _, err := io.Copy(struct{ io.Writer }{call}, files); err != nil {
			return endedBy(call, err)
		}
		if err := call.CloseSend(); err != nil {
			return endedBy(call, err)
		}
	}
	var b *release.Built
	err = x.follow(call, true, func(n release.News) {
		if n.Built != nil {
			b = n.Built
		}
	})
	if err != nil {
		return err
	}
	if b == nil || !release.ImageRule.MatchString(b.Image) {
		return errors.New("the engine named no image")
	}
	x.rel.Image, x.rel.Size = b.Image, b.Bytes
	return nil
}

// follow reads the messages of a part until it is done.
func (x *course) follow(call *rpc.Call, build bool, each func(release.News)) error {
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if f.Message == nil {
			continue
		}
		var n release.News
		if err := json.Unmarshal(f.Message, &n); err != nil {
			return err
		}
		if each != nil {
			each(n)
		}
		if err := x.news(n, build); err != nil {
			return err
		}
		if n.End != nil && (n.End.Code != 0 || n.End.Reason != "") {
			return &stepError{*n.End, x.titleOf(n.End.Step)}
		}
	}
}

// ---- before the start --------------------------------------------------------------------------

// compare refuses what is known to fail: a value that exists elsewhere but not
// here, and database steps that the live version does not understand.
func (x *course) compare() error {
	m, w := x.m, x.run.Want
	if x.a.Plan.Style != release.Static && !w.may("variables") && x.run.Kind != kindRestart && x.run.Kind != kindAutomatic && x.run.Kind != kindBack {
		if miss, err := m.missing(x, x.a, x.e); err != nil {
			return err
		} else if len(miss) > 0 {
			return missingFault(miss, x.e)
		}
	}
	if x.run.Kind != kindRelease && x.run.Kind != kindPromote {
		return nil
	}
	ch, err := m.changesOf(x.Ctx, x.a, x.at.Account, x.rel, x.former())
	if err != nil {
		return err
	}
	x.run.Changed = ch.New
	for _, q := range ch.New {
		if len(q.Dangers) > 0 && !w.may("dangerous") && x.a.Database != nil && x.a.Database.When == "before" && x.former() != "" {
			return fault.New(409, "DEP-DANGEROUS-STEP", "“"+q.Name+"” changes the database in a way that the live version may not understand.",
				"Release in two steps: first stop using what is removed, then remove it. Or confirm that this is wanted.").With("steps", ch.New)
		}
	}
	return nil
}

// ---- the database (DEP-11) --------------------------------------------------------------------------

func (x *course) database() error {
	d := x.a.Database
	return x.step("database", func() error {
		if len(x.run.Changed) == 0 && x.m.toolKnown(x.Ctx, x.a, x.at.Account, x.rel) {
			x.book.say("There are no new steps.")
			return nil
		}
		if d.Copy {
			if err := x.copyBefore(); err != nil {
				return err
			}
		}
		h, _, err := x.settings()
		if err != nil {
			return err
		}
		start := time.Now()
		err = x.once(d.Step, h, time.Duration(d.Minutes)*time.Minute)
		x.Ctx.EmitFor("deployment.database-changed", x.m.object(x.a, x.e.Name), core.Data{"app": x.a.Name, "env": x.e.Name, "steps": stepNames(x.run.Changed), "copy": x.run.Copy, "ok": err == nil})
		_ = x.m.k.Audit.System(context.WithoutCancel(x), "releases.database", "DEP-11", x.m.object(x.a, x.e.Name), core.Data{"steps": stepNames(x.run.Changed), "ms": time.Since(start).Milliseconds(), "copy": x.run.Copy, "ok": err == nil})
		var s *stepError
		if errors.As(err, &s) {
			f := fault.Spec("DEP-11-E1").With("step", or(d.Step.Title, d.Step.ID)).With("copy", x.run.Copy).With("reason", s.Reason)
			f.Message = "“" + or(d.Step.Title, d.Step.ID) + "” failed. The release was stopped, and the old version keeps running."
			if d.When == "after" {
				f.Message = "“" + or(d.Step.Title, d.Step.ID) + "” failed after the switch. The new version is live."
			}
			return f
		}
		return err
	})
}

func stepNames(l []release.Change) []string {
	out := []string{}
	for _, q := range l {
		out = append(out, q.Name)
	}
	return out
}

func (x *course) copyBefore() error {
	b, ok := x.m.copies()
	if !ok || x.j == nil || x.Person == nil {
		// Nobody is there who could decide, so a missing copy is said aloud.
		x.book.say("No copy was made: this release was started by NOVA itself or copies are not set up.")
		x.run.Warnings = append(x.run.Warnings, "no-copy")
		if x.e.Strict {
			return noCopy()
		}
		return nil
	}
	x.book.say("Making a copy of the project and its databases")
	id, set, err := b.Before(x.j, x.a.Project, "Before a release of “"+x.a.Name+"”")
	if err != nil {
		return err
	}
	if !set {
		x.run.Warnings = append(x.run.Warnings, "no-copy")
		if x.e.Strict && !x.run.Want.may("copy") {
			return noCopy()
		}
		x.book.say("No copy was made: no place for copies is set up.")
		return nil
	}
	x.run.Copy = id
	x.book.say("Copy %s is complete", id)
	x.save()
	return nil
}

func noCopy() error {
	return fault.New(409, "DEP-NO-COPY", "The database could not be copied before this release.", "Set up a place for copies, or switch the copy off in the settings of the application.")
}

// once runs one command in the finished release and waits for it.
func (x *course) once(s release.Step, h *unit.Hand, limit time.Duration) error {
	ctx, stop := context.WithTimeout(x, limit+time.Minute)
	defer stop()
	var call *rpc.Call
	var err error
	u := x.unit(x.rel.ID)
	if x.a.Plan.Style == release.Container {
		call, err = core.Open(x.With(ctx), x.Broker(), release.OpImageOnce, release.RunOnceIn{RunIn: release.RunIn{UnitIn: u, Project: x.a.Project, Image: x.rel.Image, Plan: x.rel.Plan, Hand: h, Rules: x.m.imageRules(x)}, Step: s, Limit: limit})
	} else {
		call, err = core.Open(x.With(ctx), x.WorkerOf(x.at.Account), release.OpOnce, release.OnceIn{UnitIn: u, Plan: x.rel.Plan, Step: s, Hand: h, Limit: limit})
	}
	if err != nil {
		return err
	}
	defer call.Close()
	return x.follow(call, false, nil)
}

// settings are what the release receives: today's, or those of its last start.
func (x *course) settings() (*unit.Hand, prj.Settings, error) {
	ps, err := x.m.projects()
	if err != nil {
		return nil, prj.Settings{}, err
	}
	var then *prj.Settings
	if t, ok := x.rel.Then[x.e.Name]; ok && !x.run.Want.Today && (x.run.Kind == kindBack || x.run.Kind == kindAutomatic) {
		then = &t
	}
	h, now, gone, err := ps.Hand(x, x.a.Project, x.e.Values, x.a.programs(), then)
	if err != nil {
		return nil, now, err
	}
	if len(gone) > 0 {
		return nil, now, fault.Spec("DEP-10-E2").With("names", gone)
	}
	return h, now, nil
}

// ---- start and health --------------------------------------------------------------------------------

func (x *course) live() error {
	m := x.m
	if x.a.Plan.Style == release.Static {
		return nil
	}
	// A former version that still runs only needs to be asked.
	if p := m.placed(x.a.ID, x.e.Name, x.rel.ID); p != nil && p.State == standby && x.run.Kind != kindTrial {
		if s, ok := m.stateOf(x.a.ID, x.e.Name, x.rel.ID); ok && s.Running() {
			x.skip("start")
			return x.step("check", func() error { return x.healthy(p.Port, 1, nil) })
		}
	}
	var port int
	var h *unit.Hand
	if err := x.step("start", func() (err error) {
		var now prj.Settings
		if h, now, err = x.settings(); err != nil {
			return err
		}
		if err := x.makeRoom(); err != nil {
			return err
		}
		if port, err = m.freePort(x.Ctx, x.at.Account); err != nil {
			return err
		}
		defer m.portDone(port)
		if x.run.Kind != kindTrial {
			state := checking
			if x.run.Kind == kindRestart {
				state = live
			}
			if err := m.putPlace(x, Place{App: x.a.ID, Env: x.e.Name, Release: x.rel.ID, State: state, Port: port, Settings: now, Since: core.Now()}); err != nil {
				return err
			}
			if x.rel.Then == nil {
				x.rel.Then = map[string]prj.Settings{}
			}
			x.rel.Then[x.e.Name] = now
			if err := m.saveRelease(x, x.rel); err != nil {
				return err
			}
		}
		x.book.say("Starting on port %d", port)
		s, err := m.launch(x.Ctx, x.a, x.at, x.env(), x.rel, port, h)
		if err == nil {
			m.setState(s)
		}
		return err
	}); err != nil {
		return err
	}
	if err := x.step("check", func() error {
		if p := x.a.Paused; p != nil && p.On {
			x.book.say("The checks are paused: %s", p.Reason)
			return x.stays(port, 5*time.Second)
		}
		return x.healthy(port, x.a.Health.Row, h)
	}); err != nil {
		return err
	}
	if x.has("test") {
		return x.step("test", func() error {
			err := x.once(*x.a.Test, h, 15*time.Minute)
			var s *stepError
			if errors.As(err, &s) {
				return fault.New(422, "DEP-TEST-FAILED", "The project's own tests failed.", "The log opens at the line that looks like the cause. The present version keeps running.").With("reason", s.Reason).With("run", x.run.ID)
			}
			return err
		})
	}
	return nil
}

// makeRoom stops the old version if both cannot run at the same time.
func (x *course) makeRoom() error {
	if x.run.Kind == kindTrial || x.former() == "" {
		return nil
	}
	short := x.e.Strategy == "stop" || x.run.Want.Short || x.run.Kind == kindRestart
	if !short {
		need, free, known := x.m.needed(x.a, x.e.Name)
		if known && need > free && !x.run.Want.may("memory") {
			return fault.Spec("DEP-07-E1").With("need", need).With("free", free)
		}
		return nil
	}
	p := x.m.place(x.a.ID, x.e.Name, live)
	if p == nil {
		return nil
	}
	x.halted = true
	x.book.say("Visitors see a notice while the old version ends and the new one starts.")
	s := dom.Served{Notice: &dom.ServedNotice{Title: x.a.Name, Text: "A new version is being started. This takes a few seconds.", Until: x.m.now().Add(time.Minute)}}
	x.m.lead(x.a.ID, x.e.Name, &s)
	if err := x.m.relead(x.Ctx, x.a.ID, x.e.Name); err != nil {
		return err
	}
	return x.m.halt(x.Ctx, x.a, x.at.Account, *p, time.Duration(x.e.Finish)*time.Second)
}

// healthy asks until all checks pass row times one after the other (DEP-08).
func (x *course) healthy(port, row int, h *unit.Hand) error {
	m := x.m
	end := time.Now().Add(time.Duration(x.a.Health.Within) * time.Second)
	checks := x.a.Checks
	if len(checks) == 0 {
		checks = []release.Check{{Kind: "port", Seconds: 5}}
	}
	if h == nil {
		h, _, _ = x.settings()
	}
	good, redirects := 0, 0
	var last []release.Checked
	for try := 0; ; try++ {
		s, err := m.askState(x.Ctx, x.a, x.at.Account, x.env(), x.rel.ID)
		if err != nil {
			return err
		}
		if s.Phase == unit.Ended {
			x.tail()
			return fault.New(422, "DEP-PROGRAM-ENDED", "The new version started and then ended by itself.", "Its last lines are in the log. The present version keeps running.").With("run", x.run.ID).With("code", s.Code).With("reason", s.Reason)
		}
		if last, err = m.check(x.Ctx, x.a, x.at, x.env(), x.rel, port, checks, h); err != nil {
			return err
		}
		x.run.Checks = last
		bad := slices.IndexFunc(last, func(k release.Checked) bool { return !k.OK })
		if bad < 0 {
			good++
			x.book.say("Healthy, %d of %d (%d ms)", good, row, slowest(last))
			if good >= row {
				break
			}
		} else {
			if good > 0 || try%5 == 0 {
				x.book.say("Not yet: %s", said(last[bad]))
			}
			good = 0
			if last[bad].Why == "redirect" {
				redirects++
			}
			if redirects >= 3 || time.Now().After(end) {
				x.tail()
				return x.unhealthy(port, last[bad], s)
			}
		}
		select {
		case <-x.Done():
			return x.Err()
		case <-time.After(min(time.Second, time.Duration(try+1)*200*time.Millisecond)):
		}
	}
	x.save()
	if slices.ContainsFunc(last, func(k release.Checked) bool { return k.Easy }) {
		x.run.Warnings = append(x.run.Warnings, "easy-check")
		x.book.say("The same answer comes for an address that cannot exist, so this check proves little.")
	}
	x.speed(last, h)
	return nil
}

// speed compares with the live version. Twice as slow is worth a word.
func (x *course) speed(now []release.Checked, h *unit.Hand) {
	p := x.m.place(x.a.ID, x.e.Name, live)
	if p == nil || p.Release == x.rel.ID || x.halted || x.run.Kind == kindTrial || !slices.ContainsFunc(x.a.Checks, func(k release.Check) bool { return k.Kind == "address" }) {
		return
	}
	old, err := x.m.release(x, p.Release)
	if err != nil {
		return
	}
	only := slices.DeleteFunc(slices.Clone(x.a.Checks), func(k release.Check) bool { return k.Kind != "address" })
	was, err := x.m.check(x.Ctx, x.a, x.at, x.e.Name, old, p.Port, only, h)
	if err != nil || slices.ContainsFunc(was, func(k release.Checked) bool { return !k.OK }) {
		return
	}
	a, b := slowest(was), slowest(now)
	x.run.Before, x.run.After = &Signs{CheckMs: a}, &Signs{CheckMs: b}
	if b > 2*a && b > a+100 {
		x.run.Warnings = append(x.run.Warnings, "slower")
		x.book.say("The new version answers in %d ms, the present one in %d ms.", b, a)
	}
}

func slowest(l []release.Checked) (ms int64) {
	for _, k := range l {
		ms = max(ms, k.Ms)
	}
	return ms
}

func said(k release.Checked) string {
	switch k.Why {
	case "refused":
		return "nothing answers on the port"
	case "time":
		return "the answer took too long"
	case "status":
		return fmt.Sprintf("the answer has the status %d", k.Status)
	case "redirect":
		return "the check was redirected to " + k.To
	case "word":
		return "the expected word is missing in the answer"
	case "exit":
		return "the command ended with an error"
	}
	return "the check failed"
}

func (x *course) unhealthy(port int, k release.Checked, s release.State) error {
	switch {
	case k.Database:
		return fault.Spec("DEP-08-E2").With("text", k.Text)
	case k.Why == "redirect":
		f := fault.Spec("DEP-08-E1").With("to", k.To)
		f.Message = "The check was redirected to " + k.To + "."
		return f
	case k.Why == "refused":
		real := []int{}
		for _, p := range s.Listen {
			if p != port {
				real = append(real, p)
			}
		}
		f := fault.Spec("DEP-01-E1").With("port", port).With("real", real)
		f.Message = fmt.Sprintf("The program started, but nothing answers on port %d.", port)
		return f
	}
	return fault.New(422, "DEP-UNHEALTHY", "The new version did not become healthy: "+said(k)+".", "The log shows what the program said. The present version keeps running.").With("text", k.Text).With("status", k.Status).With("run", x.run.ID)
}

// stays waits a moment and proves that the program still runs.
func (x *course) stays(_ int, d time.Duration) error {
	select {
	case <-x.Done():
		return x.Err()
	case <-time.After(d):
	}
	s, err := x.m.askState(x.Ctx, x.a, x.at.Account, x.env(), x.rel.ID)
	if err == nil && !s.Running() {
		x.tail()
		return fault.New(422, "DEP-PROGRAM-ENDED", "The new version started and then ended by itself.", "Its last lines are in the log. The present version keeps running.").With("code", s.Code).With("reason", s.Reason)
	}
	return err
}

// ---- the switch ----------------------------------------------------------------------------------------

// lead brings visitors to the new version. The records change after the
// entrance has proved its part; if anything fails, the old version stays.
func (x *course) lead() error {
	m := x.m
	x.signsBefore()
	return x.step("switch", func() error {
		if err := x.trial(); err != nil {
			return err
		}
		s := m.servedAs(x.a, x.e, x.rel, x.port())
		m.lead(x.a.ID, x.e.Name, &s)
		start := time.Now()
		if err := m.relead(x.Ctx, x.a.ID, x.e.Name); err != nil {
			return err
		}
		took := time.Since(start)
		if err := x.record(); err != nil {
			return err
		}
		if x.e.Stopped != "" { // releasing again also ends a stop
			if _, err := m.editEnv(x, x.a.ID, x.e.Name, func(e *Env) error { e.Stopped, e.To = "", ""; return nil }); err != nil {
				return err
			}
		}
		m.lead(x.a.ID, x.e.Name, nil)
		x.book.say("Visitors are led to the new version (%d ms)", took.Milliseconds())
		names := map[string]string{kindBack: "deployment.rolled-back", kindAutomatic: "deployment.reversed"}
		o := m.object(x.a, x.e.Name)
		if x.run.Kind != kindRestart {
			x.EmitFor(or(names[x.run.Kind], "deployment.switched"), o, core.Data{"app": x.a.Name, "env": x.e.Name, "label": x.e.Label, "release": x.rel.ID, "former": x.former(), "version": version(x.rel), "run": x.run.ID, "share": 100, "person": x.run.Person, "reason": x.run.Reason})
		}
		return nil
	})
}

func version(r *Release) string {
	if r.Commit != "" {
		return or(r.Ref, r.Commit[:min(12, len(r.Commit))])
	}
	return r.Image
}

func (x *course) port() int {
	if p := x.m.placed(x.a.ID, x.e.Name, x.rel.ID); p != nil {
		return p.Port
	}
	return 0
}

// record makes the new release the live one, in one step.
func (x *course) record() error {
	m, now := x.m, core.Now()
	set := x.rel.Then[x.e.Name]
	port := x.port()
	x.rel.Worked = true
	x.run.SwitchedAt = now
	if x.watchesLater() {
		x.run.WatchUntil = at(m.now().Add(time.Duration(x.e.Watch.Minutes) * time.Minute))
	}
	return m.change(x, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`UPDATE dep_places SET state='standby', since=? WHERE app=? AND env=? AND state='live' AND release<>?`, now, x.a.ID, x.e.Name, x.rel.ID); err != nil {
			return err
		}
		if err := insertPlace(tx, Place{App: x.a.ID, Env: x.e.Name, Release: x.rel.ID, State: live, Port: port, Settings: set, Since: now}); err != nil {
			return err
		}
		return errors.Join(putRelease(tx, x.rel), putRun(tx, x.run))
	})
}

func (x *course) watchesLater() bool { return x.has("watch") && x.e.Watch.Minutes > 0 }

// after is everything behind the switch: the old version finishes its work and
// waits, and late database steps run.
func (x *course) after() error {
	m := x.m
	// A stop comes too late here. What still runs keeps the former context, so
	// this is a copy.
	late := *x
	late.Ctx = x.With(m.life)
	x = &late
	if x.run.Kind == kindBack || x.run.Kind == kindAutomatic {
		why := map[string]string{kindBack: "back", kindAutomatic: "automatic"}[x.run.Kind]
		if _, err := m.editEnv(x, x.a.ID, x.e.Name, func(e *Env) error {
			if e.Trigger != nil {
				e.Frozen = &Frozen{Since: core.Now(), Why: why}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var err error
	if x.has("finish") {
		err = x.step("finish", func() error {
			// The entrance already sends new visitors to the new version. Old
			// connections get their time while the old version waits.
			f := x.former()
			// Only the former version waits; one before it only takes memory.
			for _, p := range m.placesOf(x.a.ID, x.e.Name) {
				if p.State == standby && p.Release != f {
					if _, err := m.stopUnit(x.Ctx, x.a, x.at.Account, x.e.Name, p.Release, 0); err == nil {
						_ = m.unplace(x, x.a.ID, x.e.Name, p.Release)
					}
				}
			}
			if f == "" || f == x.rel.ID || x.halted {
				if x.halted && f != "" && f != x.rel.ID {
					return m.unplace(x, x.a.ID, x.e.Name, f)
				}
				return nil
			}
			x.book.say("The former version finishes its requests and waits for an hour in case you go back.")
			return nil
		})
	}
	if err == nil && x.has("database") && x.a.Database.When == "after" && x.run.step("database").State != stepDone {
		err = x.database()
	}
	if x.a.Plan.Style == release.Static && x.former() != "" && x.former() != x.rel.ID {
		err = errors.Join(err, m.unplace(x, x.a.ID, x.e.Name, x.former()))
	}
	if x.watchesLater() {
		x.enter("watch")
	}
	return err
}

// trial leads only some visitors to the new version at first and judges by
// their errors (DEP-07).
func (x *course) trial() error {
	m := x.m
	old := m.place(x.a.ID, x.e.Name, live)
	if x.e.Trial == 0 || old == nil || x.halted || old.Release == x.rel.ID || x.a.Plan.Style == release.Static || x.run.Kind != kindRelease && x.run.Kind != kindPromote {
		return nil
	}
	d, ok := m.entrance()
	if !ok || len(d.AddressesOf(x.a.ID, x.e.Name)) == 0 {
		return nil
	}
	port := x.port()
	s := dom.Served{Ways: []dom.ServedWay{{Port: old.Port, Weight: 100 - x.e.Trial}, {Port: port, Weight: x.e.Trial}}, Assets: x.rel.Plan.Assets}
	m.lead(x.a.ID, x.e.Name, &s)
	if err := m.relead(x.Ctx, x.a.ID, x.e.Name); err != nil {
		return err
	}
	x.book.say("%d percent of the visitors use the new version now.", x.e.Trial)
	x.EmitFor("deployment.switched", m.object(x.a, x.e.Name), core.Data{"app": x.a.Name, "env": x.e.Name, "label": x.e.Label, "release": x.rel.ID, "former": old.Release, "version": version(x.rel), "run": x.run.ID, "share": x.e.Trial, "person": x.run.Person})
	from := m.now()
	for m.now().Sub(from) < m.trialTime {
		select {
		case <-x.Done():
			return x.Err()
		case <-time.After(m.tick):
		}
		was, err1 := d.Numbers(x, x.a.ID, x.e.Name, old.Port, from, m.now())
		now, err2 := d.Numbers(x, x.a.ID, x.e.Name, port, from, m.now())
		if err1 != nil || err2 != nil {
			continue
		}
		a, b := signsOf(was), signsOf(now)
		if worse(a, b) {
			x.run.Before, x.run.After = &a, &b
			f := fault.Spec("DEP-07-E2").With("before", a.Errors).With("after", b.Errors)
			f.Message = fmt.Sprintf("Errors rose from %.1f to %.1f percent, so visitors were moved back.", a.Errors, b.Errors)
			x.inspect = true
			m.lead(x.a.ID, x.e.Name, nil)
			return errors.Join(f, m.relead(x.With(m.life), x.a.ID, x.e.Name))
		}
		if s, ok := m.stateOf(x.a.ID, x.e.Name, x.rel.ID); ok && !s.Running() {
			return fault.New(422, "DEP-PROGRAM-ENDED", "The new version ended by itself while some visitors used it.", "All visitors are back at the former version.").With("code", s.Code).With("reason", s.Reason)
		}
		if b.Requests >= 200 {
			break
		}
	}
	return nil
}
