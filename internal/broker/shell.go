package broker

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/broker/guard"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
)

// A shell inside a container (CTR-08). To the browser it speaks the same
// language as the shells of the server (internal/worker/trm/keep), but there
// is no keeper: it ends with its window.

// HelperImage has the tools for containers without a shell.
const HelperImage = "docker.io/library/busybox:stable"

const (
	// The shell tells its number first, as in exec.go, because the engine
	// cannot end a program that it started.
	tellAndStay  = `echo "$$"; exec "$0"`
	hangUp       = `kill -HUP "$1"; sleep 1; kill -KILL "$1"`
	shellWindow  = 256 << 10 // so much may be on its way to the screen
	shellPiece   = 32 << 10
	helperLife   = "28800" // seconds, if nobody ends it
	maxSide      = 1000
	shellStandby = 30 * time.Second
)

var shells = []string{"/bin/bash", "/usr/bin/bash", "/bin/ash", "/bin/sh", "/usr/bin/sh", "/bin/zsh"}

func (e *engine) findShell(ctx context.Context, id string) (string, error) {
	for _, s := range shells {
		if _, ok, err := e.stat(ctx, id, s); err != nil {
			return "", e.plainly(err)
		} else if ok {
			return s, nil
		}
	}
	return "", fault.Spec("CTR-08-E1")
}

func (b *broker) shell(c *ops.Call, in api.ShellIn, s *rpc.Stream) error {
	if in.Cols < 1 || in.Rows < 1 || in.Cols > maxSide || in.Rows > maxSide {
		return fault.Invalid("cols", "This is not the size of a window.")
	}
	e, err := b.writable(c, in.Engine)
	if err != nil {
		return err
	}
	x, raw, err := e.same(c, in.Ref)
	if err != nil {
		return err
	}
	if x.State.Status != "running" {
		return fault.New(409, "CTR-NOT-RUNNING", "A shell needs a running container.", "Start it first.")
	}
	// Whoever is inside has all rights that the container has. An exception
	// that lets it run does not open it for people without administrator
	// rights.
	if err := decideOn(e.scene(c, in.Rules).judge(x, raw), in.Who, true); err != nil {
		return err
	}
	id, shell := in.ID, ""
	if in.Helper {
		if !in.Who.Admin || !in.Who.Reason || !in.Who.Critical {
			return fault.New(403, "CTR-HELPER-ADMINS", "Only administrators may start a helper container.", "Ask an administrator.")
		}
		if id, err = b.helper(c, e, x, in); err != nil {
			return err
		}
		defer func() { _ = e.discard(c, id) }()
		shell = "/bin/sh"
	} else if shell, err = e.findShell(c, id); err != nil {
		return err
	}
	l := &inside{e: e, s: s, id: id, of: in.ID, room: make(chan struct{}, 1), size: make(chan keep.Size, 1)}
	return l.run(c, in, x, shell)
}

// helper starts a container with tools in the network and among the programs
// of another one. It does not see its files.
func (b *broker) helper(c *ops.Call, e *engine, x body, in api.ShellIn) (string, error) {
	img, err := e.says(c, HelperImage)
	if absent(err) {
		return "", fault.New(404, "CTR-IMAGE-ABSENT", "The image with the tools is not on this server.", "Fetch it first.").With("image", HelperImage)
	} else if err != nil {
		return "", e.plainly(err)
	}
	project := ownerOf(x.Config.Labels)
	top := obj{"Image": img.ID, "Entrypoint": []string{"/bin/sleep"}, "Cmd": []string{helperLife}, "Env": []string{},
		"HostConfig": obj{"NetworkMode": "container:" + x.ID, "PidMode": "container:" + x.ID, "AutoRemove": true, "CapDrop": []string{"ALL"}, "SecurityOpt": []string{"no-new-privileges"},
			"Memory": int64(128 << 20), "PidsLimit": 100, "LogConfig": obj{"Type": "none"}}}
	marks(top, "", nil, true)
	top["Labels"].(obj)[api.LabelHelper] = x.ID
	raw, _ := json.Marshal(top)
	s := e.scene(c, in.Rules)
	if err := decide(guard.Check(raw, guard.Facts{Policy: in.Rules.Policy, Podman: e.podman, Project: s.rules.Same(project), Own: true, Production: in.Rules.Production, Cloud: in.Rules.Cloud,
		Container: func(n string) guard.Group { return s.containers()[n] }}), in.Who); err != nil {
		return "", err
	}
	id, err := e.create(c, x.Name+api.KeptEnd+"tools-"+strings.ToLower(rand.Text()[:6]), raw)
	if err == nil {
		if err = e.post(c, "/containers/"+id+"/start", nil); err != nil {
			_ = e.discard(c, id)
		}
	}
	return id, e.plainly(err)
}

