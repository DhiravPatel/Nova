package broker

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---- The messages of BuildKit ------------------------------------------------

// field is one value of a protobuf message: a number or bytes.
type field struct {
	no    int
	n     uint64
	bytes []byte
}

var errTrace = errors.New("the engine's report about the build cannot be read")

// fields reads one level of a message. It reserves no memory by what the
// message says about itself.
func fields(b []byte) (out []field, err error) {
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 || key>>3 == 0 || key>>3 > 1<<29 {
			return nil, errTrace
		}
		b = b[n:]
		f := field{no: int(key >> 3)}
		switch key & 7 {
		case 0:
			if f.n, n = binary.Uvarint(b); n <= 0 {
				return nil, errTrace
			}
			b = b[n:]
		case 1, 5:
			size := 8
			if key&7 == 5 {
				size = 4
			}
			if len(b) < size {
				return nil, errTrace
			}
			b = b[size:]
		case 2:
			l, n := binary.Uvarint(b)
			if n <= 0 || l > uint64(len(b)-n) {
				return nil, errTrace
			}
			f.bytes, b = b[n:n+int(l)], b[n+int(l):]
		default:
			return nil, errTrace
		}
		out = append(out, f)
	}
	return out, nil
}

// vertex is one step as BuildKit reports it.
type vertex struct {
	digest, name, err          string
	cached, started, completed bool
}

type vertexLog struct {
	digest string
	bad    bool
	text   []byte
}

// readTrace reads a moby.buildkit.v1.StatusResponse, as far as NOVA shows it.
func readTrace(b []byte) (steps []vertex, logs []vertexLog, err error) {
	top, err := fields(b)
	for _, m := range top {
		if err != nil {
			break
		}
		if m.no != 1 && m.no != 3 {
			continue
		}
		var l []field
		if l, err = fields(m.bytes); err != nil {
			break
		}
		if m.no == 1 {
			var v vertex
			for _, f := range l {
				switch f.no {
				case 1:
					v.digest = string(f.bytes)
				case 3:
					v.name = string(f.bytes)
				case 4:
					v.cached = f.n != 0
				case 5:
					v.started = true
				case 6:
					v.completed = true
				case 7:
					v.err = string(f.bytes)
				}
			}
			steps = append(steps, v)
			continue
		}
		var g vertexLog
		for _, f := range l {
			switch f.no {
			case 1:
				g.digest = string(f.bytes)
			case 3:
				g.bad = f.n == 2
			case 4:
				g.text = f.bytes
			}
		}
		logs = append(logs, g)
	}
	return steps, logs, err
}

// ---- From messages to steps ----------------------------------------------------

// failure is the step that ended a build.
type failure struct {
	step, name string
	code       int
	reason     string
	no, of     int
}

// story turns the messages of either builder into steps and lines.
type story struct {
	t       *teller
	n       int
	steps   map[string]*storyStep
	failed  *failure
	classic *storyStep
}

type storyStep struct {
	id, name string
	out, bad *liner
	end      tail // of its words, to recognise why it failed
	ended    bool
}

const maxSteps = 2000

var (
	stepNumber = regexp.MustCompile(`^\[(?:[^\]]* )?([0-9]{1,4})/([0-9]{1,4})\]`)
	exitCode   = regexp.MustCompile(`(?:exit code: |non-zero code: )([0-9]{1,3})`)
	noMemory   = regexp.MustCompile(`(?i)out of memory|cannot allocate memory|bad_alloc|memoryerror|enomem|memory exhausted`)
	noSpace    = regexp.MustCompile(`(?i)no space left on device|enospc`)
)

func newStory(t *teller) *story { return &story{t: t, steps: map[string]*storyStep{}} }

func (s *story) begin(name string) *storyStep {
	s.n++
	x := &storyStep{id: "step-" + strconv.Itoa(s.n), name: name, end: tail{most: 4 << 10}}
	x.out = &liner{to: func(l string) { s.t.line(x.id, l, false) }}
	x.bad = &liner{to: func(l string) { s.t.line(x.id, l, true) }}
	s.t.begin(x.id)
	s.t.line(x.id, name, false)
	return x
}

func (x *storyStep) say(b []byte, bad bool) {
	_, _ = x.end.Write(b)
	if bad {
		_, _ = x.bad.Write(b)
	} else {
		_, _ = x.out.Write(b)
	}
}

func (s *story) finish(x *storyStep, err string) {
	if x.ended {
		return
	}
	x.ended = true
	x.out.flush()
	x.bad.flush()
	if err == "" {
		s.t.end(x.id, 0, "")
		return
	}
	f := &failure{step: x.id, name: x.name, code: 1, reason: "exit"}
	if m := exitCode.FindStringSubmatch(err); m != nil {
		f.code, _ = strconv.Atoi(m[1])
	}
	if m := stepNumber.FindStringSubmatch(x.name); m != nil {
		f.no, _ = strconv.Atoi(m[1])
		f.of, _ = strconv.Atoi(m[2])
	}
	words := err + "\n" + string(x.end.b)
	switch {
	case strings.Contains(err, "context canceled"):
		// Another one failed. This one is ended after it, by abandon, so that
		// the first bad end in the news is the reason.
		return
	case noSpace.MatchString(words):
		f.reason = "disk"
	case f.code == 137 || noMemory.MatchString(words):
		f.reason = "memory"
	}
	s.t.line(x.id, err, true)
	s.t.end(x.id, f.code, f.reason)
	if s.failed == nil {
		s.failed = f
	}
}

