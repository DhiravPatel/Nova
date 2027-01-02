package mon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	wsto "github.com/nova-desktop/nova/internal/worker/sto"
)

type plotsOf map[string]string // project: folder

func (p plotsOf) Below(string) map[string]core.Object {
	out := map[string]core.Object{}
	for id, dir := range p {
		out[dir] = core.Object{Kind: "project", ID: id, Name: strings.ToUpper(id), Project: id}
	}
	return out
}
func (p plotsOf) Account(string) string { return coretest.Account }

// The folder of each project is counted once a day, and a person sees only
// the numbers of their own projects.
func TestMON08_SpaceOfProjects(t *testing.T) {
	w := newWorld(t)
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	wsto.NewFor(wsto.Name(home)).Register(w.Worker)
	fill := func(project string, n int) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(home, project), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, project, "data"), make([]byte, n<<20), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fill("a", 3)
	fill("b", 1)
	all := plotsOf{"a": filepath.Join(home, "a"), "b": filepath.Join(home, "b")}
	w.Provide("prj.where", all)
	table := func(who interface {
		Try(action string, in any, name string) (json.RawMessage, error)
	}) map[string]UseOf {
		t.Helper()
		raw, err := who.Try("mon.use", useIn{}, "")
		if err != nil {
			t.Fatal(err)
		}
		var o struct {
			List []struct {
				UseOf
				Disk     *float64 `json:"disk"`
				DiskMore *float64 `json:"diskMore"`
			} `json:"list"`
		}
		if err := json.Unmarshal(raw, &o); err != nil {
			t.Fatal(err)
		}
		out := map[string]UseOf{}
		for _, u := range o.List {
			u.UseOf.Disk, u.UseOf.DiskMore = unknownValue, unknownValue
			if u.Disk != nil {
				u.UseOf.Disk = Maybe(*u.Disk)
			}
			if u.DiskMore != nil {
				u.UseOf.DiskMore = Maybe(*u.DiskMore)
			}
			out[u.Kind+u.ID] = u.UseOf
		}
		return out
	}
	mega := func(v Maybe) int { return int((float64(v) + 1<<19) / (1 << 20)) }
	if l := table(w.As("Viewer")); len(l) != 0 {
		t.Fatalf("%+v", l)
	}

	// Projects that used no processor are in the table because of their space.
	w.m.countDue(context.Background())
	l := table(w.As("Viewer"))
	if mega(l["projecta"].Disk) != 3 || mega(l["projectb"].Disk) != 1 || !l["projecta"].DiskMore.IsZero() || l["projecta"].DiskAt == "" || l["projecta"].Name != "A" {
		t.Fatalf("%+v", l)
	}
	// Somebody who may not see b gets it only as part of a sum.
	l = table(w.Person(except("b")))
	if _, ok := l["projectb"]; ok || mega(l["others"].Disk) != 1 {
		t.Fatalf("%+v", l)
	}

	// Not twice on one day, and what came on is known after the period.
	fill("a", 5)
	w.now = w.now.Add(time.Hour)
	w.m.countDue(context.Background())
	if l = table(w.As("Viewer")); mega(l["projecta"].Disk) != 3 {
		t.Fatalf("%+v", l)
	}
	w.now = w.now.Add(8 * 24 * time.Hour)
	w.m.countDue(context.Background())
	if l = table(w.As("Viewer")); mega(l["projecta"].Disk) != 5 || mega(l["projecta"].DiskMore) != 2 {
		t.Fatalf("%+v", l)
	}

	// By hand, one at a time, and only the projects of this person.
	fill("a", 7)
	fill("b", 4)
	w.m.spacing.Lock()
	w.As("Viewer").Refused("mon.space.count", struct{}{}, "", "MON-COUNTING")
	w.m.spacing.Unlock()
	w.As("Guest").Refused("mon.space.count", struct{}{}, "", "NO-PERMISSION")
	var j core.JobInfo
	w.Person(except("b")).Do("mon.space.count", struct{}{}, "", &j)
	if j = w.WaitJob(j.ID); j.State != "succeeded" {
		t.Fatalf("%+v", j)
	}
	if l = table(w.As("Viewer")); mega(l["projecta"].Disk) != 7 || mega(l["projectb"].Disk) != 1 {
		t.Fatalf("%+v", l)
	}

	// A project that is gone takes no space.
	delete(all, "b")
	if l = table(w.As("Viewer")); len(l) != 1 {
		t.Fatalf("%+v", l)
	}
}
