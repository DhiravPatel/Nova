package tables

import (
	"archive/zip"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

// Limits of a spreadsheet. A small file can unpack to any size; what is kept
// in memory is therefore counted, and what passes through too.
const (
	sheetRows   = 1_048_576
	sharedBytes = 64 << 20
	sharedCount = 4_000_000
	partBytes   = 16 << 20 // workbook, styles, relations
	sheetBytes  = 16 << 30
	textMax     = 32_767 // of one cell, by the format
)

// xlsx reads one sheet of a workbook.
type xlsx struct {
	body   io.ReadCloser
	limit  *budget
	d      *xml.Decoder
	shared []string
	dates  []bool // by style
	from   time.Time
	line   int64
}

type book struct {
	z      *zip.Reader
	files  map[string]*zip.File
	sheets []bookSheet
	d1904  bool
	shared string
	styles string
}

type bookSheet struct{ name, file string }

func tooLargeSheet() error {
	return fault.New(422, "DBS-FILE-SHEET", "This spreadsheet is too large to be read.", "Save the sheet as separated text (CSV) and choose that file.")
}

func openBook(in Input) (*book, error) {
	if in.At == nil {
		return nil, errors.New("tables: a spreadsheet needs a file that can be read at any place")
	}
	z, err := zip.NewReader(in.At, in.Size)
	if err != nil {
		return nil, damaged(err.Error())
	}
	b := &book{z: z, files: map[string]*zip.File{}}
	if len(z.File) > 10_000 {
		return nil, tooLargeSheet()
	}
	for _, f := range z.File {
		b.files[strings.ToLower(strings.TrimPrefix(f.Name, "/"))] = f
	}
	var root, rel struct {
		L []struct {
			ID     string `xml:"Id,attr"`
			Type   string `xml:"Type,attr"`
			Target string `xml:"Target,attr"`
		} `xml:"Relationship"`
	}
	if err := b.part("_rels/.rels", &root); err != nil {
		return nil, err
	}
	main := "xl/workbook.xml"
	for _, r := range root.L {
		if strings.HasSuffix(r.Type, "/officeDocument") {
			main = strings.TrimPrefix(r.Target, "/")
		}
	}
	var w struct {
		Pr struct {
			D1904 string `xml:"date1904,attr"`
		} `xml:"workbookPr"`
		Sheets []struct {
			Name string     `xml:"name,attr"`
			Any  []xml.Attr `xml:",any,attr"`
		} `xml:"sheets>sheet"`
	}
	if err := b.part(main, &w); err != nil {
		return nil, err
	}
	dir := path.Dir(main)
	if err := b.part(dir+"/_rels/"+path.Base(main)+".rels", &rel); err != nil {
		return nil, err
	}
	b.d1904 = w.Pr.D1904 == "1" || w.Pr.D1904 == "true"
	at := func(t string) string {
		if strings.HasPrefix(t, "/") {
			return t[1:]
		}
		return path.Join(dir, t)
	}
	where := map[string]string{}
	for _, r := range rel.L {
		switch path.Base(r.Type) {
		case "worksheet":
			where[r.ID] = at(r.Target)
		case "sharedStrings":
			b.shared = at(r.Target)
		case "styles":
			b.styles = at(r.Target)
		}
	}
	for _, s := range w.Sheets {
		for _, a := range s.Any {
			if a.Name.Local == "id" && where[a.Value] != "" { // charts have no table
				b.sheets = append(b.sheets, bookSheet{s.Name, where[a.Value]})
			}
		}
	}
	if len(b.sheets) == 0 {
		return nil, damaged("no sheet with a table")
	}
	return b, nil
}

func (b *book) open(name string, limit int64) (io.ReadCloser, *budget, error) {
	f := b.files[strings.ToLower(name)]
	if f == nil {
		return nil, nil, damaged("missing " + name)
	}
	r, err := f.Open()
	if err != nil {
		return nil, nil, damaged(err.Error())
	}
	return r, &budget{r: r, left: limit, over: tooLargeSheet()}, nil
}

func (b *book) part(name string, out any) error {
	r, l, err := b.open(name, partBytes)
	if err != nil {
		return err
	}
	defer r.Close()
	return readable(xml.NewDecoder(l).Decode(out))
}

// readable tells apart what the file is guilty of.
func readable(err error) error {
	var f *fault.Fault
	if err == nil || errors.As(err, &f) || errors.Is(err, io.EOF) {
		return err
	}
	return damaged(err.Error())
}

func (b *book) names() []string {
	out := []string{}
	for _, s := range b.sheets {
		out = append(out, s.name)
	}
	return out
}

func openXLSX(in Input, f Format) (raw, error) {
	b, err := openBook(in)
	if err != nil {
		return nil, err
	}
	at := b.sheets[0].file
	if f.Sheet != "" {
		at = ""
		for _, s := range b.sheets {
			if s.name == f.Sheet {
				at = s.file
			}
		}
		if at == "" {
			return nil, fault.Invalid("sheet", "The file has no sheet with this name.")
		}
	}
	x := &xlsx{from: time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)}
	if b.d1904 {
		x.from = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)
	}
	if b.shared != "" {
		if err := x.readShared(b); err != nil {
			return nil, err
		}
	}
	if b.styles != "" {
		if err := x.readStyles(b); err != nil {
			return nil, err
		}
	}
	if x.body, x.limit, err = b.open(at, sheetBytes); err != nil {
		return nil, err
	}
	// The whole sheet has one budget, each row a smaller one inside it.
	x.limit = &budget{r: x.limit, left: rowMax, over: tooLargeSheet()}
	x.d = xml.NewDecoder(x.limit)
	return x, nil
}

