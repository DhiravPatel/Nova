package tables

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

func file(name string, b []byte) Input {
	return Input{Name: name, Size: int64(len(b)), At: bytes.NewReader(b), Open: func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b)), nil }}
}

func see(t *testing.T, name, body string, f Format) Look {
	t.Helper()
	l, err := See(file(name, []byte(body)), f)
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return l
}

func all(t *testing.T, in Input, f Format, names []string) (cols []string, rows []Row) {
	t.Helper()
	s, err := Open(in, f, names)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for {
		r, err := s.Next()
		if errors.Is(err, io.EOF) {
			return s.Columns(), rows
		}
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, r)
	}
}

func code(err error) string {
	var f *fault.Fault
	if errors.As(err, &f) {
		return f.Code
	}
	return fmt.Sprint(err)
}

func TestDBS13_T01_Detection(t *testing.T) {
	long := strings.Repeat("Anna;3,5;01.02.2026\n", 3)
	u16 := func(s string, o binary.ByteOrder, mark bool) string {
		if mark {
			s = "\ufeff" + s
		}
		var b bytes.Buffer
		_ = binary.Write(&b, o, utf16.Encode([]rune(s)))
		return b.String()
	}
	for _, x := range []struct {
		name, body, kind, sep, quote, charset string
		header                                bool
	}{
		{"a.csv", "id,name\n1,\"a, b\"\n2,c\n", CSV, ",", `"`, UTF8, true},
		{"a.txt", "1;x\n2;y\n", CSV, ";", `"`, UTF8, false},
		{"a.tsv", "id\tname, first\n1\tx\n", CSV, "\t", `"`, UTF8, true},
		{"a.csv", "id|a\n1|b\n", CSV, "|", `"`, UTF8, true},
		{"a.csv", "id,name\n1,'a, b'\n2,'c'\n", CSV, ",", "'", UTF8, true},
		{"a.csv", "id,name\n1,it's\n2,c\n", CSV, ",", `"`, UTF8, true},
		{"a.csv", "\xef\xbb\xbfname;rate;day\n" + long, CSV, ";", `"`, UTF8, true},
		{"a.csv", "name;city\nx;K\xf6ln\ny;\x80 5\n", CSV, ";", `"`, Win1252, true},
		{"a.csv", u16("name;city\nx;Köln\n", binary.LittleEndian, true), CSV, ";", `"`, UTF16LE, true},
		{"a.csv", u16("name;city\nx;Köln\n", binary.BigEndian, true), CSV, ";", `"`, UTF16BE, true},
		{"a.csv", u16("name;city\nx;y\n", binary.LittleEndian, false), CSV, ";", `"`, UTF16LE, true},
		{"a.json", `[{"a":1}]`, JSON, "", "", UTF8, false},
		{"a.txt", "{\"a\":1}\n{\"a\":2}", JSON, "", "", UTF8, false},
		{"a.txt", "-- hello\n/* x */ insert into t values (1);", SQL, "", "", UTF8, false},
		{"a.sql", "select 1;", SQL, "", "", UTF8, false},
		{"a.csv", "update a set,b\nx,y\n", CSV, ",", `"`, UTF8, true},
	} {
		l := see(t, x.name, x.body, Format{})
		f := l.Format
		if f.Kind != x.kind || f.Separator != x.sep || f.Quote != x.quote || f.Charset != x.charset || x.kind == CSV && *f.Header != x.header {
			t.Errorf("%q: %+v", x.body, f)
		}
	}
	for body, want := range map[string]string{
		"SQLite format 3\x00....":         "DBS-FILE-SQLITE",
		"\x1f\x8b\x08":                    "DBS-FILE-PACKED",
		"\xd0\xcf\x11\xe0\xa1\xb1":        "DBS-FILE-OLD",
		"PK\x03\x04 and nothing more":     "DBS-FILE-DAMAGED",
		"\x7fELF\x02\x01\x01\x00\x00\x00": "DBS-FILE-UNKNOWN",
		"PGDMP\x01":                       "DBS-FILE-DAMAGED",
		"  \n":                            "DBS-FILE-EMPTY",
	} {
		if _, err := See(file("x", []byte(body)), Format{}); code(err) != want {
			t.Errorf("%q: %v", body, err)
		}
	}
}

