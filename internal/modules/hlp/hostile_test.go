package hlp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/modules/upd"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/repair"
)

// A report with a package of facts is made on a server where every source holds
// secrets, names, addresses and paths (HLP-08, UPD-10). None of them may be in
// what the person is asked to send.
func TestHLP08_NothingOfThisServerIsInAReport(t *testing.T) {
	names := map[string]string{
		"container": "zorbax-db", "app": "Quillhaven", "database": "ledger_private", "address": "intranet.frobnitz.example",
		"secret": "STRIPE_ZEBRA", "store-app": "Mumblecloud",
	}
	k := coretest.New(t, upd.Register, Register, func(k *core.Kernel) error {
		for kind, n := range names {
			k.Lists(kind, func(context.Context) []core.Object { return []core.Object{{Kind: kind, ID: n, Name: n}} })
		}
		core.Handle(k, core.Action{Name: "files.move", Feature: "FIL-08", Permission: core.SignedIn, Risk: core.Change}, func(c *core.Ctx, _ struct{}) (core.JobInfo, error) {
			return k.Jobs.Start(c, core.JobSpec{Title: "Move Salaries-Wombat.ods"}, func(*core.Job) (any, error) {
				return nil, errors.New("zorbax-db at 203.0.113.77 refused /home/wombatina/Salaries-Wombat.ods password=" + hidden)
			})
		})
		return nil
	})
	k.PlantValue("password", hidden)
	// The facts of a server that is not well name everything as well.
	ops.Handle(k.Helper, "ins.repair-check", func(*ops.Call, struct{}) (repair.Report, error) {
		return repair.Report{Version: "1", Files: 3, Kept: []string{}, Findings: []repair.Finding{{Kind: "changed", Name: "/etc/nova/x Quillhaven token=" + hidden, Problem: "edited"}}}, nil
	})
	if _, err := k.Records.Exec(t.Context(), `CREATE TABLE IF NOT EXISTS iam_identity (id TEXT, name TEXT, login TEXT, account TEXT, state TEXT, created_at TEXT);
INSERT INTO iam_identity VALUES ('1','Wombatina Ödegård','wombat','wombatina','active','1');
CREATE TABLE IF NOT EXISTS prj_projects (id TEXT, name TEXT);
INSERT INTO prj_projects VALUES ('1','Kittiwake Shop')`); err != nil {
		t.Fatal(err)
	}
	host, _ := os.Hostname()
	all := "Wombatina Ödegård (wombat, wombatina@frobnitz.example) on " + host + " in Kittiwake Shop: zorbax-db, Quillhaven, ledger_private, intranet.frobnitz.example, STRIPE_ZEBRA, Mumblecloud, 203.0.113.77, 2001:db8::77, 02:42:ac:11:00:02, /srv/kittiwake/notes.txt, ~/diary.txt, https://frobnitz.example/?token=" + hidden + " password=" + hidden
	k.Log.Error("it failed: "+all, "path", "/home/wombatina/Salaries-Wombat.ods", "password", hidden, "dsn", "postgres://wombat:"+hidden+"@10.20.30.40/ledger_private")

	o := k.As("Owner")
	var j core.JobInfo
	o.Do("files.move", struct{}{}, "", &j)
	k.WaitJob(j.ID)

	bad := []string{hidden, "Wombat", "degård", "Kittiwake", "zorbax", "Quillhaven", "ledger_private", "frobnitz", "ZEBRA", "Mumblecloud", "203.0.113.77", "2001:db8", "02:42", "10.20.30.40", "/srv/", "/home/", "diary", "Salaries"}
	if len(host) > 3 {
		bad = append(bad, host)
	}
	clean := func(what, s string) {
		t.Helper()
		for _, b := range bad {
			if strings.Contains(strings.ToLower(s), strings.ToLower(b)) {
				t.Errorf("%s holds %q:\n%s", what, b, s)
			}
		}
	}

	var f upd.Facts
	o.Do("upd.facts.collect", upd.FactsIn{Contains: []string{"versions", "states", "settings", "errors"}}, "", &f)
	in := upd.StoreIn{ID: f.ID}
	for _, p := range f.Parts {
		in.Parts = append(in.Parts, p.ID)
	}
	var file upd.FactFile
	o.Do("upd.facts.store", in, "", &file)
	if b, err := os.ReadFile(k.Dirs.Core() + "/support/" + file.Name); err != nil || strings.Contains(string(b), hidden) {
		t.Errorf("the stored file holds a secret: %v\n%s", err, b)
	}
	var a Attached
	o.Do("hlp.report.attach", AttachIn{file.Name}, "", &a)
	clean("the package", a.Text)
	if !strings.Contains(a.Text, "0.0.0-test") || !strings.Contains(a.Text, "files.move") && !strings.Contains(a.Text, "jobs") || a.Hidden == 0 {
		t.Errorf("the package says too little:\n%s", a.Text)
	}

	var r Report
	o.Do("hlp.report.prepare", ReportIn{Kind: "problem", Did: all, Expected: "no " + all, Happened: strings.ToUpper("Wombatina lost zorbax-db") + "\n" + all}, "", &r)
	b, _ := json.Marshal(r)
	clean("the report", string(b))
	if r.Hidden == 0 || !strings.Contains(r.Text, "[container 1]") || !strings.Contains(r.Text, "[person ") {
		t.Errorf("%+v", r)
	}
	// A looked up message comes back clean as well, and nothing was written down.
	var e ErrorOut
	o.Do("hlp.error", ErrorIn{Text: "password=" + hidden}, "", &e)
	for _, l := range k.Leaks() {
		// The log and the list of jobs are where this test planted it.
		if !strings.Contains(l, "log of the program") && !strings.Contains(l, "table jobs of events") && !strings.Contains(l, "core/events.db") {
			t.Error(l)
		}
	}

	// That a package was attached is recorded, with its name and nothing of it.
	es, err := k.Audit.Query(t.Context(), `WHERE action='hlp.report.attach' AND phase='done'`)
	if err != nil || len(es) != 1 || es[0].Object.ID != file.Name {
		t.Errorf("%v %+v", err, es)
	}
	for _, n := range []string{"", "../records.db", "/etc/passwd", "nova-facts-20200101-000000.txt"} {
		if _, err := o.Try("hlp.report.attach", AttachIn{n}, ""); err == nil {
			t.Errorf("%q can be attached", n)
		}
	}
	k.As("Developer").Refused("hlp.report.attach", AttachIn{file.Name}, "", "NO-PERMISSION")
}

