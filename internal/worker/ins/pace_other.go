//go:build !linux

package ins

import (
	"context"
	"time"
)

const isThread = false // the time of one thread is not known

var start = time.Now()

func hold() func() { return func() {} }

// worked counts all time: the search is then slower than it has to be.
func worked() time.Duration { return time.Since(start) }

func ownTable(context.Context) []byte { return nil }
