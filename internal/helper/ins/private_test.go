package ins

import (
	"context"
	"slices"
	"testing"

	"github.com/nova-desktop/nova/internal/ops"
)

func TestINS10_OnlyOneFixedService(t *testing.T) {
	for _, in := range []string{`{"on":true,"unit":"ssh.service"}`, `{"on":"true"}`, `{"on":1}`, `{"card":"eth0"}`, `["--now"]`, `"on"`} {
		var v PrivateIn
		if ops.Decode([]byte(in), &v) == nil {
			t.Errorf("%s is accepted", in)
		}
	}
	old := systemctl
	defer func() { systemctl = old }()
	var got [][]string
	systemctl = func(_ context.Context, a ...string) (string, error) { got = append(got, a); return "", nil }
	_ = private(t.Context(), PrivateIn{On: true})
	_ = private(t.Context(), PrivateIn{})
	if len(got) != 2 || !slices.Equal(got[0], []string{"enable", "--now", "nova-private.service"}) || !slices.Equal(got[1], []string{"disable", "--now", "nova-private.service"}) {
		t.Error(got)
	}
}
