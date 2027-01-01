package weak

import (
	"cmp"
	"regexp"
	"strconv"
	"strings"
)

// Ecosystems as the source of the weaknesses names them.
const (
	NPM  = "npm"
	PyPI = "PyPI"
)

// Compare orders two versions of a package. A text that is no version comes
// before all others, so it never counts as corrected.
func Compare(eco, a, b string) int {
	if eco == PyPI {
		return comparePython(a, b)
	}
	return compareNode(a, b)
}

func part(a, b string) int {
	x, ex := strconv.Atoi(a)
	y, ey := strconv.Atoi(b)
	switch {
	case ex == nil && ey == nil:
		return cmp.Compare(x, y)
	case ex == nil:
		return -1
	case ey == nil:
		return 1
	}
	return strings.Compare(a, b)
}

func compareNode(a, b string) int {
	split := func(s string) ([]string, []string, bool) {
		s, _, _ = strings.Cut(strings.TrimPrefix(strings.TrimSpace(s), "v"), "+")
		n, pre, has := strings.Cut(s, "-")
		p := strings.Split(n, ".")
		for _, x := range p {
			if _, err := strconv.Atoi(x); err != nil {
				return nil, nil, false
			}
		}
		if !has {
			return p, nil, true
		}
		return p, strings.Split(pre, "."), true
	}
	n, p, ok := split(a)
	m, q, ok2 := split(b)
	if !ok || !ok2 {
		return cmp.Compare(b2i(ok), b2i(ok2))
	}
	if c := numbers(n, m); c != 0 {
		return c
	}
	switch { // 1.0.0-rc.1 comes before 1.0.0
	case p == nil && q == nil:
		return 0
	case p == nil:
		return 1
	case q == nil:
		return -1
	}
	for i := range min(len(p), len(q)) {
		if c := part(p[i], q[i]); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(p), len(q))
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func numbers(a, b []string) int {
	for i := range max(len(a), len(b)) {
		x, y := 0, 0
		if i < len(a) {
			x, _ = strconv.Atoi(a[i])
		}
		if i < len(b) {
			y, _ = strconv.Atoi(b[i])
		}
		if x != y {
			return cmp.Compare(x, y)
		}
	}
	return 0
}

// pep is the form of versions of Python packages (PEP 440).
var pep = regexp.MustCompile(`^v?(?:(\d+)!)?(\d+(?:\.\d+)*)(?:[-_.]?(alpha|a|beta|b|preview|pre|c|rc)[-_.]?(\d*))?(?:-(\d+)|[-_.]?(post|rev|r)[-_.]?(\d*))?(?:[-_.]?(dev)[-_.]?(\d*))?(?:\+[a-z0-9]+(?:[-_.][a-z0-9]+)*)?$`)

func comparePython(a, b string) int {
	type v struct {
		epoch, kind, pre, post, dev int
		n                           []string
	}
	read := func(s string) (o v, ok bool) {
		m := pep.FindStringSubmatch(strings.ToLower(strings.TrimSpace(s)))
		if m == nil {
			return o, false
		}
		num := func(s string) int { i, _ := strconv.Atoi(s); return i }
		const final = 1 << 30
		o = v{epoch: num(m[1]), n: strings.Split(m[2], "."), kind: 4, post: -1, dev: final}
		switch m[3] {
		case "a", "alpha":
			o.kind, o.pre = 1, num(m[4])
		case "b", "beta":
			o.kind, o.pre = 2, num(m[4])
		case "c", "rc", "pre", "preview":
			o.kind, o.pre = 3, num(m[4])
		}
		if m[5] != "" {
			o.post = num(m[5])
		} else if m[6] != "" {
			o.post = num(m[7])
		}
		if m[8] != "" {
			o.dev = num(m[9])
			if o.kind == 4 && o.post < 0 {
				o.kind = 0 // 1.0.dev1 comes before 1.0a1
			}
		}
		return o, true
	}
	x, ok := read(a)
	y, ok2 := read(b)
	if !ok || !ok2 {
		return cmp.Compare(b2i(ok), b2i(ok2))
	}
	return cmp.Or(cmp.Compare(x.epoch, y.epoch), numbers(x.n, y.n), cmp.Compare(x.kind, y.kind), cmp.Compare(x.pre, y.pre), cmp.Compare(x.post, y.post), cmp.Compare(x.dev, y.dev))
}