func TestDBS13_T02_NothingAndEmptyText(t *testing.T) {
	_, rows := all(t, file("a.csv", []byte("a,b,c\r\n,\"\",\\N\r\n\"\\N\",\"x\"\"y\nz\",\n\n1,2\n1,\"2\"x,3")), Format{Kind: CSV}, nil)
	want := [][]db.Cell{{db.Null(), db.String(""), db.Null()}, {db.String(`\N`), db.String("x\"y\nz"), db.Null()}}
	for i, w := range want {
		if !reflect.DeepEqual(rows[i].Cells, w) || rows[i].Bad != "" {
			t.Errorf("row %d: %+v", i, rows[i])
		}
	}
	if len(rows) != 4 || rows[0].Line != 2 || rows[1].Line != 3 || rows[2].Line != 6 || rows[3].Line != 7 {
		t.Fatalf("lines: %+v", rows)
	}
	if rows[2].Bad != "This line has 2 values instead of 3." || !strings.Contains(rows[3].Bad, "behind a closing") {
		t.Errorf("reasons: %q, %q", rows[2].Bad, rows[3].Bad)
	}
	s, _ := Open(file("a.csv", []byte("a,b\n1,\"open\n2,3\n")), Format{Kind: CSV}, nil)
	if _, err := s.Next(); code(err) != "DBS-FILE-QUOTE" || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("open mark: %v", err)
	}
}

func TestDBS13_T03_UnsureValuesAreAsked(t *testing.T) {
	l := see(t, "a.csv", "id;day;price;at\n1;03/04/2026;1,234;2026-01-02T03:04:05Z\n2;05/06/2026;5,678;2026-01-02 04:00\n", Format{})
	d, p := l.Columns[1].Unsure, l.Columns[2].Unsure
	if d == nil || d.What != "dates" || len(d.Readings) != 2 || d.Readings[0] != (Reading{"dmy", "2026-04-03"}) || d.Readings[1] != (Reading{"mdy", "2026-03-04"}) || l.Format.Dates != "" {
		t.Errorf("dates: %+v %+v", d, l.Format)
	}
	if p == nil || p.What != "decimal" || p.Readings[0].Value != "1234" || p.Readings[1].Value != "1.234" || l.Format.Decimal != "" {
		t.Errorf("decimal: %+v %+v", p, l.Format)
	}
	if l.Columns[3].Class != db.Time || l.Columns[3].Unsure != nil {
		t.Errorf("clear times: %+v", l.Columns[3])
	}
	// One value that can only be read in one way proves it.
	l = see(t, "a.csv", "id;day;price\n1;03/04/2026;1,234\n2;25/06/2026;5,6\n", Format{})
	if l.Columns[1].Unsure != nil || l.Format.Dates != "dmy" || l.Format.Decimal != "," || l.Columns[2].Class != db.Number {
		t.Errorf("proof: %+v", l)
	}
	// Another column that proves nothing is still asked.
	l = see(t, "a.csv", "a;b\n25/06/2026;03/04/2026\n", Format{})
	if l.Columns[1].Unsure == nil || l.Format.Dates != "" {
		t.Errorf("second column: %+v", l)
	}
	l = see(t, "a.csv", "a;b\n25/06/2026;03/04/2026\n", Format{Dates: "dmy"})
	if l.Columns[1].Unsure != nil || l.Format.Dates != "dmy" {
		t.Errorf("answered: %+v", l)
	}
	var u *Unsure
	if _, _, err := Value(db.String("03.04.2026"), db.Date, Format{Kind: CSV}, false); !errors.As(err, &u) {
		t.Errorf("dots: %v", err)
	}
	if v, _, err := Value(db.String("04.04.2026"), db.Date, Format{Kind: CSV}, false); err != nil || v.Text != "2026-04-04" {
		t.Errorf("same day: %v %v", v, err)
	}
}

