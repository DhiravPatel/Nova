package fil

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
)

type sizeIn struct {
	Path Name `json:"path"`
	// Again counts anew. Otherwise the last result comes with its time.
	Again bool `json:"again,omitempty"`
}

func (i sizeIn) Object() core.Object { return ref(i.Path) }

type sumIn struct{ filapi.ChecksumIn }

func (i sumIn) Object() core.Object { return ref(i.Path) }

// facts registers the slow parts of FIL-14. files.stat has the quick ones.
func (m *module) facts() {
	core.Stream(m.k, core.Action{Name: "files.size", Feature: "FIL-14"}, m.size)
	core.Stream(m.k, core.Action{Name: "files.checksum", Feature: "FIL-14"}, func(c *core.Ctx, in sumIn, s *rpc.Stream) error {
		call, err := core.Open(c, c.Worker(), "fil.checksum", in.ChecksumIn)
		if err != nil {
			return err
		}
		return core.Pipe(call, s)
	})
}

func (m *module) size(c *core.Ctx, in sizeIn, s *rpc.Stream) error {
	if !in.Again {
		var raw string
		err := m.k.Volatile.Read().QueryRowContext(c, `SELECT counted FROM fil_sizes WHERE person=? AND path=?`, c.Person.ID, in.Path.Wire()).Scan(&raw)
		if err == nil {
			return s.Send(json.RawMessage(raw))
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	call, err := core.Open(c, c.Worker(), "fil.size", filapi.SizeIn{Path: in.Path})
	if err != nil {
		return err
	}
	defer call.Close()
	for {
		f, err := call.Recv()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		var msg filapi.SizeMessage
		if err := json.Unmarshal(f.Message, &msg); err != nil {
			return err
		}
		if msg.Done {
			now := m.now()
			msg.At = &now
			b, _ := json.Marshal(msg)
			if _, err := m.k.Volatile.Exec(c, `INSERT INTO fil_sizes VALUES (?,?,?,?) ON CONFLICT DO UPDATE SET at=excluded.at, counted=excluded.counted`,
				c.Person.ID, in.Path.Wire(), core.FormatTime(now), string(b)); err != nil {
				m.k.Log.Warn("size of a folder was not kept", "err", err)
			}
		}
		if err := s.Send(msg); err != nil {
			return err
		}
	}
}
