package judge

import "github.com/nova-desktop/nova/internal/db"

// cond decides whether a condition depends on the row that is changed. A
// condition that does not is no condition: it takes all rows or none. That is
// asked instead of "is it always true", so 1=1, 'a'='a', NOT false, :x and
// random() < 2 need no calculation. Conditions that name a column and are true
// all the same (id > -1, id IS NULL OR id IS NOT NULL) are not found; for those
// the rows are counted before.
type cond struct {
	s    *Statement
	mine map[string]bool // how the changed tables are called
	any  bool            // columns of other tables count as well
}

// mood is what would let all rows through.
type mood uint8

const (
	holds  mood = iota // the condition is true
	fails              // it is false, inside of NOT
	either             // inside of a comparison
)

// free tells whether the condition between lo and hi may let every row through
// without looking at it.
func (c *cond) free(lo, hi int, m mood) bool {
	some, all := false, true
	cases := 0
	from := lo
	for i := lo; i <= hi; i = c.s.skip(i) {
		if i < hi {
			if c.joint(i, &cases) != jOr {
				continue
			}
		}
		f := c.both(from, i, m)
		some, all = some || f, all && f
		from = i + 1
	}
	if m == fails {
		return all
	}
	return some
}

// both is a chain of AND.
func (c *cond) both(lo, hi int, m mood) bool {
	some, all := false, true
	cases, between := 0, false
	from := lo
	for i := lo; i <= hi; i = c.s.skip(i) {
		if i < hi {
			j := c.joint(i, &cases)
			if j == jBetween {
				between = true
			}
			if j != jAnd {
				continue
			}
			if between { // the AND of BETWEEN 1 AND 5
				between = false
				continue
			}
		}
		f := c.one(from, i, m)
		some, all = some || f, all && f
		from = i + 1
	}
	if m == holds {
		return all
	}
	return some
}

type joint uint8

const (
	jNone joint = iota
	jOr
	jAnd
	jBetween
)

// joint tells what the token joins. Inside of CASE nothing is joined.
func (c *cond) joint(i int, cases *int) joint {
	t, found := c.s.toks[i], jNone
	switch t.class {
	case tSign:
		if c.s.mysql() && t.is("||") {
			found = jOr
		} else if c.s.mysql() && t.is("&&") {
			found = jAnd
		}
	case tWord:
		switch t.a {
		case 'c':
			if c.s.word(i, "case") {
				*cases++
			}
		case 'e':
			if c.s.word(i, "end") && *cases > 0 {
				*cases--
			}
		case 'o', 'x':
			if c.s.word(i, "or", "xor") {
				found = jOr
			}
		case 'a':
			if c.s.word(i, "and") {
				found = jAnd
			}
		case 'b':
			if c.s.word(i, "between") {
				found = jBetween
			}
		}
	}
	if *cases > 0 {
		return jNone
	}
	return found
}

// one is a part without AND and OR.
func (c *cond) one(lo, hi int, m mood) bool {
	for {
		if c.s.word(lo, "not") || c.s.sign(lo, "!") {
			lo++
			switch m {
			case holds:
				m = fails
			case fails:
				m = holds
			}
			continue
		}
		if lo < hi && c.s.sign(lo, "(") && c.s.skip(lo) == hi && !c.query(lo) {
			return c.free(lo+1, hi-1, m)
		}
		break
	}
	return c.same(lo, hi) || c.value(lo, hi)
}

// same finds x = x and x LIKE '%'.
func (c *cond) same(lo, hi int) bool {
	s := c.s
	for i := lo; i < hi; i = s.skip(i) {
		t := s.at(i)
		if t.class == tWord && (s.low(t) == "like" || s.low(t) == "ilike" || s.low(t) == "glob") && i+2 == hi && s.at(i+1).class == tText {
			raw := s.raw(i+1, i+2)
			return raw == "'%'" || raw == "'%%'" || raw == "'*'"
		}
		if t.class != tSign || t.a != '=' && t.a != '<' && t.a != '>' && t.a != '!' {
			continue
		}
		a, b := [2]int{lo, i}, [2]int{i + 1, hi}
		for _, side := range []*[2]int{&a, &b} {
			for side[0] < side[1] && s.sign(side[0], "(") && s.skip(side[0]) == side[1] {
				side[0]++
				side[1]--
			}
		}
		if a[1]-a[0] != b[1]-b[0] {
			return false
		}
		for n := 0; n < a[1]-a[0]; n++ {
			x, y := s.at(a[0]+n), s.at(b[0]+n)
			if x.class != y.class || s.low(x) != s.low(y) || x.class != tWord && s.raw(a[0]+n, a[0]+n+1) != s.raw(b[0]+n, b[0]+n+1) {
				return false
			}
		}
		return true
	}
	return false
}

// query tells whether the bracket at i holds a query.
func (c *cond) query(i int) bool {
	return c.s.word(i+1, "select", "with", "values", "table")
}

// value tells whether nothing between lo and hi names a column of the row.
func (c *cond) value(lo, hi int) bool {
	s := c.s
	for i := lo; i < hi; {
		if s.sign(i, "(") || s.sign(i, "[") {
			if c.query(i) {
				if c.mentions(i, s.skip(i)) {
					return false
				}
			} else if !c.free(i+1, s.skip(i)-1, either) {
				return false
			}
			i = s.skip(i)
			continue
		}
		t := s.at(i)
		if t.class != tWord && t.class != tName && t.class != tDouble && t.class != tOdd {
			i++
			continue
		}
		if s.word(i, "as") { // CAST(1 AS big int): up to the bracket only a type
			for i++; s.at(i).class == tWord || s.at(i).class == tName; i++ {
			}
			continue
		}
		first := i
		for i++; s.sign(i, ".") && i+1 < hi; i += 2 {
		}
		switch {
		case s.sign(i, "(") && !noName(s.kind, s.low(t)): // a function
		case s.sign(first-1, "::"), s.word(first-1, "collate", "using", "is"): // a type, IS JSON
		case s.sign(i, "=>"), s.sign(i, ":="): // the name of an argument
		case s.word(i, "with", "without", "varying", "precision"): // timestamp with time zone '…'
		case s.sign(first-1, "(") && s.word(first-2, "extract", "timestampdiff", "timestampadd"): // a unit
		case s.sign(first-1, ",") && s.mysql() && t.class == tWord && converted[s.low(t)], s.word(first-1, "signed", "unsigned"): // CONVERT(1, signed)
		case s.sign(first-1, "."): // a field of what stands before
		case i-first > 1:
			if c.any || c.mine[lower(s.unquote(i-3))] {
				return false
			}
		case t.class == tDouble: // a text for MySQL
		case t.class == tWord && (noName(s.kind, s.low(t)) || s.at(i).class == tText || s.word(first-2, "interval")):
		case s.word(first, "time") && s.word(first-1, "at", "with", "without"):
		default:
			return false
		}
	}
	return true
}

// mentions tells whether a query inside of the condition speaks of the changed
// row, which it can only be seen to do by the name of the table. If the query
// has a table of the same name itself, it may mean that one.
func (c *cond) mentions(lo, hi int) bool {
	s, found := c.s, false
	for i := lo; i < hi; i++ {
		t := s.at(i)
		if t.class != tWord && t.class != tName && t.class != tDouble && !(t.class == tText && s.kind == db.SQLite) {
			continue
		}
		low := s.low(t)
		if t.class != tWord {
			low = lower(s.unquote(i))
		}
		if !c.mine[low] {
			continue
		}
		if s.sign(i+1, ".") {
			found = true
		} else if c.query(lo) {
			return false
		}
	}
	return found
}
