// Helpcodes collects every error number of NOVA with its words from the code,
// so that the help explains exactly the numbers of this version (HLP-06).
//
//	go run ./tools/helpcodes            # writes internal/modules/hlp/data/codes.json
//	go run ./tools/helpcodes -check     # only compares
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/nova-desktop/nova/internal/modules/hlp/codes"
)

func main() {
	check := flag.Bool("check", false, "only compare")
	root := flag.String("root", ".", "folder of the repository")
	flag.Parse()
	now, err := codes.Collect(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	file := filepath.Join(*root, codes.File)
	if *check {
		if old, err := os.ReadFile(file); err != nil || !bytes.Equal(old, now) {
			fmt.Fprintln(os.Stderr, "The error numbers of the help are out of date: go run ./tools/helpcodes")
			os.Exit(1)
		}
		return
	}
	if err := os.WriteFile(file, now, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