func (x *xlsx) close() error { return x.body.Close() }

func attr(e xml.StartElement, name string) string {
	for _, a := range e.Attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

func (x *xlsx) readShared(b *book) error {
	r, l, err := b.open(b.shared, 1<<30)
	if err != nil {
		return err
	}
	defer r.Close()
	one := &budget{r: l, left: rowMax, over: tooLargeSheet()}
	d, size := xml.NewDecoder(one), 0
	for {
		t, err := d.RawToken()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return readable(err)
		}
		e, ok := t.(xml.StartElement)
		if !ok || e.Name.Local != "si" {
			continue
		}
		one.left = rowMax
		s, err := texts(d, "si")
		if err != nil {
			return readable(err)
		}
		if size += len(s) + 16; size > sharedBytes || len(x.shared) >= sharedCount {
			return tooLargeSheet()
		}
		x.shared = append(x.shared, s)
	}
}

// texts joins the pieces of a text up to the end of the element, without the
// reading aid that Japanese texts have.
func texts(d *xml.Decoder, end string) (string, error) {
	var b strings.Builder
	in, aid := false, 0
	for {
		t, err := d.RawToken()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return "", err
		}
		switch t := t.(type) {
		case xml.StartElement:
			if t.Name.Local == "rPh" {
				aid++
			}
			in = t.Name.Local == "t"
		case xml.CharData:
			if in && aid == 0 {
				b.Write(t)
			}
		case xml.EndElement:
			in = false
			switch t.Name.Local {
			case "rPh":
				aid--
			case end:
				return unescape(b.String()), nil
			}
		}
	}
}

