package builder

import (
	"encoding/json"
	"errors"
	"io"
	"net"

	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/rpc"
)

type netConn = net.Conn

const (
	pieceSource  = "source"
	pieceRuntime = "runtime:"
	pieceStore   = "store"
	pieceResult  = "result"
)

var (
	errOrder = errors.New("builder: the other side does not keep to the order of messages")
	errShort = errors.New("builder: an archive ended too early")
	// errGone: the other side does not take anything any more. Its answer
	// tells why.
	errGone = errors.New("builder: the other side has ended the call")
)

// sendPiece sends one archive. A size of 0 or more is a promise.
func sendPiece(s *rpc.Stream, name string, size int64, r io.Reader) error {
	if size < 0 {
		size = -1
	}
	if s.Send(release.Piece{Name: name, Size: size}) != nil {
		return errGone
	}
	if size >= 0 {
		r = io.LimitReader(r, size)
	}
	b := make([]byte, rpc.ChunkSize)
	var sent int64
	for {
		n, err := io.ReadFull(r, b)
		if n > 0 {
			if _, werr := s.Write(b[:n]); werr != nil {
				return errGone
			}
			sent += int64(n)
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			break
		}
		if err != nil {
			return err
		}
	}
	if size >= 0 {
		if sent != size {
			return errShort
		}
		return nil
	}
	if s.Send(release.Piece{}) != nil {
		return errGone
	}
	return nil
}

// piece reads the bytes of one archive. It ends with io.EOF exactly where the
// archive ends, and has to be read up to there before the next one.
type piece struct {
	release.Piece
	recv func() (rpc.Frame, error)
	left int64
	rest []byte
	over bool
}

// nextPiece waits for the announcement of an archive; io.EOF: none follows.
func nextPiece(recv func() (rpc.Frame, error)) (*piece, error) {
	f, err := recv()
	if err != nil {
		return nil, err
	}
	p := &piece{recv: recv}
	if f.Message == nil || json.Unmarshal(f.Message, &p.Piece) != nil || p.Name == "" || p.Size < -1 {
		return nil, errOrder
	}
	p.left = p.Size
	return p, nil
}

func (p *piece) Read(b []byte) (int, error) {
	if len(b) == 0 {
		return 0, nil
	}
	for len(p.rest) == 0 {
		if p.over || p.Size >= 0 && p.left == 0 {
			return 0, io.EOF
		}
		f, err := p.recv()
		if errors.Is(err, io.EOF) {
			return 0, errShort
		}
		if err != nil {
			return 0, err
		}
		if f.Message != nil {
			var e release.Piece
			if p.Size >= 0 || json.Unmarshal(f.Message, &e) != nil || e != (release.Piece{}) {
				return 0, errOrder
			}
			p.over = true
			continue
		}
		if p.Size >= 0 {
			if p.left -= int64(len(f.Data)); p.left < 0 {
				return 0, errOrder
			}
		}
		p.rest = f.Data
	}
	n := copy(b, p.rest)
	p.rest = p.rest[n:]
	return n, nil
}