type inside struct {
	e       *engine
	s       *rpc.Stream
	id, of  string // of may have a helper beside it
	program string // of the program, as the engine calls it

	mu    sync.Mutex
	sent  uint64
	acked uint64
	room  chan struct{}
	size  chan keep.Size
}

func (l *inside) json(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = l.s.Write(append([]byte{keep.KJSON}, b...))
	return err
}

func (l *inside) run(c *ops.Call, in api.ShellIn, x body, shell string) error {
	wish := obj{"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Tty": true, "Env": []string{"TERM=xterm-256color"}, "Cmd": []string{shell, "-c", tellAndStay, shell}}
	account := x.Config.User
	if in.Root || in.Helper {
		wish["User"], account = "0:0", "root"
	}
	if account == "" {
		account = "root"
	}
	raw, _ := json.Marshal(wish)
	var made struct{ ID string }
	if err := l.e.ask(c, http.MethodPost, "/containers/"+l.id+"/exec", nil, raw, &made); err != nil {
		return l.e.plainly(err)
	}
	if err := valid(made.ID); err != nil {
		return err
	}
	l.program = made.ID
	conn, r, err := l.e.line(c, made.ID, true)
	if err != nil {
		return l.e.plainly(err)
	}
	defer conn.Close()
	l.resize(c, keep.Size{Cols: in.Cols, Rows: in.Rows})
	_ = conn.SetReadDeadline(time.Now().Add(shellStandby))
	number, err := firstNumber(r)
	_ = conn.SetReadDeadline(time.Time{})
	if err != nil {
		return fault.New(502, "CTR-SHELL", "The shell did not start.", "Look at the log of the container.").WithDetail(err.Error())
	}
	defer l.end(c, shell, number, wish["User"])

	ctx, cancel := context.WithCancel(c)
	defer cancel()
	info := api.ShellInfo{ID: made.ID, Account: account, Shell: shell, Program: shell[strings.LastIndex(shell, "/")+1:], Cols: in.Cols, Rows: in.Rows, Viewers: 1, StartedAt: now(), ActiveAt: now(), State: keep.Running}
	if err := l.json(obj{"attached": obj{"from": 0, "live": 0, "inputAt": 0, "reset": true, "info": info}}); err != nil {
		return err
	}
	gone := make(chan struct{})
	go func() { defer close(gone); l.input(ctx, conn) }()
	go func() {
		for {
			select {
			case z := <-l.size:
				l.resize(ctx, z)
			case <-ctx.Done():
				return
			}
		}
	}()
	over := make(chan struct{})
	go func() { defer close(over); l.output(ctx, r) }()
	select {
	case <-over:
	case <-gone: // the window was closed
		return c.Err()
	case <-c.Done():
		return c.Err()
	}
	info.State, info.EndedAt = keep.Ended, now()
	info.ExitCode, info.Reason = l.why(c)
	return l.json(obj{"info": info})
}

func now() string { return time.Now().UTC().Format("2006-01-02T15:04:05.000Z") }

// firstNumber reads the line of tellAndStay and nothing more.
func firstNumber(r *bufio.Reader) (string, error) {
	line := make([]byte, 0, 32)
	for {
		b, err := r.ReadByte()
		if err != nil {
			return "", errors.New(strings.ToValidUTF8(string(line), ""))
		}
		if b == '\n' {
			break
		}
		if line = append(line, b); len(line) > 500 {
			return "", errors.New(strings.ToValidUTF8(string(line), ""))
		}
	}
	n := string(bytes.TrimSpace(line))
	if !programNumber.MatchString(n) {
		return "", errors.New(strings.ToValidUTF8(n, ""))
	}
	return n, nil
}

