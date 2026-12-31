package tables

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

// text reads separated text. The reader of the standard library does not tell
// "" from nothing, and knows only one quotation mark.
type text struct {
	c          io.Closer
	r          *bufio.Reader
	sep, quote byte // quote 0: none
	line       int64
	buf        []byte
}

func openCSV(in Input, f Format) (raw, error) {
	r, err := in.Open()
	if err != nil {
		return nil, err
	}
	return newText(r, f), nil
}

func newText(r io.ReadCloser, f Format) *text {
	t := &text{c: r, r: bufio.NewReaderSize(decode(r, f.Charset), 64<<10), sep: ',', quote: '"', line: 1}
	if f.Separator != "" {
		t.sep = f.Separator[0]
	}
	if f.Quote == "none" {
		t.quote = 0
	} else if f.Quote != "" {
		t.quote = f.Quote[0]
	}
	return t
}

func (t *text) close() error { return t.c.Close() }

func (t *text) next() (Row, error) {
	for {
		row, blank, err := t.row()
		if err != nil {
			return row, err
		}
		if !blank {
			if !validText(row.Cells) && row.Bad == "" {
				row.Bad = "This line has signs that do not belong to the character set UTF-8."
			}
			return row, nil
		}
	}
}

func (t *text) row() (row Row, blank bool, err error) {
	row.Line = t.line
	size, some := 0, false
	for {
		c, err := t.r.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) && some { // the file ends with a separator
				row.Cells = append(row.Cells, db.Null())
				return row, false, nil
			}
			return row, false, err
		}
		if len(row.Cells) == columnsMax {
			return row, false, tooWide()
		}
		t.buf = t.buf[:0]
		quoted := t.quote != 0 && c == t.quote
		if quoted {
			c, err = t.quoted(row.Line, &row)
		} else {
			for ; err == nil && c != t.sep && c != '\n' && c != '\r'; c, err = t.r.ReadByte() {
				if t.buf = append(t.buf, c); len(t.buf) > cellMax {
					return row, false, tooLong(row.Line)
				}
			}
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return row, false, err
		}
		if size += len(t.buf); size > rowMax {
			return row, false, tooLong(row.Line)
		}
		if v := string(t.buf); !quoted && (v == "" || v == `\N`) {
			row.Cells = append(row.Cells, db.Null())
		} else {
			row.Cells = append(row.Cells, db.String(v))
		}
		if err == nil && c == t.sep {
			some = true
			continue
		}
		if err == nil {
			t.line++
			if c == '\r' {
				if p, _ := t.r.Peek(1); len(p) == 1 && p[0] == '\n' {
					_, _ = t.r.Discard(1)
				}
			}
		}
		return row, !some && !quoted && len(t.buf) == 0, nil
	}
}

// quoted reads up to the closing mark and returns the sign behind it.
func (t *text) quoted(line int64, row *Row) (byte, error) {
	begin := t.line
	for {
		c, err := t.r.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return 0, fault.New(422, "DBS-FILE-QUOTE", fmt.Sprintf("The quotation mark that begins in line %d is never closed.", begin), "Correct this line, or choose another quotation mark.").With("line", begin)
			}
			return 0, err
		}
		if c == t.quote {
			c, err = t.r.ReadByte()
			if err != nil || c == t.sep || c == '\n' || c == '\r' {
				return c, err
			}
			if c != t.quote {
				row.Bad = "There is text behind a closing quotation mark."
				for err == nil && c != t.sep && c != '\n' && c != '\r' {
					if t.buf = append(t.buf, c); len(t.buf) > cellMax {
						return 0, tooLong(line)
					}
					c, err = t.r.ReadByte()
				}
				return c, err
			}
		}
		if c == '\n' {
			t.line++
		}
		if t.buf = append(t.buf, c); len(t.buf) > cellMax {
			return 0, tooLong(line)
		}
	}
}

// Marks at which a spreadsheet takes a text for a formula.
const formulaSigns = "=+-@\t\r"

// shield is a sign without width. In front of a text it changes nothing that
// can be seen, and the text no longer begins like a formula.
const shield = "\u200b"

// harmless tells whether a spreadsheet would show the text as it is. Numbers
// begin with + and - too, and may stay numbers.
func harmless(s string) bool {
	return s == "" || strings.IndexByte(formulaSigns, s[0]) < 0 || plainNumber(s) || commaNumber(s)
}

// Unshield takes the sign away again when a file comes back.
func Unshield(s string) string {
	if x, ok := strings.CutPrefix(s, shield); ok && x != "" && strings.IndexByte(formulaSigns, x[0]) >= 0 {
		return x
	}
	return s
}

type csvWriter struct {
	w       *bufio.Writer
	e       *encoder
	sep     byte
	quote   byte
	shield  string
	decimal bool // a comma
	columns []db.Column
}

func newCSV(w io.Writer, f Format) *csvWriter {
	x := &csvWriter{e: &encoder{w: w, charset: f.Charset}, sep: ',', quote: '"', shield: shield, decimal: f.Decimal == ","}
	x.w = bufio.NewWriterSize(x.e, 64<<10)
	if f.Separator != "" {
		x.sep = f.Separator[0]
	}
	if f.Quote != "" && f.Quote != "none" {
		x.quote = f.Quote[0]
	}
	if f.Charset == Win1252 || f.Charset == Latin1 {
		x.shield = "'" // they have no sign without width
	}
	return x
}

func (x *csvWriter) begin(l []db.Column, header bool) error {
	x.columns = l
	if !header {
		return nil
	}
	for i, c := range l {
		x.cell(i, c.Name, false)
	}
	_, err := x.w.WriteString("\r\n")
	return err
}

func (x *csvWriter) row(l []db.Cell) error {
	for i, c := range l {
		switch {
		case c.Null:
			if i > 0 {
				_ = x.w.WriteByte(x.sep)
			} else if len(l) == 1 {
				_, _ = x.w.WriteString(`\N`) // an empty line would be no row
			}
			continue
		case c.Binary:
			c.Text = hexText(c)
		case x.columns[i].Class == db.Number && x.decimal && plainNumber(c.Text):
			c.Text = strings.Replace(c.Text, ".", ",", 1)
		}
		x.cell(i, c.Text, true)
	}
	_, err := x.w.WriteString("\r\n")
	return err
}

// cell writes one value. A text without signs is quoted, so that it is not the
// same as nothing.
func (x *csvWriter) cell(i int, s string, value bool) {
	if i > 0 {
		_ = x.w.WriteByte(x.sep)
	}
	if !harmless(s) {
		s = x.shield + s
	}
	q := string(x.quote)
	if value && (s == "" || s == `\N`) || strings.IndexByte(s, x.sep) >= 0 || strings.ContainsAny(s, q+"\r\n") || s != "" && (s[0] == ' ' || s[len(s)-1] == ' ') {
		_ = x.w.WriteByte(x.quote)
		_, _ = x.w.WriteString(strings.ReplaceAll(s, q, q+q))
		_ = x.w.WriteByte(x.quote)
		return
	}
	_, _ = x.w.WriteString(s)
}

func (x *csvWriter) end() error  { return x.w.Flush() }
func (x *csvWriter) lost() int64 { return x.e.Lost }
