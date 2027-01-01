// Package unpack takes archives of others apart without letting them reach out
// of their folder: names and links stay inside, special files are refused, and
// size and number of files have a limit.
package unpack

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

type Limits struct {
	Bytes int64
	Files int
}

var (
	// ErrUnsafe: the archive wants to write or point outside of its folder.
	ErrUnsafe = errors.New("the archive reaches out of its folder")
	// ErrTooLarge: more content than allowed.
	ErrTooLarge = errors.New("the archive is too large")
)

type sink struct {
	to    *os.Root
	strip int
	left  Limits
}

// name takes leading folders off and refuses everything that is not a plain
// path below the folder. "" means that nothing is left of it.
func (s *sink) name(n string) (string, error) {
	if strings.ContainsAny(n, "\x00\\") || path.IsAbs(n) {
		return "", fmt.Errorf("%w: %q", ErrUnsafe, n)
	}
	parts := strings.Split(path.Clean(n), "/")
	for _, p := range strings.Split(n, "/") {
		if p == ".." {
			return "", fmt.Errorf("%w: %q", ErrUnsafe, n)
		}
	}
	if len(parts) <= s.strip || parts[0] == "." {
		return "", nil
	}
	return path.Join(parts[s.strip:]...), nil
}

func (s *sink) count() error {
	if s.left.Files--; s.left.Files < 0 {
		return ErrTooLarge
	}
	return nil
}

func (s *sink) file(n string, mode fs.FileMode, r io.Reader) error {
	if err := s.to.MkdirAll(path.Dir(n), 0o755); err != nil {
		return err
	}
	_ = s.to.Remove(n) // a later entry replaces an earlier one, never through a link
	f, err := s.to.OpenFile(n, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644|mode&0o111)
	if err != nil {
		return err
	}
	w, err := io.Copy(f, io.LimitReader(r, s.left.Bytes+1))
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	if s.left.Bytes -= w; s.left.Bytes < 0 {
		return ErrTooLarge
	}
	return nil
}

// link makes a link if it leads to a place inside. What the text says counts
// only while no other link takes part: so ".." stands at the beginning or not
// at all, and the link lies in real folders.
func (s *sink) link(n, target string) error {
	unsafe := fmt.Errorf("%w: %q leads to %q", ErrUnsafe, n, target)
	if path.IsAbs(target) || strings.ContainsRune(target, 0) || !filepath.IsLocal(path.Join(path.Dir(n), target)) {
		return unsafe
	}
	down := false
	for p := range strings.SplitSeq(target, "/") {
		if p == ".." && down {
			return unsafe
		}
		down = down || p != ".." && p != "." && p != ""
	}
	dir := path.Dir(n)
	if err := s.to.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for d := dir; d != "."; d = path.Dir(d) {
		if st, err := s.to.Lstat(d); err != nil || !st.IsDir() {
			return unsafe
		}
	}
	_ = s.to.Remove(n)
	return s.to.Symlink(target, n)
}

// Tar unpacks a flow of tar into the folder.
func Tar(r io.Reader, to *os.Root, strip int, l Limits) error { return TarLook(r, to, strip, l, nil) }

// TarLook is Tar with an eye on every entry before it is written. If look
// returns true, the caller has dealt with the entry and nothing is written.
// The name is as in the archive and was checked.
func TarLook(r io.Reader, to *os.Root, strip int, l Limits, look func(h *tar.Header) (bool, error)) error {
	s := &sink{to, strip, l}
	t := tar.NewReader(r)
	for {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := s.count(); err != nil {
			return err
		}
		n, err := s.name(h.Name)
		if err != nil {
			return err
		}
		if n == "" {
			continue
		}
		if look != nil {
			if done, err := look(h); err != nil {
				return err
			} else if done {
				continue
			}
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = to.MkdirAll(n, 0o755)
		case tar.TypeReg:
			err = s.file(n, h.FileInfo().Mode(), t)
		case tar.TypeSymlink:
			err = s.link(n, h.Linkname)
		case tar.TypeXGlobalHeader:
		case tar.TypeLink:
			// A second name for a file of the archive: stored as a copy, so
			// that no name outside can ever be meant.
			var from string
			if from, err = s.name(h.Linkname); err == nil {
				err = s.copy(from, n)
			}
		default:
			err = fmt.Errorf("%w: %q is a special file", ErrUnsafe, h.Name)
		}
		if err != nil {
			return err
		}
	}
}

func (s *sink) copy(from, to string) error {
	st, err := s.to.Lstat(from)
	if err != nil || !st.Mode().IsRegular() {
		return fmt.Errorf("%w: %q", ErrUnsafe, from)
	}
	f, err := s.to.Open(from)
	if err != nil {
		return err
	}
	defer f.Close()
	return s.file(to, st.Mode(), f)
}

// TarGz unpacks a .tar.gz.
func TarGz(r io.Reader, to *os.Root, strip int, l Limits) error {
	z, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer z.Close()
	return Tar(z, to, strip, l)
}

// Zip unpacks a .zip.
func Zip(r io.ReaderAt, size int64, to *os.Root, strip int, l Limits) error {
	z, err := zip.NewReader(r, size)
	if err != nil {
		return err
	}
	s := &sink{to, strip, l}
	for _, e := range z.File {
		if err := s.count(); err != nil {
			return err
		}
		n, err := s.name(strings.TrimSuffix(e.Name, "/"))
		if err != nil {
			return err
		}
		if n == "" {
			continue
		}
		m := e.Mode()
		if m.IsDir() || strings.HasSuffix(e.Name, "/") {
			if err := to.MkdirAll(n, 0o755); err != nil {
				return err
			}
			continue
		}
		f, err := e.Open()
		if err != nil {
			return err
		}
		switch {
		case m.IsRegular():
			err = s.file(n, m, f)
		case m&fs.ModeSymlink != 0:
			var b []byte
			if b, err = io.ReadAll(io.LimitReader(f, 4096)); err == nil {
				err = s.link(n, string(b))
			}
		default:
			err = fmt.Errorf("%w: %q is a special file", ErrUnsafe, e.Name)
		}
		f.Close()
		if err != nil {
			return err
		}
	}
	return nil
}
