package broker

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Events of containers that change what people see. Health checks run a
// command every few seconds; those events never reach us.
var watched = []string{"create", "start", "stop", "die", "kill", "oom", "pause", "unpause", "destroy", "rename", "update", "health_status"}

func (b *broker) events(c *ops.Call, in api.EventsIn, s *rpc.Stream) error {
	e, err := b.open(c, in.Engine)
	if err != nil {
		return err
	}
	f, _ := json.Marshal(map[string][]string{"type": {"container"}, "event": watched})
	q := url.Values{"filters": {string(f)}}
	if in.Since > 0 { // only the past
		q.Set("since", seconds(in.Since))
		q.Set("until", seconds(time.Now().UnixNano()))
	}
	res, err := e.send(c, http.MethodGet, "/events", q)
	if err != nil {
		return e.plainly(err)
	}
	defer res.Body.Close()
	if err := s.Send(api.Event{Action: "connected"}); err != nil {
		return err
	}
	d := json.NewDecoder(res.Body)
	for {
		var m struct {
			Action, Status string
			TimeNano       int64 `json:"timeNano"`
			Actor          struct {
				ID         string
				Attributes map[string]string
			}
		}
		if err := d.Decode(&m); err != nil {
			if c.Err() != nil {
				return c.Err()
			}
			if in.Since > 0 && errors.Is(err, io.EOF) {
				return nil
			}
			return unusable(e.place, api.Stopped, err.Error())
		}
		if valid(m.Actor.ID) != nil {
			continue
		}
		x := api.Event{ID: m.Actor.ID, Name: m.Actor.Attributes["name"], Action: m.Action, At: m.TimeNano, Signal: m.Actor.Attributes["signal"]}
		x.ExitCode, _ = strconv.Atoi(m.Actor.Attributes["exitCode"])
		if err := s.Send(x); err != nil {
			return err
		}
	}
}

// seconds writes a time in nanoseconds as the engine reads it.
func seconds(n int64) string { return fmt.Sprintf("%d.%09d", n/1e9, n%1e9) }

const maxLines = 50_000

func (b *broker) logs(c *ops.Call, in api.LogsIn, s *rpc.Stream) error {
	if in.Lines < 0 || in.Lines > maxLines || in.Since < 0 || in.Limit < 0 {
		return fault.Invalid("lines", "Choose a number of lines from 1 to 50,000.")
	}
	q := url.Values{"timestamps": {"1"}, "stdout": {"1"}, "stderr": {"1"}, "tail": {"all"}}
	switch in.Show {
	case "", "all":
	case "output":
		q.Del("stderr")
	case "errors":
		q.Del("stdout")
	default:
		return fault.Invalid("show", "Choose everything, the output or the errors.")
	}
	if in.Lines > 0 {
		q.Set("tail", strconv.Itoa(in.Lines))
	}
	if in.Since > 0 {
		q.Set("since", fmt.Sprintf("%d.%09d", in.Since/1e9, in.Since%1e9))
	}
	if in.Follow {
		q.Set("follow", "1")
	}
	e, err := b.open(c, in.Engine)
	if err != nil {
		return err
	}
	x, _, err := e.same(c, in.Ref)
	if err != nil {
		return err
	}
	l := x.HostConfig.LogConfig
	res, err := e.send(c, http.MethodGet, "/containers/"+in.ID+"/logs", q)
	if err != nil {
		var r *refusal
		if errors.As(err, &r) && r.status != http.StatusNotFound && l.Type != "json-file" && l.Type != "local" && l.Type != "journald" {
			return fault.Spec("CTR-07-E1").With("driver", l.Type).WithDetail(r.message)
		}
		return e.plainly(err)
	}
	defer res.Body.Close()
	limited := l.Type != "json-file" || l.Config["max-size"] != ""
	if err := s.Send(api.LogsHead{Driver: l.Type, Limited: limited, StartedAt: x.State.StartedAt, Secrets: *secrets(x)}); err != nil {
		return err
	}
	d := &demux{r: bufio.NewReaderSize(res.Body, 64<<10), tty: x.Config.Tty}
	n := 0
	ctx, cancel := context.WithCancel(c)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { res.Body.Close() }) // next blocks on it
	defer stop()
	err = logline.Pump(ctx, func() (logline.Raw, error) {
		if n++; in.Limit > 0 && n > in.Limit {
			return logline.Raw{}, io.EOF
		}
		return d.next()
	}, func(b logline.Batch) error { return s.Send(b) })
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil
	}
	return err
}

