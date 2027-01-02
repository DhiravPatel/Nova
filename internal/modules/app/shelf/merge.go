package shelf

import "strings"

// Conflict is a place where the person and the new version changed the same
// lines in different ways (APP-03).
type Conflict struct {
	// Line is where it begins in the merged text, counted from 1.
	Line   int      `json:"line"`
	Base   []string `json:"base"`
	Mine   []string `json:"mine"`
	Theirs []string `json:"theirs"`
}

// Merge carries the changes from base to mine over to theirs, line by line. In
// a conflict the merged text has the lines of theirs; the person decides.
func Merge(base, mine, theirs string) (string, []Conflict) {
	conflicts := []Conflict{}
	if mine == base {
		return theirs, conflicts
	}
	if theirs == base || theirs == mine {
		return mine, conflicts
	}
	b, m, t := lines(base), lines(mine), lines(theirs)
	inMine, inTheirs := pairs(b, m), pairs(b, t)
	out := []string{}
	i, j, k := 0, 0, 0
	for i < len(b) || j < len(m) || k < len(t) {
		// Lines that are the same everywhere.
		for i < len(b) && inMine[i] == j && inTheirs[i] == k {
			out = append(out, b[i])
			i, j, k = i+1, j+1, k+1
		}
		// The next line that both have kept ends the changed part.
		e := i
		for e < len(b) && (inMine[e] < j || inTheirs[e] < k) {
			e++
		}
		mEnd, tEnd := len(m), len(t)
		if e < len(b) {
			mEnd, tEnd = inMine[e], inTheirs[e]
		}
		x, y, z := b[i:e], m[j:mEnd], t[k:tEnd]
		switch {
		case same(y, x):
			out = append(out, z...)
		case same(z, x), same(y, z):
			out = append(out, y...)
		default:
			conflicts = append(conflicts, Conflict{len(out) + 1, clone(x), clone(y), clone(z)})
			out = append(out, z...)
		}
		i, j, k = e, mEnd, tEnd
	}
	return strings.Join(out, "\n") + "\n", conflicts
}

func clone(l []string) []string { return append([]string{}, l...) }

func lines(s string) []string {
	s = strings.TrimSuffix(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

func same(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// pairs tells for each line of a where it is in b, or -1, by their longest
// common part. Files of the store are small (MaxFile).
func pairs(a, b []string) []int {
	n := make([][]int32, len(a)+1)
	for i := range n {
		n[i] = make([]int32, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				n[i][j] = n[i+1][j+1] + 1
			} else {
				n[i][j] = max(n[i+1][j], n[i][j+1])
			}
		}
	}
	out := make([]int, len(a))
	i, j := 0, 0
	for ; i < len(a); i++ {
		out[i] = -1
		for j < len(b) && a[i] != b[j] && n[i+1][j] < n[i][j] {
			j++
		}
		if j < len(b) && a[i] == b[j] {
			out[i] = j
			j++
		}
	}
	return out
}
