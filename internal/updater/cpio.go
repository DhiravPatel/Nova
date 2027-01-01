package updater

import (
	"archive/tar"
	"errors"
	"io"
	"strconv"
	"strings"
)

var errNotInside = errors.New("the program is not in the package")

// one copies a single file out of an archive.
func one(each func(io.Reader, func(string) io.Writer) error, r io.Reader, name string, w io.Writer) error {
	found := false
	err := each(r, func(n string) io.Writer {
		if n != name || found {
			return nil
		}
		found = true
		return w
	})
	if err == nil && !found {
		err = errNotInside
	}
	return err
}

func fromCpio(r io.Reader, name string, w io.Writer) error { return one(eachCpio, r, name, w) }
func fromTar(r io.Reader, name string, w io.Writer) error  { return one(eachTar, r, name, w) }

// eachTar offers every file of an archive to pick; nil leaves it out.
func eachTar(r io.Reader, pick func(name string) io.Writer) error {
	t := tar.NewReader(r)
	for {
		h, err := t.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		if w := pick(strings.TrimPrefix(h.Name, ".")); w != nil {
			if _, err := io.CopyN(w, t, h.Size); err != nil {
				return err
			}
		}
	}
}

// eachCpio does the same with the "newc" form, which is what rpm packages
// contain.
func eachCpio(r io.Reader, pick func(name string) io.Writer) error {
	head := make([]byte, 110)
	for {
		if _, err := io.ReadFull(r, head); err != nil {
			return err
		}
		if m := string(head[:6]); m != "070701" && m != "070702" {
			return errors.New("unknown form of archive")
		}
		field := func(i int) (int64, error) { return strconv.ParseInt(string(head[6+8*i:14+8*i]), 16, 64) }
		mode, err0 := field(1)
		size, err1 := field(6)
		n, err2 := field(11)
		if err := errors.Join(err0, err1, err2); err != nil || n < 1 || n > 4096 {
			return errors.New("damaged archive")
		}
		b := make([]byte, n+(4-(110+n)%4)%4)
		if _, err := io.ReadFull(r, b); err != nil {
			return err
		}
		name := strings.TrimPrefix(string(b[:n-1]), ".")
		if name == "TRAILER!!!" {
			return nil
		}
		w := io.Writer(io.Discard)
		if mode&0o170000 == 0o100000 {
			if x := pick(name); x != nil {
				w = x
			}
		}
		if _, err := io.CopyN(w, r, size); err != nil {
			return err
		}
		if _, err := io.CopyN(io.Discard, r, (4-size%4)%4); err != nil {
			return err
		}
	}
}
