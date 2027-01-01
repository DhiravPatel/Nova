package fil

import (
	"archive/tar"
	"archive/zip"
	"compress/flate"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"io/fs"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func (s *Service) compress(c *ops.Call, in filapi.CompressIn, st *rpc.Stream) error {
	if err := checkPaths(in.Paths); err != nil {
		return err
	}
	if err := in.To.CheckPath(); err != nil {
		return err
	}
	switch in.Format {
	case "":
		in.Format = filapi.Zip
	case filapi.Zip, filapi.TarGz, filapi.TarZst:
	default:
		return fault.Invalid("format", "Choose zip, tar.gz or tar.zst.")
	}
	for _, l := range in.LeaveOut {
		if l != "dependencies" && l != "builds" {
			return fault.Invalid("leaveOut", "Only dependency folders and build results can be left out.")
		}
	}
	name := in.Name
	if name == "" {
		name = in.Paths[0].Base()
	}
	if !strings.HasSuffix(strings.ToLower(string(name)), "."+in.Format) {
		name += Name("." + in.Format)
	}
	if err := name.Check(); err != nil {
		return err
	}
	if own(name) {
		return fault.Invalid("name", "Names of this form are used by NOVA itself. Choose another one.")
	}
	for _, p := range in.Paths { // a problem with the selection comes first
		d, n, err := safefs.Locate(p)
		if err == nil {
			_, err = d.Lstat(n)
			d.Close()
		}
		if err != nil {
			return safefs.Fault(err, p.Base())
		}
	}
	to, err := s.openListed(in.To)
	if err != nil {
		return err
	}
	defer to.Close()
	ctx, cancel := stoppable(c, st)
	defer cancel()
	t := &teller{st: st}
	t.Step = "counting"
	t.tell(true)
	if m, err := func() (*filapi.Measured, error) {
		ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		return s.measure(ctx, in.Paths)
	}(); err == nil { // otherwise the work is done without a total
		t.TotalFiles, t.TotalBytes = m.Files, m.Bytes
	}
	tmp := safefs.TempName()
	f, err := to.Create(tmp, 0o600)
	if err != nil {
		return safefs.Fault(err, in.To.Base())
	}
	placed := false
	defer func() {
		f.Close()
		if !placed {
			_ = to.Unlink(tmp)
		}
	}()
	me, err := safefs.StatFile(f)
	if err != nil {
		return err
	}
	p := &packer{s: s, buf: make([]byte, 128<<10), told: func(n int64) { t.Bytes += n; t.tell(false) }}
	switch in.Format {
	case filapi.Zip:
		p.z = zip.NewWriter(f)
		p.z.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) { return flate.NewWriter(w, flate.DefaultCompression) })
	case filapi.TarGz:
		p.gz = gzip.NewWriter(f)
	default:
		if p.gz, err = zstd.NewWriter(f, zstd.WithEncoderConcurrency(1)); err != nil {
			return err
		}
	}
	if p.gz != nil {
		p.t = tar.NewWriter(p.gz)
	}
	t.Step = "packing"
	var sent filapi.Sent
	err = quietly(func() (err error) {
		if sent, err = s.pack(ctx, p, in.Paths, in.LeaveOut, &me, func(at Name, files int64) { t.Files += files; t.Now = at; t.tell(false) }); err == nil {
			err = errors.Join(p.close(), to.Usual(f), f.Sync())
		}
		return err
	})
	if err != nil {
		if c.Err() != nil {
			return c.Err()
		}
		if safefs.Full(err) {
			return safefs.Fault(err, name)
		}
		if ctx.Err() != nil {
			return context.Canceled
		}
		return safefs.Fault(err, name)
	}
	for range 20 {
		if err = to.Rename(tmp, to, name); !errors.Is(err, fs.ErrExist) {
			break
		}
		if name, err = to.FreeName(name); err != nil {
			break
		}
	}
	if err != nil {
		return safefs.Fault(err, name)
	}
	placed = true
	to.Sync()
	out := &filapi.CompressOut{Path: in.To.Join(name), Files: sent.Files, Bytes: sent.Bytes, Left: sent.Left, Changed: sent.Changed, Secrets: sent.Secrets}
	if i, err := safefs.StatFile(f); err == nil {
		out.Size = i.Size
		out.Undo = []filapi.Step{{Do: "trash", Item: filapi.Item{Path: out.Path, Ident: i.Ident()}}}
	}
	return st.Send(filapi.ArchiveMessage{Compress: out})
}
