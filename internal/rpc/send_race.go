//go:build race

package rpc

import "net"

// send is for tests with the race detector. Go tells it that what was done
// before a Write happened before the Read on the other side, but not for
// net.Buffers. Without that, a wish and its answer have no order for the
// detector, and it reports races between steps that wait for each other.
func send(c net.Conn, head, body []byte) error {
	_, err := c.Write(append(head[:len(head):len(head)], body...))
	return err
}
