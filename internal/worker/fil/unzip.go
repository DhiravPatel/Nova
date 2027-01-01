package fil

import (
	"archive/zip"
	"compress/flate"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha1" //nolint:gosec // both kinds of protection of the zip format are built on it
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"hash"
	"hash/crc32"
	"io"
)

// Archives with a password. The library of Go reads zip archives but none
// that are protected. Two kinds exist: the old one of 1990, which is weak but
// common, and AES as WinZip introduced it. Nothing here protects anything new.

var (
	errPassword = errors.New("the password does not fit")
	errDamaged  = errors.New("the entry is damaged")
	errMethod   = errors.New("unknown kind of packing")
)

const methodAES = 99

// openEntry returns the content of an entry, unpacked and checked at its end.
func openEntry(f *zip.File, password string) (io.Reader, func(), error) {
	if f.Flags&1 == 0 {
		r, err := f.Open()
		if err != nil {
			if errors.Is(err, zip.ErrAlgorithm) {
				err = errMethod
			}
			return nil, nil, err
		}
		return r, func() { r.Close() }, nil
	}
	if password == "" {
		return nil, nil, errPassword
	}
	raw, err := f.OpenRaw()
	if err != nil {
		return nil, nil, err
	}
	size := int64(f.CompressedSize64) //nolint:gosec // checked by the list of contents
	method := f.Method
	checkCRC := true
	var body io.Reader
	if f.Method == methodAES {
		body, method, checkCRC, err = openAES(f, raw, size, password)
	} else {
		body, err = openOld(f, raw, password)
	}
	if err != nil {
		return nil, nil, err
	}
	done := func() {}
	switch method {
	case zip.Store:
	case zip.Deflate:
		d := flate.NewReader(body)
		done = func() { d.Close() }
		body = &both{d, body}
	default:
		return nil, nil, errMethod
	}
	if checkCRC {
		body = &checked{r: body, h: crc32.NewIEEE(), want: f.CRC32}
	}
	return body, done, nil
}

// both reads the packed data to its end as well, where its seal is checked.
type both struct{ r, under io.Reader }

func (b *both) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if err == io.EOF {
		if _, e := io.Copy(io.Discard, b.under); e != nil {
			return n, e
		}
	}
	return n, err
}

type checked struct {
	r    io.Reader
	h    hash.Hash32
	want uint32
}

func (c *checked) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.h.Write(p[:n])
	if err == io.EOF && c.h.Sum32() != c.want {
		return n, errDamaged
	}
	return n, err
}

// keys is the old protection.
type keys [3]uint32

func newKeys(password string) *keys {
	k := &keys{0x12345678, 0x23456789, 0x34567890}
	for i := range len(password) {
		k.update(password[i])
	}
	return k
}

func crcByte(crc uint32, b byte) uint32 { return crc32.IEEETable[byte(crc)^b] ^ crc>>8 }

func (k *keys) update(b byte) {
	k[0] = crcByte(k[0], b)
	k[1] = (k[1]+k[0]&0xff)*134775813 + 1
	k[2] = crcByte(k[2], byte(k[1]>>24))
}

func (k *keys) plain(b []byte) {
	for i, c := range b {
		t := k[2]&0xffff | 2
		c ^= byte(t * (t ^ 1) >> 8)
		k.update(c)
		b[i] = c
	}
}

type oldReader struct {
	r io.Reader
	k *keys
}

func (o *oldReader) Read(p []byte) (int, error) {
	n, err := o.r.Read(p)
	o.k.plain(p[:n])
	return n, err
}

func openOld(f *zip.File, r io.Reader, password string) (io.Reader, error) {
	var head [12]byte
	if _, err := io.ReadFull(r, head[:]); err != nil {
		return nil, errDamaged
	}
	k := newKeys(password)
	k.plain(head[:])
	// One byte tells a wrong password in 255 of 256 cases; the checksum at
	// the end finds the rest.
	want := byte(f.CRC32 >> 24)
	if f.Flags&8 != 0 {
		want = byte(f.ModifiedTime >> 8) //nolint:staticcheck // the field of the format itself is needed
	}
	if head[11] != want {
		return nil, errPassword
	}
	return &oldReader{r, k}, nil
}

// openAES follows the published description of WinZip (AE-1 and AE-2).
func openAES(f *zip.File, r io.Reader, size int64, password string) (body io.Reader, method uint16, crc bool, err error) {
	var version uint16
	var strength byte
	for x := f.Extra; len(x) >= 4; {
		id, n := binary.LittleEndian.Uint16(x), int(binary.LittleEndian.Uint16(x[2:]))
		if x = x[4:]; n > len(x) {
			break
		}
		if id == 0x9901 && n >= 7 {
			version, strength, method = binary.LittleEndian.Uint16(x), x[4], binary.LittleEndian.Uint16(x[5:])
		}
		x = x[n:]
	}
	if strength < 1 || strength > 3 {
		return nil, 0, false, errMethod
	}
	key := 8 + 8*int(strength)
	salt := make([]byte, key/2+2)
	body64 := size - int64(len(salt)) - 10
	if _, err := io.ReadFull(r, salt); err != nil || body64 < 0 {
		return nil, 0, false, errDamaged
	}
	salt, check := salt[:key/2], salt[key/2:]
	all, err := pbkdf2.Key(sha1.New, password, salt, 1000, 2*key+2)
	if err != nil {
		return nil, 0, false, err
	}
	if subtle.ConstantTimeCompare(all[2*key:], check) != 1 {
		return nil, 0, false, errPassword
	}
	block, err := aes.NewCipher(all[:key])
	if err != nil {
		return nil, 0, false, err
	}
	return &aesReader{r: io.LimitReader(r, body64), seal: r, b: block, mac: hmac.New(sha1.New, all[key:2*key]), at: aes.BlockSize}, method, version == 1, nil
}

// aesReader counts from the low end, which the library does not offer.
type aesReader struct {
	r, seal io.Reader
	b       cipher.Block
	mac     hash.Hash
	n       uint64
	pad     [aes.BlockSize]byte
	at      int
	done    bool
}

func (a *aesReader) Read(p []byte) (int, error) {
	if a.done {
		return 0, io.EOF
	}
	n, err := a.r.Read(p)
	a.mac.Write(p[:n])
	for i := range p[:n] {
		if a.at == aes.BlockSize {
			a.n++
			var c [aes.BlockSize]byte
			binary.LittleEndian.PutUint64(c[:], a.n)
			a.b.Encrypt(a.pad[:], c[:])
			a.at = 0
		}
		p[i] ^= a.pad[a.at]
		a.at++
	}
	if err == io.EOF {
		a.done = true
		var s [10]byte
		if _, e := io.ReadFull(a.seal, s[:]); e != nil || !hmac.Equal(s[:], a.mac.Sum(nil)[:10]) {
			return n, errDamaged
		}
	}
	return n, err
}
