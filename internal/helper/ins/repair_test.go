package ins

import (
	"testing"

	"github.com/nova-desktop/nova/internal/ops"
)

// The reading half takes no values at all, so nothing can name a file.
func TestRepairCheckTakesNoValues(t *testing.T) {
	for _, in := range []string{`{"path":"/etc/shadow"}`, `{"files":true}`, `{"put":["/usr/bin/nova"]}`, `[]`, `"x"`} {
		var v struct{}
		if ops.Decode([]byte(in), &v) == nil {
			t.Errorf("%s is accepted", in)
		}
	}
}
