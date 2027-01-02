package ctr

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
)

func TestCTR17_T03_PasswordsInFiles(t *testing.T) {
	k, _, d := atHome(t)
	ops.Handle(k.Worker, "fil.places", func(*ops.Call, struct{}) ([]filapi.Place, error) {
		return []filapi.Place{{Path: "/home/tester", Kind: "home"}, {Path: "/", Kind: "root"}}, nil
	})
	dev := k.As("Developer")
	var l signInsOut
	dev.Do("registries.found", struct{}{}, "", &l)
	if l.Found == nil || len(l.Found) != 0 {
		t.Errorf("%+v", l)
	}
	token := k.Plant("token in a file")
	code := base64.StdEncoding.EncodeToString([]byte("robot:" + token))
	wrong := base64.StdEncoding.EncodeToString([]byte("robot:wrong"))
	const file = "/home/tester/.docker/config.json"
	text := `{"auths":{"https://index.docker.io/v1/":{"auth":"` + code + `"},"ghcr.io":{"auth":"` + wrong + `"},"stored.example":{}, "odd":{"auth":"%%"}},"detachKeys":"ctrl-x"}`
	d.files[file] = text
	d.files["/home/tester/.config/containers/auth.json"] = "no json"
	dev.Do("registries.found", struct{}{}, "", &l)
	if len(l.Found) != 2 || l.Found[0].Address != "docker.io" || l.Found[0].User != "robot" {
		t.Fatalf("%+v", l)
	}
	k.As("Operator").Refused("registries.found", struct{}{}, "", "NO-PERMISSION")
	in := SignInTake{Engine: api.Docker, File: l.Found[1].File, Entry: "ghcr.io", Forget: true}
	dev = dev.Confirmed()
	dev.Refused("registries.take", in, "", "CTR-17-E1")
	if d.files[file] != text {
		t.Error("the file changed although NOVA has no access")
	}
	for _, x := range []SignInTake{{Engine: api.Docker, File: "../../etc/shadow", Entry: "ghcr.io"}, {Engine: api.Docker, File: in.File, Entry: "stored.example"}, {Engine: api.Docker, File: in.File, Entry: "none"}} {
		dev.Refused("registries.take", x, "", "NOT-FOUND")
	}
	in.Entry = l.Found[0].Entry
	var out SignInTaken
	dev.Do("registries.take", in, "", &out)
	if now := d.files[file]; !out.Forgotten || out.Address != "docker.io" || strings.Contains(now, code) || !strings.Contains(now, wrong) || !strings.Contains(now, "detachKeys") {
		t.Errorf("%+v %s", out, now)
	}
	k.NoLeaks()
}
