package app

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/broker/api"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/app/shelf"
	"github.com/nova-desktop/nova/internal/modules/prj/prjtest"
)

func sameStrings(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s: %v, want %v", what, got, want)
	}
}

// ---- APP-02 ------------------------------------------------------------------------

func TestAPP02_T01_InstallsEverythingThatBelongsToIt(t *testing.T) {
	b := start(t)
	r := b.installed()
	if r.State != ready || r.Port != 18101 || r.Project == "" || !r.Made || r.Shown == "" {
		t.Fatalf("%+v", r)
	}
	have, err := b.m.hoard(t.Context(), r)
	if err != nil || len(have["DB_PASSWORD"]) != 32 || len(have["ADMIN_PASSWORD"]) != 20 {
		t.Fatalf("%d %v", len(have), err)
	}
	for _, v := range have {
		b.PlantValue("generated", v)
	}
	o := b.d.orders[0]
	if o.Stack.Services[0].Env["DATABASE"]+o.Stack.Services[1].Env["DATABASE"] != "postgres://notes:"+have["DB_PASSWORD"]+"@db:5432/notes" {
		t.Error("the parts did not get the password")
	}
	for _, s := range o.Stack.Services {
		for _, p := range s.Ports {
			if s.Name != "web" || p.Address != "127.0.0.1" {
				t.Errorf("%s is open at %q", s.Name, p.Address)
			}
		}
	}
	var d Detail
	b.boss.Do("store.get", AppIn{r.ID}, "", &d)
	if d.Secret != r.Shown || d.Backup != "none" || len(d.Parts) != 2 || d.ProjectName != "notes" {
		t.Errorf("%+v", d)
	}
	var f FileOut
	b.boss.Do("store.file", AppIn{r.ID}, "", &f)
	if strings.Contains(f.File+f.Own, have["DB_PASSWORD"]) {
		t.Error("the file shows a password")
	}
	b.NoLeaks()
}

func TestAPP02_T02_AFailureLeavesNothing(t *testing.T) {
	b := start(t)
	b.offer(notes(version("1.0.0", "2026-01-01", false)))
	for _, f := range []*fault.Fault{fault.New(404, "CTR-PULL-ABSENT", "This image does not exist.", ""), fault.New(507, "CTR-ROOM", "The disk is full.", "")} {
		b.d.says(f)
		r, j := b.tryInstall(InstallIn{Entry: "notes", Version: "1.0.0", Name: "notes"})
		if j.State != "failed" || j.Error.Code != f.Code || r != nil {
			t.Errorf("%v %+v", j.Error, r)
		}
		b.empty()
	}
	// An existing project stays, with everything else in it.
	b.d.says(nil)
	first := b.installed()
	b.d.says(fault.New(507, "CTR-ROOM", "The disk is full.", ""))
	if r, j := b.tryInstall(InstallIn{Entry: "notes", Version: "1.0.0", Name: "second", Project: first.Project}); j.State != "failed" || r != nil {
		t.Errorf("%v", j.Error)
	}
	if _, v := b.d.state(); len(v) != 1 || b.count("prj_projects") != 1 || b.count("app_installed") != 1 {
		t.Errorf("%v", v)
	}
}

