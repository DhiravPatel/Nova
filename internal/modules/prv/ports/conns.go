package ports

import (
	"cmp"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/nova-desktop/nova/internal/modules/mon/procs"
)

// Conn is one connection of a program on this server with somebody (NET-03).
type Conn struct {
	Local  netip.AddrPort
	Remote netip.AddrPort
	State  string
	UID    uint32
	Inode  uint64
	Cgroup uint64
	// Received and Sent count since the connection began; IdleMs is the time
	// since something came or went. Counted is false if the kernel does not say.
	Received, Sent uint64
	IdleMs         int64
	Counted        bool
}

// Directions of a connection as this server sees it.
const (
	In    = "in"
	OutTo = "out"
)

// Stream is a connection, or many of one program with the same other side.
type Stream struct {
	// Door is the port of this server for incoming ones, and the port of the
	// other side for outgoing ones.
	Direction string     `json:"direction"`
	Door      int        `json:"door"`
	Other     string     `json:"other"` // address
	Inner     bool       `json:"inner"` // both ends are on this server or in its containers
	UID       uint32     `json:"uid"`
	Account   string     `json:"account"`
	ID        int        `json:"id,omitempty"` // of the program, if it is known for sure
	Start     uint64     `json:"start,omitempty"`
	Program   string     `json:"program"`
	Unit      procs.Unit `json:"unit"`

	Count int `json:"count"`
	// States that tell something: open, opening, closing (the normal wait after
	// the end) and left (the other side has ended, and the program has not).
	Open    int `json:"open"`
	Opening int `json:"opening"`
	Closing int `json:"closing"`
	Left    int `json:"left"`

	Received uint64 `json:"received"`
	Sent     uint64 `json:"sent"`
	// SinceMs is how long the oldest one has been seen. Exact is false if it was
	// there at the first look, so it can be older.
	SinceMs int64 `json:"sinceMs"`
	Exact   bool  `json:"exact"`
	IdleMs  int64 `json:"idleMs"`
}

// Single is one connection, for a search.
type Single struct {
	Stream
	Local string `json:"local"`
	Port  int    `json:"port"` // of the other side
	State string `json:"state"`
}

// Search asks for the connections of this server.
type Search struct {
	// Text looks for an address, a port, a program or an account, and then the
	// single connections come along.
	Text string `json:"text,omitempty"`
}

// Talks is the whole picture.
type Talks struct {
	Streams []Stream `json:"streams"`
	// Total counts all connections, also those of streams that were left out
	// because there are too many.
	Total int `json:"total"`
	Rest  int `json:"rest"`
	// Programs: connections of programs that are only known by their group.
	Singles []Single `json:"singles"`
	Found   int      `json:"found"`
}

const (
	streamsMost = 2000
	singlesMost = 200
	rememberMax = 100_000
)

// Watcher remembers when it has seen a connection for the first time, because
// the kernel does not tell its age.
type Watcher struct {
	mu    sync.Mutex
	first map[uint64]seenAt
	began bool
	read  func() ([]Conn, error) // replaced in tests
	now   func() time.Time
}

type seenAt struct {
	at    time.Time
	exact bool
}

func NewWatcher() *Watcher {
	return &Watcher{first: map[uint64]seenAt{}, read: Conns, now: time.Now}
}

// ages has to be called with the lock.
func (w *Watcher) ages(l []Conn) {
	now := w.now()
	next := make(map[uint64]seenAt, min(len(l), rememberMax))
	for _, c := range l {
		if c.Inode == 0 || len(next) >= rememberMax {
			continue
		}
		a, ok := w.first[c.Inode]
		if !ok {
			a = seenAt{now, w.began}
		}
		next[c.Inode] = a
	}
	w.first, w.began = next, true
}

// known describes the program of a socket.
type holder struct {
	id      int
	start   uint64
	program string
	unit    procs.Unit
}

// Look reads all connections and puts those together that have the same
// program and the same other side.
func (w *Watcher) Look(in Search) (Talks, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	l, err := w.read()
	if err != nil {
		return Talks{}, err
	}
	w.ages(l)
	who, accounts, err := holdersOf(l)
	if err != nil {
		return Talks{}, err
	}
	doors, err := Listeners()
	if err != nil {
		return Talks{}, err
	}
	own, inner := around()
	return w.together(l, doors, own, inner, who, accounts, in), nil
}

