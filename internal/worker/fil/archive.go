package fil

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/klauspost/compress/zstd"
	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/japanese"
	"golang.org/x/text/encoding/korean"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/traditionalchinese"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
	"github.com/nova-desktop/nova/internal/worker/sto/disks"
)

// NameEncodings are the old encodings that names in archives may have.
var nameEncodings = map[string]encoding.Encoding{
	"utf-8": nil, "cp437": charmap.CodePage437, "cp850": charmap.CodePage850, "cp866": charmap.CodePage866,
	"windows-1251": charmap.Windows1251, "windows-1252": charmap.Windows1252,
	"shift-jis": japanese.ShiftJIS, "gbk": simplifiedchinese.GBK, "big5": traditionalchinese.Big5, "euc-kr": korean.EUCKR,
}

// A name table or a stream can itself be made to eat memory and time.
const (
	entriesMax   = 2_000_000
	lookTime     = 20 * time.Second
	ratioMax     = 200
	suspectBytes = 1 << 30
	suspectFiles = 1_000_000
)

var errNoArchive = errors.New("no archive")

// entry is one item of an archive, of any format.
type entry struct {
	raw    string // as it stands in the archive
	name   Name   // decoded, with slashes, without one at the end
	kind   safefs.Kind
	hard   bool // link is the name of another entry
	size   int64
	mode   fs.FileMode
	known  bool // the archive tells rights
	link   string
	mod    time.Time
	locked bool
	open   func(password string) (io.Reader, func(), error)
}

// archive reads the entries one after the other.
type archive struct {
	kind   string
	f      *os.File
	info   safefs.Info
	base   Name
	enc    string
	z      *zip.Reader
	unsure bool
}

func openArchive(p Name, enc string) (*archive, error) {
	if err := p.CheckPath(); err != nil {
		return nil, err
	}
	if _, ok := nameEncodings[enc]; enc != "" && !ok {
		return nil, fault.Invalid("encoding", "Choose one of the offered encodings.")
	}
	f, st, err := openContent(p)
	if err != nil {
		return nil, safefs.Fault(err, p.Base())
	}
	a := &archive{f: f, info: st, base: p.Base(), enc: enc}
	head := make([]byte, 512)
	n, _ := f.ReadAt(head, 0)
	head = head[:n]
	switch low := strings.ToLower(string(p)); {
	case bytes.HasPrefix(head, []byte("PK\x03\x04")), bytes.HasPrefix(head, []byte("PK\x05\x06")):
		a.kind = filapi.Zip
		if !modest(f, st.Size) {
			f.Close()
			return nil, damagedFault(p.Base(), errors.New("the list of contents is larger than 256 MB"))
		}
		if a.z, err = zip.NewReader(f, st.Size); a.z == nil {
			f.Close()
			return nil, damagedFault(p.Base(), err)
		}
		a.judge()
	case bytes.HasPrefix(head, []byte{0x1f, 0x8b}):
		a.kind = filapi.TarGz
	case bytes.HasPrefix(head, []byte{0x28, 0xb5, 0x2f, 0xfd}):
		a.kind = filapi.TarZst
	case bytes.HasPrefix(head, []byte("BZh")):
		a.kind = "tar.bz2"
	case len(head) >= 262 && string(head[257:262]) == "ustar", strings.HasSuffix(low, ".tar") && len(head) == 512:
		a.kind = "tar"
	default:
		f.Close()
		return nil, fault.New(422, "FIL-NO-ARCHIVE", "“"+p.Base().Display()+"” is not an archive that can be unpacked here.", "Zip, tar, tar.gz, tar.zst and tar.bz2 are possible. Use a terminal for other kinds.")
	}
	return a, nil
}

// modest refuses a zip archive whose list of contents, which has to lie in
// memory as a whole, is made to be huge.
func modest(f io.ReaderAt, size int64) bool {
	b := make([]byte, min(size, 1<<16+22))
	n, _ := f.ReadAt(b, size-int64(len(b)))
	i := bytes.LastIndex(b[:n], []byte("PK\x05\x06"))
	if i < 0 || i+22 > n {
		return true // the reader finds out
	}
	dir := binary.LittleEndian.Uint32(b[i+12:])
	return dir <= 256<<20 || (dir == 0xffffffff && size <= 1<<30)
}

func damagedFault(n Name, err error) error {
	f := fault.New(422, "FIL-DAMAGED-ARCHIVE", "“"+n.Display()+"” is damaged or not complete.", "Download it again, and compare its checksum if the sender names one.")
	if err != nil {
		f = f.WithDetail(err.Error())
	}
	return f
}

func (a *archive) close() { a.f.Close() }