// A part that does not become healthy is for the person to decide about.
func TestAPP02_T02_NotReadyCanBeTriedAgainOrRemoved(t *testing.T) {
	b := start(t)
	b.offer(notes(version("1.0.0", "2026-01-01", false)))
	b.d.fails(func(in api.StackIn, s string) string {
		if s == "web" {
			return "cannot sign in with " + in.Stack.Services[0].Env["ADMIN"] + in.Stack.Services[1].Env["ADMIN"]
		}
		return ""
	})
	r, j := b.tryInstall(InstallIn{Entry: "notes", Version: "1.0.0", Name: "notes"})
	if j.State != "failed" || j.Error.Code != "APP-02-E1" || r == nil || r.State != unready {
		t.Fatalf("%v %+v", j.Error, r)
	}
	have, _ := b.m.hoard(t.Context(), r)
	b.PlantValue("generated", have["ADMIN_PASSWORD"])
	if raw, _ := json.Marshal(j.Error); strings.Contains(string(raw), have["ADMIN_PASSWORD"]) || !strings.Contains(string(raw), "•••") {
		t.Errorf("%s", raw)
	}
	if j = b.Job(b.boss.Confirmed(), "store.retry", AppIn{r.ID}, ""); j.State != "failed" {
		t.Fatal("it cannot work yet")
	}
	b.d.fails(nil)
	if j = b.Job(b.boss.Confirmed(), "store.retry", AppIn{r.ID}, ""); j.State != "succeeded" || b.read(r.ID).State != ready {
		t.Fatalf("%v", j.Error)
	}
	b.NoLeaks()

	b.boss.Refused("store.discard", NamedIn{r.ID, "notes"}, "notes", "APP-BUSY") // it works now
	r.State = unready
	if err := b.m.save(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	b.good("store.discard", NamedIn{r.ID, "notes"})
	b.empty()
}

func TestAPP02_T03_StoppingTakesEverythingBack(t *testing.T) {
	b := start(t)
	b.offer(notes(version("1.0.0", "2026-01-01", false)))
	reached, goOn := make(chan struct{}), make(chan struct{})
	b.d.before = func() { close(reached); <-goOn }
	var out InstallOut
	b.boss.Do("store.install", InstallIn{Entry: "notes", Version: "1.0.0", Name: "notes"}, "notes", &out)
	<-reached
	b.boss.Do("jobs.stop", map[string]string{"id": out.Job.ID}, "", nil)
	close(goOn)
	if j := b.End(out.Job.ID); j.State != "stopped" {
		t.Errorf("%s %v", j.State, j.Error)
	}
	b.empty()
}

func TestAPP02_NamesAndQuestions(t *testing.T) {
	b := start(t)
	r := b.installed()
	in := InstallIn{Entry: "notes", Version: "1.0.0", Name: "notes"}
	b.boss.Refused("store.install", in, "notes", "APP-NAME")
	for _, n := range []string{"Notes", "a", "-x", "nova-x", "../x", "x y", strings.Repeat("x", 50)} {
		in.Name = n
		if _, err := b.boss.Try("store.install", in, n); err == nil {
			t.Errorf("%q was accepted", n)
		}
	}
	in = InstallIn{Entry: "notes", Version: "0.9", Name: "second"}
	b.boss.Refused("store.install", in, "second", "APP-NEWER")
	in.Version, in.Project = "1.0.0", "nobody"
	if _, err := b.boss.Try("store.install", in, "second"); fault.From(err).Status != 404 {
		t.Errorf("%v", err)
	}
	// The same one can run twice, each with data and a port of its own.
	in.Project = ""
	s, j := b.tryInstall(in)
	if j.State != "succeeded" || s.Port == r.Port || s.Volumes["data"] == r.Volumes["data"] {
		t.Fatalf("%v %+v", j.Error, s)
	}
	if b.d.content(r.Volumes["data"]) != "first" {
		t.Error("the first one lost its data")
	}
	var e EntryOut
	b.boss.Do("store.entry", EntryIn{Entry: "notes"}, "", &e)
	if e.Free != "notes-2" || len(e.Here) != 2 {
		t.Errorf("%s %v", e.Free, e.Here)
	}
	// A volume that somebody else left is never taken over.
	b.d.write("third_data", "somebody's")
	in.Name = "third"
	b.boss.Refused("store.install", in, "third", "APP-NAME")
}

func TestAPP02_E2_RightsAreNamedAndNotGiven(t *testing.T) {
	b := start(t)
	e := notes(version("1.0.0", "2026-01-01", false))
	e.Wants = []string{"engine"}
	b.offer(e)
	f := b.boss.Refused("store.install", InstallIn{Entry: "notes", Version: "1.0.0", Name: "notes"}, "notes", "APP-02-E2")
	if !strings.Contains(f.Message, "full access to the container engine") {
		t.Error(f.Message)
	}
	// A description that hides its wish is found out as well.
	for what, more := range map[string]string{
		"privileged": "    privileged: true\n", "socket": "    volumes:\n      - /var/run/docker.sock:/var/run/docker.sock\n", "folder": "    volumes:\n      - /etc:/host\n",
		"host network": "    network_mode: host\n", "port": "    ports:\n      - \"5432:5432\"\n", "capability": "    cap_add: [SYS_ADMIN]\n", "pid": "    pid: host\n", "device": "    devices: [\"/dev/sda:/dev/sda\"]\n",
		"profile of the system": "    security_opt: [\"seccomp=unconfined\"]\n",
	} {
		v := version("1.0.0", "2026-01-01", false)
		v.Compose = file("1.0.0", more)
		b.offer(notes(v))
		if f := b.boss.Refused("store.install", InstallIn{Entry: "notes", Version: "1.0.0", Name: "notes"}, "notes", "APP-02-E2"); f == nil {
			t.Error(what)
		}
	}
	b.empty()
	if len(b.d.orders) > 0 {
		t.Error("something was carried out")
	}
}

func TestAPP02_RecoversAfterAnInterruption(t *testing.T) {
	d := &dock{rows: map[string]*api.Container{}, volumes: map[string]string{}, owners: map[string]string{}}
	dirs := prjtest.Options{State: t.TempDir(), Home: t.TempDir(), Units: t.TempDir()}
	var id string
	t.Run("first", func(t *testing.T) {
		b := startIn(t, dirs, d)
		r := b.installed()
		id = r.ID
		// Crashed in the middle of an update: the copy exists, the new
		// version runs, and the record still has the former state.
		r.State, r.New = updating, []string{"notes_data_abcdef"}
		d.write("notes_data_abcdef", "half")
		if err := b.m.save(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		half := *r
		half.ID, half.Name, half.Stack, half.State, half.Project, half.Made, half.Shown, half.Hoard = "half", "half", "half", installing, "", true, "", ""
		half.Volumes, half.New = map[string]string{"data": "half_data"}, nil
		d.write("half_data", "")
		if err := b.m.save(t.Context(), &half); err != nil {
			t.Fatal(err)
		}
	})
	b := startIn(t, dirs, d)
	for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if l, _ := b.m.all(t.Context()); len(l) == 1 && l[0].State == ready {
			break
		}
		if time.Now().After(end) {
			l, _ := b.m.all(t.Context())
			t.Fatalf("%+v", l)
		}
	}
	if r := b.read(id); len(r.New) > 0 || r.Version != "1.0.0" {
		t.Errorf("%+v", r)
	}
	_, v := d.state()
	sameStrings(t, "volumes", v, []string{"notes_data"})
}

// ---- APP-03 ------------------------------------------------------------------------

func TestAPP03_T01_UpdateAndBack(t *testing.T) {
	b := start(t)
	r := b.installed()
	first := r.Volumes["data"]
	b.offer(notes(version("1.1.0", "2026-02-01", true, shelf.Change{Text: "Faster."}), version("1.0.0", "2026-01-01", false)))
	var l UpdateLook
	b.boss.Do("store.update.look", AppIn{r.ID}, "", &l)
	if l.To != "1.1.0" || l.Data != int64(len("first")) || len(l.Changes) != 1 || l.Edited || l.Notice != nil || l.Keep != 7 {
		t.Errorf("%+v", l)
	}
	b.boss.Refused("store.update", UpdateIn{App: r.ID, Name: "notes", Version: "1.2.0"}, "notes", "APP-NEWER")
	b.good("store.update", UpdateIn{App: r.ID, Name: "notes", Version: "1.1.0"})
	r = b.read(r.ID)
	if r.Version != "1.1.0" || r.Volumes["data"] == first || b.d.content(r.Volumes["data"]) != "first" || len(r.Copies) != 1 || r.State != ready {
		t.Fatalf("%+v", r)
	}
	b.d.write(r.Volumes["data"], "second")
	if b.d.content(first) != "first" {
		t.Fatal("the new version wrote into the copy")
	}
	b.boss.Refused("store.update.look", AppIn{r.ID}, "", "APP-CURRENT")
	// Nobody cleans the copy away.
	if b.count("ctr_stay") == 0 {
		t.Error("the copy is not protected")
	}

	b.good("store.update.back", BackIn{r.ID, "notes", r.Copies[0].ID})
	r = b.read(r.ID)
	if r.Version != "1.0.0" || b.d.content(r.Volumes["data"]) != "first" || !slices.Contains(r.Skipped, "1.1.0") {
		t.Fatalf("%+v", r)
	}
	// And this can be taken back too.
	b.good("store.update.back", BackIn{r.ID, "notes", r.Copies[0].ID})
	if r = b.read(r.ID); r.Version != "1.1.0" || b.d.content(r.Volumes["data"]) != "second" {
		t.Fatalf("%+v", r)
	}
	// The copy goes when its week is over.
	b.time = b.time.Add(8 * 24 * time.Hour)
	b.m.tend(t.Context())
	if r = b.read(r.ID); len(r.Copies) != 0 {
		t.Error("the copy is still there")
	}
	_, v := b.d.state()
	sameStrings(t, "volumes", v, r.names())
}

func TestAPP03_E1_AFailedUpdateIsReversed(t *testing.T) {
	b := start(t)
	r := b.installed()
	b.offer(notes(version("1.1.0", "2026-02-01", true), version("1.0.0", "2026-01-01", false)))
	b.d.fails(func(in api.StackIn, s string) string {
		for _, x := range in.Stack.Services {
			if x.Name == s && strings.Contains(x.Image, "notes:1.1.0") {
				for v := range b.d.volumes { // the lock is held
					if v != "notes_data" {
						b.d.volumes[v] = "ruined by the new version"
					}
				}
				return "the database could not be changed"
			}
		}
		return ""
	})
	j := b.do("store.update", UpdateIn{App: r.ID, Name: "notes", Version: "1.1.0"})
	if j.State != "failed" || j.Error.Code != "APP-03-E1" {
		t.Fatalf("%v", j.Error)
	}
	r = b.read(r.ID)
	if r.Version != "1.0.0" || r.State != ready || b.d.content(r.Volumes["data"]) != "first" || len(r.Copies) != 0 || len(r.New) != 0 {
		t.Errorf("%+v", r)
	}
	_, v := b.d.state()
	sameStrings(t, "volumes", v, []string{"notes_data"})
	if img := b.d.images("notes"); !strings.Contains(strings.Join(img, " "), "notes:1.0.0") {
		t.Errorf("%v runs", img)
	}
	// It is not offered again and again.
	var d Detail
	b.boss.Do("store.get", AppIn{r.ID}, "", &d)
	if d.Newer != "" || len(d.Skipped) != 1 {
		t.Errorf("%+v", d)
	}
}

func TestAPP03_E2_GoesThroughTheVersionsBetween(t *testing.T) {
	b := start(t)
	r := b.installed()
	three := version("3.0.0", "2026-03-01", false)
	three.After = "2.0.0"
	two := version("2.0.0", "2026-02-01", false)
	b.offer(notes(three, two, version("1.0.0", "2026-01-01", false)))
	var l UpdateLook
	b.boss.Do("store.update.look", AppIn{r.ID}, "", &l)
	if l.Notice == nil || l.Notice.Code != "APP-03-E2" || !slices.Equal(l.Through, []string{"2.0.0"}) {
		t.Fatalf("%+v", l)
	}
	n := len(b.d.orders)
	b.good("store.update", UpdateIn{App: r.ID, Name: "notes", Version: "3.0.0"})
	steps := []string{}
	for _, o := range b.d.orders[n:] {
		for _, s := range o.Stack.Services {
			if s.Name == "web" {
				steps = append(steps, strings.Split(s.Image, "@")[0])
			}
		}
	}
	sameStrings(t, "steps", steps, []string{"example.org/notes:2.0.0", "example.org/notes:3.0.0"})
	r = b.read(r.ID)
	if r.Version != "3.0.0" || len(r.Copies) != 1 || r.Copies[0].Version != "1.0.0" {
		t.Errorf("%s %+v", r.Version, r.Copies)
	}
	if _, v := b.d.state(); len(v) != 2 {
		t.Errorf("%v", v)
	}
}

func TestAPP03_OwnChangesAreKept(t *testing.T) {
	b := start(t)
	r := b.installed()
	var f FileOut
	b.boss.Do("store.file", AppIn{r.ID}, "", &f)
	mine := strings.Replace(f.File, "      URL: ${NOVA_URL}\n", "      URL: ${NOVA_URL}\n      THEME: dark\n", 1)
	set := func(text, mark string) FileIn { return FileIn{App: r.ID, Name: "notes", File: text, Mark: mark} }
	b.boss.Refused("store.file.set", set(mine, "old"), "notes", "APP-FILE-CHANGED")
	b.boss.Refused("store.file.set", set(strings.Replace(mine, "URL:", "  privileged: true\n      URL:", 1)+"\nx: [", f.Mark), "notes", "APP-FILE")
	b.boss.Refused("store.file.set", set(strings.Replace(mine, "    image: postgres", "    privileged: true\n    image: postgres", 1), f.Mark), "notes", "APP-02-E2")
	b.boss.Refused("store.file.set", set(strings.NewReplacer("    volumes:\n      - data:/var/lib/postgresql\n", "", "volumes:\n  data:\n", "").Replace(mine), f.Mark), "notes", "APP-FILE-DATA")
	b.good("store.file.set", set(mine, f.Mark))

	b.offer(notes(version("1.1.0", "2026-02-01", true), version("1.0.0", "2026-01-01", false)))
	var l UpdateLook
	b.boss.Do("store.update.look", AppIn{r.ID}, "", &l)
	if !l.Edited || len(l.Conflicts) != 0 || !strings.Contains(l.File, "THEME: dark") || !strings.Contains(l.File, "notes:1.1.0") {
		t.Fatalf("%+v", l)
	}
	b.good("store.update", UpdateIn{App: r.ID, Name: "notes", Version: "1.1.0"})
	if r = b.read(r.ID); !strings.Contains(r.File, "THEME: dark") || strings.Contains(r.Base, "THEME") {
		t.Error("the change was lost")
	}

	// A change of the same line is a question for the person.
	b.boss.Do("store.file", AppIn{r.ID}, "", &f)
	b.good("store.file.set", set(strings.Replace(f.File, "notes:1.1.0", "notes:1.1.0-mine", 1), f.Mark))
	b.offer(notes(version("1.2.0", "2026-03-01", true), version("1.1.0", "2026-02-01", true), version("1.0.0", "2026-01-01", false)))
	b.boss.Refused("store.update", UpdateIn{App: r.ID, Name: "notes", Version: "1.2.0"}, "notes", "APP-CONFLICT")
	b.boss.Do("store.update.look", AppIn{r.ID}, "", &l)
	if len(l.Conflicts) != 1 {
		t.Fatalf("%+v", l.Conflicts)
	}
	b.good("store.update", UpdateIn{App: r.ID, Name: "notes", Version: "1.2.0", File: file("1.2.0", "")})
}

func TestAPP03_ABadFileIsTakenBack(t *testing.T) {
	b := start(t)
	r := b.installed()
	b.d.fails(func(in api.StackIn, s string) string {
		for _, x := range in.Stack.Services {
			if x.Name == s && x.Env["THEME"] != "" {
				return "no such theme"
			}
		}
		return ""
	})
	mine := strings.Replace(r.File, "      URL: ${NOVA_URL}\n", "      URL: ${NOVA_URL}\n      THEME: dark\n", 1)
	if j := b.do("store.file.set", FileIn{App: r.ID, Name: "notes", File: mine, Mark: printOf(r.File)}); j.State != "failed" || j.Error.Code != "APP-FILE-BACK" {
		t.Fatalf("%v", j.Error)
	}
	if r = b.read(r.ID); r.State != ready || strings.Contains(r.File, "THEME") {
		t.Errorf("%+v", r)
	}
}

func TestAPP03_T04_FollowsOnlyAsWished(t *testing.T) {
	b := start(t)
	r := b.installed()
	night := time.Date(2026, 12, 1, 4, 0, 0, 0, time.Local)
	b.boss.Refused("store.follow", FollowIn{r.ID, "always"}, "", "INVALID")
	small, large := version("1.0.1", "2026-02-01", true), version("2.0.0", "2026-03-01", false)
	careful := version("1.0.1", "2026-02-01", true, shelf.Change{Text: "Do something first.", Attention: true})
	old := version("1.0.0", "2026-01-01", false)
	tend := func() string {
		b.m.tend(t.Context())
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			if x := b.read(r.ID); x.State == ready && idle(b) {
				return x.Version
			}
		}
		t.Fatal("it did not end")
		return ""
	}
	for _, x := range []struct {
		name, follow string
		at           time.Time
		l            []shelf.Version
		want         string
	}{
		{"only told", followTell, night, []shelf.Version{small, old}, "1.0.0"},
		{"by day", followWindow, night.Add(6 * time.Hour), []shelf.Version{small, old}, "1.0.0"},
		{"something to do", followWindow, night, []shelf.Version{careful, old}, "1.0.0"},
		{"large for small", followSmall, night, []shelf.Version{large, old}, "1.0.0"},
		{"small for small", followSmall, night, []shelf.Version{small, old}, "1.0.1"},
		{"large in the window", followWindow, night, []shelf.Version{large, small, old}, "2.0.0"},
	} {
		b.boss.Do("store.follow", FollowIn{r.ID, x.follow}, "", nil)
		b.time = x.at
		b.offer(notes(x.l...))
		if got := tend(); got != x.want {
			t.Errorf("%s: %s, want %s", x.name, got, x.want)
		}
	}
}

