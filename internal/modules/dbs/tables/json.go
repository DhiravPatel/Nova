package tables

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

// objects reads a list of objects or one object after the other.
type objects struct {
	c       io.Closer
	r       *bufio.Reader
	list    bool // [ … ]
	single  bool // one in each line, so a broken one can be left out
	begun   bool
	line    int64
	columns []string
	index   map[string]int
	grow    bool // take every name that comes
	others  []string
}

func openJSON(in Input, f Format, names []string) (*objects, error) {
	r, err := in.Open()
	if err != nil {
		return nil, err
	}
	x := &objects{c: r, r: bufio.NewReaderSize(decode(r, f.Charset), 256<<10), line: 1, index: map[string]int{}, grow: names == nil, columns: []string{}}
	for i, n := range names {
		x.columns = append(x.columns, n)
		x.index[n] = i
	}
	return x, nil
}

func (x *objects) Columns() []string { return x.columns }
func (x *objects) Close() error      { return x.c.Close() }

// Others are names that were not asked for, the first hundred.
func (x *objects) Others() []string { return x.others }

func (x *objects) broken(what string) error {
	return fault.New(422, "DBS-FILE-JSON", fmt.Sprintf("Line %d is not valid JSON.", x.line), "Correct the file and choose it again.").With("line", x.line).WithDetail(what)
}

// skip reads up to the next sign that means something.
func (x *objects) skip() (byte, error) {
	for {
		c, err := x.r.ReadByte()
		if err != nil {
			return 0, err
		}
		switch c {
		case '\n':
			x.line++
		case ' ', '\t', '\r':
		default:
			return c, x.r.UnreadByte()
		}
	}
}

func (x *objects) begin() error {
	x.begun = true
	c, err := x.skip()
	if err != nil {
		return err
	}
	if c == '[' {
		x.list = true
		_, _ = x.r.Discard(1)
		return nil
	}
	head, _ := x.r.Peek(x.r.Size())
	if i := bytes.IndexByte(head, '\n'); i >= 0 {
		x.single = json.Valid(head[:i])
	}
	return nil
}

func (x *objects) Next() (Row, error) {
	if !x.begun {
		if err := x.begin(); err != nil {
			return Row{}, err
		}
	}
	c, err := x.skip()
	if err != nil {
		if x.list && errors.Is(err, io.EOF) {
			return Row{}, x.broken("the list is not closed")
		}
		return Row{}, err
	}
	if x.list {
		switch c {
		case ']':
			return Row{}, io.EOF
		case ',':
			_, _ = x.r.Discard(1)
			if _, err = x.skip(); err != nil {
				return Row{}, x.broken("the list is not closed")
			}
		}
	}
	line := x.line
	var b []byte
	if x.single {
		b, err = x.wholeLine()
	} else {
		b, err = x.element()
	}
	if err != nil {
		return Row{}, err
	}
	row := Row{Line: line}
	if !x.single && !json.Valid(b) {
		x.line = line
		return row, x.broken("")
	}
	x.fill(&row, b)
	return row, nil
}

func (x *objects) wholeLine() ([]byte, error) {
	var b []byte
	for {
		p, err := x.r.ReadSlice('\n')
		if b = append(b, p...); len(b) > rowMax {
			return nil, tooLong(x.line)
		}
		switch {
		case err == nil:
			x.line++
			return b, nil
		case errors.Is(err, io.EOF):
			return b, nil
		case !errors.Is(err, bufio.ErrBufferFull):
			return nil, err
		}
	}
}

// element reads one value up to where it ends, without understanding it.
func (x *objects) element() ([]byte, error) {
	var b []byte
	depth, text, escaped := 0, false, false
	for {
		c, err := x.r.ReadByte()
		if err != nil {
			if errors.Is(err, io.EOF) {
				if depth == 0 && !text {
					return b, nil
				}
				return nil, x.broken("the file ends in the middle of an entry")
			}
			return nil, err
		}
		if len(b) >= rowMax {
			return nil, tooLong(x.line)
		}
		if c == '\n' {
			x.line++
		}
		if text {
			b = append(b, c)
			switch {
			case escaped:
				escaped = false
			case c == '\\':
				escaped = true
			case c == '"':
				text = false
			}
			continue
		}
		switch c {
		case '"':
			text = true
		case '{', '[':
			depth++
		case '}', ']', ',':
			if depth == 0 { // of the list around it
				return b, x.r.UnreadByte()
			}
			if c != ',' {
				depth--
				if depth == 0 {
					return append(b, c), nil
				}
			}
		}
		b = append(b, c)
	}
}

