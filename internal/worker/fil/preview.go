package fil

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	previewUsual = 2 << 20
	previewMax   = 4 << 20
	itemsMax     = 1000
)

// images that contain no program. Vector pictures are text here.
func imageType(head []byte) string {
	switch t := http.DetectContentType(head); t {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return t
	}
	if len(head) >= 12 && string(head[4:8]) == "ftyp" && (string(head[8:12]) == "avif" || string(head[8:12]) == "avis") {
		return "image/avif"
	}
	return ""
}

// openContent opens the file behind a path, following a link knowingly.
func openContent(p Name) (*os.File, safefs.Info, error) {
	d, n, err := safefs.Resolve(p)
	if err != nil {
		return nil, safefs.Info{}, err
	}
	defer d.Close()
	return d.OpenFile(n)
}

func (s *Service) preview(c *ops.Call, in filapi.PreviewIn) (*filapi.Preview, error) {
	if err := in.Path.CheckPath(); err != nil {
		return nil, err
	}
	if in.Limit == 0 {
		in.Limit = previewUsual
	}
	if in.Limit < 1 || in.Limit > previewMax || in.Offset < 0 {
		return nil, fault.Invalid("limit", "At most 4 MB can be read at once.")
	}
	if in.Encoding != "" && !knownEncoding(in.Encoding) {
		return nil, fault.Invalid("encoding", "Choose one of the offered encodings.")
	}
	prop, err := s.stat(c, filapi.PathIn{Path: in.Path})
	if err != nil {
		return nil, err
	}
	out := &filapi.Preview{Entry: prop.Entry, OpenedBy: prop.OpenBy}
	if prop.Kind == safefs.Folder || prop.Leads == safefs.Folder {
		out.Is = "folder"
		return out, nil
	}
	f, st, err := openContent(in.Path)
	if errors.Is(err, safefs.ErrSpecial) {
		out.Is = "special"
		return out, nil
	}
	if err != nil {
		return nil, safefs.Fault(err, in.Path.Base())
	}
	defer f.Close()
	out.Size, out.Modified, out.Version = st.Size, st.Modified.UTC(), st.Version()
	// Files of the kernel say 0 although they have content.
	head := make([]byte, 4096)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, safefs.Fault(err, in.Path.Base())
	}
	head = head[:n]
	if n == 0 {
		out.Is = "empty"
		return out, nil
	}
	secret := LooksSecret(in.Path.Base()) || bytes.Contains(head, []byte("PRIVATE KEY-----"))
	if secret {
		c.Log.Debug("preview of a file that looks like a secret")
	}
	if t := imageType(head); t != "" && !secret {
		out.Is, out.Type = "image", t
		return out, nil
	}
	if !secret {
		if k, items, more := archiveItems(f, st.Size, head, in.Path.Base()); k != "" {
			out.Is, out.Type, out.Items, out.More = "archive", k, items, more
			return out, nil
		}
	}
	buf := make([]byte, in.Limit)
	n, err = f.ReadAt(buf, in.Offset)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, safefs.Fault(err, in.Path.Base())
	}
	buf = buf[:n]
	enc, certain := in.Encoding, true
	if enc == "" {
		enc, certain = detect(head)
	}
	if enc == "" {
		out.Is, out.Type = "binary", http.DetectContentType(head)
		if secret {
			out.Is = "secret"
		}
		return out, nil
	}
	text, used := decode(buf, enc, in.Offset == 0, in.Offset+int64(n) >= st.Size)
	out.Is, out.Text, out.Encoding, out.Certain = "text", text, enc, certain
	out.Offset, out.End = in.Offset, in.Offset+int64(used)
	out.More = out.End < st.Size
	if secret && !in.Reveal {
		out.Is, out.Text = "secret", cover(text)
	}
	return out, nil
}

// cover keeps the names and hides the values.
func cover(text string) string {
	var b strings.Builder
	for line := range strings.Lines(text) {
		t := strings.TrimSpace(line)
		switch k, _, ok := strings.Cut(t, "="); {
		case t == "" || (strings.HasPrefix(t, "#") && !strings.Contains(t, "=")):
			b.WriteString(t)
		case strings.HasPrefix(t, "-----BEGIN "), strings.HasPrefix(t, "-----END "):
			b.WriteString(t)
		case ok && len(k) < 100 && !strings.ContainsAny(strings.TrimPrefix(k, "export "), " \t:/@"):
			b.WriteString(k + "=••••••••")
		default:
			b.WriteString("••••••••")
		}
		b.WriteByte('\n')
		if b.Len() > 64<<10 {
			break
		}
	}
	return b.String()
}

var encodings = []string{"utf-8", "utf-16le", "utf-16be", "windows-1252", "iso-8859-1"}

func knownEncoding(e string) bool {
	for _, x := range encodings {
		if x == e {
			return true
		}
	}
	return false
}

// detect judges by the first bytes. "" means that this is not text.
func detect(head []byte) (enc string, certain bool) {
	switch {
	case bytes.HasPrefix(head, []byte{0xef, 0xbb, 0xbf}):
		return "utf-8", true
	case bytes.HasPrefix(head, []byte{0xff, 0xfe}):
		return "utf-16le", true
	case bytes.HasPrefix(head, []byte{0xfe, 0xff}):
		return "utf-16be", true
	}
	if bytes.IndexByte(head, 0) >= 0 {
		return "", false
	}
	odd := 0
	for _, c := range head {
		if c < 0x20 && c != '\n' && c != '\r' && c != '\t' && c != 0x1b && c != '\f' && c != '\b' {
			odd++
		}
	}
	if odd*20 > len(head) {
		return "", false
	}
	if utf8.Valid(whole(head)) {
		return "utf-8", true
	}
	return "windows-1252", false
}

