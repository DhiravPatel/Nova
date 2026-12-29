package prj_test

import (
	"net"
	"os"
	"strconv"
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	helperprv "github.com/nova-desktop/nova/internal/helper/prv"
	"github.com/nova-desktop/nova/internal/modules/prj"
	. "github.com/nova-desktop/nova/internal/modules/prj/prjtest"
	"github.com/nova-desktop/nova/internal/modules/prv"
	workerprv "github.com/nova-desktop/nova/internal/worker/prv"
)

// PRJ-14 and PRV together: the previews know whose port it is, and a taken port
// is exchanged for the one that they suggest.
func TestPRJ14_WithPreviews(t *testing.T) {
	const gate = 3007 // inside of the range for projects, on purpose
	t.Setenv("NOVA_PREVIEW_PORT", strconv.Itoa(gate))
	b := start(t, Options{Also: []func(*core.Kernel) error{prv.Register}})
	workerprv.Register(b.Worker)
	helperprv.Register(b.Helper)
	one, two := b.static("one"), b.static("two")
	first := b.get(one).Ports[0].Port
	type port struct {
		Port    int
		Project *struct{ ID, Name string }
		Own     bool
		Closed  string
	}
	seen := func(who interface {
		Do(string, any, string, any)
	}, n int) *port {
		var l struct{ Ports []port }
		who.Do("ports.list", M{"show": "all"}, "", &l)
		for i := range l.Ports {
			if l.Ports[i].Port == n {
				return &l.Ports[i]
			}
		}
		return nil
	}
	if p := seen(b.Dev, first); p == nil || p.Project == nil || p.Project.ID != one || p.Project.Name != "one" || !p.Own || p.Closed != "" {
		t.Fatalf("%+v", p)
	}
	// The port of the second project is taken while it does not run.
	b.Dev.Do("projects.stop", M{"project": two, "name": "two"}, "two", nil)
	mine := b.get(two).Ports[0].Port
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(mine))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	j := b.Job(b.Dev, "projects.start", M{"project": two}, "")
	if j.Error == nil || j.Error.Code != "PRJ-04-E1" {
		t.Fatalf("%+v", j)
	}
	var h struct {
		State   string
		Suggest int
		Setter  bool
		Holder  *struct{ ID int }
	}
	b.Dev.Do("ports.holder", M{"port": mine, "project": two}, "", &h)
	if h.State != "held" || !h.Setter || h.Holder == nil || h.Holder.ID != os.Getpid() || h.Suggest == first || h.Suggest == gate || h.Suggest == 0 {
		t.Fatalf("%+v", h)
	}
	if _, err := b.Dev.Try("ports.move", M{"project": two, "from": mine, "to": gate}, ""); err == nil {
		t.Fatal("NOVA's own port was given away")
	}
	if _, err := b.Dev.Try("projects.ports.set", M{"project": two, "part": "web", "port": gate}, ""); err == nil {
		t.Fatal("NOVA's own port was given away")
	}
	b.Dev.Do("ports.move", M{"project": two, "from": mine, "to": h.Suggest}, "", nil)
	if j := b.Job(b.Dev, "projects.start", M{"project": two}, ""); j.State != "succeeded" {
		t.Fatalf("%+v", j.Error)
	}
	if p := seen(b.Dev, h.Suggest); p == nil || p.Project == nil || p.Project.ID != two {
		t.Fatalf("%+v", p)
	}
	var v prj.View
	b.Dev.Do("projects.get", M{"project": two}, "", &v)
	if v.State != "running" {
		t.Fatal(v.State)
	}
	// Somebody without access to a project does not learn its name.
	if _, err := b.Records.Exec(t.Context(), `UPDATE prj_projects SET account='somebody', person='x' WHERE id=?`, one); err != nil {
		t.Fatal(err)
	}
	b.Dev.Do("projects.edit", M{"project": two, "autoStart": true}, "", nil) // reads the records again
	if p := seen(b.Dev, first); p == nil || p.Project != nil {
		t.Fatalf("%+v", p)
	}
}
