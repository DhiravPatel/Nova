// Package trm holds the operations of the Session Worker for shells. The
// shells themselves live in keepers (package keep); this package starts them,
// finds them again and passes their lines on.
package trm

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
)

// OpenIn starts a shell.
type OpenIn struct {
	Folder  safefs.Name       `json:"folder,omitempty"` // home if empty
	Project string            `json:"project,omitempty"`
	Shell   string            `json:"shell,omitempty"` // the account's own if empty
	Plain   bool              `json:"plain,omitempty"` // without start files
	Name    string            `json:"name,omitempty"`
	Cols    int               `json:"cols,omitempty"`
	Rows    int               `json:"rows,omitempty"`
	Env     map[string]string `json:"env,omitempty"` // of the project
	Limit   int               `json:"limit"`
	Lines   int               `json:"lines"`
	KeepMs  int64             `json:"keepMs"`

	// Start is typed at the first prompt (TRM-13).
	Start   string `json:"start,omitempty"`
	Tag     string `json:"tag,omitempty"` // comes back with its result
	Profile string `json:"profile,omitempty"`
	// HomeIfGone opens in the home folder if Folder does not exist any more.
	HomeIfGone bool `json:"homeIfGone,omitempty"`
	// History is the key for the command history; empty: none is kept (TRM-08).
	History []byte    `json:"history,omitempty"`
	Raised  *RaisedIn `json:"raised,omitempty"` // TRM-09
	Ssh     *SshIn    `json:"ssh,omitempty"`    // TRM-10
}

type OpenOut struct {
	keep.Info
	FolderGone bool `json:"folderGone,omitempty"`
}

type IDIn struct {
	ID string `json:"id"`
}

type SetIn struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type ReleaseIn struct {
	ID      string `json:"id"`
	AfterMs int64  `json:"afterMs"`
}

type AttachIn struct {
	ID      string  `json:"id"`
	Client  string  `json:"client"`
	From    *uint64 `json:"from,omitempty"`
	Cols    int     `json:"cols,omitempty"`
	Rows    int     `json:"rows,omitempty"`
	Visible bool    `json:"visible,omitempty"`
	Take    bool    `json:"take,omitempty"` // instead of the other views
	Size    string  `json:"size,omitempty"` // mine, keep, or empty for the smallest
	Record  bool    `json:"record,omitempty"`
}

type ListOut struct {
	Shells []keep.Info `json:"shells"`
}

type ChoicesIn struct {
	// AskRoot: find out whether the account becomes root without a password.
	AskRoot bool `json:"askRoot,omitempty"`
}

type ChoicesOut struct {
	Home   string   `json:"home"`
	Shells []string `json:"shells"`
	Shell  string   `json:"shell"` // empty: this account may not open shells
	Root   bool     `json:"root"`
}

type PictureIn struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

type PictureOut struct {
	Path safefs.Name `json:"path"`
	// Insert is the path as it has to be typed.
	Insert string `json:"insert"`
	Size   int64  `json:"size"`
}

// Register adds the operations.
func Register(r *ops.Registry) { register(r, newShells(stateFolder())) }

func register(r *ops.Registry, s *shells) {
	ops.Handle(r, "term.choices", func(c *ops.Call, in ChoicesIn) (ChoicesOut, error) { return choices(c, in) })
	ops.Handle(r, "term.open", func(c *ops.Call, in OpenIn) (OpenOut, error) { return s.open(c, c.Claims.Person, in) })
	ops.Handle(r, "term.list", func(c *ops.Call, _ struct{}) (ListOut, error) {
		return ListOut{weigh(s.list(c, c.Claims.Person))}, nil
	})
	ops.Handle(r, "term.info", func(c *ops.Call, in IDIn) (keep.Info, error) {
		return s.ask(c, c.Claims.Person, in.ID, keep.Request{Op: "info"})
	})
	ops.Handle(r, "term.set", func(c *ops.Call, in SetIn) (keep.Info, error) {
		return s.ask(c, c.Claims.Person, in.ID, keep.Request{Op: "set", Name: &in.Name})
	})
	ops.Handle(r, "term.release", func(c *ops.Call, in ReleaseIn) (keep.Info, error) {
		return s.ask(c, c.Claims.Person, in.ID, keep.Request{Op: "release", AfterMs: in.AfterMs})
	})
	ops.Handle(r, "term.end", s.finish)
	ops.Stream(r, "term.attach", s.attach)
	ops.Stream(r, "term.watch", s.watch)
	ops.Stream(r, "term.picture", s.picture)
	s.more(r)
}

