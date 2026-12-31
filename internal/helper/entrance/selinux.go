package web

import (
	"errors"
	"strconv"
	"strings"
)

// granted reads the first number of an answer of SELinux: one bit for each right.
func granted(s string) (uint64, error) {
	w := strings.Fields(s)
	if len(w) < 5 {
		return 0, errors.New("SELinux gave no answer")
	}
	return strconv.ParseUint(w[0], 16, 32)
}
