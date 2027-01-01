package fil

import (
	"archive/tar"
	"archive/zip"
	"compress/flate"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func (s *Service) download(c *ops.Call, in filapi.DownloadIn, st *rpc.Stream) error {
	if err := checkPaths(in.Paths); err != nil {
		return err
	}
	for _, l := range in.LeaveOut {
		if l != "dependencies" && l != "builds" {
			return fault.Invalid("leaveOut", "Only dependency folders and build results can be left out.")
		}
	}
	switch in.Format {
	case "", "zip", "tar":
	default:
		return fault.Invalid("format", "Choose zip or tar.")
	}
	if len(in.Paths) == 1 && in.Format == "" {
		f, info, err := openContent(in.Paths[0])
		if err == nil {
			defer f.Close()
			return s.sendFile(c, in, f, info, st)
		}
		if p, err2 := s.stat(c, filapi.PathIn{Path: in.Paths[0]}); err2 != nil || p.Kind != safefs.Folder {
			return safefs.Fault(err, in.Paths[0].Base())
		}
	}
	if in.Inline || in.Offset > 0 {
		return fault.Invalid("offset", "A folder is packed while it is sent, so it begins again.")
	}
	return s.sendArchive(c, in, st)
}

func (s *Service) sendFile(c *ops.Call, in filapi.DownloadIn, f *os.File, info safefs.Info, st *rpc.Stream) error {
	n := in.Paths[0].Base()
	head := make([]byte, 512)
	k, _ := f.ReadAt(head, 0)
	h := filapi.Head{Name: n.Display(), Type: "application/octet-stream", Version: info.Version(), Full: info.Size}
	if t := imageType(head[:k]); t != "" {
		h.Type, h.Inline = t, in.Inline
	} else if in.Inline {
		return fault.New(422, "FIL-NOT-SHOWN", "Only pictures are shown this way.", "Download the file.")
	}
	if in.Offset < 0 || in.Offset > info.Size {
		return fault.New(416, "FIL-RANGE", "The file is shorter than what you already have.", "Download it again.")
	}
	if in.Offset > 0 {
		if _, err := f.Seek(in.Offset, io.SeekStart); err != nil {
			return safefs.Fault(err, n)
		}
	}
	h.From = in.Offset
	size := info.Size - in.Offset
	h.Size = &size
	if err := st.Send(h); err != nil {
		return err
	}
	sent, err := io.CopyBuffer(struct{ io.Writer }{st}, io.LimitReader(f, size), make([]byte, 256<<10))
	if err != nil {
		return safefs.Fault(err, n)
	}
	if sent < size {
		return safefs.Fault(safefs.ErrChanged, n)
	}
	out := filapi.Sent{Files: 1, Bytes: sent, Secrets: []Name{}}
	if LooksSecret(n) {
		out.Secrets = append(out.Secrets, in.Paths[0])
	}
	return st.Send(out)
}

// calm lets the packing use at most half of one processor: after each piece
// of work it rests as long as it has worked. Waiting for the network counts
// as rest.
type calm struct {
	w      io.Writer
	begun  time.Time
	waited time.Duration
}

func (c *calm) Write(p []byte) (int, error) {
	t := time.Now()
	n, err := c.w.Write(p)
	c.waited += time.Since(t)
	return n, err
}

func (c *calm) rest() {
	if c == nil { // the work has its own limits
		return
	}
	total := time.Since(c.begun)
	if work := total - c.waited; work > 2*time.Millisecond {
		if pause := work - c.waited; pause > 0 {
			time.Sleep(pause)
		}
		c.begun, c.waited = time.Now(), 0
	}
}

// packed files gain nothing from being packed again.
var dense = map[string]bool{".zip": true, ".gz": true, ".tgz": true, ".bz2": true, ".xz": true, ".zst": true, ".7z": true, ".rar": true, ".jpg": true, ".jpeg": true,
	".png": true, ".gif": true, ".webp": true, ".avif": true, ".mp4": true, ".mov": true, ".mkv": true, ".webm": true, ".mp3": true, ".ogg": true, ".m4a": true,
	".woff2": true, ".woff": true, ".pdf": true, ".jar": true, ".docx": true, ".xlsx": true, ".pptx": true, ".deb": true, ".br": true}

// entryName is the name inside a zip archive: always below the folder in
// which it is unpacked, on every system.
func entryName(rel Name) string {
	parts := strings.Split(string(rel), "/")
	for i, p := range parts {
		v := Name(p).Display()
		v = strings.Map(func(r rune) rune {
			if r == '\\' || (r >= 0x2400 && r <= 0x2421) || r == 0xfffd {
				return '_'
			}
			return r
		}, v)
		if v != p {
			// Two different names must not become one.
			h := sha256.Sum256([]byte(p))
			stem, ext := safefs.SplitExt(Name(v))
			v = stem + "~" + hex.EncodeToString(h[:3]) + ext
		}
		parts[i] = v
	}
	return strings.Join(parts, "/")
}

type packer struct {
	z   *zip.Writer
	t   *tar.Writer
	gz  io.WriteCloser
	c   *calm
	s   *Service
	buf []byte
	// told is called for every piece. May be nil.
	told func(bytes int64)
}

func (p *packer) close() error {
	if p.z != nil {
		return p.z.Close()
	}
	return errors.Join(p.t.Close(), p.gz.Close())
}

func (p *packer) add(rel Name, st safefs.Info, link string, body io.Reader) (int64, error) {
	m := os.FileMode(st.Mode & 0o777)
	name := string(rel)
	if p.z != nil {
		h := &zip.FileHeader{Name: entryName(rel), Modified: st.Modified, Method: zip.Store}
		switch st.Kind {
		case safefs.Folder:
			h.Name += "/"
			m |= os.ModeDir
		case safefs.Link:
			m |= os.ModeSymlink
			body = strings.NewReader(link)
		default:
			_, ext := safefs.SplitExt(rel)
			if !dense[strings.ToLower(ext)] {
				h.Method = zip.Deflate
			}
		}
		h.SetMode(m)
		w, err := p.z.CreateHeader(h)
		if err != nil || body == nil {
			return 0, err
		}
		return p.copy(w, body)
	}
	o, g := p.s.names.of(st.UID, st.GID)
	h := &tar.Header{Name: name, Mode: int64(st.Mode), Uid: int(st.UID), Gid: int(st.GID), Uname: o, Gname: g, ModTime: st.Modified, Typeflag: tar.TypeReg, Size: st.Size}
	switch st.Kind {
	case safefs.Folder:
		h.Typeflag, h.Size = tar.TypeDir, 0
		h.Name += "/"
	case safefs.Link:
		h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, link, 0
	}
	if err := p.t.WriteHeader(h); err != nil || h.Size == 0 {
		return 0, err
	}
	n, err := p.copy(p.t, io.LimitReader(body, h.Size))
	if err == nil && n < h.Size {
		// The file became shorter. The archive has promised the old size.
		_, err = p.copy(p.t, io.LimitReader(zeros{}, h.Size-n))
	}
	return n, err
}

type zeros struct{}

func (zeros) Read(b []byte) (int, error) { clear(b); return len(b), nil }

func (p *packer) copy(w io.Writer, r io.Reader) (n int64, err error) {
	for {
		k, err := r.Read(p.buf)
		if k > 0 {
			if _, err := w.Write(p.buf[:k]); err != nil {
				return n, err
			}
			n += int64(k)
			if p.told != nil {
				p.told(int64(k))
			}
			p.c.rest()
		}
		if err == io.EOF {
			return n, nil
		}
		if err != nil {
			return n, readErr{err}
		}
	}
}

// readErr marks an error of the source; the archive itself is fine.
type readErr struct{ error }

func (s *Service) sendArchive(c *ops.Call, in filapi.DownloadIn, st *rpc.Stream) error {
	base := in.Paths[0].Base()
	if len(in.Paths) > 1 {
		if base = in.Paths[0].Parent().Base(); base == "/" {
			base = "files"
		}
	}
	// A problem with the selection itself is reported before the first byte.
	for _, p := range in.Paths {
		if _, err := s.stat(c, filapi.PathIn{Path: p}); err != nil {
			return err
		}
	}
	p := &packer{s: s, c: &calm{w: st, begun: time.Now()}, buf: make([]byte, 64<<10)}
	h := filapi.Head{Name: base.Display() + ".zip", Type: "application/zip"}
	if in.Format == "tar" {
		h.Name, h.Type = base.Display()+".tar.gz", "application/gzip"
		p.gz, _ = gzip.NewWriterLevel(p.c, gzip.BestSpeed)
		p.t = tar.NewWriter(p.gz)
	} else {
		p.z = zip.NewWriter(p.c)
		p.z.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) { return flate.NewWriter(w, flate.BestSpeed) })
	}
	if err := st.Send(h); err != nil {
		return err
	}
	out, err := s.pack(c, p, in.Paths, in.LeaveOut, nil, nil)
	if err != nil {
		return err
	}
	if err := p.close(); err != nil {
		return err
	}
	return st.Send(out)
}

