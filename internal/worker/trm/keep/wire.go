// Package keep is the keeper of one shell: a small process that owns the
// pseudo terminal and the saved output, so that the browser, the Front Door,
// Core and the Session Worker can all end without the shell noticing.
//
// It depends on nothing else of NOVA. That keeps it small (every shell has its
// own process), and it keeps its language fixed: a keeper that was started
// before an update has to be understood by the worker that comes after it.
// Fields may be added; none may change its meaning.
package keep

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

// A frame on the socket is a length and a body; the first byte of the body is
// its kind. The bodies of an attached viewer travel unchanged to the browser.
const (
	KBytes = 0 // u64 position (big endian) + bytes, in both directions
	KJSON  = 1 // a JSON object
	KRaw   = 2 // bytes for the screen that are not part of the output

	MaxBody   = 1 << 20
	MaxPiece  = 32 << 10
	bytesHead = 9
)

// Request opens every connection to a keeper.
type Request struct {
	Op string `json:"op"` // info, watch, attach, set, release, end

	// attach
	Client  string  `json:"client,omitempty"`
	From    *uint64 `json:"from,omitempty"` // position of the first missing byte; nil for all
	Cols    int     `json:"cols,omitempty"`
	Rows    int     `json:"rows,omitempty"`
	Visible bool    `json:"visible,omitempty"`

	// set
	Name   *string `json:"name,omitempty"`
	KeepMs int64   `json:"keepMs,omitempty"`

	// release: end after this time unless somebody attaches or a program runs
	AfterMs int64 `json:"afterMs,omitempty"`

	// end
	Reason string `json:"reason,omitempty"`
}

// Control is what a viewer sends besides input.
type Control struct {
	Ack     *uint64 `json:"ack,omitempty"` // position up to which the output is on the screen
	Resize  *Size   `json:"resize,omitempty"`
	Visible *bool   `json:"visible,omitempty"`
}

type Size struct {
	Cols int `json:"cols"`
	Rows int `json:"rows"`
}

// Message is what a viewer receives besides output.
type Message struct {
	Attached *Attached `json:"attached,omitempty"`
	Info     *Info     `json:"info,omitempty"`
	// InputAt counts the input bytes of this client that were taken over.
	InputAt *uint64 `json:"inputAt,omitempty"`
	// Skipped counts bytes that are no longer saved.
	Skipped uint64 `json:"skipped,omitempty"`
	Error   string `json:"error,omitempty"`
}

type Attached struct {
	From uint64 `json:"from"`
	// Live is the end of the output at this moment. Everything before it is a
	// repetition: questions in it must not be answered again.
	Live    uint64 `json:"live"`
	InputAt uint64 `json:"inputAt"`
	// Reset asks the viewer to clear the screen first.
	Reset bool `json:"reset"`
	Info  Info `json:"info"`
}

// States and reasons of an end.
const (
	Running = "running"
	Ended   = "ended"

	ByProgram = "exit"     // the shell ended by itself
	ByPerson  = "person"   // ended from the list
	ByClosing = "closed"   // its part was closed and nobody came back
	ByRest    = "idle"     // too long without activity
	ByMemory  = "memory"   // the system ran out of memory
	ByStart   = "start"    // the start files stopped it
	ByStop    = "stopped"  // the server was shut down
	ByRestart = "restart"  // found after a restart of the server
	ByLoss    = "vanished" // the keeper was killed
)

// Info describes a shell. It is also the file info.json in its folder.
type Info struct {
	V         int       `json:"v"`
	ID        string    `json:"id"`
	Person    string    `json:"person"`
	Account   string    `json:"account"`
	Shell     string    `json:"shell"`
	Folder    string    `json:"folder"` // present folder of the shell
	Project   string    `json:"project,omitempty"`
	Name      string    `json:"name,omitempty"` // given by the person
	Program   string    `json:"program"`        // in the foreground
	Busy      bool      `json:"busy"`           // the program is not the shell itself
	Pid       int       `json:"pid"`
	KeeperPid int       `json:"keeperPid"`
	Sock      string    `json:"sock"`
	Boot      string    `json:"boot"`
	Kills     int64     `json:"kills,omitempty"` // of the system for lack of memory, at the start
	Cols      int       `json:"cols"`
	Rows      int       `json:"rows"`
	Viewers   int       `json:"viewers"`
	StartedAt time.Time `json:"startedAt"`
	ActiveAt  time.Time `json:"activeAt"`
	// EndsAt is set while the shell waits for its end after its part was closed.
	EndsAt *time.Time `json:"endsAt,omitempty"`
	// Overdue: longer unused than allowed, but a program is running.
	Overdue  bool       `json:"overdue,omitempty"`
	State    string     `json:"state"`
	EndedAt  *time.Time `json:"endedAt,omitempty"`
	ExitCode *int       `json:"exitCode,omitempty"`
	Signal   string     `json:"signal,omitempty"`
	Reason   string     `json:"reason,omitempty"`
}

// Conn sends and receives frames. Write may be used by several goroutines.
type Conn struct {
	c   net.Conn
	r   *bufio.Reader
	wmu sync.Mutex
}

func NewConn(c net.Conn) *Conn { return &Conn{c: c, r: bufio.NewReaderSize(c, 4<<10)} }

func (c *Conn) Close() error { return c.c.Close() }

// Read returns the next body. An empty body is skipped.
func (c *Conn) Read() ([]byte, error) {
	for {
		var h [4]byte
		if _, err := io.ReadFull(c.r, h[:]); err != nil {
			return nil, err
		}
		n := binary.BigEndian.Uint32(h[:])
		if n > MaxBody {
			return nil, errors.New("keeper: frame too large")
		}
		if n == 0 {
			continue
		}
		b := make([]byte, n)
		_, err := io.ReadFull(c.r, b)
		return b, err
	}
}

func (c *Conn) Write(parts ...[]byte) error {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	var h [4]byte
	binary.BigEndian.PutUint32(h[:], uint32(n))
	b := append(net.Buffers{h[:]}, parts...)
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err := b.WriteTo(c.c)
	return err
}

func (c *Conn) WriteJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.Write([]byte{KJSON}, b)
}

// ReadJSON expects a JSON frame.
func (c *Conn) ReadJSON(v any) error {
	b, err := c.Read()
	if err != nil {
		return err
	}
	if b[0] != KJSON {
		return errors.New("keeper: unexpected frame")
	}
	return json.Unmarshal(b[1:], v)
}

func position(b []byte) (uint64, []byte, bool) {
	if len(b) < bytesHead {
		return 0, nil, false
	}
	return binary.BigEndian.Uint64(b[1:]), b[bytesHead:], true
}