func stateWord(n uint8) string {
	switch n {
	case 1:
		return "open"
	case 2, 3, 12:
		return "opening"
	case 8:
		return "left"
	}
	return "closing"
}

func (w *Watcher) together(l []Conn, doors []Listener, own []netip.Addr, inner []netip.Prefix, who func(Conn) holder, accounts map[uint32]string, in Search) Talks {
	out := Talks{Streams: []Stream{}, Singles: []Single{}, Total: len(l)}
	serves := func(a netip.AddrPort) bool {
		return slices.ContainsFunc(doors, func(d Listener) bool {
			return d.Port == int(a.Port()) && (d.Address.IsUnspecified() || d.Address.Unmap() == a.Addr())
		})
	}
	here := func(a netip.Addr) bool {
		return a.IsLoopback() || slices.Contains(own, a) || slices.ContainsFunc(inner, func(p netip.Prefix) bool { return p.Contains(a) })
	}
	type key struct {
		dir     string
		door    int
		other   netip.Addr
		uid     uint32
		unit    string
		id      int
		program string
	}
	at := map[key]int{}
	now := w.now()
	text := strings.ToLower(strings.TrimSpace(in.Text))
	for _, c := range l {
		h := who(c)
		s := Stream{Direction: OutTo, Door: int(c.Remote.Port()), Other: c.Remote.Addr().String(), Inner: here(c.Remote.Addr()), UID: c.UID, ID: h.id, Start: h.start, Program: h.program, Unit: h.unit,
			Count: 1, Received: c.Received, Sent: c.Sent, IdleMs: c.IdleMs}
		if serves(c.Local) {
			s.Direction, s.Door = In, int(c.Local.Port())
		}
		if c.Inode == 0 {
			s.Account = "" // the program has closed it, and the kernel only waits
		} else if s.Account = accounts[c.UID]; s.Account == "" {
			s.Account = strconv.Itoa(int(c.UID))
		}
		if a, ok := w.first[c.Inode]; ok {
			s.SinceMs, s.Exact = now.Sub(a.at).Milliseconds(), a.exact
		}
		switch c.State {
		case "open":
			s.Open = 1
		case "opening":
			s.Opening = 1
		case "left":
			s.Left = 1
		default:
			s.Closing = 1
		}
		if text != "" && found(text, s, c) {
			if out.Found++; len(out.Singles) < singlesMost {
				out.Singles = append(out.Singles, Single{s, c.Local.String(), int(c.Remote.Port()), c.State})
			}
		}
		k := key{s.Direction, s.Door, c.Remote.Addr(), c.UID, h.unit.ID, h.id, h.program}
		i, ok := at[k]
		if !ok {
			at[k] = len(out.Streams)
			out.Streams = append(out.Streams, s)
			continue
		}
		o := &out.Streams[i]
		o.Count++
		o.Open, o.Opening, o.Closing, o.Left = o.Open+s.Open, o.Opening+s.Opening, o.Closing+s.Closing, o.Left+s.Left
		o.Received, o.Sent = o.Received+s.Received, o.Sent+s.Sent
		o.IdleMs = min(o.IdleMs, s.IdleMs)
		if s.SinceMs > o.SinceMs {
			o.SinceMs, o.Exact = s.SinceMs, s.Exact
		} else if s.SinceMs == o.SinceMs {
			o.Exact = o.Exact && s.Exact
		}
	}
	slices.SortStableFunc(out.Streams, func(a, b Stream) int {
		return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Door, b.Door), cmp.Compare(a.Other, b.Other))
	})
	if len(out.Streams) > streamsMost {
		for _, s := range out.Streams[streamsMost:] {
			out.Rest += s.Count
		}
		out.Streams = out.Streams[:streamsMost]
	}
	return out
}

func found(text string, s Stream, c Conn) bool {
	return strings.Contains(s.Other, text) || text == strconv.Itoa(s.Door) || text == strconv.Itoa(int(c.Remote.Port())) || strings.Contains(strings.ToLower(s.Program), text) ||
		strings.Contains(strings.ToLower(s.Unit.Name), text) || strings.EqualFold(s.Account, text)
}

// talker is theirs for connections. Here the worker may be the one that speaks.
func talker(u procs.Unit, program string, uid uint32) procs.Unit {
	if program == "" || program == "nova" || program == "nova-keeper" {
		return u
	}
	return theirs(u, uid)
}