// trace takes a message of BuildKit. Its own preparations appear only if they
// fail.
func (s *story) trace(b []byte) error {
	steps, logs, err := readTrace(b)
	if err != nil {
		return err
	}
	for _, v := range steps {
		x := s.steps[v.digest]
		shown := v.err != "" || v.started && (strings.HasPrefix(v.name, "[") && !strings.HasPrefix(v.name, "[internal]") || v.name == "exporting to image")
		if x == nil && shown && len(s.steps) < maxSteps {
			x = s.begin(v.name)
			s.steps[v.digest] = x
			if v.cached {
				s.t.line(x.id, "Unchanged since an earlier build.", false)
			}
		}
		if x != nil && (v.completed || v.err != "") {
			s.finish(x, v.err)
		}
	}
	for _, l := range logs {
		if x := s.steps[l.digest]; x != nil && !x.ended {
			x.say(l.text, l.bad)
		}
	}
	return nil
}

var (
	classicStep  = regexp.MustCompile(`^Step ([0-9]{1,4})/([0-9]{1,4}) : (.*)`)
	classicNoise = regexp.MustCompile(`^(?: ---> |Successfully built [0-9a-f]{12}\n|Successfully tagged nova/)`)
)

// words takes a piece of the classic builder's text. It mixes its own words
// with those of the programs: a program can only make the log look odd. What
// comes from the error output is written in red.
func (s *story) words(text string) {
	if m := classicStep.FindStringSubmatch(text); m != nil && s.n < maxSteps {
		if s.classic != nil {
			s.finish(s.classic, "")
		}
		s.classic = s.begin("[" + m[1] + "/" + m[2] + "] " + m[3])
		return
	}
	if s.classic == nil || text == "\n" {
		return
	}
	if classicNoise.MatchString(text) {
		s.classic.out.flush() // the program's last line may have no end
		return
	}
	s.classic.say([]byte(text), strings.HasPrefix(text, "\x1b[91m"))
}

// ---- Session ---------------------------------------------------------------

// BuildKit fetches images only if the caller keeps a line open on which it
// could ask for access data, files and secrets. NOVA's line answers that it is
// alive and offers nothing: images are fetched without signing in, and no
// build can reach anything through it. Only a build for people has more to
// offer: the secrets and the access that were chosen for it (registries.go).
func (e *engine) session(ctx context.Context) (id string, end func(), err error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", e.socket)
	if err != nil {
		return "", nil, err
	}
	id = strings.ToLower(rand.Text())
	more, offers := moreOf(ctx), ""
	for _, m := range more.offers() {
		offers += "X-Docker-Expose-Session-Grpc-Method: " + m + "\r\n"
	}
	_ = conn.SetDeadline(time.Now().Add(patience))
	_, err = fmt.Fprintf(conn, "POST /v1.%d/session HTTP/1.1\r\nHost: engine\r\nConnection: Upgrade\r\nUpgrade: h2c\r\nX-Docker-Expose-Session-Uuid: %s\r\nX-Docker-Expose-Session-Name: nova\r\nX-Docker-Expose-Session-Grpc-Method: /grpc.health.v1.Health/Check\r\n%sContent-Length: 0\r\n\r\n", e.minor, id, offers)
	r := bufio.NewReader(conn)
	var res *http.Response
	if err == nil {
		res, err = http.ReadResponse(r, nil) //nolint:bodyclose // the connection goes on
	}
	if err == nil && res.StatusCode != http.StatusSwitchingProtocols {
		err = &refusal{res.StatusCode, "no session"}
	}
	if err != nil {
		conn.Close()
		return "", nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	l := &single{conn: &buffered{conn, r}, over: make(chan struct{})}
	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true)
	srv := &http.Server{Protocols: p, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !more.answer(w, r) {
			alive(w, r)
		}
	}), ReadHeaderTimeout: patience}
	go func() { _ = srv.Serve(l) }()
	return id, func() { srv.Close(); conn.Close() }, nil
}

// alive answers "is it serving" with yes and everything else with "unknown".
func alive(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, 64<<10))
	h := w.Header()
	h.Set("Content-Type", "application/grpc")
	h.Set("Trailer", "Grpc-Status")
	if r.URL.Path != "/grpc.health.v1.Health/Check" {
		h.Set("Grpc-Status", "12")
		return
	}
	_, _ = w.Write([]byte{0, 0, 0, 0, 2, 0x08, 1})
	h.Set("Grpc-Status", "0")
}

// buffered gives back what was read too far.
type buffered struct {
	net.Conn
	r *bufio.Reader
}

func (b *buffered) Read(p []byte) (int, error) { return b.r.Read(p) }

// single is a listener with exactly one connection.
type single struct {
	mu   sync.Mutex
	conn net.Conn
	once sync.Once
	over chan struct{}
}

func (s *single) Accept() (net.Conn, error) {
	s.mu.Lock()
	c := s.conn
	s.conn = nil
	s.mu.Unlock()
	if c != nil {
		return c, nil
	}
	<-s.over
	return nil, net.ErrClosed
}
func (s *single) Close() error   { s.once.Do(func() { close(s.over) }); return nil }
func (s *single) Addr() net.Addr { return &net.UnixAddr{Name: "engine", Net: "unix"} }

// jsonText is for values that the engine takes as JSON in a query.
func jsonText(v any) string { b, _ := json.Marshal(v); return string(b) }

func sorted[V any](m map[string]V) []string {
	l := make([]string, 0, len(m))
	for k := range m {
		l = append(l, k)
	}
	slices.Sort(l)
	return l
}
