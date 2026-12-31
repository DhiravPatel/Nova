package vault

import (
	"io"

	"github.com/klauspost/compress/zstd"
)

const (
	pieceMin = 256 << 10
	pieceMax = 4 << 20
	// On average a border comes a megabyte after the minimum.
	pieceMask = uint64(1<<20-1) << 44
)

// Cut divides a content at places that depend on the content itself. An
// insertion at the beginning therefore changes only the first piece.
type Cut struct {
	k    *Keys
	r    io.Reader
	buf  []byte
	n    int // filled
	done bool
}

// Cut begins to divide; Next returns the pieces.
func (k *Keys) Cut(r io.Reader) *Cut { return &Cut{k: k, r: r} }

// Reset reuses the buffer for the next content.
func (c *Cut) Reset(r io.Reader) { c.r, c.n, c.done = r, 0, false }

// Next hands out a piece, which is valid until fn returns. At the end it
// returns io.EOF. An empty content has no pieces.
func (c *Cut) Next(fn func(raw []byte) error) error {
	for !c.done && c.n < pieceMax {
		if c.n == len(c.buf) {
			// Most files are small: the buffer grows only when one needs it.
			b := make([]byte, min(pieceMax, max(64<<10, 2*len(c.buf))))
			copy(b, c.buf[:c.n])
			c.buf = b
		}
		n, err := c.r.Read(c.buf[c.n:])
		c.n += n
		if err == io.EOF {
			c.done = true
		} else if err != nil {
			return err
		}
	}
	if c.n == 0 {
		return io.EOF
	}
	at := c.border(c.buf[:c.n])
	if err := fn(c.buf[:at]); err != nil {
		return err
	}
	copy(c.buf, c.buf[at:c.n])
	c.n -= at
	return nil
}

func (c *Cut) border(b []byte) int {
	if len(b) <= pieceMin {
		return len(b)
	}
	var h uint64
	// 64 bytes decide about a border, so the reading begins shortly before.
	for i := pieceMin - 64; i < len(b); i++ {
		h = h<<1 + c.k.gear[b[i]]
		if i >= pieceMin && h&pieceMask == 0 {
			return i + 1
		}
	}
	return len(b)
}

// coder compresses. Each has buffers of some megabytes, so it is shared by all
// pieces of one run.
type coder struct {
	enc *zstd.Encoder
	dec *zstd.Decoder
}

func newCoder(write bool) (c coder, err error) {
	if write {
		c.enc, err = zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedDefault), zstd.WithWindowSize(1<<20), zstd.WithLowerEncoderMem(true), zstd.WithEncoderCRC(false))
	}
	if err == nil {
		c.dec, err = zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(2*pieceMax), zstd.WithDecoderLowmem(true))
	}
	return c, err
}

func (c coder) close() {
	if c.enc != nil {
		c.enc.Close()
	}
	if c.dec != nil {
		c.dec.Close()
	}
}

const (
	asIs       = 0
	compressed = 1
)

func (c coder) pack(raw []byte) []byte {
	out := make([]byte, 1, len(raw)/2+64)
	out[0] = compressed
	if out = c.enc.EncodeAll(raw, out); len(out) < len(raw) {
		return out
	}
	return append([]byte{asIs}, raw...)
}

func (c coder) unpack(b []byte) ([]byte, error) {
	if len(b) == 0 {
		return nil, ErrDamaged
	}
	switch b[0] {
	case asIs:
		return b[1:], nil
	case compressed:
		raw, err := c.dec.DecodeAll(b[1:], nil)
		if err != nil || len(raw) > pieceMax {
			return nil, ErrDamaged
		}
		return raw, nil
	}
	return nil, ErrFormat
}

// newWideDecoder is for index objects, which are longer than a piece.
func newWideDecoder() (*zstd.Decoder, error) {
	return zstd.NewReader(nil, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(64<<20))
}
