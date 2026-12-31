package tables

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/db"
)

var (
	pointed   = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d{1,4})?$`)
	comma     = regexp.MustCompile(`^[+-]?(\d+,?\d*|,\d+)([eE][+-]?\d{1,4})?$`)
	byCommas  = regexp.MustCompile(`^[+-]?\d{1,3}(,\d{3})+(\.\d*)?$`)
	byPoints  = regexp.MustCompile(`^[+-]?\d{1,3}(\.\d{3})+(,\d*)?$`)
	bySpaces  = regexp.MustCompile(`^[+-]?\d{1,3}([ \x{a0}\x{202f}']\d{3})+([.,]\d*)?$`)
	dated     = regexp.MustCompile(`^(\d{1,4})([-/. ])(\d{1,2})([-/. ])(\d{1,4})(?:[T ]+(\d{1,2}):(\d{2})(?::(\d{2})([.,]\d{1,9})?)?(?: ?([AaPp])\.?[Mm]\.?)?(?: ?(Z|UTC|[+-]\d{2}(?::?\d{2})?))?)?$`)
	gapInText = strings.NewReplacer(" ", "", "\u00a0", "", "\u202f", "", "'", "")
)

func plainNumber(s string) bool { return pointed.MatchString(s) }
func commaNumber(s string) bool { return comma.MatchString(s) }

// readNumber gives a number with a point, as it is meant if decimal is the
// sign before the fraction.
func readNumber(s, decimal string) (string, bool) {
	if bySpaces.MatchString(s) {
		s = gapInText.Replace(s)
	}
	if decimal == "," {
		switch {
		case byPoints.MatchString(s):
			s = strings.ReplaceAll(s, ".", "")
		case !commaNumber(s):
			return "", false
		}
		s = strings.Replace(s, ",", ".", 1)
	} else if byCommas.MatchString(s) {
		s = strings.ReplaceAll(s, ",", "")
	}
	if !plainNumber(s) {
		return "", false
	}
	return strings.TrimPrefix(s, "+"), true
}

// numberReadings are both ways to read a number; empty if one is impossible.
func numberReadings(s string) (point, commaed string) {
	point, _ = readNumber(s, ".")
	commaed, _ = readNumber(s, ",")
	return
}

type moment struct {
	a, b, c     string // the three numbers as written
	year, m, d  int
	clock, zone string
}

// readDate takes a date apart. order is needed when the year is not in front;
// unsure tells that the result depends on it and it is not known.
func readDate(s, order string) (x moment, unsure, ok bool) {
	p := dated.FindStringSubmatch(s)
	if p == nil || p[2] != p[4] {
		return x, false, false
	}
	x.a, x.b, x.c = p[1], p[3], p[5]
	n := func(s string) int { i, _ := strconv.Atoi(s); return i }
	a, b, c := n(p[1]), n(p[3]), n(p[5])
	switch {
	case len(p[1]) == 4 && len(p[5]) <= 2:
		x.year, x.m, x.d = a, b, c
	case len(p[1]) > 2 || len(p[5]) != 4 && len(p[5]) != 2:
		return x, false, false
	case order == "ymd" && len(p[5]) == 2:
		x.year, x.m, x.d = century(a), b, c
	case order == "dmy":
		x.year, x.m, x.d = c, b, a
	case order == "mdy":
		x.year, x.m, x.d = c, a, b
	default:
		return x, true, true
	}
	if len(p[5]) == 2 && len(p[1]) != 4 && order != "ymd" {
		x.year = century(c)
	}
	if t := time.Date(x.year, time.Month(x.m), x.d, 0, 0, 0, 0, time.UTC); x.year < 1 || t.Day() != x.d || int(t.Month()) != x.m {
		return x, false, false
	}
	if p[6] == "" {
		return x, false, true
	}
	h, min, sec := n(p[6]), n(p[7]), n(p[8])
	if p[10] != "" {
		if h < 1 || h > 12 {
			return x, false, false
		}
		if h %= 12; p[10] == "p" || p[10] == "P" {
			h += 12
		}
	}
	if h > 23 || min > 59 || sec > 60 {
		return x, false, false
	}
	x.clock = fmt.Sprintf("%02d:%02d:%02d", h, min, sec) + strings.Replace(p[9], ",", ".", 1)
	switch x.zone = p[11]; {
	case x.zone == "Z" || x.zone == "UTC":
		x.zone = "+00:00"
	case len(x.zone) == 3:
		x.zone += ":00"
	case len(x.zone) == 5:
		x.zone = x.zone[:3] + ":" + x.zone[3:]
	}
	return x, false, true
}

func century(y int) int {
	if y < 70 {
		return 2000 + y
	}
	return 1900 + y
}

func (x moment) day() string { return fmt.Sprintf("%04d-%02d-%02d", x.year, x.m, x.d) }

func (x moment) String() string {
	if x.clock == "" {
		return x.day()
	}
	return x.day() + " " + x.clock + x.zone
}

// Unsure is a value that means different things to different people. NOVA
// asks and never guesses.
type Unsure struct {
	What     string    `json:"what"` // dates, decimal
	Example  string    `json:"example"`
	Readings []Reading `json:"readings"`
}

// Reading is one meaning: As goes into the format, Value is what comes out.
type Reading struct {
	As    string `json:"as"`
	Value string `json:"value"`
}

func (u *Unsure) Error() string { return "tables: “" + u.Example + "” can be read in several ways" }

// unsureDate returns nil if every order that is possible gives the same day.
func unsureDate(s string) *Unsure {
	u := &Unsure{What: "dates", Example: s, Readings: []Reading{}}
	for _, o := range []string{"dmy", "mdy", "ymd"} {
		if x, _, ok := readDate(s, o); ok && (o != "ymd" || len(x.c) == 2) {
			u.Readings = append(u.Readings, Reading{o, x.String()})
		}
	}
	for _, r := range u.Readings {
		if r.Value != u.Readings[0].Value {
			return u
		}
	}
	return nil
}

func unsureNumber(s string) *Unsure {
	p, c := numberReadings(s)
	if p == "" || c == "" || p == c {
		return nil
	}
	return &Unsure{What: "decimal", Example: s, Readings: []Reading{{".", p}, {",", c}}}
}

// Value turns what stands in a file into what a database takes for a column
// of this class. reason says why that is impossible. The error is an *Unsure
// if the format does not say how to read the value. native values come from a
// format that knows numbers itself.
func Value(c db.Cell, class string, f Format, native bool) (out db.Cell, reason string, err error) {
	if c.Null || c.Binary {
		return c, "", nil
	}
	if f.Kind == CSV {
		c.Text = Unshield(c.Text)
	}
	s := strings.TrimSpace(c.Text)
	switch class {
	case db.Number:
		if native {
			switch s {
			case "true":
				return db.String("1"), "", nil
			case "false":
				return db.String("0"), "", nil
			}
			f.Decimal = "."
		}
		if s == "" {
			return c, "An empty text is no number.", nil
		}
		if f.Decimal == "" {
			if u := unsureNumber(s); u != nil {
				return c, "", u
			}
			p, k := numberReadings(s)
			if p == "" {
				p = k
			}
			if p != "" {
				return db.String(p), "", nil
			}
		} else if n, ok := readNumber(s, f.Decimal); ok {
			return db.String(n), "", nil
		}
		switch strings.ToLower(strings.TrimLeft(s, "+-")) {
		case "nan", "inf", "infinity":
			return db.String(s), "", nil
		}
		return c, short(s) + " is no number.", nil
	case db.Bool:
		switch strings.ToLower(s) {
		case "true", "t", "yes", "y", "on", "1":
			return db.String("true"), "", nil
		case "false", "f", "no", "n", "off", "0":
			return db.String("false"), "", nil
		}
		return c, short(s) + " is neither yes nor no.", nil
	case db.Date, db.Time:
		x, unsure, ok := readDate(s, f.Dates)
		if unsure {
			u := unsureDate(s)
			if u != nil {
				return c, "", u
			}
			if x, _, ok = readDate(s, "dmy"); !ok {
				x, _, ok = readDate(s, "mdy")
			}
		}
		switch {
		case !ok && hasWord(s):
			return db.String(s), "", nil // like 3 April 2026: the database knows months
		case !ok:
			return c, short(s) + " is no date.", nil
		case class == db.Time:
			return db.String(x.String()), "", nil
		case strings.Trim(x.clock, "0:.") != "":
			return c, "The column holds only days, and the time in " + short(s) + " would be lost.", nil
		}
		return db.String(x.day()), "", nil
	case db.JSON:
		if !json.Valid([]byte(s)) {
			return c, short(s) + " is not valid JSON.", nil
		}
	case db.Binary:
		if h, ok := strings.CutPrefix(s, `\x`); ok {
			if b, err := hex.DecodeString(h); err == nil {
				return db.Bytes(b), "", nil
			}
		}
		return db.Bytes([]byte(c.Text)), "", nil
	}
	if strings.IndexByte(c.Text, 0) >= 0 {
		return c, "The text has a sign with the number 0, which databases do not keep.", nil
	}
	return c, "", nil
}

func hasWord(s string) bool {
	n := 0
	for _, r := range s {
		if r|0x20 >= 'a' && r|0x20 <= 'z' {
			if n++; n == 3 {
				return true
			}
		} else {
			n = 0
		}
	}
	return false
}

func short(s string) string {
	if r := []rune(s); len(r) > 40 {
		s = string(r[:39]) + "…"
	}
	return "“" + s + "”"
}

func hexText(c db.Cell) string {
	b, err := c.Raw()
	if err != nil {
		return c.Text
	}
	return `\x` + hex.EncodeToString(b)
}

// Guess is what a column seems to hold.
type Guess struct {
	Name     string
	Class    string
	Whole    bool // numbers without a fraction
	Length   int  // of the longest value, in signs
	Empty    bool // some row has nothing
	Zoned    bool // times that say their zone
	Examples []string
	Unsure   *Unsure

	n                         int
	number, bools, dates, doc bool
	point, comma              bool // still possible
	provenPoint, provenComma  bool
	dmy, mdy, ymd             bool // still possible
	clock, dayFirst           bool // dates whose order has to be known
	numberU, dateU            *Unsure
	zero                      bool
}

func newGuess(name string) *Guess {
	return &Guess{Name: name, Whole: true, Examples: []string{}, number: true, bools: true, dates: true, doc: true, point: true, comma: true, dmy: true, mdy: true, ymd: true}
}

func (g *Guess) add(c db.Cell, native bool) {
	if c.Null {
		g.Empty = true
		return
	}
	g.Length = max(g.Length, len([]rune(c.Text)))
	s := strings.TrimSpace(c.Text)
	if s == "" {
		return
	}
	g.n++
	if len(g.Examples) < 3 {
		x := s
		if r := []rune(s); len(r) > 100 {
			x = string(r[:99]) + "…"
		}
		g.Examples = append(g.Examples, x)
	}
	if g.number {
		p, k := numberReadings(s)
		if native {
			k = p
		}
		if p == "" && k == "" || !native && zeroed(s) {
			g.number = false
		}
		g.point, g.comma = g.point && p != "", g.comma && k != ""
		if !native && g.numberU == nil {
			g.numberU = unsureNumber(s)
		}
		g.provenPoint, g.provenComma = g.provenPoint || p != "" && k == "", g.provenComma || k != "" && p == ""
		if strings.ContainsAny(s, ".,eE") {
			g.Whole = false
		}
	}
	if g.bools {
		switch strings.ToLower(s) {
		case "true", "false", "yes", "no", "t", "f":
		default:
			g.bools = false
		}
	}
	if g.dates {
		x, unsure, ok := readDate(s, "")
		if unsure {
			g.dayFirst = true
			_, _, d := readDate(s, "dmy")
			_, _, m := readDate(s, "mdy")
			y := false
			if len(x.c) == 2 {
				_, _, y = readDate(s, "ymd")
			}
			g.dmy, g.mdy, g.ymd = g.dmy && d, g.mdy && m, g.ymd && y
			ok = d || m || y
			if g.dateU == nil {
				g.dateU = unsureDate(s)
			}
		}
		g.dates = ok
		if ok {
			p := dated.FindStringSubmatch(s)
			g.Zoned = g.Zoned || p[11] != ""
		}
		g.clock = g.clock || strings.Contains(s, ":")
	}
	if g.doc && (s[0] != '{' && s[0] != '[' || !json.Valid([]byte(s))) {
		g.doc = false
	}
}

// zeroed finds numbers that are names, like 00123 or a telephone number: as a
// number they would lose their beginning.
func zeroed(s string) bool {
	return s[0] == '+' || len(s) > 1 && s[0] == '0' && s[1] >= '0' && s[1] <= '9'
}

// settle decides. A column whose values can be read in several ways is marked
// and not decided.
func (g *Guess) settle(f Format) (dates, decimal string) {
	g.Class = db.Text
	switch {
	case g.n == 0:
	case g.bools:
		g.Class = db.Bool
	case g.number && (g.point || g.comma):
		g.Class = db.Number
		if g.point != g.comma {
			if decimal = "."; g.comma {
				decimal = ","
			}
		} else if f.Decimal == "" {
			g.Unsure = g.numberU
		}
	case g.dates && (!g.dayFirst || g.dmy || g.mdy || g.ymd):
		if g.Class = db.Date; g.clock {
			g.Class = db.Time
		}
		if !g.dayFirst {
			break
		}
		switch {
		case g.dmy && !g.mdy && !g.ymd:
			dates = "dmy"
		case g.mdy && !g.dmy && !g.ymd:
			dates = "mdy"
		case g.ymd && !g.dmy && !g.mdy:
			dates = "ymd"
		case f.Dates == "":
			g.Unsure = g.dateU
		}
	case g.doc:
		g.Class = db.JSON
	}
	return dates, decimal
}
