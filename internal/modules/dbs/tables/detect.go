package tables

import (
	"bytes"
	"errors"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/db"
	"github.com/nova-desktop/nova/internal/fault"
)

const headBytes = 1 << 20

// Dump is a copy of a whole database, made by its own program.
type Dump struct {
	Kind    string // of the database
	Version string // of the server it was made from
	Major   int    // 16 for PostgreSQL 16.4, 8 for MySQL 8.4
	Minor   int
	Packed  bool // in the own format of pg_dump
}

var (
	pgFrom   = regexp.MustCompile(`(?m)^-- Dumped from database version (\d+)(?:\.(\d+))?`)
	myFrom   = regexp.MustCompile(`(?m)^-- Server version\s+((\d+)\.(\d+)[^\s]*)`)
	pgHead   = regexp.MustCompile(`(?m)^-- PostgreSQL database (cluster )?dump`)
	myHead   = regexp.MustCompile(`(?m)^(/\*M?!999999.*\n)?-- (MySQL|MariaDB) dump `)
	likeSQL  = regexp.MustCompile(`(?i)^(insert\s+into|create\s+(table|database|schema|type|index|unique|view|or|function|extension|temp|sequence)|update\s+\S+\s+set|delete\s+from|drop\s+(table|index|view)|alter\s+table|begin\s*;|start\s+transaction|set\s+\S+\s*(=|to)|with\s+\S+\s+as|replace\s+into|merge\s+into|pragma\s)`)
	comments = regexp.MustCompile(`(?s)^(\s+|--[^\n]*(\n|$)|/\*.*?\*/)`)
)

// Detect says what a file is from its beginning. A copy of a database also
// says from which version it is.
func Detect(name string, head []byte, whole bool) (Format, *Dump, error) {
	switch {
	case bytes.HasPrefix(head, []byte("PGDMP")):
		d, err := packed(head)
		return Format{Kind: Copy}, d, err
	case bytes.HasPrefix(head, []byte("PK\x03\x04")):
		return Format{Kind: XLSX}, nil, nil
	case bytes.HasPrefix(head, []byte{0xd0, 0xcf, 0x11, 0xe0}):
		return Format{}, nil, fault.New(422, "DBS-FILE-OLD", "This is a spreadsheet in the old format, or one with a password.", "Save it as .xlsx without a password, or as CSV.")
	case bytes.HasPrefix(head, []byte("SQLite format 3\x00")):
		return Format{}, nil, fault.New(422, "DBS-FILE-SQLITE", "This is a database of its own.", "Open it as a file instead of importing it.")
	case bytes.HasPrefix(head, []byte{0x1f, 0x8b}), bytes.HasPrefix(head, []byte("BZh")), bytes.HasPrefix(head, []byte{0x28, 0xb5, 0x2f, 0xfd}), bytes.HasPrefix(head, []byte("\xfd7zXZ")):
		return Format{}, nil, fault.New(422, "DBS-FILE-PACKED", "This file is compressed.", "Unpack it first.")
	}
	cs := charsetOf(head, whole)
	b, err := io.ReadAll(decode(bytes.NewReader(head), cs))
	if err != nil {
		return Format{}, nil, err
	}
	if n := bytes.Count(b, []byte{0}); n > 0 {
		return Format{}, nil, fault.New(422, "DBS-FILE-UNKNOWN", "This file holds no text, and NOVA does not know its format.", "Choose CSV, a spreadsheet (.xlsx), JSON or statements of SQL.")
	}
	if d := plain(b); d != nil {
		return Format{Kind: Copy, Charset: cs}, d, nil
	}
	ext := strings.ToLower(filepath.Ext(name))
	s := bytes.TrimSpace(b)
	if len(s) == 0 {
		return Format{}, nil, fault.New(422, "DBS-FILE-EMPTY", "This file is empty.", "Choose another file.")
	}
	table := ext == ".csv" || ext == ".tsv" || ext == ".tab"
	if !table && (s[0] == '{' || s[0] == '[') {
		return Format{Kind: JSON, Charset: cs}, nil, nil
	}
	rest := string(s[:min(len(s), 64<<10)])
	for m := ""; ; rest = rest[len(m):] {
		if m = comments.FindString(rest); m == "" {
			break
		}
	}
	if ext == ".sql" || !table && likeSQL.MatchString(rest) {
		return Format{Kind: SQL, Charset: cs}, nil, nil
	}
	f := Format{Kind: CSV, Charset: cs}
	f.Separator, f.Quote = separator(b, whole)
	return f, nil, nil
}

