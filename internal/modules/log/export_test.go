package logs

import (
	"context"

	"github.com/nova-desktop/nova/internal/core"
)

// Collect runs the collector once.
func Collect(k *core.Kernel) {
	m, _ := core.Use[*Module](k, "log")
	m.collect(context.Background())
}

// Parse is for the tests of the search text.
var Parse = parse
