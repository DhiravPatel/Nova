package judge

import "strings"

// Near suggests the known name that was probably meant: "email" for "emial".
func Near(name string, known []string) (string, bool) {
	a := []rune(strings.ToLower(name))
	if len(a) < 3 || len(a) > 64 {
		return "", false
	}
	best, found := min(len(a)/3, 3)+1, ""
	for _, k := range known {
		if len(k) > 256 {
			continue
		}
		b := []rune(strings.ToLower(k))
		if d := len(a) - len(b); k == name || d >= best || -d >= best {
			continue
		}
		if d := distance(a, b); d < best {
			best, found = d, k
		}
	}
	return found, found != ""
}

// distance counts letters that are missing, wrong, too many or swapped.
func distance(a, b []rune) int {
	older, prev, row := make([]int, len(b)+1), make([]int, len(b)+1), make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		row[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			row[j] = min(prev[j]+1, row[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				row[j] = min(row[j], older[j-2]+1)
			}
		}
		older, prev, row = prev, row, older
	}
	return prev[len(b)]
}
