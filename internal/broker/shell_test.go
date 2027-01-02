package broker

import (
	"encoding/binary"
	"errors"
	"testing"

	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/trm/keep"
)

type shut struct{}

func (shut) Write([]byte) (int, error) { return 0, errors.New("the shell has ended") }

// Somebody types at the moment when the shell ends. That is not the end of the
// window: how the shell ended must still arrive, and the answers about what is
// drawn still count, or the last output would wait for them for ever.
func TestCTR08_TypingWhileTheShellEnds(t *testing.T) {
	c := serve(t, newFake(t).b)
	acked := make(chan uint64, 1)
	ops.Stream(c.reg, "test.typing", func(call *ops.Call, _ struct{}, s *rpc.Stream) error {
		l := &inside{s: s, sent: 100, room: make(chan struct{}, 1), size: make(chan keep.Size, 1)}
		l.input(call, shut{})
		acked <- l.acked
		return nil
	})
	call, err := rpc.Open(t.Context(), c.dial, c.request("test.typing", struct{}{}))
	if err != nil {
		t.Fatal(err)
	}
	defer call.Close()
	if _, err := call.Write(append(binary.BigEndian.AppendUint64([]byte{keep.KBytes}, 0), "ls"...)); err != nil {
		t.Fatal(err)
	}
	n := uint64(60)
	if err := call.Send(keep.Control{Ack: &n}); err != nil {
		t.Fatal(err)
	}
	if err := call.CloseSend(); err != nil {
		t.Fatal(err)
	}
	if got := <-acked; got != n {
		t.Errorf("the key ended the window: %d of 60 bytes are known as drawn", got)
	}
}
