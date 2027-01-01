package upd

import (
	"testing"

	"github.com/nova-desktop/nova/internal/ops"
)

func TestRestartOnlyFourParts(t *testing.T) {
	for part, unit := range onDemand {
		if u, err := (RestartIn{part}).unit(); err != nil || u != unit {
			t.Errorf("%s: %s %v", part, u, err)
		}
	}
	for _, p := range []string{"", "core", "web", "helper", "ssh", "nova-broker.service", "broker.service", "broker ssh", "--all", "../broker", "BROKER", "broker\n", "*"} {
		if u, err := (RestartIn{p}).unit(); err == nil {
			t.Errorf("%q restarts %s", p, u)
		}
	}
	var in RestartIn
	for _, raw := range []string{`{"part":"broker","unit":"ssh.service"}`, `{"part":["broker"]}`, `"broker"`} {
		if ops.Decode([]byte(raw), &in) == nil {
			t.Errorf("%s is accepted", raw)
		}
	}
}