// demux takes the engine's stream apart. Without a terminal both outputs come
// in one flow of frames: one byte for the output, three empty ones, four for
// the length. A long line comes in several frames.
type demux struct {
	r     *bufio.Reader
	tty   bool
	left  uint32 // of the present frame
	err   int    // output of the present frame
	lines [2]partial
	ready []logline.Raw
}

type partial struct {
	b    []byte
	more int // bytes behind MaxLine that were dropped
}

func (d *demux) next() (logline.Raw, error) {
	for len(d.ready) == 0 {
		if err := d.piece(); err != nil {
			for i := range d.lines { // the last line may have no end
				d.finish(i)
			}
			if len(d.ready) > 0 {
				break
			}
			return logline.Raw{}, err
		}
	}
	l := d.ready[0]
	d.ready = d.ready[1:]
	return l, nil
}

func (d *demux) piece() error {
	if !d.tty && d.left == 0 {
		var h [8]byte
		if _, err := io.ReadFull(d.r, h[:]); err != nil {
			return err
		}
		if h[0] > 3 || h[1]|h[2]|h[3] != 0 {
			return errors.New("the engine's log has an unknown form")
		}
		d.err, d.left = 0, binary.BigEndian.Uint32(h[4:])
		if h[0] >= 2 {
			d.err = 1
		}
		if p := &d.lines[d.err]; len(p.b) > 0 { // a later part repeats the time
			if head, err := d.r.Peek(int(min(d.left, stampMax))); err == nil && sameTime(p.b, head) {
				n, _ := d.r.Discard(strings.IndexByte(string(head), ' ') + 1)
				d.left -= uint32(n)
			}
		}
		if d.left == 0 {
			return nil
		}
	}
	p, err := d.r.Peek(1)
	if err != nil {
		return err
	}
	if n := d.r.Buffered(); n > 1 {
		p, _ = d.r.Peek(n)
	}
	if !d.tty && uint32(len(p)) > d.left {
		p = p[:d.left]
	}
	used := len(p)
	for len(p) > 0 {
		i := strings.IndexByte(string(p[:min(len(p), 64<<10)]), '\n')
		part := p
		if i >= 0 {
			part = p[:i]
		}
		l := &d.lines[d.err]
		room := max(0, logline.MaxLine+2048-len(l.b))
		l.b = append(l.b, part[:min(room, len(part))]...)
		l.more += max(0, len(part)-room)
		if i < 0 {
			break
		}
		l.b = append(l.b, '\n')
		d.finish(d.err)
		p = p[i+1:]
	}
	_, _ = d.r.Discard(used)
	if !d.tty {
		d.left -= uint32(used)
	}
	return nil
}

const stampMax = 40

func (d *demux) finish(i int) {
	l := &d.lines[i]
	if len(l.b) == 0 {
		return
	}
	at, text := stamp(strings.TrimSuffix(string(l.b), "\n"))
	text, cut := logline.Shorten(strings.TrimSuffix(text, "\r"))
	d.ready = append(d.ready, logline.Raw{At: at, Text: text, Err: i == 1, Cut: cut + l.more})
	*l = partial{b: l.b[:0]}
}

// stamp takes the engine's time off a line.
func stamp(s string) (int64, string) {
	if i := strings.IndexByte(s, ' '); i > 0 && i < stampMax {
		if t, err := time.Parse(time.RFC3339Nano, s[:i]); err == nil {
			return t.UnixNano(), s[i+1:]
		}
	} else if t, err := time.Parse(time.RFC3339Nano, s); i < 0 && len(s) < stampMax && err == nil {
		return t.UnixNano(), "" // an empty line
	}
	return 0, s
}

func sameTime(line, head []byte) bool {
	i := strings.IndexByte(string(head), ' ')
	return i > 19 && len(line) > i && string(line[:i+1]) == string(head[:i+1])
}
