//go:build ignore

// Builds internal/modules/iam/data/leaked.bin from lists of passwords in the
// order of their frequency, one per line:
//
//	go run tools/leaked/main.go LIST... > internal/modules/iam/data/leaked.bin
//
// The present file comes from SecLists (MIT licence), Common-Credentials:
// Pwdb_top-1000000.txt and xato-net-10-million-passwords-100000.txt. It holds
// the first 40 bits of the SHA-256 of each lower-case password, sorted: the
// 130000 most frequent with 8 characters or more, and all with 12 or more.
package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"os"
	"slices"
	"strings"
	"unicode/utf8"
)

func main() {
	seen := map[[5]byte]bool{}
	n := 0
	for _, p := range os.Args[1:] {
		f, err := os.Open(p)
		if err != nil {
			panic(err)
		}
		s := bufio.NewScanner(f)
		for s.Scan() {
			w := strings.ToLower(strings.TrimRight(s.Text(), "\r"))
			l := utf8.RuneCountInString(w)
			if l < 8 || (n >= 130000 && l < 12) {
				continue
			}
			h := sha256.Sum256([]byte(w))
			if k := [5]byte(h[:5]); !seen[k] {
				seen[k] = true
				n++
			}
		}
		f.Close()
	}
	all := make([][]byte, 0, len(seen))
	for k := range seen {
		all = append(all, bytes.Clone(k[:]))
	}
	slices.SortFunc(all, bytes.Compare)
	_, _ = os.Stdout.Write(bytes.Join(all, nil))
}