func (x *objects) fill(row *Row, b []byte) {
	row.Cells = make([]db.Cell, len(x.columns))
	for i := range row.Cells {
		row.Cells[i] = db.Null()
	}
	row.Native = make([]bool, len(x.columns))
	if !utf8.Valid(b) {
		row.Bad = "This entry has signs that do not belong to the character set UTF-8."
	}
	d := json.NewDecoder(bytes.NewReader(b))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		row.Bad = "This entry is no object with names and values."
		return
	}
	for d.More() {
		k, err := d.Token()
		var v json.RawMessage
		if err == nil {
			err = d.Decode(&v)
		}
		if err != nil {
			row.Bad = "This entry is not valid JSON."
			return
		}
		name, _ := k.(string)
		i, ok := x.index[name]
		if !ok {
			if !x.grow || len(x.columns) == columnsMax {
				if len(x.others) < 100 && !slices.Contains(x.others, name) {
					x.others = append(x.others, name)
				}
				continue
			}
			i = len(x.columns)
			x.index[name] = i
			x.columns = append(x.columns, name)
			row.Cells, row.Native = append(row.Cells, db.Null()), append(row.Native, false)
		}
		row.Cells[i], row.Native[i] = jsonCell(v)
		if len(row.Cells[i].Text) > cellMax {
			row.Bad = "A value is larger than 4 MB."
		}
	}
	if _, err := d.Token(); err != nil {
		row.Bad = "This entry is not valid JSON."
	} else if _, err := d.Token(); !errors.Is(err, io.EOF) {
		row.Bad = "There is more than one entry in this line."
	}
}

func jsonCell(v []byte) (c db.Cell, native bool) {
	switch v[0] {
	case 'n':
		return db.Null(), false
	case '"':
		var s string
		_ = json.Unmarshal(v, &s) // it was valid
		return db.String(s), false
	case '{', '[':
		var b bytes.Buffer
		_ = json.Compact(&b, v)
		return db.String(b.String()), false
	}
	return db.String(string(v)), true
}

type jsonWriter struct {
	w       *bufio.Writer
	lines   bool
	some    bool
	columns []db.Column
	names   [][]byte
}

func newJSON(w io.Writer, f Format) *jsonWriter {
	return &jsonWriter{w: bufio.NewWriterSize(w, 64<<10), lines: f.Lines}
}

func jsonText(s string) []byte {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	_ = e.Encode(s) // a text can always be written
	return bytes.TrimRight(b.Bytes(), "\n")
}

func (x *jsonWriter) begin(l []db.Column, _ bool) error {
	x.columns = l
	names := make([]db.Cell, len(l))
	for i, c := range l {
		names[i] = db.String(c.Name)
	}
	for _, n := range columnNames(names) { // two columns of a query may have one name
		x.names = append(x.names, append(jsonText(n), ':'))
	}
	if !x.lines {
		_ = x.w.WriteByte('[')
	}
	return nil
}

func (x *jsonWriter) row(l []db.Cell) error {
	if x.some && !x.lines {
		_ = x.w.WriteByte(',')
	}
	if !x.lines {
		_ = x.w.WriteByte('\n')
	}
	x.some = true
	_ = x.w.WriteByte('{')
	for i, c := range l {
		if i > 0 {
			_ = x.w.WriteByte(',')
		}
		_, _ = x.w.Write(x.names[i])
		_, _ = x.w.Write(jsonValue(c, x.columns[i].Class))
	}
	err := x.w.WriteByte('}')
	if x.lines {
		err = x.w.WriteByte('\n')
	}
	return err
}

func jsonValue(c db.Cell, class string) []byte {
	switch {
	case c.Null:
		return []byte("null")
	case c.Binary:
		return jsonText(hexText(c))
	}
	b := []byte(c.Text)
	switch class {
	case db.Number:
		if plainNumber(c.Text) && json.Valid(b) {
			return b
		}
	case db.Bool:
		switch c.Text {
		case "true", "t", "1":
			return []byte("true")
		case "false", "f", "0":
			return []byte("false")
		}
	case db.JSON:
		var z bytes.Buffer
		if json.Compact(&z, b) == nil {
			return z.Bytes()
		}
	}
	return jsonText(c.Text)
}

func (x *jsonWriter) end() error {
	if !x.lines {
		_, _ = x.w.WriteString("\n]\n")
	}
	return x.w.Flush()
}

func (x *jsonWriter) lost() int64 { return 0 }
