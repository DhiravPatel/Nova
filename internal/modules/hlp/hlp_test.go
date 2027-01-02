package hlp

import (
	"encoding/json"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/hlp/codes"
	"github.com/nova-desktop/nova/internal/redact"
)

func raw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

type obj = map[string]any

func TestHLP01_T01_TheLineComesFromTheRealValues(t *testing.T) {
	out, err := build(CommandIn{Action: "containers.stop", Input: raw(t, obj{"engine": "docker", "id": "abc"})}, "CTR-02", nil)
	if err != nil || len(out.Lines) != 1 || !strings.Contains(out.Lines[0].Text, "docker stop") || out.Says != "" {
		t.Fatalf("%v %+v", err, out)
	}
	for _, w := range out.Lines[0].Words {
		if w.Text == "" {
			t.Errorf("an empty word in %+v", out.Lines[0])
		}
	}
}

func TestHLP01_T02_SeveralCommandsAreCounted(t *testing.T) {
	for n := range commands {
		out, err := build(CommandIn{Action: n, Name: "x"}, "HLP-01", nil)
		if err != nil {
			t.Fatal(n, err)
		}
		if (len(out.Lines) > 1) != (out.Says != "") || len(out.Lines) > 1 && !strings.Contains(out.Says, fmt.Sprint(len(out.Lines), " steps")) {
			t.Errorf("%s: %d lines, %q", n, len(out.Lines), out.Says)
		}
		for _, l := range out.Lines {
			for _, w := range l.Words {
				if w.Text == "" || strings.Contains(w.Text, " # ") {
					t.Errorf("%s: bad word in %q", n, l.Text)
				}
			}
		}
	}
}

func TestHLP01_T03_TheDifferenceIsNamed(t *testing.T) {
	out, err := build(CommandIn{Action: "security.firewall.set"}, "SEC-02", nil)
	if err != nil || len(out.Differs) == 0 {
		t.Fatalf("%v %+v", err, out)
	}
}

func TestHLP01_SecretsAndHostileValues(t *testing.T) {
	secret := "AKIA" + "IOSFODNN7EXAMPLE"
	b := &builder{in: obj{}, secrets: redact.New(nil)}
	if w := b.w("password="+secret, ""); strings.Contains(w.Text, secret) || !b.blanks {
		t.Errorf("a secret is shown: %+v", w)
	}
	// What bash makes of the line is the value again and nothing else.
	for _, v := range []string{"", "a b", "it's", "$(touch /tmp/nv-hlp)", "`id`", "a\nb", "\x1b[31mred", "-rf", "*", "~", "=x", "a\\b'c", "\u202eevil", "é ü 漢", "#x", "!x", "\xff\xfe", "a;b|c&d"} {
		got, err := exec.Command("bash", "-c", "printf %s "+quote(v)).Output()
		if err != nil || string(got) != v {
			t.Errorf("%q became %q from %s (%v)", v, got, quote(v), err)
		}
		if strings.ContainsAny(quote(v), "\x1b\n\u202e") {
			t.Errorf("%q changes the screen", v)
		}
	}
}

