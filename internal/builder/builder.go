// Package builder builds foreign code in a throwaway sandbox (DEP-05). Its
// first half is what Core uses: Dial and Build. The rest runs only in the part
// `nova builder`.
//
// The border is made by systemd and not by this program: a fresh account for
// each connection, an own view of the files, no way to this server or to
// private networks (packaging/systemd/nova-builder@.service). What this
// program adds are the limits of each build, the end of all processes after
// each step, the hiding of secrets and the check of archives. It refuses to
// build when it finds the border open. See docs/decisions/releases.md.
//
// On a system without systemd (development on a Mac) the same steps run as
// plain child processes. That is no border: Isolated is false there.
package builder

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/paths"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Places in the sandbox. A result may name them, because an environment of
// Python holds absolute paths; relocate.Relocate corrects that after
// unpacking:
//
//	relocate.Relocate(dir, builder.AppDir(plan), dir)
//	relocate.Relocate(dir, builder.RuntimeDir("python"), folderOfPython)
const (
	workRoot = "/var/tmp/nova-build"
	// Prefix is where the files of the commit lie during the build.
	Prefix = workRoot + "/app"
)

// AppDir is the folder of the application during the build.
func AppDir(p release.Plan) string { return path.Join(Prefix, p.Dir) }

// RuntimeDir is the folder of a language during the build.
func RuntimeDir(lang string) string { return path.Join(workRoot, "rt", lang) }

// Socket is where Core reaches the Builder. narrow is the one whose network
// ends at the sources of packages.
func Socket(d paths.Dirs, narrow bool) string {
	if narrow && !d.Dev {
		return filepath.Join(d.Run, "builder-narrow.sock")
	}
	return filepath.Join(d.Run, "builder.sock")
}

// Isolated reports whether builds on this system run behind a border.
func Isolated() bool { return runtime.GOOS == "linux" && !paths.FromEnv().Dev }

type narrowKey struct{}

// Dial reaches the Builder. Build tells it by the context which of the two
// sockets it needs.
func Dial(d paths.Dirs) rpc.Dialer {
	return func(ctx context.Context) (c netConn, err error) {
		narrow, _ := ctx.Value(narrowKey{}).(bool)
		return rpc.Unix(Socket(d, narrow))(ctx)
	}
}

// Opener opens an archive at the moment when the Builder can take it. size is
// -1 if it is not known.
type Opener func(ctx context.Context) (r io.ReadCloser, size int64, err error)

// Sources are the archives (plain tar) for one build.
type Sources struct {
	// Source holds the files of the commit; its root is the repository.
	Source Opener
	// Runtimes holds an archive for each language of the plan, with bin/ in
	// its root.
	Runtimes map[string]Opener
	// Store is the kept store of packages, or nil.
	Store Opener
}

// Build carries one build out. The archives pass through without being
// collected: a slow receiver slows the sender down. onNews hears of
// everything but Built, in order, and may be nil. result receives the archive
// of the application; store, which may be nil, the store of packages, and only
// if the plan keeps one. What was written is worth nothing if Build returns an
// error. Ending ctx ends the build.
func Build(ctx context.Context, dial rpc.Dialer, in release.BuildIn, sources Sources, onNews func(release.News), result, store io.Writer) (release.Built, error) {
	var built release.Built
	if sources.Source == nil {
		return built, errors.New("builder: no files to build")
	}
	for _, r := range in.Plan.Runtimes {
		if sources.Runtimes[r.Lang] == nil {
			return built, errors.New("builder: no archive for " + r.Lang)
		}
	}
	p, err := json.Marshal(in)
	if err != nil {
		return built, err
	}
	ctx, cancel := context.WithCancel(context.WithValue(ctx, narrowKey{}, in.Packages))
	defer cancel()
	call, err := rpc.Open(ctx, dial, rpc.Request{Op: release.OpBuild, Params: p})
	if err != nil {
		return built, fault.Unavailable("The Builder").WithDetail(err.Error())
	}
	defer call.Close()

	sent := make(chan error, 1)
	go func() {
		err := sendAll(ctx, call.Stream, in.Plan, sources)
		if err != nil && !errors.Is(err, errGone) {
			cancel() // the Builder must not wait for the rest
		}
		sent <- err
	}()
	err = receive(call, onNews, &built, result, store)
	cancel()
	call.Close()
	// A source that failed is the cause; that the call ended is its effect.
	if serr := <-sent; serr != nil && err != nil && !errors.Is(serr, errGone) && !errors.Is(serr, context.Canceled) {
		return built, serr
	}
	return built, err
}

func sendAll(ctx context.Context, s *rpc.Stream, p release.Plan, from Sources) error {
	one := func(name string, open Opener) error {
		r, size, err := open(ctx)
		if err != nil {
			return err
		}
		stop := context.AfterFunc(ctx, func() { r.Close() })
		defer func() {
			if stop() {
				r.Close()
			}
		}()
		return sendPiece(s, name, size, r)
	}
	if err := one(pieceSource, from.Source); err != nil {
		return err
	}
	for _, r := range p.Runtimes {
		if err := one(pieceRuntime+r.Lang, from.Runtimes[r.Lang]); err != nil {
			return err
		}
	}
	if from.Store != nil {
		if err := one(pieceStore, from.Store); err != nil {
			return err
		}
	}
	if err := s.CloseSend(); err != nil {
		return errGone
	}
	return nil
}

func receive(call *rpc.Call, onNews func(release.News), built *release.Built, result, store io.Writer) error {
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return fault.Unavailable("The Builder") // an answer without a result
		}
		if err != nil {
			return err
		}
		var n release.News
		if f.Message == nil {
			return errOrder
		}
		if err := json.Unmarshal(f.Message, &n); err != nil {
			return err
		}
		if n.Built != nil {
			*built = *n.Built
			break
		}
		if onNews != nil {
			onNews(n)
		}
	}
	got := false
	for {
		p, err := nextPiece(call.Recv)
		if errors.Is(err, io.EOF) {
			if !got {
				return fault.Unavailable("The Builder")
			}
			return nil
		}
		if err != nil {
			return err
		}
		to := io.Discard
		switch {
		case p.Name == pieceResult && !got:
			to, got = result, true
		case p.Name == pieceStore && got:
			if store != nil {
				to = store
			}
		default:
			return errOrder
		}
		if _, err := io.Copy(to, p); err != nil {
			return err
		}
	}
}

// self is the program that a step begins with.
func self() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(exe)
}
