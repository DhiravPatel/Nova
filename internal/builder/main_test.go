package builder

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"testing"
	"time"
)

// The test program also plays the roles of `nova`, for the steps and for the
// units of sandbox_linux_test.go.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		if s := os.Getenv("BLD_SLICE"); s != "" {
			slice, borderDir = s, os.Getenv("BLD_DIR")
		}
		var err error
		switch os.Args[1] {
		case StepRole:
			err = Step(os.Args[2:])
		case "bld-border":
			err = PrepareBorder(context.Background())
		case "bld-serve":
			core, _ := strconv.Atoi(os.Getenv("BLD_CORE"))
			port, _ := strconv.Atoi(os.Getenv("BLD_PORT"))
			if os.Getenv("BLD_PAUSE") != "" { // the server is short of memory for 3 seconds of a step
				var from time.Time
				spare = func() int64 {
					if from.IsZero() {
						from = time.Now()
					}
					if time.Since(from) < 3*time.Second {
						return 0
					}
					return 1 << 40
				}
			}
			err = ServeOne(context.Background(), uint32(core), slog.Default(), Options{Narrow: len(os.Args) > 2 && os.Args[2] == "narrow", Port: port})
		default:
			os.Exit(m.Run())
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}
