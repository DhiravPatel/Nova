// Package tables reads and writes the files in which people keep tables:
// separated text, spreadsheets, JSON and statements of SQL. Everything is a
// stream, so the size of a file does not matter to the memory. Nothing here
// knows a database or a person.
package tables

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

// Kinds of files.
const (
	CSV  = "csv"
	XLSX = "xlsx"
	JSON = "json"
	SQL  = "sql"
	Copy = "copy" // of a whole database, made by its own program
)

// Limits that keep a hostile file from filling the memory.
const (
	columnsMax = 1600
	cellMax    = 4 << 20
	rowMax     = 16 << 20
)

// Format says how a file is written. Empty fields are detected when a file is
// looked at, and have the usual value when one is written.
type Format struct {
	Kind      string `json:"kind"`
	Separator string `json:"separator,omitempty"`
	Quote     string `json:"quote,omitempty"` // "none" for files without
	Charset   string `json:"charset,omitempty"`
	Header    *bool  `json:"header,omitempty"`
	Sheet     string `json:"sheet,omitempty"`
	Dates     string `json:"dates,omitempty"`   // dmy, mdy, ymd
	Decimal   string `json:"decimal,omitempty"` // "." or ","
	// Lines writes JSON as one object for each line instead of one list.
	Lines bool `json:"lines,omitempty"`
}

// Input is a file that can be read several times.
type Input struct {
	Name string
	Size int64 // -1 unknown
	Open func() (io.ReadCloser, error)
	// At is needed for spreadsheets, which have their table of contents at the
	// end.
	At io.ReaderAt
}

// Row is one row of a file. An empty cell without quotes is Null.
type Row struct {
	Line  int64
	Cells []db.Cell
	// Bad says why the row cannot be used. The cells are then as far as they
	// could be read.
	Bad string
	// Native tells which values the format itself knows as numbers or as true
	// and false; nil: none.
	Native []bool
}

// Source gives the rows of a file one after the other, io.EOF at the end.
type Source interface {
	Columns() []string
	Next() (Row, error)
	Close() error
}

// raw rows come without a decision about the first one.
type raw interface {
	next() (Row, error)
	close() error
}

func (f Format) check() error {
	one := func(field, s string) error {
		if s != "" && (len(s) != 1 || s[0] < ' ' && s[0] != '\t' || s[0] >= 0x7f || strings.ContainsAny(s, "0123456789") || s[0]|0x20 >= 'a' && s[0]|0x20 <= 'z') {
			return fault.Invalid(field, "Enter one sign that is no letter and no digit.")
		}
		return nil
	}
	if err := one("separator", f.Separator); err != nil {
		return err
	}
	if f.Quote != "none" {
		if err := one("quote", f.Quote); err != nil {
			return err
		}
	}
	switch {
	case !slices.Contains([]string{CSV, XLSX, JSON, SQL, Copy}, f.Kind):
		return fault.Invalid("kind", "Choose separated text, a spreadsheet, JSON or statements.")
	case f.Separator != "" && f.Separator == f.Quote:
		return fault.Invalid("quote", "The separator and the quotation mark have to be different.")
	case f.Charset != "" && !slices.Contains(charsets, f.Charset):
		return fault.Invalid("charset", "NOVA does not know this character set.")
	case !slices.Contains([]string{"", "dmy", "mdy", "ymd"}, f.Dates):
		return fault.Invalid("dates", "Choose the order of day, month and year.")
	case !slices.Contains([]string{"", ".", ","}, f.Decimal):
		return fault.Invalid("decimal", "Choose a point or a comma.")
	}
	return nil
}

// Check refuses values that a format does not have.
func (f Format) Check() error { return f.check() }

func (f Format) headed() bool { return f.Header == nil || *f.Header }

// Open reads a file as the format says. names are the columns that are wanted
// of JSON, where every row can have others.
func Open(in Input, f Format, names []string) (Source, error) {
	if err := f.check(); err != nil {
		return nil, err
	}
	if f.Kind == JSON {
		return openJSON(in, f, names)
	}
	r, err := openRaw(in, f)
	if err != nil {
		return nil, err
	}
	s := &sheet{raw: r}
	first, err := r.next()
	switch {
	case errors.Is(err, io.EOF):
		return s, nil
	case err != nil:
		r.close()
		return nil, err
	case f.headed():
		s.columns = columnNames(first.Cells)
	default:
		s.columns = columnNames(make([]db.Cell, len(first.Cells)))
		s.first = &first
	}
	return s, nil
}

func openRaw(in Input, f Format) (raw, error) {
	switch f.Kind {
	case CSV:
		return openCSV(in, f)
	case XLSX:
		return openXLSX(in, f)
	}
	return nil, fault.Invalid("kind", "This file holds no table.")
}

// sheet is a source with one width for all rows.
type sheet struct {
	raw
	columns []string
	first   *Row
}

func (s *sheet) Columns() []string { return s.columns }
func (s *sheet) Close() error      { return s.close() }

func (s *sheet) Next() (Row, error) {
	if s.first != nil {
		r := *s.first
		s.first = nil
		return r, nil
	}
	if len(s.columns) == 0 {
		return Row{}, io.EOF
	}
	r, err := s.next()
	if err != nil {
		return r, err
	}
	if n, want := len(r.Cells), len(s.columns); n != want {
		if _, ok := s.raw.(*xlsx); ok && n < want {
			for len(r.Cells) < want { // a spreadsheet leaves out empty cells at the end
				r.Cells, r.Native = append(r.Cells, db.Null()), append(r.Native, false)
			}
		} else if r.Bad == "" {
			r.Bad = fmt.Sprintf("This line has %d values instead of %d.", n, want)
		}
	}
	return r, nil
}

// columnNames gives every column a name of its own.
func columnNames(l []db.Cell) []string {
	out, seen := make([]string, len(l)), map[string]bool{}
	for i, c := range l {
		n := strings.TrimSpace(c.Text)
		if n == "" {
			n = "Column " + strconv.Itoa(i+1)
		}
		if r := []rune(n); len(r) > 200 {
			n = string(r[:200])
		}
		base := n
		for k := 2; seen[n]; k++ {
			n = base + " " + strconv.Itoa(k)
		}
		seen[n], out[i] = true, n
	}
	return out
}

func tooWide() error {
	return fault.New(422, "DBS-FILE-WIDE", "This file has more than 1,600 columns.", "Choose another separator, or divide the file.")
}

func tooLong(line int64) error {
	return fault.New(422, "DBS-FILE-LONG", fmt.Sprintf("A value that begins in line %d is larger than 4 MB.", line), "Check the separator and the quotation mark. Usually a quotation mark is not closed there.").With("line", line)
}

func damaged(detail string) error {
	return fault.New(422, "DBS-FILE-DAMAGED", "This file is damaged or is not what its name says.", "Save it again in the program that made it.").WithDetail(detail)
}

// budget ends reading when one thing takes more bytes than it may. The one who
// uses it fills it up again after each thing.
type budget struct {
	r    io.Reader
	left int64
	over error
}

func (b *budget) Read(p []byte) (int, error) {
	if b.left <= 0 {
		return 0, b.over
	}
	n, err := b.r.Read(p[:min(int64(len(p)), b.left)])
	b.left -= int64(n)
	return n, err
}

func validText(l []db.Cell) bool {
	for _, c := range l {
		if !utf8.ValidString(c.Text) {
			return false
		}
	}
	return true
}