func TestDBS13_T04_Values(t *testing.T) {
	de := Format{Kind: CSV, Dates: "dmy", Decimal: ","}
	us := Format{Kind: CSV, Dates: "mdy", Decimal: "."}
	for _, x := range []struct {
		in, class string
		f         Format
		out       string // empty: refused
	}{
		{"1.234,50", db.Number, de, "1234.50"}, {"1 234,5", db.Number, de, "1234.5"}, {"1.5", db.Number, de, ""},
		{"1,234.50", db.Number, us, "1234.50"}, {"+7", db.Number, us, "7"}, {"-.5e3", db.Number, us, "-.5e3"}, {"12a", db.Number, us, ""},
		{"NaN", db.Number, us, "NaN"}, {"99999999999999999999.123456789012345678", db.Number, us, "99999999999999999999.123456789012345678"},
		{"3.4.26", db.Date, de, "2026-04-03"}, {"3/4/99", db.Date, us, "1999-03-04"}, {"31/02/2026", db.Date, de, ""}, {"2026-02-29", db.Date, de, ""},
		{"13/01/2026", db.Date, us, ""}, {"3.4.2026 12:30", db.Date, de, ""}, {"3.4.2026 00:00", db.Date, de, "2026-04-03"},
		{"3/4/2026 1:05 PM", db.Time, us, "2026-03-04 13:05:00"}, {"2026-03-04T10:00:00.123456Z", db.Time, us, "2026-03-04 10:00:00.123456+00:00"},
		{"2026-03-04 10:00:00+0530", db.Time, us, "2026-03-04 10:00:00+05:30"}, {"4 April 2026", db.Date, us, "4 April 2026"}, {"1234", db.Date, us, ""},
		{"Yes", db.Bool, us, "true"}, {"0", db.Bool, us, "false"}, {"maybe", db.Bool, us, ""},
		{`{"a":1}`, db.JSON, us, `{"a":1}`}, {`{a:1}`, db.JSON, us, ""}, {" x ", db.Text, us, " x "}, {"a\x00b", db.Text, us, ""},
		{"\u200b=1+1", db.Text, us, "=1+1"},
	} {
		v, reason, err := Value(db.String(x.in), x.class, x.f, false)
		if err != nil || (reason != "") != (x.out == "") || reason == "" && v.Text != x.out {
			t.Errorf("%q as %s: %q, %q, %v", x.in, x.class, v.Text, reason, err)
		}
	}
	if v, _, _ := Value(db.String(`\xdeadbeef`), db.Binary, us, false); v != db.Bytes([]byte{0xde, 0xad, 0xbe, 0xef}) {
		t.Errorf("binary: %+v", v)
	}
	// 1.234 of a format with numbers of its own is never a thousand.
	if v, r, err := Value(db.String("1.234"), db.Number, de, true); err != nil || r != "" || v.Text != "1.234" {
		t.Errorf("native: %v %v %v", v, r, err)
	}
}

func TestDBS13_T05_Kinds(t *testing.T) {
	l := see(t, "a.csv", "zip,phone,n,part,ok,doc,note,none\n01234,+49170,1,1.5,yes,\"{\"\"a\"\":1}\",x,\n99999,+49171,22,0.25,no,[1],,\n", Format{})
	want := []string{db.Text, db.Text, db.Number, db.Number, db.Bool, db.JSON, db.Text, db.Text}
	for i, g := range l.Columns {
		if g.Class != want[i] {
			t.Errorf("%s: %s", g.Name, g.Class)
		}
	}
	if !l.Columns[2].Whole || l.Columns[3].Whole || !l.Columns[6].Empty || l.Columns[0].Empty || l.Columns[0].Length != 5 || l.Lines != 2 || !l.Exact {
		t.Errorf("%+v", l)
	}
	if l = see(t, "a.csv", "name,name,\nx,y,z\n", Format{Header: new(true)}); l.Columns[1].Name != "name 2" || l.Columns[2].Name != "Column 3" {
		t.Errorf("names: %+v", l.Columns)
	}
}

