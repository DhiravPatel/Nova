package tables

import (
	"bufio"
	"fmt"
	"io"
	"strings"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

// Target is the table that statements of an export name. Its names are quoted
// already.
type Target struct {
	Kind    string // of the database
	Table   string
	Columns []string
}

type writer interface {
	begin(l []db.Column, header bool) error
	row(l []db.Cell) error
	end() error
	lost() int64
}

// Writer writes rows in a format.
type Writer struct {
	w    writer
	n    int
	Rows int64
}

// Write begins a file. Values that a spreadsheet would take for a formula are
// written so that it does not.
func Write(w io.Writer, f Format, l []db.Column, t Target) (*Writer, error) {
	if err := f.check(); err != nil {
		return nil, err
	}
	x := &Writer{n: len(l)}
	switch f.Kind {
	case CSV:
		x.w = newCSV(w, f)
	case XLSX:
		x.w = newXLSX(w)
	case JSON:
		x.w = newJSON(w, f)
	case SQL:
		if t.Table == "" || len(t.Columns) != len(l) {
			return nil, fault.Invalid("format", "Statements need the name of a table.")
		}
		x.w = &sqlWriter{w: bufio.NewWriterSize(w, 64<<10), t: t}
	default:
		return nil, fault.Invalid("format", "NOVA cannot write this kind of file.")
	}
	return x, x.w.begin(l, f.headed())
}

// Row writes one row. A shortened value is an error, never a silent loss.
func (x *Writer) Row(l []db.Cell) error {
	if len(l) != x.n {
		return fmt.Errorf("tables: a row of %d values for %d columns", len(l), x.n)
	}
	for _, c := range l {
		if c.Binary && c.Size > len(c.Text)/4*3 || !c.Binary && c.Size > len(c.Text) {
			return fault.New(422, "DBS-VALUE-LONG", "A value is larger than 4 MB and cannot be exported completely.", "Leave out this column, or make a backup of the database instead.")
		}
	}
	x.Rows++
	return x.w.row(l)
}

// Close completes the file.
func (x *Writer) Close() error { return x.w.end() }

// Lost counts signs that the character set of the file does not have.
func (x *Writer) Lost() int64 { return x.w.lost() }

const (
	insertRows  = 200
	insertBytes = 512 << 10
)

type sqlWriter struct {
	w       *bufio.Writer
	t       Target
	columns []db.Column
	n, size int
}

func (x *sqlWriter) begin(l []db.Column, _ bool) error {
	x.columns = l
	return nil
}

func (x *sqlWriter) row(l []db.Cell) error {
	if x.n == 0 {
		_, _ = x.w.WriteString("INSERT INTO " + x.t.Table + " (" + strings.Join(x.t.Columns, ", ") + ") VALUES\n(")
	} else {
		_, _ = x.w.WriteString(",\n(")
	}
	for i, c := range l {
		if i > 0 {
			_, _ = x.w.WriteString(", ")
		}
		s := Literal(x.t.Kind, c, x.columns[i].Class)
		x.size += len(s)
		_, _ = x.w.WriteString(s)
	}
	err := x.w.WriteByte(')')
	if x.n++; x.n == insertRows || x.size > insertBytes {
		err = x.close()
	}
	return err
}

func (x *sqlWriter) close() error {
	if x.n == 0 {
		return nil
	}
	x.n, x.size = 0, 0
	_, err := x.w.WriteString(";\n")
	return err
}

func (x *sqlWriter) end() error {
	_ = x.close()
	return x.w.Flush()
}

func (x *sqlWriter) lost() int64 { return 0 }

// Literal writes a value into a statement for a file. Statements that NOVA runs
// itself hand their values over beside the text instead.
func Literal(kind string, c db.Cell, class string) string {
	if c.Null {
		return "NULL"
	}
	my := kind == db.MySQL || kind == db.MariaDB
	if c.Binary {
		h := hexText(c)
		if kind == db.Postgres {
			return "'" + h + "'"
		}
		return "X'" + h[2:] + "'"
	}
	switch class {
	case db.Number:
		if plainNumber(c.Text) {
			return c.Text
		}
	case db.Bool:
		switch c.Text {
		case "true", "t":
			return "TRUE"
		case "false", "f":
			return "FALSE"
		case "0", "1":
			if my || kind == db.SQLite {
				return c.Text
			}
		}
	}
	s := strings.ReplaceAll(c.Text, "'", "''")
	if strings.Contains(s, `\`) {
		if s2 := strings.ReplaceAll(s, `\`, `\\`); kind == db.Postgres {
			return "E'" + s2 + "'"
		} else if my {
			s = s2
		}
	}
	if kind == db.SQLite && strings.IndexByte(s, 0) >= 0 {
		return "CAST(X'" + hexText(db.Bytes([]byte(c.Text)))[2:] + "' AS TEXT)"
	}
	if my {
		s = strings.ReplaceAll(s, "\x00", `\0`)
	}
	return "'" + s + "'"
}
