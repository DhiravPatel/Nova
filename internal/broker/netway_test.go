package broker

import (
	"testing"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/modules/net/chain"
)

func TestNET02_T06_UnfittingTargets(t *testing.T) {
	f := newFake(t)
	c := serve(t, f.b)
	for _, in := range []chain.In{{Host: "", Port: 80}, {Host: "-oProxyCommand=x", Port: 80, Speak: "web"}, {Host: "a.example;id", Port: 80, Speak: "web"}, {Host: "a.example", Port: 0, Speak: "web"}, {Host: "a.example", Port: 80, Speak: "shell"}} {
		if _, err := do[any](c, api.OpNetworkWay, api.NetWayIn{From: ref("a", "web"), Test: in}); err == nil {
			t.Errorf("%+v was accepted", in)
		}
	}
	ok := chain.In{Host: "a.example", Port: 80, Speak: "web"}
	refused(c, api.OpNetworkWay, api.NetWayIn{From: ref("a", "other"), Test: ok}, "CTR-RENAMED")
	if p := f.posts(); len(p) != 0 {
		t.Errorf("%q", p)
	}
}