func lib(t *testing.T) *library {
	t.Helper()
	l, err := loadLibrary()
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestHLP06_T06_EnoughNumbersAndMessages(t *testing.T) {
	l := lib(t)
	if len(l.codes) < 1500 {
		t.Errorf("%d own numbers", len(l.codes))
	}
	if len(l.messages) < 500 {
		t.Errorf("%d messages", len(l.messages))
	}
	for c := range l.codes {
		e, ok := l.own1(c)
		if !ok || e.Effect == "" || e.Next == "" || len(e.Causes) == 0 && e.Message == "" {
			t.Errorf("%s has no complete page: %+v", c, e)
		}
	}
}

func TestHLP06_EveryMessageFindsItself(t *testing.T) {
	l := lib(t)
	for _, m := range l.messages {
		for _, p := range m.patterns {
			s := strings.ReplaceAll(p.text, "…", "x1")
			if f := l.look(s, ""); !slices.ContainsFunc(f, func(e Explained) bool { return e.Next == m.next }) {
				t.Errorf("%q does not find itself", s)
			}
		}
		if len(m.causes) == 0 || m.causes[0] == "" || m.effect == "" || m.next == "" {
			t.Errorf("%q is not complete", m.patterns[0].text)
		}
	}
}

func TestHLP06_OrdinaryTextIsNoError(t *testing.T) {
	l := lib(t)
	for _, s := range []string{"the garden is green today", "version 499 of my list", "HELLO WORLD", "I like cats", "port 1045 is used by my radio"} {
		if f := l.look(s, ""); len(f) > 0 {
			t.Errorf("%q is taken for %q", s, f[0].Message)
		}
	}
}

func TestHLP06_T03_TheLikelyCauseComesFirst(t *testing.T) {
	l := lib(t)
	n := 0
	for _, m := range l.messages {
		for i, c := range m.causes {
			at, rest, ok := strings.Cut(c, "} ")
			if !ok || c[0] != '{' || i == 0 {
				continue
			}
			n++
			s := strings.ReplaceAll(m.patterns[0].text, "…", "x1")
			if !slices.ContainsFunc(l.look(s, at[1:]), func(e Explained) bool { return e.Causes[0] == rest }) {
				t.Errorf("%q in %s does not begin with %q", s, at[1:], rest)
			}
		}
	}
	if n == 0 {
		t.Error("no message knows its window")
	}
}

func TestTheNumbersAreUpToDate(t *testing.T) {
	text, err := codes.Collect("../../..")
	if err != nil {
		t.Fatal(err)
	}
	var now codes.All
	if err := json.Unmarshal(text, &now); err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, c := range now.Own {
		have[c.Code] = true
	}
	var all codes.All
	b, _ := files.ReadFile("data/codes.json")
	if err := json.Unmarshal(b, &all); err != nil {
		t.Fatal(err)
	}
	for _, c := range all.Own {
		if !have[c.Code] {
			t.Errorf("%s is explained, but NOVA does not use it: go run ./tools/helpcodes", c.Code)
		}
		delete(have, c.Code)
	}
	if len(have) > 0 {
		t.Errorf("without a page: %v: go run ./tools/helpcodes", slices.Sorted(maps.Keys(have)))
	}
}

func fail(_ *core.Ctx, in target) (struct{}, error) {
	if in.ID == "bad" {
		return struct{}{}, fault.Spec("FIL-08-E1")
	}
	return struct{}{}, nil
}

type target struct {
	ID string `json:"id"`
}

func (t target) Object() core.Object { return core.Object{Kind: "file", ID: "f", Name: "f"} }

func TestHLP06_T01_TheNumberLeadsToThePage(t *testing.T) {
	k := coretest.New(t, Register, func(k *core.Kernel) error {
		core.Handle(k, core.Action{Name: "files.move", Feature: "FIL-08", Permission: core.SignedIn, Risk: core.Change}, fail)
		core.Handle(k, core.Action{Name: "files.access", Feature: "FIL-10", Permission: core.SignedIn, Risk: core.Change}, fail)
		return nil
	})
	o := k.As("Owner")
	o.Refused("files.move", target{"bad"}, "", "FIL-08-E1")
	o.Do("files.access", target{"good"}, "", nil)
	o.Do("files.move", target{"good"}, "", nil)
	var out ErrorOut
	o.Do("hlp.error", ErrorIn{Text: " fil-08-e1. "}, "", &out)
	if len(out.Found) != 1 || out.Found[0].Code != "FIL-08-E1" || out.Found[0].Module != "FIL" || out.Found[0].Next == "" {
		t.Fatalf("%+v", out)
	}
	if len(out.Before) != 1 || out.Before[0].Worked == "" || !slices.Equal(out.Before[0].Helped, []string{catalog.Features["FIL-10"].Title}) {
		t.Errorf("%+v", out.Before)
	}
	// Another person learns nothing about it.
	k.As("Guest").Do("hlp.error", ErrorIn{Text: "FIL-08-E1"}, "", &out)
	if len(out.Before) != 0 {
		t.Errorf("a guest sees %+v", out.Before)
	}
	// Every error of a wish is recorded, so a real number is found in a sentence.
	o.Do("hlp.error", ErrorIn{Text: "It says FIL-08-E1 when I move it"}, "", &out)
	if len(out.Found) == 0 || out.Found[0].Code != "FIL-08-E1" {
		t.Errorf("%+v", out.Found)
	}
}

func TestHLP06_T02_AnUnknownMessage(t *testing.T) {
	k := coretest.New(t, Register)
	var out ErrorOut
	k.As("Viewer").Do("hlp.error", ErrorIn{Text: "zorp frobnicated while rsync was humming"}, "", &out)
	if out.Says != "This message is not known yet." || len(out.Found) != 0 || len(out.Parts) != 1 || out.Parts[0].Text != "rsync" {
		t.Errorf("%+v", out)
	}
	k.As("Viewer").Refused("hlp.error", ErrorIn{Text: " "}, "", "INVALID")
}

func TestHLP06_APastedMessageIsCleaned(t *testing.T) {
	k := coretest.New(t, Register)
	s := k.Plant("password")
	var out ErrorOut
	k.As("Viewer").Do("hlp.error", ErrorIn{Text: "\x1b[31m2026-01-02T03:04:05Z bash: foo: command not found\x1b[0m password=" + s}, "", &out)
	if strings.Contains(out.Text, s) || strings.Contains(out.Text, "\x1b") || strings.Contains(out.Text, "2026") || len(out.Found) == 0 {
		t.Errorf("%+v", out)
	}
	if out.Found[0].More == "" {
		t.Errorf("no help of the other program: %+v", out.Found[0])
	}
	k.NoLeaks()
}

func TestHLP05_Search(t *testing.T) {
	k := coretest.New(t, dsk.Register, Register)
	v := k.As("Viewer")
	var out SearchOut
	// T02: nothing found.
	v.Do("hlp.search", SearchIn{Text: "wildcart"}, "", &out)
	if len(out.Results) > 0 && out.Says != "" || len(out.Results) == 0 && out.Says != "Nothing found for “wildcart”." {
		t.Errorf("%+v", out)
	}
	// A mistake in typing leads to the word that was meant.
	for _, w := range []string{"wildcart", "wildcartt", "certifcate", "bakcup"} {
		v.Do("hlp.search", SearchIn{Text: w}, "", &out)
		if len(out.Results) == 0 && len(out.Close) == 0 {
			t.Errorf("%s leads nowhere", w)
		}
	}
	v.Do("hlp.search", SearchIn{Text: "qqqqxzzz"}, "", &out)
	if out.Says == "" || out.Next == "" || len(out.Results) != 0 {
		t.Errorf("%+v", out)
	}
	// T04: Linux has its own small reference.
	v.Do("hlp.search", SearchIn{Text: "rsync"}, "", &out)
	if !slices.ContainsFunc(out.Results, func(h Hit) bool { return h.Kind == "command" && h.ID == "rsync" && h.Example != "" }) {
		t.Errorf("%+v", out.Results)
	}
	// A number leads to its page.
	v.Do("hlp.search", SearchIn{Text: "fil-08-e1"}, "", &out)
	if len(out.Results) == 0 || out.Results[0].Kind != "error" {
		t.Errorf("%+v", out.Results)
	}
	v.Refused("hlp.search", SearchIn{Text: " "}, "", "INVALID")
	v.Refused("hlp.search", SearchIn{Text: strings.Repeat("x", 501)}, "", "INVALID")
	v.Refused("hlp.article", idIn{"../data/own"}, "", fault.NotFound().Code)
	// T06: 95 of 100 within 100 milliseconds; here every average far below it.
	at := time.Now()
	for range 100 {
		v.Do("hlp.search", SearchIn{Text: "how do i get back a file i deletd yesterdey from the trash"}, "", nil)
	}
	if d := time.Since(at) / 100; d > 50*time.Millisecond {
		t.Errorf("a search takes %v", d)
	}
	// T07: the global search finds articles.
	var g struct{ Results []dsk.Found }
	v.Do("search.query", obj{"text": "terminal"}, "", &g)
	if !slices.ContainsFunc(g.Results, func(f dsk.Found) bool { return f.Kind == "article" }) {
		t.Errorf("%+v", g.Results)
	}
}

// What the search shows is finished text: values instead of their keys.
func TestHLP05_AnswersShowValues(t *testing.T) {
	o := coretest.New(t, Register).As("Owner")
	var out SearchOut
	o.Do("hlp.search", SearchIn{Text: "deleted file"}, "", &out)
	if out.Answer == nil || len(out.Results) == 0 {
		t.Fatalf("%+v", out)
	}
	all := ""
	for _, s := range out.Answer.Parts {
		all += s.Text
	}
	for _, r := range out.Results {
		all += r.Title + r.Text
	}
	if strings.Contains(all, "{value") || strings.Contains(all, "fil.") {
		t.Error(all)
	}
}

func TestHLP06_SpeaksToTheReader(t *testing.T) {
	for in, want := range map[string]string{
		"The person can empty old items first. Ask the person who did it.": "You can empty old items first. Ask the person who did it.",
		"The person fixes the record they entered.":                        "You fix the record you entered.",
		"The person's network is among them.":                              "Your network is among them.",
		"See [UPD-07 Go back](#upd-07).":                                   "See “Go back”.",
		"The person is the last Owner.":                                    "You are the last Owner.",
	} {
		if got := toYou(in); got != want {
			t.Errorf("%q", got)
		}
	}
	l := lib(t)
	for c := range l.codes {
		e, _ := l.own1(c)
		if all := strings.Join(e.Causes, " ") + e.Next; strings.Contains(all, "](") {
			t.Errorf("%s: %s", c, all)
		}
	}
}

func TestHLP07_ViewsAndWayBack(t *testing.T) {
	dir := t.TempDir()
	k := coretest.NewIn(t, dir, Register)
	o := k.As("Owner")
	var s State
	o.Do("hlp.state", struct{}{}, "", &s)
	if s.View != "normal" || s.Learning || len(s.Commands) != len(commands) {
		t.Fatalf("%+v", s)
	}
	out := ViewOut{}
	o.Do("hlp.view.set", ViewIn{Window: "files", View: "complete"}, "", &out)
	o.Do("hlp.view.set", ViewIn{View: "calm"}, "", &out)
	if out.Before != "normal" || out.State.View != "calm" || out.State.Windows["files"] != "complete" {
		t.Errorf("%+v", out)
	}
	// Somebody else keeps their own.
	k.As("Viewer").Do("hlp.state", struct{}{}, "", &s)
	if s.View != "normal" || len(s.Windows) != 0 {
		t.Errorf("%+v", s)
	}
	es, err := k.Audit.Query(t.Context(), `WHERE action='hlp.view.set' AND phase='done'`)
	if err != nil || len(es) != 2 {
		t.Errorf("%v %+v", err, es)
	}
	// T07: back, also later.
	o.Do("hlp.view.set", ViewIn{Window: "files"}, "", &out)
	out = ViewOut{}
	o.Do("hlp.view.set", ViewIn{View: "normal"}, "", &out)
	if out.Before != "calm" || len(out.State.Windows) != 0 {
		t.Errorf("%+v", out)
	}
	for _, in := range []ViewIn{{View: "loud"}, {}, {Window: "../x", View: "calm"}, {Window: "files", View: "x"}} {
		o.Refused("hlp.view.set", in, "", "INVALID")
	}
}

func TestHLP09_News(t *testing.T) {
	var m *module
	k := coretest.New(t, func(k *core.Kernel) (err error) { m, err = register(k); return err })
	d := k.As("Developer")
	var out News
	ask := func(c coretest.Caller, in NewsIn) News {
		t.Helper()
		out = News{}
		c.Do("hlp.news", in, "", &out)
		return out
	}
	m.news = []Point{
		{Version: "0.0.0-a1", Kind: "new", Module: "FIL", Text: "one"},
		{Version: "0.0.0-a2", Kind: "changed", Module: "FIL", Text: "two"},
		{Version: "0.0.0-a2", Kind: "removed", Module: "FIL", Text: "three", Instead: "other"},
		{Version: "0.0.0-a2", Kind: "new", Module: "FIL", Text: "four"},
		{Version: "0.0.0-a2", Kind: "removed", Module: "SEC", Permission: "people.manage", Text: "hidden"},
		{Version: "0.0.0-a3", Kind: "removed", Module: "GIT", Text: "unused"},
		{Version: "9.0.0", Kind: "removed", Module: "FIL", Text: "future"},
	}
	// The first visit ever is no return after an update.
	if n := ask(d, NewsIn{Modules: []string{"FIL"}}); len(n.Points) != 0 || len(n.All) != 5 {
		t.Fatalf("%+v", n)
	}
	back := func() {
		if _, err := k.Records.Exec(t.Context(), `UPDATE hlp_seen SET version='0.0.0-a0'`); err != nil {
			t.Fatal(err)
		}
	}
	back()
	n := ask(d, NewsIn{Modules: []string{"FIL"}})
	if len(n.Points) != 3 || n.Points[0].Text != "three" || n.Points[1].Text != "two" || n.Points[2].Kind != "new" {
		t.Errorf("%+v", n.Points)
	}
	if n.Says != "Three versions have passed since your last visit." {
		t.Errorf("%q", n.Says)
	}
	if n := ask(d, NewsIn{}); len(n.Points) != 0 {
		t.Errorf("nothing of it was used: %+v", n.Points)
	}
	// All, never, and once closed never again.
	set := func(v string) {
		if _, err := k.Settings.Set(t.Context(), "x", personOf(t, k, "Developer"), newsAfter, v); err != nil {
			t.Fatal(err)
		}
	}
	set("all")
	if n := ask(d, NewsIn{}); len(n.Points) != 3 || n.Points[0].Kind != "removed" || n.Points[1].Kind != "removed" {
		t.Errorf("%+v", n.Points)
	}
	set("never")
	if n := ask(d, NewsIn{Modules: []string{"FIL"}}); len(n.Points) != 0 || len(n.All) != 5 {
		t.Errorf("%+v", n)
	}
	set("for me")
	d.Do("hlp.news.seen", struct{}{}, "", nil)
	if n := ask(d, NewsIn{Modules: []string{"FIL"}}); len(n.Points) != 0 {
		t.Errorf("%+v", n.Points)
	}
	for _, p := range mustNews(t) {
		if !slices.Contains(order, p.Kind) || p.Text == "" || p.Version == "" || p.Kind == "removed" && p.Instead == "" {
			t.Errorf("%+v is not complete", p)
		}
	}
}

func mustNews(t *testing.T) []Point {
	t.Helper()
	l, err := loadNews()
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func personOf(t *testing.T, k *coretest.Kit, role string) string {
	t.Helper()
	k.As(role).Do("hlp.view.set", ViewIn{Window: "probe", View: "calm"}, "", nil)
	var id string
	if err := k.DB().QueryRow(`SELECT person FROM hlp_view WHERE window='probe'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestHLP08_ReportsSayWhatIsPublic(t *testing.T) {
	k := coretest.New(t, Register)
	v := k.As("Viewer")
	var r Report
	v.Do("hlp.report.prepare", ReportIn{Kind: "problem", Did: "I moved a file", Expected: "It moves", Happened: "It stayed", Code: "fil-08-e1", Module: "FIL"}, "", &r)
	for _, w := range []string{"### What did you do?", "I moved a file", "NOVA: 0.0.0-test", "Error: FIL-08-E1", "Part: FIL"} {
		if !strings.Contains(r.Text, w) {
			t.Errorf("%q is missing in\n%s", w, r.Text)
		}
	}
	if r.Title != "FIL-08-E1: It stayed" || r.Hole || r.Open != "" || r.Hidden != 0 {
		t.Errorf("%+v", r)
	}
	place = Place{Issues: "https://reports.example/nova/issues", Mail: "private@reports.example", Key: "ABCD"}
	t.Cleanup(func() { place = Place{} })
	v.Do("hlp.report.prepare", ReportIn{Kind: "problem", Did: "a", Happened: strings.Repeat("long ", 700), Code: "FIL-08-E1"}, "", &r)
	if !strings.HasPrefix(r.Search, place.Issues+"?q=FIL-08-E1") || !strings.HasPrefix(r.Open, place.Issues+"/new?") || len(r.Open) > 7000 {
		t.Errorf("%+v", r)
	}
	// A security hole never gets a public address.
	for _, in := range []ReportIn{{Kind: "hole", Did: "x"}, {Kind: "problem", Happened: "I could read other users' files without a password"}, {Kind: "idea", Did: "stop the SQL injection in search"}} {
		r = Report{}
		v.Do("hlp.report.prepare", in, "", &r)
		if !r.Hole || r.Open != "" || r.Search != "" || r.Place.Mail == "" || in.Kind != "hole" && r.Because == "" {
			t.Errorf("%+v gives %+v", in, r)
		}
	}
	for _, in := range []ReportIn{{Kind: "x", Did: "a"}, {Kind: "idea"}, {Kind: "idea", Did: strings.Repeat("x", 4001)}, {Kind: "idea", Did: "a", Code: "NO-SUCH"}, {Kind: "idea", Did: "a", Module: "ZZZ"}} {
		v.Refused("hlp.report.prepare", in, "", "INVALID")
	}
}

// Nothing in this module may open a connection (HLP-08, CONTRACT).
func TestHLP08_T06_NothingIsSent(t *testing.T) {
	out, err := exec.Command("grep", "-rlE", `"net/http"|"net"$|net\.Dial|http\.(Get|Post|Client)`, "--include=*.go", "--exclude=*_test.go", ".").Output()
	if len(out) > 0 {
		t.Errorf("%s can open a connection (%v)", out, err)
	}
}

func TestValuesReadLikeSpeech(t *testing.T) {
	for _, x := range []struct {
		n          int64
		unit, want string
	}{{240, "min", "4 hours"}, {1440, "minutes", "24 hours"}, {1, "h", "1 hour"}, {90, "s", "90 seconds"}, {30, "days", "30 days"}, {0, "min", "never"}, {80, "percent", "80 percent"}, {300, "", "300"}} {
		if got := amount(x.n, x.unit); got != x.want {
			t.Errorf("%d %s: %q", x.n, x.unit, got)
		}
	}
}
