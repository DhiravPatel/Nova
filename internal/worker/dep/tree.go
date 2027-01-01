package dep

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const depthMax = 400

var errDeep = errors.New("folders are nested too deeply")

type visit func(d *safefs.Dir, n, rel safefs.Name, st safefs.Info) (into bool, err error)

// walk visits everything below a folder in a fixed order, a folder before its
// content. It never follows a link.
func walk(ctx context.Context, d *safefs.Dir, fn visit) error { return walkAt(ctx, d, "", 0, fn) }

func walkAt(ctx context.Context, d *safefs.Dir, at safefs.Name, depth int, fn visit) error {
	if depth > depthMax {
		return errDeep
	}
	names := []safefs.Name{}
	if err := d.Each(func(e safefs.Entry) error { names = append(names, e.Name); return nil }); err != nil {
		return err
	}
	slices.Sort(names)
	for _, n := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		st, err := d.Lstat(n)
		if err != nil {
			return err
		}
		rel := n
		if at != "" {
			rel = at.Join(n)
		}
		into, err := fn(d, n, rel, st)
		if err != nil {
			return err
		}
		if !into || st.Kind != safefs.Folder {
			continue
		}
		s, err := d.Sub(n, true)
		if err != nil {
			return err
		}
		err = walkAt(ctx, s, rel, depth+1, fn)
		s.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

// at opens the folder of a relative path and returns it with the last name.
func at(d *safefs.Dir, rel safefs.Name, make bool) (*safefs.Dir, safefs.Name, error) {
	if err := rel.CheckRelative(); err != nil {
		return nil, "", err
	}
	i := strings.LastIndexByte(string(rel), '/')
	var mk func(*safefs.Dir, safefs.Name) error
	if make {
		mk = func(p *safefs.Dir, n safefs.Name) error { return p.Mkdir(n, 0o755) }
	}
	p, err := d.Walk(rel[:max(i, 0)], mk)
	return p, rel[i+1:], err
}

// digest covers names, rights and contents of a folder, but not the rights of
// the folder itself. Entries in without are left out; a kept folder counts as
// such, wherever it leads.
func digest(ctx context.Context, d *safefs.Dir, kept []string, without func(rel safefs.Name) bool) (string, error) {
	all := sha256.New()
	buf := make([]byte, 128<<10)
	err := walk(ctx, d, func(d *safefs.Dir, n, rel safefs.Name, st safefs.Info) (bool, error) {
		if without != nil && without(rel) {
			return false, nil
		}
		what := ""
		switch st.Kind {
		case safefs.Folder:
		case safefs.Link:
			if slices.Contains(kept, string(rel)) {
				what = "kept"
				break
			}
			to, err := d.Readlink(n)
			if err != nil {
				return false, err
			}
			st.Mode, what = 0, string(to)
		case safefs.File:
			f, _, err := d.OpenFile(n)
			if err != nil {
				return false, err
			}
			sum := sha256.New()
			_, err = io.CopyBuffer(struct{ io.Writer }{sum}, struct{ io.Reader }{f}, buf)
			f.Close()
			if err != nil {
				return false, err
			}
			what = hex.EncodeToString(sum.Sum(nil))
		default:
			return false, safefs.ErrSpecial
		}
		// Every part has its length in front, so no name can pretend to be a
		// further entry.
		fmt.Fprintf(all, "%s %o %d:%s %d:%s\n", st.Kind, st.Mode, len(rel), string(rel), len(what), what)
		return true, nil
	})
	return hex.EncodeToString(all.Sum(nil)), err
}

// loosen makes the folders of a tree writable, so that it can be removed.
func loosen(ctx context.Context, d *safefs.Dir, n safefs.Name) {
	st, err := d.Lstat(n)
	if err != nil || st.Kind != safefs.Folder {
		return
	}
	_ = d.Chmod(n, 0o700)
	s, err := d.Sub(n, true)
	if err != nil {
		return
	}
	defer s.Close()
	_ = s.Each(func(e safefs.Entry) error {
		if e.Kind == safefs.Folder {
			loosen(ctx, s, e.Name)
		}
		return ctx.Err()
	})
}

// drop removes a tree. First it gets another name, so that a half removed one
// is never taken for a complete one.
func drop(ctx context.Context, d *safefs.Dir, n safefs.Name) error {
	if st, err := d.Lstat(n); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	} else if !strings.HasPrefix(string(n), safefs.TempPrefix) {
		if st.Kind == safefs.Folder {
			_ = d.Chmod(n, 0o700)
		}
		tmp := safefs.TempName()
		if err := d.Rename(n, d, tmp); err != nil {
			return err
		}
		n = tmp
	}
	loosen(ctx, d, n)
	var kept error
	r := safefs.Remover{Ctx: ctx, Kept: func(_ safefs.Name, err error) { kept = errors.Join(kept, err) }}
	return errors.Join(r.Remove(d, n), kept)
}

func readJSON(d *safefs.Dir, n safefs.Name, v any) error {
	b, err := rt.ReadFile(d, n, 32<<20)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

func writeJSON(d *safefs.Dir, n safefs.Name, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = d.WriteFile(n, bytes.NewReader(b), safefs.WriteOptions{Mode: 0o600})
	return err
}

// pack writes a folder as tar.
func pack(ctx context.Context, d *safefs.Dir, w io.Writer, leave func(rel safefs.Name) bool) error {
	t := tar.NewWriter(w)
	err := walk(ctx, d, func(d *safefs.Dir, n, rel safefs.Name, st safefs.Info) (bool, error) {
		if leave != nil && leave(rel) {
			return false, nil
		}
		h := &tar.Header{Name: string(rel), Mode: int64(st.Mode & 0o777), ModTime: st.Modified, Format: tar.FormatPAX}
		switch st.Kind {
		case safefs.Folder:
			h.Typeflag, h.Name, h.Mode = tar.TypeDir, h.Name+"/", 0o755
			return true, t.WriteHeader(h)
		case safefs.Link:
			to, err := d.Readlink(n)
			if err != nil {
				return false, err
			}
			h.Typeflag, h.Linkname = tar.TypeSymlink, string(to)
			return false, t.WriteHeader(h)
		case safefs.File:
			f, st, err := d.OpenFile(n)
			if err != nil {
				return false, err
			}
			defer f.Close()
			h.Typeflag, h.Size = tar.TypeReg, st.Size
			if err := t.WriteHeader(h); err != nil {
				return false, err
			}
			_, err = io.CopyN(t, f, st.Size)
			return false, err
		}
		return false, nil // sockets and the like are nothing that can be handed on
	})
	if err != nil {
		return err
	}
	return t.Close()
}

func words(err error, n safefs.Name) error {
	if errors.Is(err, errDeep) {
		return fault.New(413, "DEP-TOO-DEEP", "The folders of this release are nested too deeply.", "Look for a link or a build step that copies a folder into itself.")
	}
	return safefs.Fault(err, n)
}