const hidden = "Xq7vLm2Rt9Zk4Wd8"

// A name is replaced wherever it stands as a whole word, and nothing else is.
func TestCoverReplacesWholeWordsOnly(t *testing.T) {
	k := coretest.New(t, Register, func(k *core.Kernel) error {
		k.Lists("container", func(context.Context) []core.Object {
			return []core.Object{{Name: "an"}, {Name: "shop"}, {Name: "shop-test"}, {Name: "İrem"}, {Name: "a.b"}}
		})
		return nil
	})
	var r Report
	k.As("Viewer").Do("hlp.report.prepare", ReportIn{Kind: "problem", Did: "the plan of an animal, shop-testing, shop-test, SHOP, İrem, a.b, axb and/or nginx.service fil.hidden-files /usr/bin/ls 127.0.0.1"}, "", &r)
	for _, w := range []string{"the plan of [container", "animal", "]-testing", "axb and/or nginx.service fil.hidden-files /usr/bin/ls 127.0.0.1"} {
		if !strings.Contains(r.Text, w) {
			t.Errorf("%q is missing in %s", w, r.Text)
		}
	}
	for _, w := range []string{" an ", "shop", "SHOP", "rem,", "a.b"} {
		if strings.Contains(r.Text, w) {
			t.Errorf("%q is in %s", w, r.Text)
		}
	}
}