// judge finds the encoding of the names. Most programs that do not say it
// write UTF-8 all the same; the format itself says code page 437.
func (a *archive) judge() {
	odd := false
	for _, f := range a.z.File {
		if f.NonUTF8 && !utf8.ValidString(f.Name) {
			odd = true
			break
		}
	}
	if a.unsure = odd; a.enc != "" {
		return
	}
	if a.enc = "utf-8"; odd {
		a.enc = "cp437"
	}
}

// decoded gives a name as text, if an encoding is known for it.
func (a *archive) decoded(raw string, old bool) string {
	e := nameEncodings[a.enc]
	if e == nil || !old {
		return raw
	}
	s, err := e.NewDecoder().String(raw)
	if err != nil || strings.Contains(s, "\x00") {
		return raw
	}
	return s
}

func plainName(s string) Name {
	// Some programs for Windows write their own sign between folders.
	if !strings.Contains(s, "/") {
		s = strings.ReplaceAll(s, `\`, "/")
	}
	s = strings.TrimRight(s, "/")
	for strings.HasPrefix(s, "./") {
		s = strings.TrimLeft(s[2:], "/")
	}
	return Name(s)
}

// each calls fn for every entry. The content can be read only inside of fn.
func (a *archive) each(ctx context.Context, fn func(*entry) error) error {
	if a.z != nil {
		for i, f := range a.z.File {
			if i >= entriesMax {
				return errDamaged
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			m := f.Mode()
			name := a.decoded(f.Name, f.NonUTF8)
			e := &entry{raw: f.Name, name: plainName(name), kind: safefs.File, size: int64(min(f.UncompressedSize64, 1<<62)), mode: m, mod: f.Modified, locked: f.Flags&1 != 0, //nolint:gosec // limited
				known: f.CreatorVersion>>8 == 3 || f.CreatorVersion>>8 == 19}
			e.open = func(pw string) (io.Reader, func(), error) { return openEntry(f, pw) }
			switch {
			case m.IsDir() || strings.HasSuffix(name, "/") || strings.HasSuffix(name, `\`):
				e.kind, e.size = safefs.Folder, 0
			case m&fs.ModeSymlink != 0:
				e.kind = safefs.Link
			case m&fs.ModeType != 0:
				e.kind = safefs.Device
			}
			if err := fn(e); err != nil {
				return err
			}
		}
		return nil
	}
	if _, err := a.f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	r, done, err := unpacked(a.kind, a.f)
	if err != nil {
		return errors.Join(errDamaged, err)
	}
	defer done()
	head := make([]byte, 512)
	n, err := io.ReadFull(r, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return errors.Join(errDamaged, err)
	}
	r = io.MultiReader(bytes.NewReader(head[:n]), &patient{ctx, r})
	if a.kind != "tar" && (n < 512 || (string(head[257:262]) != "ustar" && !oldTar(head))) {
		// One packed file and not a tar archive.
		stem, _ := safefs.SplitExt(a.base)
		if stem == string(a.base) {
			stem += ".out"
		}
		a.kind = strings.TrimPrefix(a.kind, "tar.")
		return fn(&entry{raw: stem, name: Name(stem), kind: safefs.File, size: -1, mod: a.info.Modified, open: func(string) (io.Reader, func(), error) { return r, func() {}, nil }})
	}
	t := tar.NewReader(r)
	for count := 0; ; count++ {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			if count == 0 && a.info.Size > 0 && n == 512 && !bytes.Equal(head, make([]byte, 512)) {
				return errDamaged
			}
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || count >= entriesMax {
			return errors.Join(errDamaged, err)
		}
		e := &entry{raw: h.Name, name: plainName(a.decoded(h.Name, true)), kind: safefs.File, size: h.Size, mode: h.FileInfo().Mode(), known: true, mod: h.ModTime, link: a.decoded(h.Linkname, true),
			open: func(string) (io.Reader, func(), error) { return t, func() {}, nil }}
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeRegA, tar.TypeGNUSparse: //nolint:staticcheck // old archives use it
			if strings.HasSuffix(h.Name, "/") {
				e.kind, e.size = safefs.Folder, 0
			}
		case tar.TypeDir:
			e.kind, e.size = safefs.Folder, 0
		case tar.TypeSymlink:
			e.kind, e.size = safefs.Link, 0
		case tar.TypeLink:
			e.hard, e.size = true, 0
		case tar.TypeXGlobalHeader:
			continue
		default:
			e.kind, e.size = safefs.Device, 0
		}
		if e.name == "" || e.name == "." {
			continue
		}
		if err := fn(e); err != nil {
			return err
		}
	}
}

// oldTar knows archives from before 1988 by their checksum.
func oldTar(b []byte) bool {
	sum := 0
	for i, c := range b {
		if i >= 148 && i < 156 {
			c = ' '
		}
		sum += int(c)
	}
	want := 0
	for _, c := range bytes.Trim(b[148:156], " \x00") {
		if c < '0' || c > '7' {
			return false
		}
		want = want*8 + int(c-'0')
	}
	return sum == want && want > 8*' '
}

// patient ends reading when the work is stopped.
type patient struct {
	ctx context.Context
	r   io.Reader
}

func (p *patient) Read(b []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	return p.r.Read(b)
}

func unpacked(kind string, f io.Reader) (io.Reader, func(), error) {
	switch kind {
	case filapi.TarGz:
		g, err := gzip.NewReader(f)
		if err != nil {
			return nil, nil, err
		}
		return g, func() { g.Close() }, nil
	case filapi.TarZst:
		// One thread, and a limit for the window that the archive may ask for.
		d, err := zstd.NewReader(f, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(256<<20), zstd.WithDecoderMaxWindow(128<<20))
		if err != nil {
			return nil, nil, err
		}
		return d, d.Close, nil
	case "tar.bz2":
		return bzip2.NewReader(f), func() {}, nil
	}
	return f, func() {}, nil
}

// unsafe says whether a name would leave the folder.
func (e *entry) unsafe() bool { return e.name.CheckRelative() != nil }

// leads says whether a link stays inside of the folder wherever the folders
// on its way lead: steps up are allowed only at the beginning.
func leadsOut(at Name, target string) bool {
	if target == "" || strings.HasPrefix(target, "/") || strings.Contains(target, "\x00") || len(target) > 4000 {
		return true
	}
	up, down := 0, false
	for p := range strings.SplitSeq(target, "/") {
		switch p {
		case "", ".":
		case "..":
			if up++; down {
				return true
			}
		default:
			down = true
		}
	}
	return up > strings.Count(string(at), "/")
}

// look reads the list of contents.
func (s *Service) lookInto(ctx context.Context, a *archive) (*filapi.ArchiveLook, error) {
	out := &filapi.ArchiveLook{Items: []filapi.ArchiveItem{}, Unsafe: []Name{}, Packed: a.info.Size}
	stem, _ := safefs.SplitExt(a.base)
	if stem == string(a.base) {
		stem += " (unpacked)"
	}
	out.Folder = Name(stem)
	ctx, cancel := context.WithTimeout(ctx, lookTime)
	defer cancel()
	err := a.each(ctx, func(e *entry) error {
		bad := e.unsafe() || (e.kind == safefs.Link && e.link != "" && leadsOut(e.name, e.link))
		if bad {
			if out.UnsafeCount++; len(out.Unsafe) < maxLeft {
				out.Unsafe = append(out.Unsafe, Name(e.raw))
			}
		}
		out.Password = out.Password || e.locked
		if e.size < 0 { // a single file does not say its size
			r, _, err := e.open("")
			if err != nil {
				return err
			}
			n, err := io.Copy(io.Discard, r)
			if e.size = n; err != nil {
				out.Files, out.Bytes = 1, n
				return errors.Join(errDamaged, err)
			}
		}
		if e.kind == safefs.Folder {
			out.Folders++
		} else {
			out.Files++
			out.Bytes += e.size
		}
		if out.Bytes < 0 {
			out.Bytes = 1 << 62
		}
		if len(out.Items) < itemsMax {
			n := e.name
			if bad {
				n = Name(e.raw)
			}
			out.Items = append(out.Items, filapi.ArchiveItem{Name: n, Size: e.size, Folder: e.kind == safefs.Folder, Unsafe: bad})
		} else {
			out.More = true
		}
		return nil
	})
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		out.Partial = true
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case err != nil:
		out.Damaged = true
	}
	out.Type, out.Encoding, out.Unsure = a.kind, a.enc, a.unsure
	if out.Encoding == "" {
		out.Encoding = "utf-8"
	}
	// Ordinary text shrinks to a tenth, at the very best to a fiftieth.
	out.Suspicious = out.Files > suspectFiles || (out.Bytes > suspectBytes && out.Bytes/ratioMax > out.Packed)
	return out, nil
}

func (s *Service) archiveLook(c *ops.Call, in filapi.LookIn) (*filapi.ArchiveLook, error) {
	a, err := openArchive(in.Path, in.Encoding)
	if err != nil {
		return nil, err
	}
	defer a.close()
	out, err := s.lookInto(c, a)
	if err != nil {
		return nil, err
	}
	if d, err := safefs.Open(in.Path.Parent()); err == nil {
		if sp, err := disks.Of(d.FD()); err == nil {
			out.Free = sp.Free
		}
		d.Close()
	}
	return out, nil
}