// plain finds the lines with which the programs of the databases begin.
func plain(b []byte) *Dump {
	b = b[:min(len(b), 8<<10)]
	n := func(b []byte) int { i, _ := strconv.Atoi(string(b)); return i }
	if m := myHead.FindSubmatch(b); m != nil {
		d := &Dump{Kind: db.MySQL}
		if v := myFrom.FindSubmatch(b); v != nil {
			d.Version, d.Major, d.Minor = string(v[1]), n(v[2]), n(v[3])
		}
		if string(m[2]) == "MariaDB" || strings.Contains(d.Version, "MariaDB") {
			d.Kind = db.MariaDB
		}
		return d
	}
	if !pgHead.Match(b) {
		return nil
	}
	d := &Dump{Kind: db.Postgres}
	if v := pgFrom.FindSubmatch(b); v != nil {
		d.Major, d.Minor = n(v[1]), n(v[2])
		d.Version = strings.TrimSuffix(string(v[1])+"."+string(v[2]), ".")
	}
	return d
}

// packed reads the beginning of a file of pg_dump: numbers with their own
// length, then the texts for the database and both versions.
func packed(b []byte) (*Dump, error) {
	bad := damaged("the beginning of a copy by pg_dump cannot be read")
	if len(b) < 11 {
		return nil, bad
	}
	version := int(b[5])<<8 | int(b[6])
	size := int(b[8])
	b = b[11:] // also the length of places and the kind of file
	if version < 1<<8|10 || size < 1 || size > 8 {
		return nil, bad
	}
	number := func() int {
		if len(b) < size+1 {
			b = nil
			return -1
		}
		n := 0
		for i := min(size, 4); i > 0; i-- {
			n = n<<8 | int(b[i])
		}
		if b[0] != 0 {
			n = -n
		}
		b = b[size+1:]
		return n
	}
	text := func() string {
		n := number()
		if n < 0 || n > len(b) {
			return ""
		}
		s := string(b[:n])
		b = b[n:]
		return s
	}
	if version >= 1<<8|15 {
		b = b[min(1, len(b)):] // the way of compression
	} else {
		number()
	}
	for range 7 { // when it was made
		number()
	}
	text() // the name of the database
	d := &Dump{Kind: db.Postgres, Packed: true, Version: text()}
	d.Version, _, _ = strings.Cut(d.Version, " ")
	major, minor, _ := strings.Cut(d.Version, ".")
	d.Major, _ = strconv.Atoi(major)
	d.Minor, _ = strconv.Atoi(minor)
	if d.Major == 0 {
		return nil, bad
	}
	return d, nil
}

// separator takes the sign that divides the first lines into equally many
// values.
func separator(b []byte, whole bool) (sep, quote string) {
	b = b[:min(len(b), 256<<10)]
	quote = `"`
	if single := bytes.Count(b, []byte("'")); single > 1 && !bytes.Contains(b, []byte(`"`)) {
		n := 0
		for _, s := range []string{",'", ";'", "\t'", "|'", "\n'"} {
			n += bytes.Count(b, []byte(s))
		}
		if n*2 >= single-2 && n > 1 {
			quote = "'"
		}
	}
	best := 0.0
	sep = ","
	for _, s := range []string{",", ";", "\t", "|"} {
		l := []int{}
		t := newText(io.NopCloser(bytes.NewReader(b)), Format{Separator: s, Quote: quote})
		for len(l) < 200 {
			r, err := t.next()
			if err != nil {
				if !whole && len(l) > 1 {
					l = l[:len(l)-1] // the last one is cut
				}
				break
			}
			l = append(l, len(r.Cells))
		}
		count := map[int]int{}
		usual := 0
		for _, n := range l {
			if count[n]++; count[n] > count[usual] {
				usual = n
			}
		}
		if usual < 2 {
			continue
		}
		// Equal lines count most, more columns decide between equals.
		if x := float64(count[usual])/float64(len(l)) + float64(min(usual, 100))/1000; x > best {
			best, sep = x, s
		}
	}
	return sep, quote
}

// header tells whether the first row holds names: all are there, all are
// different and none is a value.
func header(first Row, rest []Row) bool {
	seen := map[string]bool{}
	for i, c := range first.Cells {
		s := strings.TrimSpace(c.Text)
		_, _, date := readDate(s, "")
		p, k := numberReadings(s)
		if s == "" || seen[s] || date || p != "" || k != "" || strings.EqualFold(s, "true") || strings.EqualFold(s, "false") || first.Native != nil && first.Native[i] || len(s) > 200 {
			return false
		}
		seen[s] = true
	}
	// A list of words alone: the first may be one of them.
	if len(first.Cells) == 1 {
		for _, r := range rest {
			if len(r.Cells) == 1 && strings.TrimSpace(r.Cells[0].Text) == strings.TrimSpace(first.Cells[0].Text) {
				return false
			}
		}
	}
	return true
}

// Look is what the beginning of a file shows.
type Look struct {
	Format  Format
	Columns []Guess
	Rows    []Row // the first hundred
	Sheets  []string
	Dump    *Dump
	// Lines are the rows without the header; Exact says that all were read.
	Lines int64
	Exact bool
	Bad   int64 // rows among them that cannot be read
}

const (
	lookRows  = 100
	guessRows = 5_000
	countAll  = 32 << 20
	countTime = 8 * time.Second
	shownMax  = 500 // signs of a value that are shown
)