// whole cuts off a letter that is not complete at the end.
func whole(b []byte) []byte {
	for i := 1; i <= 3 && i <= len(b); i++ {
		if c := b[len(b)-i]; utf8.RuneStart(c) {
			if !utf8.FullRune(b[len(b)-i:]) {
				return b[:len(b)-i]
			}
			break
		}
	}
	return b
}

var cp1252 = []rune("€\u0081‚ƒ„…†‡ˆ‰Š‹Œ\u008dŽ\u008f\u0090‘’“”•–—˜™š›œ\u009džŸ")

// decode turns bytes into text and says how many were used.
func decode(b []byte, enc string, first, last bool) (string, int) {
	switch enc {
	case "utf-16le", "utf-16be":
		n := len(b) &^ 1
		u := make([]uint16, 0, n/2)
		for i := 0; i < n; i += 2 {
			if enc == "utf-16le" {
				u = append(u, uint16(b[i])|uint16(b[i+1])<<8) //nolint:gosec // the length was checked before
			} else {
				u = append(u, uint16(b[i+1])|uint16(b[i])<<8) //nolint:gosec // the length was checked before
			}
		}
		if first && len(u) > 0 && u[0] == 0xfeff {
			u = u[1:]
		}
		if last {
			n = len(b)
		}
		return string(utf16.Decode(u)), n
	case "windows-1252", "iso-8859-1":
		var s strings.Builder
		s.Grow(len(b))
		for _, c := range b {
			if c >= 0x80 && c < 0xa0 && enc == "windows-1252" {
				s.WriteRune(cp1252[c-0x80])
			} else {
				s.WriteRune(rune(c))
			}
		}
		return s.String(), len(b)
	}
	t := b
	if !last {
		t = whole(b)
	}
	n := len(t)
	if first {
		t = bytes.TrimPrefix(t, []byte{0xef, 0xbb, 0xbf})
	}
	return strings.ToValidUTF8(string(t), "\ufffd"), n
}

// archiveItems lists what is inside an archive without unpacking anything.
func archiveItems(f *os.File, size int64, head []byte, n Name) (kind string, items []filapi.ArchiveItem, more bool) {
	add := func(name string, size int64, folder bool) bool {
		if len(items) >= itemsMax {
			more = true
			return false
		}
		v := Name(strings.TrimSuffix(name, "/"))
		items = append(items, filapi.ArchiveItem{Name: v, Size: size, Folder: folder, Unsafe: v.CheckRelative() != nil || strings.Contains(name, `\`)})
		return true
	}
	if bytes.HasPrefix(head, []byte("PK\x03\x04")) || bytes.HasPrefix(head, []byte("PK\x05\x06")) {
		z, err := zip.NewReader(f, size)
		if err != nil && z == nil {
			return "", nil, false
		}
		if len(z.File) > itemsMax*100 {
			more = true
		}
		for _, e := range z.File {
			if !add(e.Name, int64(e.UncompressedSize64), e.FileInfo().IsDir()) {
				break
			}
		}
		return "zip", items, more
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", nil, false
	}
	const most = 64 << 20 // unpacked bytes; a small file can hide much more
	var r io.Reader = f
	kind = "tar"
	if bytes.HasPrefix(head, []byte{0x1f, 0x8b}) {
		g, err := gzip.NewReader(f)
		if err != nil {
			return "", nil, false
		}
		r, kind = g, "tar.gz"
	} else if len(head) < 262 || string(head[257:262]) != "ustar" {
		return "", nil, false
	}
	l := &io.LimitedReader{R: r, N: most}
	t := tar.NewReader(l)
	for {
		h, err := t.Next()
		if err != nil {
			more = more || l.N == 0
			break
		}
		if !add(h.Name, h.Size, h.Typeflag == tar.TypeDir) {
			break
		}
	}
	if len(items) == 0 {
		return "", nil, false
	}
	return kind, items, more
}

// follow shows what is added to a file, like a log.
func (s *Service) follow(c *ops.Call, in filapi.FollowIn, st *rpc.Stream) error {
	if err := in.Path.CheckPath(); err != nil {
		return err
	}
	if LooksSecret(in.Path.Base()) {
		return fault.New(409, "FIL-SECRET", "This file looks like a secret and is not followed.", "Show it once in the preview instead.")
	}
	f, was, err := openContent(in.Path)
	if err != nil {
		return safefs.Fault(err, in.Path.Base())
	}
	defer func() { f.Close() }()
	at := in.From
	if at < 0 || at > was.Size || was.Size-at > previewUsual {
		at = max(0, was.Size-64<<10)
	}
	buf := make([]byte, 256<<10)
	t := time.NewTicker(300 * time.Millisecond)
	defer t.Stop()
	for i := 1; ; i++ {
		now, err := safefs.StatFile(f)
		if err != nil {
			return safefs.Fault(err, in.Path.Base())
		}
		reset := now.Size < at
		if reset {
			at = 0
		}
		if i%7 == 0 {
			// A new file may have taken the name (rotation).
			if g, st, err := openContent(in.Path); err == nil {
				if st.Same(now) {
					g.Close()
				} else {
					f.Close()
					f, at, reset, now = g, 0, true, st
				}
			}
		}
		for at < now.Size || reset {
			n, err := f.ReadAt(buf, at)
			if err != nil && err != io.EOF {
				return safefs.Fault(err, in.Path.Base())
			}
			text, used := decode(buf[:n], "utf-8", at == 0, false)
			if used == 0 && !reset {
				break // half a letter
			}
			at += int64(used)
			if err := st.Send(filapi.FollowMessage{Text: text, Size: at, Reset: reset}); err != nil {
				return err
			}
			reset = false
		}
		select {
		case <-c.Done():
			return c.Err()
		case <-t.C:
		}
	}
}