// unescape reads _x000D_ and the like, which stand for signs XML does not have.
func unescape(s string) string {
	if !strings.Contains(s, "_x") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if i+7 <= len(s) && s[i] == '_' && s[i+1] == 'x' && s[i+6] == '_' {
			if n, err := strconv.ParseUint(s[i+2:i+6], 16, 16); err == nil {
				b.WriteRune(rune(n))
				i += 6
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func (x *xlsx) readStyles(b *book) error {
	var s struct {
		Formats []struct {
			ID   int    `xml:"numFmtId,attr"`
			Code string `xml:"formatCode,attr"`
		} `xml:"numFmts>numFmt"`
		Cells []struct {
			ID int `xml:"numFmtId,attr"`
		} `xml:"cellXfs>xf"`
	}
	if err := b.part(b.styles, &s); err != nil {
		return err
	}
	own := map[int]bool{}
	for _, f := range s.Formats {
		own[f.ID] = dateCode(f.Code)
	}
	for _, c := range s.Cells {
		is, ok := own[c.ID]
		if !ok {
			is = c.ID >= 14 && c.ID <= 22 || c.ID >= 27 && c.ID <= 36 || c.ID >= 45 && c.ID <= 47 || c.ID >= 50 && c.ID <= 58
		}
		x.dates = append(x.dates, is)
	}
	return nil
}

// dateCode tells whether a number format draws a date or a time.
func dateCode(s string) bool {
	s, _, _ = strings.Cut(strings.ToLower(s), ";")
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\', '_', '*':
			i++
		case '"':
			for i++; i < len(s) && s[i] != '"'; i++ {
			}
		case '[': // colours and countries; [h] is a time
			n := strings.IndexByte(s[i:], ']')
			if n < 0 {
				return false
			}
			if in := s[i+1 : i+n]; strings.Trim(in, "h") == "" || strings.Trim(in, "m") == "" || strings.Trim(in, "s") == "" {
				return true
			}
			i += n
		case 'y', 'd', 'm', 'h', 's':
			return true
		case 'g', 'e', '#', '0', '?', '@':
			return false
		}
	}
	return false
}

func (x *xlsx) next() (Row, error) {
	for {
		x.limit.left = rowMax
		t, err := x.d.RawToken()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return Row{}, readable(err)
		}
		switch t := t.(type) {
		case xml.EndElement:
			if t.Name.Local == "sheetData" {
				return Row{}, io.EOF
			}
		case xml.StartElement:
			if t.Name.Local != "row" {
				continue
			}
			x.line++
			if n, err := strconv.ParseInt(attr(t, "r"), 10, 64); err == nil && n >= x.line {
				x.line = n
			}
			if x.line > sheetRows {
				return Row{}, tooLargeSheet()
			}
			r, err := x.row()
			if err != nil {
				return r, readable(err)
			}
			for _, c := range r.Cells {
				if !c.Null {
					return r, nil
				}
			}
			if r.Bad != "" {
				return r, nil
			}
		}
	}
}

func (x *xlsx) row() (Row, error) {
	r := Row{Line: x.line, Cells: []db.Cell{}, Native: []bool{}}
	for {
		t, err := x.d.RawToken()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return r, err
		}
		switch t := t.(type) {
		case xml.EndElement:
			if t.Name.Local == "row" {
				return r, nil
			}
		case xml.StartElement:
			if t.Name.Local != "c" {
				continue
			}
			at := len(r.Cells)
			if n := column(attr(t, "r")); n > at {
				at = n
			}
			if at >= columnsMax {
				return r, tooWide()
			}
			for len(r.Cells) < at {
				r.Cells, r.Native = append(r.Cells, db.Null()), append(r.Native, false)
			}
			c, native, bad, err := x.cell(t)
			if err != nil {
				return r, err
			}
			if bad != "" && r.Bad == "" {
				r.Bad = bad
			}
			r.Cells, r.Native = append(r.Cells, c), append(r.Native, native)
		}
	}
}

// column reads the letters of a place like AB12, from 0; -1 without.
func column(s string) int {
	n := 0
	for i := 0; i < len(s) && i < 4 && s[i] >= 'A' && s[i] <= 'Z'; i++ {
		n = n*26 + int(s[i]-'A') + 1
	}
	return n - 1
}

