package edt

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"slices"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Files above the limit are shown in pieces. Their version is that of the
// disk (size, time, object), because a fingerprint would take too long.

const sliceMax = 256 << 10

type SliceIn struct {
	Path     Name   `json:"path"`
	At       int64  `json:"at"` // some byte; the piece begins with its line
	Bytes    int    `json:"bytes,omitempty"`
	Encoding string `json:"encoding"`
}

type SliceOut struct {
	Text    string `json:"text"`
	From    int64  `json:"from"`
	To      int64  `json:"to"`
	Size    int64  `json:"size"`
	Version string `json:"version"`
	// Sum is the fingerprint of the bytes of this piece.
	Sum      string `json:"sum"`
	Writable bool   `json:"writable"`
	LineEnds string `json:"lineEnds,omitempty"`
	// Exact is false if the piece cannot be written back without a change.
	Exact bool `json:"exact"`
}

func oneByteOrUTF8(e string) error {
	if e == UTF16LE || e == UTF16BE || !slices.Contains(encodings, e) {
		return fault.Invalid("encoding", "Large files can be shown as UTF-8 or with one byte for each character.")
	}
	return nil
}

// cutRune takes off a character that is not complete at the end.
func cutRune(b []byte) []byte {
	for i := 1; i <= min(3, len(b)); i++ {
		if c := b[len(b)-i]; c >= 0xC0 {
			if !utf8.FullRune(b[len(b)-i:]) {
				return b[:len(b)-i]
			}
			break
		} else if c < 0x80 {
			break
		}
	}
	return b
}

func slice(in SliceIn) (SliceOut, error) {
	if err := oneByteOrUTF8(in.Encoding); err != nil {
		return SliceOut{}, err
	}
	d, n, f, st, err := look(in.Path)
	if err != nil {
		return SliceOut{}, safefs.Fault(err, in.Path.Base())
	}
	defer d.Close()
	defer f.Close()
	size := in.Bytes
	if size <= 0 || size > sliceMax {
		size = sliceMax / 2
	}
	out := SliceOut{Size: st.Size, Version: st.Version(), Writable: d.Access(n, unix.W_OK)}
	at := min(max(in.At, 0), st.Size)
	// Back to the beginning of the line, if it is near.
	back := make([]byte, min(at, 64<<10))
	if _, err := f.ReadAt(back, at-int64(len(back))); err != nil && !errors.Is(err, io.EOF) {
		return out, safefs.Fault(err, in.Path.Base())
	}
	if i := bytes.LastIndexByte(back, '\n'); i >= 0 {
		at -= int64(len(back) - i - 1)
	} else if at <= int64(len(back)) {
		at = 0
	}
	b := make([]byte, size)
	k, err := f.ReadAt(b, at)
	if err != nil && !errors.Is(err, io.EOF) {
		return out, safefs.Fault(err, in.Path.Base())
	}
	b = b[:k]
	if at+int64(k) < st.Size {
		if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
			b = b[:i+1]
		} else if in.Encoding == UTF8 {
			b = cutRune(b)
		}
	}
	t, exact := decode(b, Form{Encoding: in.Encoding})
	if in.Encoding == UTF8 && bytes.HasPrefix(b, []byte{0xEF, 0xBB, 0xBF}) {
		exact = false // the mark at the beginning would be lost
	}
	out.From, out.To, out.Sum, out.Exact = at, at+int64(len(b)), version(b), exact
	out.LineEnds = lineEnds(t)
	out.Text = string(plain(t))
	return out, nil
}

type FindIn struct {
	Path     Name   `json:"path"`
	Encoding string `json:"encoding"`
	// Text to look for from At on, or Line (from 1) to jump to.
	Text       string `json:"text,omitempty"`
	At         int64  `json:"at,omitempty"`
	IgnoreCase bool   `json:"ignoreCase,omitempty"`
	Line       int64  `json:"line,omitempty"`
}

type FindOut struct {
	Found bool  `json:"found"`
	At    int64 `json:"at"`
	Bytes int   `json:"bytes,omitempty"`
	// Lines is the number of lines, if a line beyond the end was asked for.
	Lines int64 `json:"lines,omitempty"`
}

func lower(b []byte) []byte {
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return b
}