// attach connects a viewer with its keeper. The bodies of the frames are
// passed on as they are.
func (s *shells) attach(c *ops.Call, in AttachIn, st *rpc.Stream) error {
	dir, i, err := s.find(c.Claims.Person, in.ID)
	if err != nil {
		return err
	}
	if in.Size != "" && in.Size != keep.FitMine && in.Size != keep.FitKeep {
		return fault.Invalid("size", "Choose this window, the smallest, or keep.")
	}
	if i.State == keep.Running {
		conn, err := s.dial(c, dir, i, keep.Request{Op: "attach", Client: in.Client, From: in.From, Cols: in.Cols, Rows: in.Rows, Visible: in.Visible, Take: in.Take, Size: in.Size, Record: in.Record})
		if err == nil {
			err = s.pass(conn, st)
			if err != nil {
				return err
			}
			if i, err = keep.ReadInfo(dir); err != nil {
				return err
			}
			if i.State == keep.Running && s.alive(i) {
				return nil // the same view was opened again elsewhere
			}
			i = s.settle(dir, i)
			return sendJSON(st, keep.Message{Info: &i})
		}
		i = s.settle(dir, i)
		if i.State == keep.Running {
			return fault.Unavailable("This shell").WithDetail(err.Error())
		}
	}
	return replay(dir, i, in.From, st)
}

func (s *shells) pass(conn *keep.Conn, st *rpc.Stream) error {
	defer conn.Close()
	go func() {
		defer conn.Close()
		for {
			f, err := st.Recv()
			if err != nil {
				return
			}
			if f.Message != nil {
				err = conn.Write([]byte{keep.KJSON}, f.Message)
			} else if len(f.Data) > 0 {
				err = conn.Write(f.Data)
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		b, err := conn.Read()
		if err != nil {
			return st.Context().Err()
		}
		if _, err := st.Write(b); err != nil {
			return err
		}
	}
}

func sendJSON(st *rpc.Stream, m keep.Message) error {
	b, err := json.Marshal(m)
	if err == nil {
		_, err = st.Write(append([]byte{keep.KJSON}, b...))
	}
	return err
}

// replay shows the saved output of a shell that has ended.
func replay(dir string, i keep.Info, from *uint64, st *rpc.Stream) error {
	l, err := keep.OpenLog(dir)
	if err != nil {
		return err
	}
	at, reset := l.Start(), true
	if from != nil && *from >= at && *from <= l.End() {
		at, reset = *from, false
	}
	if err := sendJSON(st, keep.Message{Attached: &keep.Attached{From: at, Live: l.End(), Reset: reset, Info: i}}); err != nil {
		return err
	}
	if p := l.Pre(); reset && p != "" {
		if _, err := st.Write(append([]byte{keep.KRaw}, p...)); err != nil {
			return err
		}
	}
	b := make([]byte, 9+keep.MaxPiece)
	for at < l.End() {
		n, err := l.ReadAt(b[9:], at)
		if err != nil || n == 0 {
			break // what cannot be read any more is left out
		}
		b[0] = keep.KBytes
		binary.BigEndian.PutUint64(b[1:], at)
		if _, err := st.Write(b[:9+n]); err != nil {
			return err
		}
		at += uint64(n)
	}
	return sendJSON(st, keep.Message{Info: &i})
}

// WatchOut is one message of term.watch: a shell that is new or has changed.
type WatchOut struct {
	Shell keep.Info `json:"shell"`
}

func (s *shells) watch(c *ops.Call, _ struct{}, st *rpc.Stream) error {
	out := make(chan keep.Info, 16)
	fresh, leave := s.follow()
	defer leave()
	seen := map[string]bool{}
	begin := func(i keep.Info) {
		if seen[i.ID] || i.Person != c.Claims.Person {
			return
		}
		seen[i.ID] = true
		go s.observe(c, i, out)
	}
	for _, i := range s.list(c, c.Claims.Person) {
		begin(i)
	}
	go func() { _, _ = io.Copy(io.Discard, st.Reader()) }()
	for {
		select {
		case <-c.Done():
			return c.Err()
		case i := <-fresh:
			begin(i)
		case i := <-out:
			if err := st.Send(WatchOut{public(i)}); err != nil {
				return err
			}
		}
	}
}

func (s *shells) observe(c *ops.Call, i keep.Info, out chan<- keep.Info) {
	send := func(i keep.Info) bool {
		select {
		case out <- i:
			return i.State == keep.Running
		case <-c.Done():
			return false
		}
	}
	dir := s.dir(i.ID)
	if whole, err := keep.ReadInfo(dir); err == nil {
		i = whole // the list leaves out where the keeper is
	}
	for tries := 0; i.State == keep.Running; tries++ {
		conn, err := s.dial(c, dir, i, keep.Request{Op: "watch"})
		if err == nil {
			stop := closeWith(c, conn)
			for {
				var m keep.Message
				if conn.ReadJSON(&m) != nil || m.Info == nil {
					break
				}
				tries = 0
				if i = *m.Info; !send(i) {
					break
				}
			}
			stop()
			conn.Close()
		}
		if c.Err() != nil {
			return
		}
		if i.State == keep.Running {
			if now, err := keep.ReadInfo(dir); err == nil {
				i = s.settle(dir, now)
			}
			if i.State == keep.Running {
				time.Sleep(min(time.Duration(tries+1)*200*time.Millisecond, 5*time.Second))
				continue
			}
			send(i)
		}
		return
	}
	send(i)
}

var errTooLarge = errors.New("too large")