func (x *xlsx) cell(e xml.StartElement) (c db.Cell, native bool, bad string, err error) {
	kind, style := attr(e, "t"), attr(e, "s")
	var v strings.Builder
	in, some, formula := false, false, false
	inner := ""
loop:
	for {
		t, err := x.d.RawToken()
		if err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return c, false, "", err
		}
		switch t := t.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "v":
				in, some = true, true
			case "f":
				formula = true
			case "is":
				if inner, err = texts(x.d, "is"); err != nil {
					return c, false, "", err
				}
				some = true
			}
		case xml.CharData:
			if in {
				v.Write(t)
			}
		case xml.EndElement:
			in = false
			if t.Name.Local == "c" {
				break loop
			}
		}
	}
	if !some {
		if formula {
			return db.Null(), false, "The formula in this row was never calculated. Open the file in its program and save it.", nil
		}
		return db.Null(), false, "", nil
	}
	s := v.String()
	switch kind {
	case "inlineStr":
		return db.String(inner), false, "", nil
	case "s":
		i, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || i < 0 || i >= len(x.shared) {
			return c, false, "", damaged("a text is missing")
		}
		return db.String(x.shared[i]), false, "", nil
	case "str":
		return db.String(unescape(s)), false, "", nil
	case "b":
		if strings.TrimSpace(s) == "1" {
			return db.String("true"), true, "", nil
		}
		return db.String("false"), true, "", nil
	case "e":
		return db.String(s), false, "The spreadsheet shows an error here: " + s, nil
	case "d":
		return db.String(strings.TrimSuffix(strings.Replace(s, "T", " ", 1), " 00:00:00")), false, "", nil
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return c, false, "", damaged("a number cannot be read")
	}
	if i, _ := strconv.Atoi(style); i >= 0 && i < len(x.dates) && x.dates[i] {
		d, ok := x.date(n)
		if !ok {
			return db.String(s), false, "This date cannot be: " + s, nil
		}
		return db.String(d), false, "", nil
	}
	return db.String(shortest(n)), true, "", nil
}

func shortest(n float64) string {
	if a := math.Abs(n); a != 0 && (a >= 1e21 || a < 1e-9) {
		return strconv.FormatFloat(n, 'e', -1, 64)
	}
	return strconv.FormatFloat(n, 'f', -1, 64)
}

// date turns the number of days into a date, and a part of a day into a time.
func (x *xlsx) date(n float64) (string, bool) {
	if n < 0 || n > 2_958_466 {
		return "", false
	}
	days := math.Floor(n)
	ms := int64(math.Round((n - days) * 86_400_000))
	clock := time.UnixMilli(ms).UTC().Format("15:04:05.999")
	if days == 0 && x.from.Year() == 1899 {
		return clock, true
	}
	if days < 61 && x.from.Year() == 1899 {
		if days == 60 { // 29 February 1900, which there never was
			return "", false
		}
		days++
	}
	t := x.from.AddDate(0, 0, int(days)).Add(time.Duration(ms) * time.Millisecond)
	if ms == 0 {
		return t.Format("2006-01-02"), true
	}
	return t.Format("2006-01-02 15:04:05.999"), true
}

// xlsxWriter writes a workbook from front to end. A new sheet begins when one
// is full.
type xlsxWriter struct {
	z       *zip.Writer
	w       io.Writer
	sheets  int
	rows    int
	header  bool
	columns []db.Column
	buf     []byte
}

func newXLSX(w io.Writer) *xlsxWriter { return &xlsxWriter{z: zip.NewWriter(w)} }

func (x *xlsxWriter) put(name, body string) error {
	w, err := x.z.Create(name)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, xml.Header+body)
	return err
}

const (
	styleDate = iota + 1
	styleTime
	styleText // begins like a formula and is none
	styleHead
)

func (x *xlsxWriter) begin(l []db.Column, header bool) error {
	x.columns, x.header = l, header
	if len(l) > columnsMax {
		return tooWide()
	}
	return x.sheet()
}