// find reads the file once from the place on. Capital letters are only
// compared without regard to size for A to Z.
func find(c context.Context, in FindIn) (FindOut, error) {
	if err := oneByteOrUTF8(in.Encoding); err != nil {
		return FindOut{}, err
	}
	d, _, f, _, err := look(in.Path)
	if err != nil {
		return FindOut{}, safefs.Fault(err, in.Path.Base())
	}
	defer d.Close()
	defer f.Close()
	buf := make([]byte, 1<<20)
	if in.Line > 0 {
		lines, at := int64(1), int64(0)
		start := int64(0)
		for lines < in.Line {
			if c.Err() != nil {
				return FindOut{}, c.Err()
			}
			n, err := f.ReadAt(buf, at)
			b := buf[:n]
			for off := 0; lines < in.Line; {
				i := bytes.IndexByte(b[off:], '\n')
				if i < 0 {
					break
				}
				off += i + 1
				lines++
				start = at + int64(off)
			}
			at += int64(n)
			if n == 0 || err != nil {
				break
			}
		}
		return FindOut{Found: lines == in.Line, At: start, Lines: lines}, nil
	}
	want, err := encode([]byte(in.Text), Form{Encoding: in.Encoding})
	if err != nil {
		return FindOut{}, nil // it cannot be in there
	}
	if len(want) == 0 || len(want) > 1000 {
		return FindOut{}, fault.Invalid("text", "Enter up to 1,000 characters.")
	}
	want = slices.Clone(want)
	if in.IgnoreCase {
		want = lower(want)
	}
	at := max(in.At, 0)
	for {
		if c.Err() != nil {
			return FindOut{}, c.Err()
		}
		n, err := f.ReadAt(buf, at)
		b := buf[:n]
		if in.IgnoreCase {
			b = lower(b)
		}
		if i := bytes.Index(b, want); i >= 0 {
			return FindOut{Found: true, At: at + int64(i), Bytes: len(want)}, nil
		}
		if n < len(buf) || err != nil {
			return FindOut{}, nil
		}
		at += int64(n - len(want) + 1)
	}
}

type SpliceIn struct {
	Path     Name   `json:"path"`
	Version  string `json:"version"`
	From     int64  `json:"from"`
	To       int64  `json:"to"`
	Sum      string `json:"sum"`
	Encoding string `json:"encoding"`
	LineEnds string `json:"lineEnds,omitempty"`
	Size     int64  `json:"size"`
}

// splice replaces one piece of a large file by writing the whole file anew,
// so that it is old or new and never half.
func splice(in SpliceIn, b []byte) (Saved, error) {
	if err := oneByteOrUTF8(in.Encoding); err != nil {
		return Saved{}, err
	}
	d, n, f, st, err := look(in.Path)
	if err != nil {
		return Saved{}, safefs.Fault(err, in.Path.Base())
	}
	defer d.Close()
	defer f.Close()
	if in.From < 0 || in.To < in.From || in.To > st.Size || in.To-in.From > sliceMax {
		return Saved{}, fault.Invalid("from", "This part does not exist.")
	}
	old := make([]byte, in.To-in.From)
	if _, err := io.ReadFull(io.NewSectionReader(f, in.From, in.To-in.From), old); err != nil {
		return Saved{}, safefs.Fault(err, in.Path.Base())
	}
	// Something may have been added at the end, as programs do with logs; the
	// piece itself must be what the person saw.
	if version(old) != in.Sum {
		return Saved{}, changed(old, st)
	}
	form := Form{Encoding: in.Encoding, LineEnds: in.LineEnds}
	now, err := encode(withEnds(b, in.LineEnds, plainOld(old, form)), form)
	if err != nil {
		return Saved{}, err
	}
	if direct(d, st) {
		return Saved{}, fault.New(409, "EDT-LARGE-FIXED", "This large file can only be changed as a whole by its owner.", "Use a terminal, or ask the owner of the file.")
	}
	whole := io.MultiReader(io.NewSectionReader(f, 0, in.From), bytes.NewReader(now), io.NewSectionReader(f, in.To, st.Size-in.To))
	w, err := d.WriteFile(n, bufio.NewReaderSize(whole, 1<<20), safefs.WriteOptions{IfVersion: st.Version()})
	if errors.Is(err, safefs.ErrChanged) {
		return Saved{}, changed(nil, st)
	}
	if err != nil {
		return Saved{}, refused(err, d, n, in.Path)
	}
	return Saved{Path: in.Path, Version: w.Version(), Size: w.Size, ModifiedAt: w.Modified}, nil
}