// ---- APP-04 ------------------------------------------------------------------------

func TestAPP04_T01_NamesEverythingAndKeepsTheData(t *testing.T) {
	b := start(t)
	r := b.installed()
	var l RemoveLook
	b.boss.Do("store.remove.look", AppIn{r.ID}, "", &l)
	if len(l.Parts) != 2 || len(l.Volumes) != 1 || l.Size != int64(len("first")) || !l.Secret || !l.ProjectToo || l.Days != 30 || len(l.Neighbours) != 0 {
		t.Errorf("%+v", l)
	}
	j := b.good("store.remove", RemoveIn{App: r.ID, Name: "notes", Data: dataKeep})
	var out Removed
	if err := json.Unmarshal(j.Result, &out); err != nil || len(out.Stayed) != 1 || out.Stayed[0].What != "data" || out.Stayed[0].Until == "" || slices.Contains(out.Gone, "data") {
		t.Errorf("%s %v", j.Result, err)
	}
	c, v := b.d.state()
	sameStrings(t, "containers", c, nil)
	sameStrings(t, "volumes", v, []string{"notes_data"})

	var all Installed
	b.boss.Do("store.installed", struct{}{}, "", &all)
	if len(all.Apps) != 0 || len(all.Kept) != 1 || all.Kept[0].Until == "" {
		t.Errorf("%+v", all)
	}
	b.Job(b.boss.Confirmed(), "store.kept.back", NamedIn{r.ID, "notes"}, "")
	if r = b.read(r.ID); r.State != ready || b.d.content(r.Volumes["data"]) != "first" || r.Project == "" {
		t.Fatalf("%+v", r)
	}
	b.good("store.remove", RemoveIn{App: r.ID, Name: "notes", Data: dataKeep})
	b.time = b.time.Add(29 * 24 * time.Hour)
	b.m.tend(t.Context())
	if _, v = b.d.state(); len(v) != 1 {
		t.Error("the data went too early")
	}
	b.time = b.time.Add(2 * 24 * time.Hour)
	b.m.tend(t.Context())
	b.empty()
}

