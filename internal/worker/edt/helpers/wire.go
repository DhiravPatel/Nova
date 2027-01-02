package helpers

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"
)

// wire speaks the Language Server Protocol over the pipes of a guest.
type wire struct {
	in  io.Writer
	out *bufio.Reader
	// heard is called for everything that the helper says by itself.
	heard func(method string, params json.RawMessage)
	// asked answers questions of the helper.
	asked func(method string, params json.RawMessage) any

	wmu  sync.Mutex
	mu   sync.Mutex
	next int64
	open map[int64]chan reply
	gone error
	done chan struct{}
}

type message struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  any             `json:"params,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *wireError      `json:"error,omitempty"`
}

type incoming struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	Result json.RawMessage `json:"result"`
	Error  *wireError      `json:"error"`
}

type wireError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *wireError) Error() string { return e.Message }

type reply struct {
	result json.RawMessage
	err    error
}

// messageMax is the longest answer that is read. A helper that sends more is
// ended, because it could fill the memory of the worker instead of its own.
const messageMax = 32 << 20

var errGone = errors.New("the helper has ended")

func newWire(in io.Writer, out io.Reader) *wire {
	return &wire{in: in, out: bufio.NewReaderSize(out, 64<<10), open: map[int64]chan reply{}, done: make(chan struct{})}
}

func (w *wire) write(m message) error {
	m.Version = "2.0"
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	w.wmu.Lock()
	defer w.wmu.Unlock()
	if _, err := fmt.Fprintf(w.in, "Content-Length: %d\r\n\r\n", len(b)); err != nil {
		return err
	}
	_, err = w.in.Write(b)
	return err
}

func (w *wire) tell(method string, params any) error {
	return w.write(message{Method: method, Params: params})
}

// ask waits for an answer. If ctx ends, the helper is told to give up.
func (w *wire) ask(ctx context.Context, method string, params, out any) error {
	w.mu.Lock()
	if w.gone != nil {
		w.mu.Unlock()
		return w.gone
	}
	w.next++
	id := w.next
	c := make(chan reply, 1)
	w.open[id] = c
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		delete(w.open, id)
		w.mu.Unlock()
	}()
	raw := json.RawMessage(strconv.FormatInt(id, 10))
	if err := w.write(message{ID: raw, Method: method, Params: params}); err != nil {
		return err
	}
	select {
	case r := <-c:
		if r.err != nil {
			return r.err
		}
		if out == nil || len(r.result) == 0 {
			return nil
		}
		return json.Unmarshal(r.result, out)
	case <-ctx.Done():
		_ = w.tell("$/cancelRequest", map[string]any{"id": id})
		return ctx.Err()
	case <-w.done:
		return errGone
	}
}

func (w *wire) read() (m incoming, err error) {
	n := -1
	for range 50 {
		l, err := w.out.ReadSlice('\n')
		if err != nil {
			return m, err
		}
		s := strings.TrimSpace(string(l))
		if s == "" {
			if n < 0 {
				continue
			}
			break
		}
		if k, v, ok := strings.Cut(s, ":"); ok && strings.EqualFold(k, "content-length") {
			if n, err = strconv.Atoi(strings.TrimSpace(v)); err != nil || n < 0 {
				return m, errors.New("the helper sent a wrong length")
			}
		}
	}
	if n < 0 || n > messageMax {
		return m, errors.New("the helper sent a message that is too long")
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(w.out, b); err != nil {
		return m, err
	}
	return m, json.Unmarshal(b, &m)
}

// run reads until the helper is gone.
func (w *wire) run() {
	var err error
	for {
		var m incoming
		if m, err = w.read(); err != nil {
			break
		}
		switch {
		case m.Method != "" && len(m.ID) > 0 && string(m.ID) != "null":
			a := message{ID: m.ID}
			if v := w.asked(m.Method, m.Params); v == errUnknown { //nolint:errorlint // v is an answer of any kind, and this the very same value
				a.Error = &wireError{-32601, "not supported"}
			} else if a.Result = v; v == nil {
				a.Result = json.RawMessage("null")
			}
			// Not here: a helper that does not read while it writes would wait
			// for this side for ever.
			go func() { _ = w.write(a) }()
		case m.Method != "":
			w.heard(m.Method, m.Params)
		default:
			id, e := strconv.ParseInt(strings.Trim(string(m.ID), `"`), 10, 64)
			if e != nil {
				continue
			}
			w.mu.Lock()
			c := w.open[id]
			w.mu.Unlock()
			if c != nil {
				r := reply{result: m.Result}
				if m.Error != nil {
					r.err = m.Error
				}
				select {
				case c <- r:
				default:
				}
			}
		}
	}
	w.mu.Lock()
	w.gone = errGone
	w.mu.Unlock()
	close(w.done)
}

var errUnknown = errors.New("unknown method")

// quickAsk is how long a person waits for an answer.
const quickAsk = 15 * time.Second
