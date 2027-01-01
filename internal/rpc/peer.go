package rpc

import (
	"errors"
	"net"
)

// Peer is the calling process, as the kernel describes it.
type Peer struct {
	UID uint32
	PID int32
}

// PeerOf tells who is at the other end of a unix socket.
func PeerOf(c net.Conn) (Peer, error) { return peerOf(c) }

func peerOf(c net.Conn) (Peer, error) {
	u, ok := c.(*net.UnixConn)
	if !ok {
		return Peer{}, errors.New("rpc: not a unix socket")
	}
	raw, err := u.SyscallConn()
	if err != nil {
		return Peer{}, err
	}
	var p Peer
	var perr error
	if err := raw.Control(func(fd uintptr) { p, perr = peerCred(int(fd)) }); err != nil {
		return Peer{}, err
	}
	return p, perr
}

// AllowUIDs accepts only the named accounts.
func AllowUIDs(uids ...uint32) func(Peer) bool {
	return func(p Peer) bool {
		for _, u := range uids {
			if p.UID == u {
				return true
			}
		}
		return false
	}
}
