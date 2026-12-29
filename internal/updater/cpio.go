package updater

import (
	"errors"
	"io"
	"strconv"
	"strings"
)

// fromCpio copies one file out of an archive in the "newc" form, which is
// what rpm packages contain.
func fromCpio(r io.Reader, name string, w io.Writer) error {
	head := make([]byte, 110)
	for {
		if _, err := io.ReadFull(r, head); err != nil {
			return err
		}
		if m := string(head[:6]); m != "070701" && m != "070702" {
			return errors.New("unknown form of archive")
		}
		field := func(i int) (int64, error) { return strconv.ParseInt(string(head[6+8*i:14+8*i]), 16, 64) }
		size, err1 := field(6)
		n, err2 := field(11)
		if err := errors.Join(err1, err2); err != nil || n < 1 || n > 4096 {
			return errors.New("damaged archive")
		}
		b := make([]byte, n+(4-(110+n)%4)%4)
		if _, err := io.ReadFull(r, b); err != nil {
			return err
		}
		found := strings.TrimPrefix(string(b[:n-1]), ".")
		if found == "TRAILER!!!" {
			return errors.New("the program is not in the package")
		}
		if found == name {
			_, err := io.CopyN(w, r, size)
			return err
		}
		if _, err := io.CopyN(io.Discard, r, size+(4-size%4)%4); err != nil {
			return err
		}
	}
}
