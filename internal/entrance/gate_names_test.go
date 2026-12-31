package entrance_test

import (
	"slices"
	"testing"

	"github.com/nova-desktop/nova/internal/entrance"
	"github.com/nova-desktop/nova/internal/preview/gate"
)

// Web server and gate have to use the same words, or every request is refused.
func TestDOM08_T01_GateNames(t *testing.T) {
	want := []string{gate.CheckPath, gate.FieldSite, gate.FieldMethod, gate.FieldURI, gate.FieldAddress, gate.FieldToken, gate.AnswerTo}
	if !slices.Equal(entrance.GateNames, want) {
		t.Fatalf("%q, the gate has %q", entrance.GateNames, want)
	}
}