func (x *xlsxWriter) sheet() (err error) {
	if x.sheets > 0 {
		if _, err = io.WriteString(x.w, "</sheetData></worksheet>"); err != nil {
			return err
		}
	}
	x.sheets++
	x.rows = 0
	if x.w, err = x.z.Create(fmt.Sprintf("xl/worksheets/sheet%d.xml", x.sheets)); err != nil {
		return err
	}
	head := `<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`
	if x.header {
		head += `<sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/></sheetView></sheetViews>`
	}
	if _, err = io.WriteString(x.w, xml.Header+head+"<sheetData>"); err != nil || !x.header {
		return err
	}
	l := make([]db.Cell, len(x.columns))
	for i, c := range x.columns {
		l[i] = db.String(c.Name)
	}
	return x.line(l, true)
}

func (x *xlsxWriter) row(l []db.Cell) error {
	if x.rows == sheetRows {
		if err := x.sheet(); err != nil {
			return err
		}
	}
	return x.line(l, false)
}

func (x *xlsxWriter) line(l []db.Cell, head bool) error {
	x.rows++
	b := append(x.buf[:0], "<row>"...)
	for i, c := range l {
		if c.Null {
			b = append(b, "<c/>"...)
			continue
		}
		s, class := c.Text, db.Text
		if c.Binary {
			s = hexText(c)
		}
		if !head {
			class = x.columns[i].Class
		}
		switch {
		case class == db.Number && fitsNumber(s):
			b = append(append(append(b, "<c><v>"...), s...), "</v></c>"...)
			continue
		case class == db.Bool && (s == "true" || s == "t" || s == "false" || s == "f"):
			b = append(b, `<c t="b"><v>`...)
			if s[0] == 't' {
				b = append(b, '1')
			} else {
				b = append(b, '0')
			}
			b = append(b, "</v></c>"...)
			continue
		case class == db.Date || class == db.Time:
			if n, style, ok := serial(s); ok {
				b = append(b, `<c s="`...)
				b = strconv.AppendInt(b, int64(style), 10)
				b = append(append(append(b, `"><v>`...), n...), "</v></c>"...)
				continue
			}
		}
		if len(s) > textMax && utf16Len(s) > textMax {
			return fault.New(422, "DBS-CELL-LONG", fmt.Sprintf("A value in “%s” has more than 32,767 signs, and a spreadsheet cannot hold it.", x.columns[i].Name), "Export this table as CSV or JSON, or leave out the column.").With("column", x.columns[i].Name)
		}
		b = append(b, `<c t="inlineStr"`...)
		if head {
			b = append(b, ` s="4"`...)
		} else if !harmless(s) {
			b = append(b, ` s="3"`...)
		}
		b = append(b, `><is><t xml:space="preserve">`...)
		b = appendXML(b, s)
		b = append(b, "</t></is></c>"...)
	}
	b = append(b, "</row>"...)
	x.buf = b
	_, err := x.w.Write(b)
	return err
}

func utf16Len(s string) (n int) {
	for _, r := range s {
		if n++; r > 0xffff {
			n++
		}
	}
	return n
}

// fitsNumber tells whether a spreadsheet keeps all digits. It counts with 15.
func fitsNumber(s string) bool {
	if !plainNumber(s) || s[0] == '+' {
		return false
	}
	m, _, _ := strings.Cut(strings.ToLower(s), "e")
	m = strings.TrimLeft(strings.Replace(strings.TrimPrefix(m, "-"), ".", "", 1), "0")
	n, err := strconv.ParseFloat(s, 64)
	return err == nil && len(m) <= 15 && !math.IsInf(n, 0)
}

// serial turns a date into the number of days. Times with a zone stay text,
// because a spreadsheet has none.
func serial(s string) (n string, style int, ok bool) {
	style = styleDate
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		style = styleTime
		if t, err = time.Parse("2006-01-02 15:04:05.999999999", s); err != nil || t.Nanosecond()%1_000_000 != 0 {
			return "", 0, false
		}
	}
	from := time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC)
	if t.Before(time.Date(1900, 3, 1, 0, 0, 0, 0, time.UTC)) || t.Year() > 9999 {
		return "", 0, false
	}
	ms := t.UnixMilli() - from.UnixMilli()
	return strconv.FormatFloat(float64(ms)/86_400_000, 'f', -1, 64), style, true
}

