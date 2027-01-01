package updater

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// climb installs the versions one after the other and keeps each.
func climb(t *testing.T, versions ...string) (*fake, *exchange) {
	t.Helper()
	s, f, x := world(t)
	l := []Version{s.version("1.0.0")}
	for _, v := range versions {
		l = append(l, s.version(v))
	}
	s.publish(2, time.Now().Add(time.Second), l...)
	if err := Fetch(t.Context(), s.d, "1.0.0", Versions); err != nil {
		t.Fatal(err)
	}
	for _, v := range versions {
		x = &exchange{d: x.d, own: f.running, m: f, log: x.log, step: time.Millisecond}
		if err := x.run(quick(x, f), Task{Do: DoInstall, Version: v, WatchMin: 2}); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if err := x.keep(); err != nil {
			t.Fatal(err)
		}
	}
	return f, &exchange{d: x.d, own: f.running, m: f, log: x.log, step: time.Millisecond}
}

func stored(t *testing.T, x *exchange) string {
	t.Helper()
	st, err := LoadStatus(x.d)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, p := range st.All() {
		out = append(out, p.Version)
		for _, f := range []string{p.File, p.Records} {
			if _, err := os.Stat(f); err != nil {
				t.Errorf("version %s: %v", p.Version, err)
			}
		}
	}
	return strings.Join(out, " ")
}

func TestUPD07_T01_KeepsTheLastThreeAndReturnsToTheOldest(t *testing.T) {
	f, x := climb(t, "2.0.0", "3.0.0", "4.0.0", "5.0.0")
	if got := stored(t, x); got != "4.0.0 3.0.0 2.0.0" {
		t.Fatal(got)
	}
	if l, _ := filepath.Glob(file(x.d, "records-*")); len(l) != 3 {
		t.Fatalf("copies: %v", l)
	}
	f.trialFails["2.0.0"] = true // it cannot read the present records
	f.counts = map[string]Counts{"core": {People: 4, Projects: 3, Entries: 90}, "then": {People: 2, Projects: 2, Entries: 50}}
	if err := x.run(quick(x, f), Task{Do: DoBack, Version: "2.0.0", WatchMin: 2, Why: "a page is slow"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	st := x.phaseNow(t)
	if f.running != "2.0.0" || f.records != "2.0.0" || st.Why != "a page is slow" || st.Lost == nil || st.Lost.People != 2 || st.Lost.Projects != 1 || st.Lost.Entries != 40 {
		t.Fatalf("%+v %+v", st, st.Lost)
	}
	if err := x.keep(); err != nil {
		t.Fatal(err)
	}
	if got := stored(t, x); got != "5.0.0 4.0.0 3.0.0" {
		t.Fatalf("the running version is offered as the way back: %s", got)
	}
}

func TestUPD07_T02_TranslationIsNotPossible(t *testing.T) {
	f, x := climb(t, "2.0.0")
	f.trialFails["1.0.0"], f.log = true, nil
	err := x.run(t.Context(), Task{Do: DoBack, Version: "1.0.0", WatchMin: 2, Records: Translated})
	if st := x.phaseNow(t); err == nil || st.Phase != Failed || st.Code != "UPD-07-E1" || f.running != "2.0.0" || strings.Contains(strings.Join(f.log, " "), "install") {
		t.Fatalf("%v %+v %v", err, st, f.log)
	}
}

func TestUPD07_RecordsOfThatTimeOnRequest(t *testing.T) {
	f, x := climb(t, "2.0.0")
	f.log = nil
	if err := x.run(quick(x, f), Task{Do: DoBack, Version: "1.0.0", WatchMin: 2, Records: OfThen}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if l := strings.Join(f.log, " "); !strings.Contains(l, "restored") || strings.Contains(l, "trial") {
		t.Fatal(l)
	}
}

func TestUPD07_LookChangesNothing(t *testing.T) {
	f, x := climb(t, "2.0.0")
	before, _ := LoadState(x.d)
	f.counts = map[string]Counts{"core": {People: 3, Steps: map[string]int{"CTR": 2, "AUT": 1, "IAM": 1}}, "then": {People: 1, Steps: map[string]int{"CTR": 1, "IAM": 1}}}
	f.log = nil
	if err := x.look(t.Context(), "1.0.0"); err != nil {
		t.Fatal(err)
	}
	l, err := LoadLook(x.d)
	if err != nil || !l.Translated || l.Lost.People != 2 || strings.Join(l.Unknown, " ") != "AUT CTR" {
		t.Fatalf("%v %+v", err, l)
	}
	if got := strings.Join(f.log, " "); got != "copy extract trial" {
		t.Fatal(got)
	}
	if now, _ := LoadState(x.d); now != before {
		t.Fatalf("the state changed: %+v", now)
	}
	if err := x.look(t.Context(), "0.9.0"); err == nil {
		t.Fatal("a version that is not stored")
	}
	if l, _ := LoadLook(x.d); l.Version != "0.9.0" || l.Error == "" {
		t.Fatalf("%+v", l)
	}
}

func TestTaskRefusesHostileValues(t *testing.T) {
	good := Task{Do: DoBack, Version: "1.0.0", WatchMin: 5, Records: OfThen, Why: "x"}
	if err := good.Check(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]func(*Task){
		"other task":      func(x *Task) { x.Do = "remove" },
		"path as version": func(x *Task) { x.Version = "../../etc" },
		"option":          func(x *Task) { x.Version = "--force" },
		"no version":      func(x *Task) { x.Version = "" },
		"time":            func(x *Task) { x.WatchMin = 0 },
		"records":         func(x *Task) { x.Records = "/etc" },
		"records forward": func(x *Task) { x.Do = DoInstall },
		"long reason":     func(x *Task) { x.Why = strings.Repeat("x", 301) },
	} {
		x := good
		change(&x)
		if x.Check() == nil {
			t.Errorf("%s is accepted", name)
		}
	}
}

func TestCountRecords(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "r.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := CountRecords(t.Context(), db); err == nil {
		t.Fatal("an empty file counts as records")
	}
	if _, err := db.Exec(`CREATE TABLE migrations (module TEXT, step INTEGER, at TEXT); INSERT INTO migrations VALUES ('IAM',1,''),('IAM',2,'');
CREATE TABLE audit (at TEXT); INSERT INTO audit VALUES ('2026-01-01'),('2026-01-02');
CREATE TABLE iam_identity (state TEXT); INSERT INTO iam_identity VALUES ('active'),('removed')`); err != nil {
		t.Fatal(err)
	}
	c, err := CountRecords(t.Context(), db)
	if err != nil || c.People != 1 || c.Projects != 0 || c.Entries != 2 || c.LastAt != "2026-01-02" || c.Steps["IAM"] != 2 {
		t.Fatalf("%v %+v", err, c)
	}
}
