package broker

import (
	"os/exec"
	"testing"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/modules/net/chain"
)

// A container of its own network sees its neighbours by name, and a network
// without a way out is recognised. Nothing outside the machine is asked.
func TestRealNET02_T03_FromAContainer(t *testing.T) {
	c := real(t)
	for _, n := range []string{"ctr-test-way", "ctr-test-shut"} {
		_ = exec.Command("/usr/bin/docker", "network", "rm", n).Run()
	}
	dockerSays(t, "network", "create", "ctr-test-way")
	dockerSays(t, "network", "create", "--internal", "ctr-test-shut")
	t.Cleanup(func() { _ = exec.Command("/usr/bin/docker", "network", "rm", "ctr-test-way", "ctr-test-shut").Run() })
	run(t, "way-b", "--network", "ctr-test-way", "--network-alias", "shop", "busybox", "httpd", "-f", "-p", "8080")
	a := run(t, "way-a", "--network", "ctr-test-way", "busybox", "sleep", "600")
	shut := run(t, "way-c", "--network", "ctr-test-shut", "busybox", "sleep", "600")
	host := run(t, "way-d", "--network", "host", "busybox", "sleep", "600")
	ask := func(r api.Ref, h string, port int) api.NetWayOut {
		t.Helper()
		return must[api.NetWayOut](c, api.OpNetworkWay, api.NetWayIn{From: r, Test: chain.In{Host: h, Port: port, Speak: "web"}})
	}
	if o := ask(a, "shop", 8080); !o.Result.Works() || o.Inner || len(o.Networks) != 1 {
		t.Errorf("%+v", o)
	}
	if o := ask(a, "shop", 9); o.Result.Works() || o.Result.Cause().Why != chain.Refused {
		t.Errorf("%+v", o)
	}
	if o := ask(shut, "shop", 8080); o.Result.Works() || o.Result.Cause().Step != chain.Name || !o.Inner {
		t.Errorf("%+v", o)
	}
	if o := ask(host, "shop", 8080); !o.Shared {
		t.Errorf("%+v", o)
	}
	for _, h := range []string{"169.254.169.254", "-c", "a b", "::ffff:169.254.169.254"} {
		if _, err := do[any](c, api.OpNetworkWay, api.NetWayIn{From: a, Test: chain.In{Host: h, Port: 80, Speak: "web"}}); err == nil {
			t.Errorf("%q was tested", h)
		}
	}
	if s := dockerSays(t, "ps", "-aq", "--filter", "network=container:"+a.ID); s != "" {
		t.Errorf("a tool was left behind: %s", s)
	}
}
