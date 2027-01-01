package broker

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nova-desktop/nova/internal/db/recipe"
	"github.com/nova-desktop/nova/internal/fault"
)

// Two fixed lines for the shell inside a container; the words behind them are
// its arguments and never read as commands. The engine cannot end a program
// that it started in a container, so the program first tells its number, and
// the second line ends it by that.
const (
	tellNumber = `echo "$$" >&2; exec "$@"`
	endNumber  = `kill -KILL "$1"`
)

var programNumber = regexp.MustCompile(`^[0-9]{1,10}$`)

// exitError is a program that ended with an error.
type exitError struct {
	code int
	said string // the end of what it said
}

func (x *exitError) Error() string { return fmt.Sprintf("code %d: %s", x.code, x.said) }

// exec runs a command of package recipe in a container and waits for its end.
// in follows after c.Stdin, out gets its output. If ctx ends, in breaks off or
// out takes nothing more, the program is ended.
//
// The environment of the command is not shown by the engine when somebody
// inspects the container, and only root and the same account can read it
// inside. The arguments are visible to all, so no password is in them.
func (e *engine) exec(ctx context.Context, id string, c recipe.Command, in io.Reader, out io.Writer) error {
	if err := valid(id); err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Env": c.Env,
		"Cmd": append([]string{"/bin/sh", "-c", tellNumber, "nova"}, c.Argv...)})
	var made struct{ ID string }
	if err := e.ask(ctx, http.MethodPost, "/containers/"+id+"/exec", nil, body, &made); err != nil {
		return err
	}
	if err := valid(made.ID); err != nil {
		return err
	}
	conn, r, err := e.line(ctx, made.ID, false)
	if err != nil {
		return err
	}
	defer conn.Close()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	go func() {
		from := io.Reader(strings.NewReader(c.Stdin))
		if in != nil {
			from = io.MultiReader(from, in)
		}
		src := &source{r: from}
		_, err := io.Copy(conn, src)
		switch {
		case src.err != nil:
			stop(src.err) // never tell the program that this was the end
		case err == nil:
			_ = conn.CloseWrite()
		}
	}()
	said := &tail{most: 4 << 10}
	var number atomic.Pointer[string]
	over := make(chan error, 1)
	go func() { over <- split(r, out, &numberFirst{to: said, number: &number}) }()
	select {
	case err = <-over:
	case <-ctx.Done():
		err = context.Cause(ctx)
	}
	if err != nil {
		e.end(context.WithoutCancel(ctx), id, made.ID, &number)
		return err
	}
	// The line is closed a moment before the engine notes the code. A program
	// that is still there afterwards is ended, whatever the reason to leave.
	err = errors.New("the program closed its output and went on")
	for range 50 {
		var x struct {
			Running  bool
			ExitCode *int
		}
		if e := e.read(ctx, "/exec/"+made.ID+"/json", nil, &x); e != nil {
			err = e
			break
		}
		if !x.Running && x.ExitCode != nil {
			if *x.ExitCode != 0 {
				return &exitError{*x.ExitCode, strings.ToValidUTF8(strings.TrimSpace(string(said.b)), "")}
			}
			return nil
		}
		select {
		case <-time.After(100 * time.Millisecond):
			continue
		case <-ctx.Done():
			err = ctx.Err()
		}
		break
	}
	e.end(context.WithoutCancel(ctx), id, made.ID, &number)
	return err
}

// end stops a program that still runs.
func (e *engine) end(ctx context.Context, id, run string, number *atomic.Pointer[string]) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for range 20 {
		if number.Load() != nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	n := number.Load()
	var x struct{ Running bool }
	if n == nil || e.read(ctx, "/exec/"+run+"/json", nil, &x) != nil || !x.Running {
		return
	}
	body, _ := json.Marshal(map[string]any{"Cmd": []string{"/bin/sh", "-c", endNumber, "nova", *n}})
	var made struct{ ID string }
	if e.ask(ctx, http.MethodPost, "/containers/"+id+"/exec", nil, body, &made) == nil && valid(made.ID) == nil {
		_ = e.ask(ctx, http.MethodPost, "/exec/"+made.ID+"/start", nil, []byte(`{"Detach":true}`), nil)
	}
	for x.Running && e.read(ctx, "/exec/"+run+"/json", nil, &x) == nil && x.Running {
		time.Sleep(100 * time.Millisecond)
	}
}