// See looks at a file. What the format already says is kept; the rest is
// detected.
func See(in Input, f Format) (Look, error) {
	out := Look{Columns: []Guess{}, Rows: []Row{}, Sheets: []string{}}
	r, err := in.Open()
	if err != nil {
		return out, err
	}
	head, err := io.ReadAll(io.LimitReader(r, headBytes))
	r.Close()
	if err != nil {
		return out, err
	}
	found, dump, err := Detect(in.Name, head, len(head) < headBytes)
	if err != nil {
		return out, err
	}
	out.Dump = dump
	if f.Kind == "" || f.Kind == found.Kind {
		f.Kind = found.Kind
		f.Charset = or(f.Charset, found.Charset)
		f.Separator, f.Quote = or(f.Separator, found.Separator), or(f.Quote, found.Quote)
	} else {
		if found.Kind == XLSX || found.Kind == Copy {
			return out, fault.Invalid("format", "This file is of another kind.")
		}
		f.Charset = or(f.Charset, found.Charset)
	}
	if out.Format = f; f.Kind == SQL || f.Kind == Copy {
		return out, f.check()
	}
	if f.Kind == XLSX {
		b, err := openBook(in)
		if err != nil {
			return out, err
		}
		out.Sheets = b.names()
		f.Sheet = or(f.Sheet, out.Sheets[0])
	}
	if f.Header == nil && f.Kind != JSON {
		yes, err := headed(in, f)
		if err != nil {
			return out, err
		}
		f.Header = &yes
	}
	s, err := Open(in, f, nil)
	if err != nil {
		return out, err
	}
	defer s.Close()
	began := time.Now()
	guess := []*Guess{}
	var bytes int64
	all := in.Size >= 0 && in.Size <= countAll
	for {
		row, err := s.Next()
		if errors.Is(err, io.EOF) {
			out.Exact = true
			break
		}
		if err != nil {
			return out, err
		}
		out.Lines++
		if row.Bad != "" {
			out.Bad++
		}
		if out.Lines <= guessRows {
			for _, c := range row.Cells {
				bytes += int64(len(c.Text)) + 1
			}
			for i := len(guess); i < len(s.Columns()); i++ {
				guess = append(guess, newGuess(s.Columns()[i]))
				guess[i].Empty = out.Lines > 1
			}
			if row.Bad == "" {
				for i, g := range guess {
					if i < len(row.Cells) {
						g.add(row.Cells[i], row.Native != nil && row.Native[i])
					} else {
						g.Empty = true
					}
				}
			}
			if len(out.Rows) < lookRows {
				out.Rows = append(out.Rows, beginning(row))
			}
		} else if !all || out.Lines%1000 == 0 && time.Since(began) > countTime {
			if in.Size > 0 && f.Kind != XLSX { // from what the rows so far took
				out.Lines = max(out.Lines, in.Size*guessRows/max(bytes, 1))
			}
			break
		}
	}
	for i := len(guess); i < len(s.Columns()); i++ { // a header without rows, or a late name
		guess = append(guess, newGuess(s.Columns()[i]))
		guess[i].Empty = true
	}
	for i := range out.Rows {
		for r := &out.Rows[i]; len(r.Cells) < len(guess) && f.Kind == JSON; {
			r.Cells = append(r.Cells, db.Null())
		}
	}
	var dates, decimal string
	agree := func(have *string, now string) {
		if *have == "" {
			*have = now
		} else if now != "" && *have != now {
			*have = "-"
		}
	}
	unsure := map[string]bool{}
	for _, g := range guess {
		a, b := g.settle(f)
		agree(&dates, a)
		agree(&decimal, b)
		if g.Unsure != nil {
			unsure[g.Unsure.What] = true
		}
		out.Columns = append(out.Columns, *g)
	}
	// What one column proves holds for the file, but not for a column that
	// proves nothing: that one is asked for.
	if f.Dates == "" && dates != "-" && !unsure["dates"] {
		f.Dates = dates
	}
	if f.Decimal == "" && decimal != "-" && !unsure["decimal"] {
		f.Decimal = decimal
	}
	out.Format = f
	return out, nil
}

func headed(in Input, f Format) (bool, error) {
	r, err := openRaw(in, f)
	if err != nil {
		return false, err
	}
	defer r.close()
	first, err := r.next()
	if errors.Is(err, io.EOF) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	rest := []Row{}
	for len(rest) < 200 {
		row, err := r.next()
		if err != nil {
			break // the reading itself will say it
		}
		rest = append(rest, row)
	}
	return header(first, rest), nil
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// beginning shortens what is only shown.
func beginning(r Row) Row {
	out := Row{Line: r.Line, Bad: r.Bad, Cells: make([]db.Cell, len(r.Cells))}
	for i, c := range r.Cells {
		if len(c.Text) > shownMax {
			if l := []rune(c.Text); len(l) > shownMax {
				c = db.Cell{Text: string(l[:shownMax]), Size: len(c.Text)}
			}
		}
		out.Cells[i] = c
	}
	return out
}