// pack puts everything into an archive. Files that cannot be read are named in
// a text inside. skip is left out: the archive itself.
func (s *Service) pack(ctx context.Context, p *packer, paths []Name, leaveOut []string, skip *safefs.Info, tell func(at Name, files int64)) (out filapi.Sent, err error) {
	out.Secrets = []Name{}
	var leftOut, changed []string
	note := func(l *[]string, count *int, rel Name, why string) {
		if *count++; len(*l) < 10_000 {
			*l = append(*l, rel.Display()+why)
		}
	}
	tops := map[Name]int{}
	for _, path := range paths {
		d, n, err := safefs.Locate(path)
		if err != nil {
			note(&leftOut, &out.Left, path.Base(), "")
			continue
		}
		top := n
		if tops[n]++; tops[n] > 1 {
			stem, ext := safefs.SplitExt(n)
			top = Name(fmt.Sprintf("%s (%d)%s", stem, tops[n], ext))
		}
		w := walker{ctx: ctx}
		var fatal error
		w.see = func(d *safefs.Dir, n, rel Name, info safefs.Info) error {
			if (rel != top && own(n)) || (skip != nil && skip.Same(info)) {
				return errSkip // unfinished files and the trash
			}
			if tell != nil {
				tell(path+rel[len(top):], 0)
			}
			switch info.Kind {
			case safefs.Folder:
				if k := heavy(d, n); k != "" && rel != top {
					for _, l := range leaveOut {
						if l == k {
							if skip == nil { // a download says it inside; here the person has just chosen it
								note(&leftOut, &out.Left, rel, " ("+k+")")
							}
							return errSkip
						}
					}
				}
				_, fatal = p.add(rel, info, "", nil)
				return fatal
			case safefs.Link:
				to, err := d.Readlink(n)
				if err != nil {
					note(&leftOut, &out.Left, rel, "")
					return nil
				}
				_, fatal = p.add(rel, info, string(to), nil)
				return fatal
			case safefs.File:
			default:
				note(&leftOut, &out.Left, rel, " (not an ordinary file)")
				return nil
			}
			f, info, err := d.OpenFile(n)
			if err != nil {
				note(&leftOut, &out.Left, rel, "")
				return nil
			}
			defer f.Close()
			if LooksSecret(n) && len(out.Secrets) < 100 {
				out.Secrets = append(out.Secrets, path+rel[len(top):])
			}
			size, err := p.add(rel, info, "", f)
			var re readErr
			if errors.As(err, &re) && p.z != nil {
				note(&changed, &out.Changed, rel, " (could not be read completely)")
				return nil
			}
			if err != nil {
				fatal = err
				return err
			}
			if now, err := safefs.StatFile(f); err != nil || now.Version() != info.Version() {
				note(&changed, &out.Changed, rel, "")
			}
			out.Files++
			out.Bytes += size
			if tell != nil {
				tell(path+rel[len(top):], 1)
			}
			return nil
		}
		w.problem = func(rel Name, err error) {
			why := ""
			if errors.Is(err, safefs.ErrOtherDisk) {
				why = " (another disk)"
			}
			note(&leftOut, &out.Left, rel, why)
		}
		err = w.walk(d, n, top)
		d.Close()
		if fatal != nil {
			return out, fatal
		}
		if err != nil {
			return out, err
		}
	}
	if len(leftOut)+len(changed) > 0 {
		var b strings.Builder
		if len(leftOut) > 0 {
			fmt.Fprintf(&b, "These %d items were left out, most of them because your account may not read them:\n\n%s\n\n", out.Left, strings.Join(leftOut, "\n"))
		}
		if len(changed) > 0 {
			fmt.Fprintf(&b, "These %d files changed while they were being packed. Download them again if you need them:\n\n%s\n", out.Changed, strings.Join(changed, "\n"))
		}
		if _, err := p.add("NOVA - please read.txt", safefs.Info{Kind: safefs.File, Mode: 0o644, UID: s.uid, Modified: time.Now(), Size: int64(b.Len())}, "", strings.NewReader(b.String())); err != nil {
			return out, err
		}
	}
	return out, nil
}
