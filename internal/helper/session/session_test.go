package session

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
)

// As cvtsudoers 1.9.15 writes them on Ubuntu 24.04; test/linux checks the
// shape against the real program.
const rules = `{"User_Specs":[
 {"User_List":[{"username":"root"}],"Host_List":[{"hostname":"ALL"}],"Cmnd_Specs":[{"runasusers":[{"username":"ALL"}],"Commands":[{"command":"ALL"}]}]},
 {"User_List":[{"usergroup":"sudo"}],"Cmnd_Specs":[{"Commands":[{"command":"ALL"}]}]},
 {"User_List":[{"username":"kim"}],"Cmnd_Specs":[{"Options":[{"authenticate":false}],"Commands":[{"command":"/usr/bin/apt"}]}]},
 {"User_List":[{"userid":1005}],"Cmnd_Specs":[{"Commands":[{"command":"ALL"}]}]},
 {"User_List":[{"usergroup":"team"},{"username":"noa","negated":true}],"Cmnd_Specs":[{"Commands":[{"command":"ALL"}]}]}
]}`

func TestPRM02_SudoRights(t *testing.T) {
	for _, c := range []struct {
		name   string
		uid    int
		groups []string
		raw    string
		want   []string
	}{
		{"alex", 1000, []string{"users"}, rules, nil},
		{"robin", 1001, []string{"sudo"}, rules, []string{"sudo"}},
		{"kim", 1002, nil, rules, []string{"sudo-without-password"}},
		{"byid", 1005, nil, rules, []string{"sudo"}},
		{"sam", 1006, []string{"team"}, rules, []string{"sudo"}},
		{"noa", 1007, []string{"team"}, rules, nil},
		{"alex", 1000, nil, `{"User_Specs":[{"User_List":[{"netgroup":"x"}],"Cmnd_Specs":[]}]}`, []string{"sudo"}},
		{"alex", 1000, nil, `{"User_Specs":[{"User_List":[{"username":"ALL"}],"Cmnd_Specs":[]}]}`, []string{"sudo"}},
		{"alex", 1000, nil, `not json`, []string{"unknown"}},
		{"alex", 1000, nil, ``, nil}, // no sudo here
	} {
		if got := sudoRights([]byte(c.raw), accounts.Account{Name: c.name, UID: c.uid, GID: c.uid}, c.groups); !slices.Equal(got, c.want) {
			t.Errorf("%s %v: got %v, wanted %v", c.name, c.groups, got, c.want)
		}
	}
}

func TestUnit(t *testing.T) {
	for in, want := range map[string]string{"robin": "nova-worker@robin.socket", "a-b.c_d": `nova-worker@a\x2db.c_d.socket`, "../x": `nova-worker@\x2e.-x.socket`} {
		if got := Unit(in); got != want {
			t.Errorf("%s: %s, wanted %s", in, got, want)
		}
	}
}

func TestPRM02_TheHelperLooksItself(t *testing.T) {
	started := []string{}
	h := helper{
		sys: accounts.Reader{FS: fstest.MapFS{
			"etc/passwd": {Data: []byte("root:x:0:0::/root:/bin/bash\nwww:x:33:33::/:/bin/bash\nrobin:x:1000:1000::/home/robin:/bin/bash\nbot:x:1001:1001::/:/usr/sbin/nologin\n")},
			"etc/group":  {Data: []byte("docker:x:110:robin\n")},
		}},
		start: func(_ context.Context, u string) error { started = append(started, u); return nil },
		rules: func(context.Context) ([]byte, error) { return []byte(rules), nil },
	}
	call := &ops.Call{Context: context.Background(), Log: slog.New(slog.DiscardHandler)}
	for name, code := range map[string]string{"root": "PRM-02-E2", "www": "PRM-02-E2", "bot": "INVALID", "nobody-here": "INVALID", "robin.service --now": "INVALID", "../../etc": "INVALID", "": "INVALID"} {
		if _, err := h.startWorker(call, core.StartWorker{Account: name}); fault.From(err).Code != code {
			t.Errorf("%q: %v, wanted %s", name, err, code)
		}
	}
	if len(started) != 0 {
		t.Fatal(started)
	}
	out, err := h.startWorker(call, core.StartWorker{Account: "robin"})
	if err != nil || !slices.Equal(out.FullControl, []string{"group:docker"}) || !slices.Equal(started, []string{"nova-worker@robin.socket"}) {
		t.Fatal(out, err, started)
	}
	// Rules that cannot be read do not make an account harmless.
	h.rules = func(context.Context) ([]byte, error) { return nil, errors.New("broken") }
	if out, err = h.startWorker(call, core.StartWorker{Account: "robin"}); err != nil || !slices.Contains(out.FullControl, "unknown") {
		t.Fatal(out, err)
	}
	h.start = func(context.Context, string) error { return errors.New("no unit") }
	if _, err = h.startWorker(call, core.StartWorker{Account: "robin"}); err == nil {
		t.Fatal("a failed start is hidden")
	}
}
