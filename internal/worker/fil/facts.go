package fil

import (
	"context"
	"crypto/md5"  //nolint:gosec // to compare with what others published
	"crypto/sha1" //nolint:gosec // to compare with what others published
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const linkedMax = 1_000_000

// size counts a folder and tells in between how far it is.
func (s *Service) size(c *ops.Call, in filapi.SizeIn, st *rpc.Stream) error {
	if err := in.Path.CheckPath(); err != nil {
		return err
	}
	// An item is named by its folder, so that a link counts as a link. The
	// root has none above it.
	var d *safefs.Dir
	var err error
	n := Name(".")
	if in.Path == "/" {
		d, err = safefs.Open("/")
	} else {
		d, n, err = safefs.Locate(in.Path)
	}
	if err != nil {
		return safefs.Fault(err, in.Path.Base())
	}
	defer d.Close()
	if n != "." {
		if _, err := d.Lstat(n); err != nil {
			return safefs.Fault(err, n)
		}
	}
	var m filapi.SizeMessage
	linked := map[string]bool{}
	last := time.Now()
	w := walker{ctx: c}
	w.see = func(_ *safefs.Dir, _, _ Name, i safefs.Info) error {
		if time.Since(last) > 400*time.Millisecond {
			last = time.Now()
			if err := st.Send(m); err != nil {
				return err
			}
		}
		if i.Kind == safefs.Folder {
			m.Folders++
			m.Used += i.Used
			return nil
		}
		m.Files++
		if i.Links > 1 {
			if linked[i.Ident()] {
				return nil // another name of something that was counted
			}
			if len(linked) < linkedMax {
				linked[i.Ident()] = true
			}
		}
		if i.Kind == safefs.File {
			m.Bytes += i.Size
		}
		m.Used += i.Used
		return nil
	}
	w.problem = func(_ Name, err error) {
		if errors.Is(err, safefs.ErrOtherDisk) {
			m.Mounts++
		} else {
			m.Unread++
		}
	}
	if err := quietly(func() error { return w.walk(d, n, n) }); err != nil {
		return err
	}
	now := time.Now().UTC()
	m.Done, m.At = true, &now
	m.Folders = max(0, m.Folders-1) // the folder itself
	return st.Send(m)
}

// sums are the kinds of checksums that download pages name.
var sums = map[string]func() hash.Hash{
	"md5": md5.New, "sha1": sha1.New, "sha256": sha256.New, "sha384": sha512.New384, "sha512": sha512.New,
}

func (s *Service) checksum(c *ops.Call, in filapi.ChecksumIn, st *rpc.Stream) error {
	if err := in.Path.CheckPath(); err != nil {
		return err
	}
	if len(in.Kinds) == 0 {
		in.Kinds = []string{"sha256"}
	}
	hs := map[string]hash.Hash{}
	for _, k := range in.Kinds {
		mk, ok := sums[k]
		if !ok {
			return fault.Invalid("kinds", "Choose SHA-256, SHA-384, SHA-512, SHA-1 or MD5.")
		}
		hs[k] = mk()
	}
	f, was, err := openContent(in.Path)
	if err != nil {
		return safefs.Fault(err, in.Path.Base())
	}
	defer f.Close()
	m := filapi.ChecksumMessage{Total: was.Size}
	if err := st.Send(m); err != nil {
		return err
	}
	err = quietly(func() error {
		last := time.Now()
		buf := make([]byte, 256<<10)
		for {
			if err := c.Err(); err != nil {
				return err
			}
			n, err := f.Read(buf)
			for _, h := range hs {
				h.Write(buf[:n])
			}
			m.Done += int64(n)
			if time.Since(last) > 250*time.Millisecond {
				last = time.Now()
				if err := st.Send(m); err != nil {
					return err
				}
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
		}
	})
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		return safefs.Fault(err, in.Path.Base())
	}
	// A sum of a file that changes meanwhile is the sum of nothing.
	if now, err := safefs.StatFile(f); err != nil || now.Version() != was.Version() {
		return safefs.Fault(safefs.ErrChanged, in.Path.Base())
	}
	m.Sums = map[string]string{}
	for k, h := range hs {
		m.Sums[k] = hex.EncodeToString(h.Sum(nil))
	}
	at := was.Modified.UTC()
	m.Modified = &at
	return st.Send(m)
}

// exist tells which remembered places are still there.
func (s *Service) exist(_ *ops.Call, in filapi.PathsIn) ([]filapi.Exists, error) {
	if len(in.Paths) > 500 {
		return nil, fault.Invalid("paths", "Ask for at most 500 places at once.")
	}
	out := make([]filapi.Exists, 0, len(in.Paths))
	for _, p := range in.Paths {
		e := filapi.Exists{Path: p}
		if p.CheckPath() == nil {
			if d, n, err := safefs.Resolve(p); err == nil {
				if i, err := d.Lstat(n); err == nil {
					e.Is, e.Folder, e.Ident = true, i.Kind == safefs.Folder, i.Ident()
				}
				d.Close()
			} else if d, err := safefs.Open(p); err == nil { // the root, and links to places that end in dots
				if i, err := d.Stat(); err == nil {
					e.Is, e.Folder, e.Ident = true, true, i.Ident()
				}
				d.Close()
			}
		}
		out = append(out, e)
	}
	return out, nil
}
