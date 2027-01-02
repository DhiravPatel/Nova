// Command release builds and signs what a version consists of. It is run by
// people and by the build machine, never on a server:
//
//	go run ./tools/release package -version 0.1.0 -arch amd64,arm64 -out dist
//	go run ./tools/release keygen -out /media/keys
//	go run ./tools/release sign -kind versions -key FILE -in draft.json -packages dist -out versions.json
//	go run ./tools/release plan
//	go run ./tools/release interface -version 1.0.0 -keep
package main

import (
	"fmt"
	"os"
)

func main() {
	run := map[string]func([]string) error{"package": pack, "keygen": keygen, "sign": sign, "plan": printPlan, "interface": keepInterface, "nfpm": nfpmVersion}
	if len(os.Args) < 2 || run[os.Args[1]] == nil {
		fmt.Fprintln(os.Stderr, "usage: release package|keygen|sign|plan|interface [options]")
		os.Exit(2)
	}
	if err := run[os.Args[1]](os.Args[2:]); err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}