func TestDBS13_T06_JSON(t *testing.T) {
	body := "[\n {\"id\": 1.50, \"name\": \"a\\u00e9\", \"in\": {\"x\": [1, 2]}},\n {\"id\": 2, \"late\": true,\n  \"name\": null}\n]"
	l := see(t, "a.json", body, Format{})
	if len(l.Columns) != 4 || l.Columns[0].Class != db.Number || l.Columns[2].Class != db.JSON || l.Columns[3].Class != db.Bool || len(l.Rows[0].Cells) != 4 {
		t.Fatalf("%+v", l)
	}
	_, rows := all(t, file("a.json", []byte(body)), Format{Kind: JSON}, []string{"name", "in", "id"})
	if len(rows) != 2 || !reflect.DeepEqual(rows[0].Cells, []db.Cell{db.String("aé"), db.String(`{"x":[1,2]}`), db.String("1.50")}) || rows[1].Line != 3 || !rows[1].Cells[0].Null {
		t.Errorf("%+v", rows)
	}
	// A broken line of many is left out, a broken list cannot go on.
	_, rows = all(t, file("a", []byte("{\"a\":1}\n{\"a\":\n\n{\"a\":3} {}\n[1]\n{\"a\":5}")), Format{Kind: JSON}, []string{"a"})
	if len(rows) != 5 || rows[0].Bad != "" || rows[1].Bad == "" || rows[2].Bad == "" || rows[3].Bad == "" || rows[4].Bad != "" || rows[4].Line != 6 {
		t.Errorf("%+v", rows)
	}
	for _, bad := range []string{`[{"a":1}`, "[{\"a\":1},\n{\"a\":}]", `[{"a":"x`} {
		s, _ := Open(file("a", []byte(bad)), Format{Kind: JSON}, []string{"a"})
		var err error
		for err == nil {
			_, err = s.Next()
		}
		if code(err) != "DBS-FILE-JSON" {
			t.Errorf("%s: %v", bad, err)
		}
	}
	s, _ := Open(file("a", []byte(`{"a":1,"b":2}`)), Format{Kind: JSON}, []string{"a"})
	_, _ = s.Next()
	if o := s.(*objects).Others(); len(o) != 1 || o[0] != "b" {
		t.Errorf("others: %v", o)
	}
}