func TestAPP04_DeletesAtOnceWhenWished(t *testing.T) {
	b := start(t)
	r := b.installed()
	b.boss.Refused("store.remove", RemoveIn{App: r.ID, Name: "notes", Data: "all"}, "notes", "INVALID")
	b.boss.Refused("store.remove", RemoveIn{App: r.ID, Name: "other", Data: dataDelete}, "other", "INVALID")
	b.good("store.remove", RemoveIn{App: r.ID, Name: "notes", Data: dataDelete})
	b.empty()
	// Kept data can be removed before their time.
	r = b.installed()
	b.good("store.remove", RemoveIn{App: r.ID, Name: "notes", Data: dataKeep})
	b.boss.Do("store.kept.remove", NamedIn{r.ID, "notes"}, "notes", nil)
	b.empty()
}

func TestAPP04_T02_SavingTheData(t *testing.T) {
	b := start(t)
	r := b.installed()
	b.boss.Refused("store.remove", RemoveIn{App: r.ID, Name: "notes", Data: dataExport}, "notes", "APP-EXPORT")
	var p PassOut
	b.boss.Do("store.data", NamedIn{r.ID, "notes"}, "notes", &p)
	other := b.As("Administrator").Confirmed()
	call := other.Stream("store.data.fetch", PassIn(p))
	if _, err := call.Recv(); fault.From(err).Code != "APP-PASS" {
		t.Fatalf("the pass of somebody else: %v", err)
	}
	call = b.boss.Stream("store.data.fetch", PassIn(p))
	if _, err := call.Recv(); err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(call.Reader())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(raw, []byte("volumes/data/text")) || !bytes.Contains(raw, []byte("first")) || !bytes.Contains(raw, []byte(describedIn)) {
		t.Error("the file does not have the data")
	}
	have, _ := b.m.hoard(t.Context(), r)
	if bytes.Contains(raw, []byte(have["DB_PASSWORD"])) {
		t.Error("the file has a password in it")
	}
	call = b.boss.Stream("store.data.fetch", PassIn(p))
	if _, err := call.Recv(); fault.From(err).Code != "APP-PASS" {
		t.Errorf("a pass counts twice: %v", err)
	}
	for range 200 {
		if b.read(r.ID).Exported != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	// It runs again, and no copy is left.
	c, v := b.d.state()
	sameStrings(t, "containers", c, []string{"notes-db-1 running", "notes-web-1 running"})
	sameStrings(t, "volumes", v, []string{"notes_data"})
	b.good("store.remove", RemoveIn{App: r.ID, Name: "notes", Data: dataExport})
	b.empty()
}

func TestAPP04_E1_SomebodyElseUsesItsDatabase(t *testing.T) {
	b := start(t)
	r := b.installed()
	b.d.foreign("stats")
	f := b.boss.Refused("store.remove", RemoveIn{App: r.ID, Name: "notes", Data: dataDelete}, "notes", "APP-04-E1")
	if !strings.Contains(f.Message, "“stats”") {
		t.Error(f.Message)
	}
	b.d.foreign("other", api.Net{Name: "notes_default", Members: []api.Member{{User: api.User{Ref: api.Ref{Name: "notes-db-1"}, Project: "notes"}}, {User: api.User{Ref: api.Ref{Name: "other"}}}}})
	f = b.boss.Refused("store.remove", RemoveIn{App: r.ID, Name: "notes", Data: dataDelete}, "notes", "APP-04-E1")
	if !strings.Contains(f.Message, "“other”, “stats” use") {
		t.Error(f.Message)
	}
	j := b.good("store.remove", RemoveIn{App: r.ID, Name: "notes", Data: dataDelete, Anyway: true})
	t.Logf("%s", j.Result)
}

func TestAPP04_TheProjectStaysIfSomethingElseIsInIt(t *testing.T) {
	b := start(t)
	r := b.installed()
	b.boss.Do("secrets.store", map[string]any{"project": r.Project, "envs": []string{"production"}, "name": "MINE", "value": "something", "kind": "password"}, "", nil)
	j := b.good("store.remove", RemoveIn{App: r.ID, Name: "notes", Data: dataDelete})
	if b.count("prj_projects") != 1 || b.count("scr_secrets") != 1 || !strings.Contains(string(j.Result), `"why":"shared"`) {
		t.Errorf("%s", j.Result)
	}
}

// ---- backups -----------------------------------------------------------------------

func TestAPP02_T05_ABackupComesBack(t *testing.T) {
	b := start(t)
	r := b.installed()
	x := forBackups{b.m}
	if l := x.All(t.Context()); len(l) != 1 || l[0].ID != "app-"+r.ID || l[0].Project != r.Project {
		t.Fatalf("%+v", l)
	}
	c := b.System(t.Context(), "store.test", "APP-02")
	var one bytes.Buffer
	if _, err := x.Dump(c, "app-"+r.ID, &one); err != nil {
		t.Fatal(err)
	}
	b.d.write(r.Volumes["data"], "later")
	restore := func(raw []byte) error {
		done := make(chan error, 1)
		if _, err := b.Jobs.Start(c, core.JobSpec{Kind: "test", Title: "x"}, func(j *core.Job) (any, error) {
			r, err := b.m.get(j, r.ID)
			if err == nil {
				_, err = b.m.restoreRun(j, r, func(w io.Writer) error { _, err := w.Write(raw); return err })
			}
			done <- err
			return nil, err
		}); err != nil {
			t.Fatal(err)
		}
		select {
		case err := <-done:
			return err
		case <-time.After(20 * time.Second):
			t.Fatal("it hangs")
			return nil
		}
	}
	for what, raw := range map[string][]byte{"half": one.Bytes()[:one.Len()/2], "nothing": nil, "no end": one.Bytes()[:one.Len()-600], "garbage": []byte(strings.Repeat("x", 2000))} {
		if err := restore(raw); fault.From(err).Code != "APP-COPY" {
			t.Errorf("%s: %v", what, err)
		}
		if r = b.read(r.ID); b.d.content(r.Volumes["data"]) != "later" || r.State != ready || len(r.Copies) != 0 {
			t.Fatalf("%s: the present data changed", what)
		}
	}
	if err := restore(one.Bytes()); err != nil {
		t.Fatal(err)
	}
	if r = b.read(r.ID); b.d.content(r.Volumes["data"]) != "first" || len(r.Copies) != 1 || b.d.content(r.Copies[0].Volumes["data"]) != "later" {
		t.Errorf("%+v", r)
	}
}

// ---- who ------------------------------------------------------------------------------

func TestAPP_OnlyPeopleOfTheProject(t *testing.T) {
	b := start(t)
	r := b.installed()
	guest := b.Person(core.Person{ID: "g", Name: "Guest", Grants: []core.Grant{{ID: "g", Role: "Viewer", Scope: core.Scope{Kind: core.ScopeProject, ID: "another"}}}}).Confirmed()
	for a, in := range map[string]any{"store.get": AppIn{r.ID}, "store.file": AppIn{r.ID}, "store.update.look": AppIn{r.ID}, "store.remove.look": AppIn{r.ID}, "store.retry": AppIn{r.ID},
		"store.remove": RemoveIn{App: r.ID, Name: "notes", Data: dataDelete}, "store.data": NamedIn{r.ID, "notes"}} {
		if _, err := guest.Try(a, in, "notes"); err == nil {
			t.Errorf("%s was allowed", a)
		}
	}
	if b.count("app_installed") != 1 {
		t.Error("it is gone")
	}
}