func appendXML(b []byte, s string) []byte {
	for i := 0; i < len(s); {
		if s[i] == '_' && i+7 <= len(s) && s[i+1] == 'x' && s[i+6] == '_' {
			if _, err := strconv.ParseUint(s[i+2:i+6], 16, 16); err == nil {
				b = append(b, "_x005F_"...) // it was meant as it stands
				i++
				continue
			}
		}
		r, n := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == '&':
			b = append(b, "&amp;"...)
		case r == '<':
			b = append(b, "&lt;"...)
		case r == '>':
			b = append(b, "&gt;"...)
		case r < ' ' && r != '\n' && r != '\t', r == 0xfffe, r == 0xffff:
			b = fmt.Appendf(b, "_x%04X_", r)
		default:
			b = utf8.AppendRune(b, r)
		}
		i += n
	}
	return b
}

func (x *xlsxWriter) end() error {
	if _, err := io.WriteString(x.w, "</sheetData></worksheet>"); err != nil {
		return err
	}
	const main = "http://schemas.openxmlformats.org/spreadsheetml/2006/main"
	const doc = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
	const pack = "http://schemas.openxmlformats.org/package/2006/"
	const kind = "application/vnd.openxmlformats-officedocument.spreadsheetml."
	var types, sheets, rels strings.Builder
	for i := 1; i <= x.sheets; i++ {
		fmt.Fprintf(&types, `<Override PartName="/xl/worksheets/sheet%d.xml" ContentType="%sworksheet+xml"/>`, i, kind)
		fmt.Fprintf(&sheets, `<sheet name="Sheet%d" sheetId="%d" r:id="rId%d"/>`, i, i, i)
		fmt.Fprintf(&rels, `<Relationship Id="rId%d" Type="%s/worksheet" Target="worksheets/sheet%d.xml"/>`, i, doc, i)
	}
	return errors.Join(
		x.put("xl/styles.xml", `<styleSheet xmlns="`+main+`"><numFmts count="2"><numFmt numFmtId="164" formatCode="yyyy\-mm\-dd"/><numFmt numFmtId="165" formatCode="yyyy\-mm\-dd\ hh:mm:ss"/></numFmts><fonts count="2"><font><sz val="11"/><name val="Calibri"/></font><font><b/><sz val="11"/><name val="Calibri"/></font></fonts><fills count="2"><fill><patternFill patternType="none"/></fill><fill><patternFill patternType="gray125"/></fill></fills><borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders><cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs><cellXfs count="5"><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/><xf numFmtId="164" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/><xf numFmtId="165" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/><xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0" quotePrefix="1"/><xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/></cellXfs></styleSheet>`),
		x.put("xl/workbook.xml", `<workbook xmlns="`+main+`" xmlns:r="`+doc+`"><sheets>`+sheets.String()+`</sheets></workbook>`),
		x.put("xl/_rels/workbook.xml.rels", `<Relationships xmlns="`+pack+`relationships">`+rels.String()+`<Relationship Id="rId0" Type="`+doc+`/styles" Target="styles.xml"/></Relationships>`),
		x.put("_rels/.rels", `<Relationships xmlns="`+pack+`relationships"><Relationship Id="rId1" Type="`+doc+`/officeDocument" Target="xl/workbook.xml"/></Relationships>`),
		x.put("[Content_Types].xml", `<Types xmlns="`+pack+`content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="xml" ContentType="application/xml"/><Override PartName="/xl/workbook.xml" ContentType="`+kind+`sheet.main+xml"/><Override PartName="/xl/styles.xml" ContentType="`+kind+`styles+xml"/>`+types.String()+`</Types>`),
		x.z.Close())
}

func (x *xlsxWriter) lost() int64 { return 0 }