func written(t *testing.T, f Format, cols []db.Column, rows ...[]db.Cell) []byte {
	t.Helper()
	var b bytes.Buffer
	w, err := Write(&b, f, cols, Target{Kind: db.Postgres, Table: `"t"`, Columns: make([]string, len(cols))})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if err := w.Row(r); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

var (
	someColumns = []db.Column{{Name: "n", Class: db.Number}, {Name: "text", Class: db.Text}, {Name: "day", Class: db.Date}, {Name: "at", Class: db.Time}, {Name: "ok", Class: db.Bool}, {Name: "raw", Class: db.Binary}, {Name: "doc", Class: db.JSON}}
	someRows    = [][]db.Cell{
		{db.String("-1.5"), db.String("=SUM(A1)"), db.String("2026-04-03"), db.String("2026-04-03 10:11:12.345"), db.String("true"), db.Bytes([]byte{0, 255}), db.String(`{"a":"<&>"}`)},
		{db.String("12345678901234567890"), db.String(""), db.String("1850-01-01"), db.String("2026-04-03 10:11:12+02"), db.String("false"), db.Null(), db.String("[1]")},
		{db.Null(), db.String("a\r\n\"b\";, _x0041_ \x01é😀"), db.Null(), db.Null(), db.Null(), db.Bytes(nil), db.Null()},
	}
)

// What is written comes back as it was, in each format.
func TestDBS14_T01_ThereAndBack(t *testing.T) {
	for _, f := range []Format{{Kind: CSV}, {Kind: CSV, Separator: ";", Charset: UTF16LE}, {Kind: CSV, Charset: UTF8BOM, Quote: "'"}, {Kind: XLSX}, {Kind: JSON}, {Kind: JSON, Lines: true}} {
		b := written(t, f, someColumns, someRows...)
		in := file("a."+f.Kind, b)
		l, err := See(in, Format{Quote: f.Quote})
		if err != nil {
			t.Fatalf("%+v: %v", f, err)
		}
		_, rows := all(t, in, l.Format, nil)
		if len(rows) != len(someRows) {
			t.Fatalf("%+v: %d rows, %+v", f, len(rows), l.Format)
		}
		for i, r := range rows {
			for j, w := range someRows[i] {
				got := db.Null()
				if j < len(r.Cells) {
					v, reason, err := Value(r.Cells[j], someColumns[j].Class, l.Format, r.Native != nil && r.Native[j])
					if got = v; reason != "" || err != nil {
						t.Errorf("%+v: %q %v", f, reason, err)
					}
				}
				same := got == w || w.Text == "2026-04-03 10:11:12+02" && got.Text == "2026-04-03 10:11:12+02:00"
				if !same {
					t.Errorf("%+v row %d %s: %+v, want %+v", f, i, someColumns[j].Name, got, w)
				}
			}
		}
	}
}

func TestDBS14_T02_FormulasStayText(t *testing.T) {
	cols := []db.Column{{Name: "=x", Class: db.Text}}
	rows := [][]db.Cell{}
	for _, s := range []string{"=1+1", "+cmd|' /C calc'!A0", "-2+3", "@SUM(1)", "\t=1", "\r=1", "-5", "+49170", "-", "x=1"} {
		rows = append(rows, []db.Cell{db.String(s)})
	}
	for _, c := range []string{UTF8, Win1252} {
		b := written(t, Format{Kind: CSV, Charset: c}, cols, rows...)
		for i, l := range strings.Split(strings.ReplaceAll(string(b), "\r=1", "¶=1"), "\r\n") {
			l = strings.Trim(l, `"`)
			if l != "" && strings.IndexByte(formulaSigns, l[0]) >= 0 && l != "-5" && l != "+49170" {
				t.Errorf("%s line %d begins like a formula: %q", c, i, l)
			}
		}
	}
	b := written(t, Format{Kind: XLSX}, cols, rows...)
	z, _ := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	r, _ := z.Open("xl/worksheets/sheet1.xml")
	x, _ := io.ReadAll(r)
	if bytes.Contains(x, []byte("<f>")) || !bytes.Contains(x, []byte(`<c t="inlineStr" s="3"><is><t xml:space="preserve">=1+1</t>`)) || !bytes.Contains(x, []byte(`<c t="inlineStr"><is><t xml:space="preserve">-5</t>`)) {
		t.Errorf("%s", x)
	}
}

func TestDBS14_T03_Statements(t *testing.T) {
	c := func(kind string, c db.Cell, class, want string) {
		if got := Literal(kind, c, class); got != want {
			t.Errorf("%s: %s, want %s", kind, got, want)
		}
	}
	c(db.Postgres, db.String(`it's \ x`), db.Text, `E'it''s \\ x'`)
	c(db.MySQL, db.String(`it's \ x`), db.Text, `'it''s \\ x'`)
	c(db.SQLite, db.String(`it's \ x`), db.Text, `'it''s \ x'`)
	c(db.Postgres, db.String("1.5"), db.Number, "1.5")
	c(db.Postgres, db.String("NaN"), db.Number, "'NaN'")
	c(db.Postgres, db.String("1); drop table x; --"), db.Number, "'1); drop table x; --'")
	c(db.Postgres, db.Bytes([]byte{1, 2}), db.Binary, `'\x0102'`)
	c(db.MySQL, db.Bytes([]byte{1, 2}), db.Binary, `X'0102'`)
	c(db.SQLite, db.Null(), db.Text, "NULL")
	var b bytes.Buffer
	w, err := Write(&b, Format{Kind: SQL}, someColumns[:2], Target{Kind: db.Postgres, Table: `"a"."t"`, Columns: []string{`"n"`, `"text"`}})
	if err != nil {
		t.Fatal(err)
	}
	_ = w.Row([]db.Cell{db.String("1"), db.String("x")})
	_ = w.Row([]db.Cell{db.Null(), db.String("")})
	_ = w.Close()
	if b.String() != "INSERT INTO \"a\".\"t\" (\"n\", \"text\") VALUES\n(1, 'x'),\n(NULL, '');\n" {
		t.Error(b.String())
	}
}

func TestDBS14_T04_NothingIsLostSilently(t *testing.T) {
	var b bytes.Buffer
	w, _ := Write(&b, Format{Kind: CSV, Charset: Win1252}, []db.Column{{Name: "a", Class: db.Text}}, Target{})
	_ = w.Row([]db.Cell{db.String("5 € für 日本")})
	_ = w.Close()
	if w.Lost() != 2 || !bytes.Contains(b.Bytes(), []byte("5 \x80 f\xfcr ??")) {
		t.Errorf("%q, lost %d", b.Bytes(), w.Lost())
	}
	if err := w.Row([]db.Cell{{Text: "beginning", Size: 5 << 20}}); code(err) != "DBS-VALUE-LONG" {
		t.Error(err)
	}
	if err := w.Row([]db.Cell{db.Bytes([]byte("whole"))}); err != nil {
		t.Error(err)
	}
	x, _ := Write(io.Discard, Format{Kind: XLSX}, []db.Column{{Name: "a", Class: db.Text}}, Target{})
	if err := x.Row([]db.Cell{db.String(strings.Repeat("x", textMax+1))}); code(err) != "DBS-CELL-LONG" {
		t.Error(err)
	}
}

// workbook builds a file as other programs write it.
func workbook(t *testing.T, sheet, shared, styles, book string) Input {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	put := func(n, s string) {
		w, _ := z.Create(n)
		_, _ = io.WriteString(w, s)
	}
	put("_rels/.rels", `<Relationships><Relationship Id="r" Type="http://x/officeDocument" Target="/xl/workbook.xml"/></Relationships>`)
	put("xl/workbook.xml", `<workbook xmlns:r="x">`+book+`<sheets><sheet name="Eins" sheetId="1" r:id="rId1"/></sheets></workbook>`)
	put("xl/_rels/workbook.xml.rels", `<Relationships><Relationship Id="rId1" Type="http://x/worksheet" Target="worksheets/s.xml"/><Relationship Id="rId2" Type="http://x/sharedStrings" Target="sharedStrings.xml"/><Relationship Id="rId3" Type="http://x/styles" Target="styles.xml"/></Relationships>`)
	put("xl/worksheets/s.xml", `<worksheet><sheetData>`+sheet+`</sheetData></worksheet>`)
	put("xl/sharedStrings.xml", `<sst>`+shared+`</sst>`)
	put("xl/styles.xml", `<styleSheet>`+styles+`</styleSheet>`)
	_ = z.Close()
	return file("a.xlsx", b.Bytes())
}

func TestDBS13_T07_Spreadsheet(t *testing.T) {
	in := workbook(t,
		`<row r="1"><c r="A1" t="s"><v>0</v></c><c r="B1" t="s"><v>1</v></c><c r="C1" t="str"><v>c</v></c><c r="D1" t="inlineStr"><is><t>d</t></is></c></row>
		<row r="3"><c r="A3"><v>0.1</v></c><c r="B3" s="1"><v>46115</v></c><c r="D3" s="2"><v>46115.5</v></c></row>
		<row r="4"><c r="A4"><v>1.2345678901234501E+19</v></c><c r="B4" s="3"><v>46115</v></c><c r="C4" t="b"><v>1</v></c></row>
		<row r="5"><c r="A5" t="e"><v>#DIV/0!</v></c></row><row r="6"><c r="A6"><f>1+1</f></c></row><row r="7"/>`,
		`<si><r><t>a</t></r><r><t xml:space="preserve"> b</t></r><rPh><t>no</t></rPh></si><si><t>x_x000A_y</t></si>`,
		`<numFmts><numFmt numFmtId="170" formatCode="[$-407]d\.\ mmm\ yyyy\ hh:mm"/><numFmt numFmtId="171" formatCode="0.00\ &quot;days&quot;"/></numFmts><cellXfs><xf numFmtId="0"/><xf numFmtId="14"/><xf numFmtId="170"/><xf numFmtId="171"/></cellXfs>`, "")
	l, err := See(in, Format{})
	if err != nil {
		t.Fatal(err)
	}
	if l.Columns[0].Name != "a b" || l.Columns[1].Name != "x\ny" || len(l.Sheets) != 1 || l.Sheets[0] != "Eins" {
		t.Errorf("%+v", l)
	}
	r := l.Rows
	if len(r) != 4 || r[0].Line != 3 || r[0].Cells[0].Text != "0.1" || r[0].Cells[1].Text != "2026-04-03" || !r[0].Cells[2].Null || r[0].Cells[3].Text != "2026-04-03 12:00:00" {
		t.Fatalf("%+v", r)
	}
	if r[1].Cells[0].Text != "12345678901234502000" || r[1].Cells[1].Text != "46115" || r[1].Cells[2].Text != "true" || r[2].Bad == "" || r[3].Bad == "" {
		t.Errorf("%+v", r)
	}
	in = workbook(t, `<row><c s="1"><v>0</v></c></row>`, "", `<cellXfs><xf numFmtId="0"/><xf numFmtId="14"/></cellXfs>`, `<workbookPr date1904="1"/>`)
	if _, rows := all(t, in, Format{Kind: XLSX, Header: new(false)}, nil); rows[0].Cells[0].Text != "1904-01-01" {
		t.Errorf("%+v", rows)
	}
}

func TestDBS13_T08_HostileFiles(t *testing.T) {
	big := strings.Repeat("a", 20<<20)
	for name, in := range map[string]Input{
		"a cell":  workbook(t, `<row><c t="str"><v>`+big+`</v></c></row>`, "", "", ""),
		"texts":   workbook(t, `<row><c t="s"><v>0</v></c></row>`, strings.Repeat("<si><t>"+big[:1<<20]+"</t></si>", 70), "", ""),
		"styles":  workbook(t, "", "", big, ""),
		"rows":    workbook(t, `<row r="99999999"><c><v>1</v></c></row>`, "", "", ""),
		"entity":  workbook(t, `<!DOCTYPE x [<!ENTITY a "aaaa">]><row><c t="str"><v>&a;</v></c></row>`, "", "", ""),
		"cut":     workbook(t, `<row><c><v>1</v></c></row></sheetData></worksheet><!--`, "", "", ""),
		"columns": workbook(t, `<row><c r="XFD1"><v>1</v></c></row>`, "", "", ""),
	} {
		_, err := See(in, Format{})
		c := code(err)
		if name == "cut" {
			if err != nil { // what is behind the table does not matter
				t.Errorf("%s: %v", name, err)
			}
		} else if c != "DBS-FILE-SHEET" && c != "DBS-FILE-DAMAGED" && c != "DBS-FILE-WIDE" {
			t.Errorf("%s: %v", name, err)
		}
	}
	for want, body := range map[string]string{
		"DBS-FILE-LONG": "a,b\n1," + big,
		"DBS-FILE-WIDE": strings.Repeat("1,", 2000) + "1\n",
	} {
		if _, err := See(file("a.csv", []byte(body)), Format{Kind: CSV, Separator: ",", Header: new(false)}); code(err) != want {
			t.Errorf("%s: %v", want, err)
		}
	}
	if _, err := See(file("a.json", []byte(`[{"a":"`+big+`"}]`)), Format{}); code(err) != "DBS-FILE-LONG" {
		t.Error(err)
	}
}

func TestDBS13_T09_Copies(t *testing.T) {
	num := func(b []byte, n int) []byte { return append(b, 0, byte(n), byte(n>>8), byte(n>>16), byte(n>>24)) }
	text := func(b []byte, s string) []byte { return append(num(b, len(s)), s...) }
	b := append([]byte("PGDMP"), 1, 16, 0, 4, 8, 1, 1)
	for range 7 {
		b = num(b, 1)
	}
	b = text(text(text(b, "shop"), "17.2 (Debian 17.2-1)"), "17.2")
	for _, x := range []struct {
		body, kind   string
		major, minor int
		packed       bool
	}{
		{string(b), db.Postgres, 17, 2, true},
		{"--\n-- PostgreSQL database dump\n--\n\n-- Dumped from database version 16.4 (Debian)\n", db.Postgres, 16, 4, false},
		{"-- MySQL dump 10.13  Distrib 8.4.3, for Linux (x86_64)\n--\n-- Host: x    Database: y\n-- ------\n-- Server version\t8.4.3\n", db.MySQL, 8, 4, false},
		{"/*M!999999\\- enable the sandbox mode */ \n-- MariaDB dump 10.19  Distrib 11.4.2-MariaDB\n-- Server version\t11.4.2-MariaDB-ubu\n", db.MariaDB, 11, 4, false},
	} {
		l, err := See(file("x.dump", []byte(x.body)), Format{})
		if err != nil || l.Dump == nil || l.Format.Kind != Copy || l.Dump.Kind != x.kind || l.Dump.Major != x.major || l.Dump.Minor != x.minor || l.Dump.Packed != x.packed {
			t.Errorf("%.40q: %+v %v", x.body, l.Dump, err)
		}
	}
}

type endless struct {
	row  string
	left int
	rest string
}

func (e *endless) Read(p []byte) (int, error) {
	if e.rest == "" {
		if e.left == 0 {
			return 0, io.EOF
		}
		n := min(e.left, 1000)
		e.rest, e.left = strings.Repeat(e.row, n), e.left-n
	}
	n := copy(p, e.rest)
	e.rest = e.rest[n:]
	return n, nil
}
func (e *endless) Close() error { return nil }

// A file of any size needs the same memory.
func TestDBS13_T10_ConstantMemory(t *testing.T) {
	const rows = 1_000_000
	in := Input{Name: "a.csv", Size: -1, Open: func() (io.ReadCloser, error) {
		return &endless{row: "123456,some name,12.50,2026-04-03\n", left: rows}, nil
	}}
	s, err := Open(in, Format{Kind: CSV, Header: new(false)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	w, _ := Write(io.Discard, Format{Kind: XLSX}, []db.Column{{Class: db.Number}, {Class: db.Text}, {Class: db.Number}, {Class: db.Date}}, Target{})
	var before, m runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	var most uint64
	for n := 0; ; n++ {
		r, err := s.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if n%5 == 0 {
			if err := w.Row(r.Cells); err != nil {
				t.Fatal(err)
			}
		}
		if n%100_000 == 0 {
			runtime.GC()
			runtime.ReadMemStats(&m)
			most = max(most, m.HeapAlloc)
		}
	}
	if err := w.Close(); err != nil || w.Rows != rows/5 {
		t.Fatal(err, w.Rows)
	}
	if most > before.HeapAlloc+8<<20 {
		t.Errorf("memory grew from %d to %d", before.HeapAlloc, most)
	}
}

func FuzzSee(f *testing.F) {
	f.Add([]byte("a;b\n1;\"2\"\n"), "a.csv")
	f.Add([]byte("[{\"a\":1}]"), "a.json")
	f.Add([]byte("PGDMP\x01\x10\x00\x04\x08\x01\x01"), "x")
	f.Add([]byte("\xff\xfea\x00;\x00b\x00"), "x")
	f.Fuzz(func(t *testing.T, b []byte, name string) {
		l, err := See(file(name, b), Format{})
		if err == nil && (l.Columns == nil || l.Rows == nil) {
			t.Error("null list")
		}
	})
}
