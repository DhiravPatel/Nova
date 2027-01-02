//go:build !race

package rpc

import "net"

// send writes both parts with one call to the system.
func send(c net.Conn, head, body []byte) error {
	b := net.Buffers{head, body}
	_, err := b.WriteTo(c)
	return err
}
