package rt

import (
	"cmp"
	"errors"
	"strconv"
	"strings"
)

// Version is major, minor and patch. Early versions (alpha, rc) are never
// installed by NOVA and count as unknown.
type Version [3]int

func ParseVersion(s string) (Version, error) {
	var v Version
	p := strings.Split(strings.TrimPrefix(strings.TrimSpace(s), "v"), ".")
	if len(p) != 3 {
		return v, errors.New("not a full version")
	}
	for i, x := range p {
		n, err := number(x)
		if err != nil {
			return v, err
		}
		v[i] = n
	}
	return v, nil
}

func number(s string) (int, error) {
	if s == "" || len(s) > 6 || strings.Trim(s, "0123456789") != "" {
		return 0, errors.New("not a number")
	}
	return strconv.Atoi(s)
}

func (v Version) String() string {
	return strconv.Itoa(v[0]) + "." + strconv.Itoa(v[1]) + "." + strconv.Itoa(v[2])
}

func (v Version) Compare(o Version) int {
	return cmp.Or(v[0]-o[0], v[1]-o[1], v[2]-o[2])
}

type bound struct {
	op string // >= > <= < = !=
	v  Version
}

// Range is a condition as projects write it: any of the groups, each with all
// of its bounds.
type Range struct {
	groups [][]bound
	// Name is a name of a line such as lts/* that only the catalogue knows.
	Name string
	text string
}

func (r Range) String() string { return r.text }

var errRange = errors.New("this version is written in a way that NOVA does not know")

// partial reads 22, 22.1, 22.x, v22.1.3 and *. n is the number of given parts.
func partial(s string) (v Version, n int, err error) {
	s = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(s), "="), "v")
	if i := strings.IndexAny(s, "-+"); i > 0 {
		return v, 0, errRange
	}
	if s == "" || s == "*" || s == "x" || s == "X" {
		return v, 0, nil
	}
	p := strings.Split(s, ".")
	if len(p) > 3 {
		return v, 0, errRange
	}
	for i, x := range p {
		if x == "x" || x == "X" || x == "*" {
			break
		}
		if v[i], err = number(x); err != nil {
			return v, 0, errRange
		}
		n++
	}
	return v, n, nil
}

// next is the first version after everything that begins with n parts of v.
func next(v Version, n int) Version {
	switch n {
	case 1:
		return Version{v[0] + 1}
	case 2:
		return Version{v[0], v[1] + 1}
	}
	return Version{v[0], v[1], v[2] + 1}
}

func one(op string, s string, python bool) ([]bound, error) {
	v, n, err := partial(s)
	if err != nil || s == "" && op != "" {
		return nil, errRange
	}
	if n == 0 {
		return []bound{{">=", Version{}}}, nil
	}
	switch op {
	case "", "=", "==", "===":
		return []bound{{">=", v}, {"<", next(v, n)}}, nil
	case "!=":
		if n < 3 {
			return nil, errRange
		}
		return []bound{{"!=", v}}, nil
	case ">=", "<":
		return []bound{{op, v}}, nil
	case ">":
		return []bound{{">=", next(v, n)}}, nil
	case "<=":
		return []bound{{"<", next(v, n)}}, nil
	case "~", "~>":
		return []bound{{">=", v}, {"<", next(v, min(n, 2))}}, nil
	case "~=":
		if !python || n < 2 {
			return nil, errRange
		}
		return []bound{{">=", v}, {"<", next(v, n-1)}}, nil
	case "^":
		m := 1
		for m < n && v[m-1] == 0 {
			m++
		}
		return []bound{{">=", v}, {"<", next(v, m)}}, nil
	}
	return nil, errRange
}

func operator(s string) (op, rest string) {
	i := 0
	for i < len(s) && strings.IndexByte("<>=~^!", s[i]) >= 0 {
		i++
	}
	return s[:i], strings.TrimSpace(s[i:])
}

// ParseRange reads what version files, package.json and pyproject.toml hold.
func ParseRange(lang, s string) (Range, error) {
	s = strings.TrimSpace(s)
	r := Range{text: s}
	if len(s) > 200 {
		return r, errRange
	}
	if lang == "node" {
		switch l := strings.ToLower(s); {
		case strings.HasPrefix(l, "lts/"), l == "node", l == "stable", l == "latest", l == "current", l == "lts":
			r.Name = l
			return r, nil
		}
	}
	if lang == "python" {
		s = strings.TrimPrefix(s, "cpython-")
	}
	for g := range strings.SplitSeq(s, "||") {
		var group []bound
		g = strings.TrimSpace(g)
		if a, b, ok := strings.Cut(g, " - "); ok && lang == "node" {
			lo, err1 := one(">=", a, false)
			hi, err2 := one("<=", b, false)
			if err := errors.Join(err1, err2); err != nil {
				return r, errRange
			}
			r.groups = append(r.groups, append(lo, hi...))
			continue
		}
		// ">= 20 < 23" and ">=20,<23": an operator belongs to what follows.
		f := strings.FieldsFunc(g, func(c rune) bool { return c == ' ' || c == ',' || c == '\t' })
		for i := 0; i < len(f); i++ {
			op, rest := operator(f[i])
			if rest == "" && op != "" && i+1 < len(f) {
				i++
				rest = f[i]
			}
			b, err := one(op, rest, lang == "python")
			if err != nil {
				return r, err
			}
			group = append(group, b...)
		}
		if group == nil {
			group = []bound{{">=", Version{}}}
		}
		r.groups = append(r.groups, group)
	}
	return r, nil
}

// Match reports whether a version fits. Named lines need the catalogue.
func (r Range) Match(v Version) bool {
	if r.groups == nil && r.Name == "" {
		return true // nobody has a wish
	}
	for _, g := range r.groups {
		ok := true
		for _, b := range g {
			c := v.Compare(b.v)
			switch b.op {
			case ">=":
				ok = ok && c >= 0
			case "<":
				ok = ok && c < 0
			case "!=":
				ok = ok && c != 0
			}
		}
		if ok {
			return true
		}
	}
	return false
}