// line starts the program and keeps the connection as a line to it. The usual
// client cannot close one direction alone, which is how the end of the input
// is told, so the request is written by hand. It holds nothing but an identity.
func (e *engine) line(ctx context.Context, run string, tty bool) (*net.UnixConn, *bufio.Reader, error) {
	var d net.Dialer
	c, err := d.DialContext(ctx, "unix", e.socket)
	if err != nil {
		return nil, nil, err
	}
	conn := c.(*net.UnixConn)
	body := `{"Detach":false,"Tty":` + strconv.FormatBool(tty) + `}`
	_ = conn.SetDeadline(time.Now().Add(patience))
	_, err = fmt.Fprintf(conn, "POST /v1.%d/exec/%s/start HTTP/1.1\r\nHost: engine\r\nContent-Type: application/json\r\nConnection: Upgrade\r\nUpgrade: tcp\r\nContent-Length: %d\r\n\r\n%s", e.minor, run, len(body), body)
	r := bufio.NewReaderSize(conn, 64<<10)
	var res *http.Response
	if err == nil {
		res, err = http.ReadResponse(r, nil) //nolint:bodyclose // the body is the connection, which goes on
	}
	if err == nil && res.StatusCode != http.StatusSwitchingProtocols && res.StatusCode != http.StatusOK {
		var m struct{ Message string }
		b, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
		_ = json.Unmarshal(b, &m)
		err = &refusal{res.StatusCode, m.Message}
	}
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, r, nil
}

// split takes the two outputs apart, which the engine sends in frames.
func split(r io.Reader, out, bad io.Writer) error {
	var h [8]byte
	for {
		if _, err := io.ReadFull(r, h[:]); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		to := out
		if h[0] == 2 {
			to = bad
		}
		if _, err := io.CopyN(to, r, int64(binary.BigEndian.Uint32(h[4:]))); err != nil {
			return err
		}
	}
}

// ask sends a body that was built here and reads the short answer.
func (e *engine) ask(ctx context.Context, method, path string, q map[string][]string, body []byte, out any) error {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	res, err := e.carry(ctx, method, path, q, "application/json", r)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil || out == nil {
		return err
	}
	return json.Unmarshal(b, out)
}

// source remembers whether reading failed, which io.Copy mixes with writing.
type source struct {
	r   io.Reader
	err error
}

func (s *source) Read(p []byte) (int, error) {
	n, err := s.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		s.err = err
	}
	return n, err
}

// tail keeps the end of what is written.
type tail struct {
	b    []byte
	most int
}

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if n := len(t.b) - t.most; n > 0 {
		t.b = append(t.b[:0], t.b[n:]...)
	}
	return len(p), nil
}

// numberFirst takes the first line, which tellNumber wrote, for itself.
type numberFirst struct {
	to     io.Writer
	line   []byte
	number *atomic.Pointer[string]
	past   bool
}

func (w *numberFirst) Write(p []byte) (int, error) {
	if w.past {
		return w.to.Write(p)
	}
	w.line = append(w.line, p...)
	i := bytes.IndexByte(w.line, '\n')
	if i < 0 && len(w.line) < 64 {
		return len(p), nil
	}
	w.past = true
	if i >= 0 && programNumber.Match(w.line[:i]) {
		n := string(w.line[:i])
		w.number.Store(&n)
		w.line = w.line[i+1:]
	}
	_, err := w.to.Write(w.line)
	return len(p), err
}

// script runs statements and returns the short answer.
func (e *engine) script(ctx context.Context, id, kind, text string, a recipe.Access) (string, error) {
	c, err := recipe.Script(kind, text, a)
	if err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	out := &tail{most: 64 << 10}
	err = e.exec(ctx, id, c, nil, out)
	return strings.TrimSpace(string(out.b)), err
}

// told turns the failure of a program into a fault. Its words are only a
// detail, shortened and without the passwords.
func (e *engine) told(err error, code, message, next string, secrets ...string) error {
	var x *exitError
	if !errors.As(err, &x) {
		return e.plainly(err)
	}
	return fault.New(502, code, message, next).WithDetail(withoutSecrets(recipe.Words(x.said), secrets)).With("exit", strconv.Itoa(x.code))
}

func withoutSecrets(s string, secrets []string) string {
	for _, p := range secrets {
		if len(p) >= 4 {
			s = strings.ReplaceAll(s, p, covered)
		}
	}
	if len(s) > 1000 {
		s = "…" + strings.ToValidUTF8(s[len(s)-1000:], "")
	}
	return s
}