// output sends what the shell writes, as fast as the screen draws it.
func (l *inside) output(ctx context.Context, r io.Reader) {
	buf := make([]byte, 9+shellPiece)
	for {
		for {
			l.mu.Lock()
			full := l.sent-l.acked >= shellWindow
			l.mu.Unlock()
			if !full {
				break
			}
			select {
			case <-l.room:
			case <-ctx.Done():
				return
			}
		}
		n, err := r.Read(buf[9:])
		if n > 0 {
			buf[0] = keep.KBytes
			l.mu.Lock()
			binary.BigEndian.PutUint64(buf[1:], l.sent)
			l.sent += uint64(n)
			l.mu.Unlock()
			if _, err := l.s.Write(buf[:9+n]); err != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// input takes keys, answers about what is drawn, and new sizes, until the
// window is closed. The end of the shell does not end it: output tells that,
// and still waits for answers about what is drawn.
func (l *inside) input(ctx context.Context, w io.Writer) {
	at := uint64(0)
	for {
		f, err := l.s.Recv()
		if err != nil {
			return
		}
		if f.Message != nil {
			var m keep.Control
			if json.Unmarshal(f.Message, &m) != nil {
				continue
			}
			if m.Ack != nil {
				l.mu.Lock()
				l.acked = max(l.acked, min(*m.Ack, l.sent))
				l.mu.Unlock()
				select {
				case l.room <- struct{}{}:
				default:
				}
			}
			if z := m.Resize; z != nil && z.Cols > 0 && z.Rows > 0 && z.Cols <= maxSide && z.Rows <= maxSide {
				select { // only the last one counts
				case <-l.size:
				default:
				}
				select {
				case l.size <- *z:
				default:
				}
			}
			continue
		}
		d := f.Data
		if len(d) <= 9 || d[0] != keep.KBytes {
			continue
		}
		pos, b := binary.BigEndian.Uint64(d[1:]), d[9:]
		if pos > at || pos+uint64(len(b)) <= at {
			continue // a gap, or a repetition
		}
		b = b[at-pos:]
		if _, err := w.Write(b); err != nil {
			continue // the shell has ended
		}
		at += uint64(len(b))
		if l.json(obj{"inputAt": at}) != nil || ctx.Err() != nil {
			return
		}
	}
}

func (l *inside) resize(ctx context.Context, z keep.Size) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	_ = l.e.post(ctx, "/exec/"+l.program+"/resize", url.Values{"w": {strconv.Itoa(z.Cols)}, "h": {strconv.Itoa(z.Rows)}})
}

// why tells how the shell ended.
func (l *inside) why(ctx context.Context) (code *int, reason string) {
	// The line closes a moment before the engine notes the end.
	for range 20 {
		if x, _, err := l.e.one(ctx, l.of); err != nil || !slices.Contains([]string{"running", "paused"}, x.State.Status) {
			return nil, "container" // CTR-08-E2
		}
		var x struct {
			Running  bool
			ExitCode *int
		}
		if l.e.read(ctx, "/exec/"+l.program+"/json", nil, &x) == nil && !x.Running && x.ExitCode != nil {
			code = x.ExitCode
			if *code != 137 && *code != 143 { // perhaps the container is just ending
				return code, keep.ByProgram
			}
		}
		select {
		case <-time.After(100 * time.Millisecond):
		case <-ctx.Done():
			return code, keep.ByProgram
		}
	}
	return code, keep.ByProgram
}

// end makes sure that no shell stays behind when its window is closed.
func (l *inside) end(ctx context.Context, shell, number string, user any) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	var x struct{ Running bool }
	if l.e.read(ctx, "/exec/"+l.program+"/json", nil, &x) != nil || !x.Running {
		return
	}
	wish := obj{"Cmd": []string{shell, "-c", hangUp, "nova", number}}
	if user != nil {
		wish["User"] = user
	}
	raw, _ := json.Marshal(wish)
	var made struct{ ID string }
	if l.e.ask(ctx, http.MethodPost, "/containers/"+l.id+"/exec", nil, raw, &made) == nil && valid(made.ID) == nil {
		_ = l.e.ask(ctx, http.MethodPost, "/exec/"+made.ID+"/start", nil, []byte(`{"Detach":true}`), nil)
	}
}
