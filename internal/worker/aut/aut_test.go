package aut

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// The test program is its own keeper, its own program for requests and its
// own crontab.
func TestMain(m *testing.M) {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	if len(os.Args) > 1 {
		var err error
		switch os.Args[1] {
		case "part":
			err = unit.Run(ctx, os.Args[2])
		case "scheduled-request":
			err = RunRequest(ctx)
		default:
			os.Exit(m.Run())
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const fakeCrontab = `#!/bin/sh
T="%s"
case "$1" in
-l) [ -e "$T.denied" ] && { echo "You (x) are not allowed to use this program (crontab)" >&2; exit 1; }
    [ -e "$T" ] || { echo "no crontab for x" >&2; exit 1; }; cat "$T";;
-) cat > "$T.new"; if [ -e "$T.refuse" ]; then echo "errors in crontab file" >&2; exit 1; fi
   if [ -e "$T.lossy" ]; then rm "$T.lossy"; head -1 "$T.new" > "$T"; else mv "$T.new" "$T"; fi;;
esac
`

func module(t *testing.T) *Module {
	t.Helper()
	exe, _ := os.Executable()
	d := t.TempDir()
	m := &Module{Home: d, Self: exe, Crontab: filepath.Join(d, "crontab"), Etc: filepath.Join(d, "etc"), Copies: filepath.Join(d, "state"),
		Units: &unit.Units{Root: filepath.Join(d, "runs"), Program: []string{exe, "part"}, Plain: true}}
	if err := os.WriteFile(m.Crontab, fmt.Appendf(nil, fakeCrontab, filepath.Join(d, "table")), 0o755); err != nil {
		t.Fatal(err)
	}
	return m
}

func code(err error) string {
	if err == nil {
		return ""
	}
	return fault.From(err).Code
}

func work(run, cmd string) Work {
	return Work{Run: "aut-s1-" + run, Title: "test", Command: cmd, LimitMs: 20_000, Priority: "low"}
}

func finish(t *testing.T, m *Module, w Work) State {
	t.Helper()
	if _, err := m.Start(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	s, err := m.Wait(t.Context(), w.Run)
	if err != nil || s.Running {
		t.Fatal(s, err)
	}
	return s
}

func TestAUT03_T01_RecordsARun(t *testing.T) {
	m := module(t)
	w := work("r1", "echo begin; pwd; echo \"$NAME\"; echo problem >&2; cat; exit 3")
	w.Env, w.Input, w.Watch = map[string]string{"NAME": "value"}, "from\ninput", []string{"problem", "absent"}
	s := finish(t, m, w)
	if s.Reason != unit.ByCrash || s.Code != 3 || s.Started == "" || s.Ended == "" || s.Peak == 0 || len(s.Seen) != 1 || s.Seen[0] != "problem" {
		t.Errorf("%+v", s)
	}
	text := strings.Join(s.Last, "\n")
	home, _ := filepath.EvalSymlinks(m.Home)
	for _, want := range []string{"begin", home, "value", "problem"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in %q", want, text)
		}
	}
	// Asking again for the same run never starts it twice.
	again, err := m.Start(t.Context(), w)
	if err != nil || again.Started != s.Started {
		t.Error(again, err)
	}
	var got []string
	if err := m.Follow(t.Context(), LogIn{Run: w.Run, Limit: 100}, func(o LogOut) error {
		for _, l := range o.Lines {
			got = append(got, l.S+l.T)
		}
		return nil
	}); err != nil || got[0] != "nstarted" || got[len(got)-1] != "nended crash 3" {
		t.Error(got, err)
	}
}

func TestSecretsAreHidden(t *testing.T) {
	m := module(t)
	w := work("r1", `echo "key is $KEY"`)
	w.Hand = &unit.Hand{Env: map[string]string{"KEY": "a-very-secret-value"}, Hide: []string{"a-very-secret-value"}}
	s := finish(t, m, w)
	if len(s.Last) != 1 || strings.Contains(s.Last[0], "very-secret") {
		t.Error(s.Last)
	}
	_ = filepath.Walk(m.Home, func(p string, i os.FileInfo, _ error) error {
		if i != nil && i.Mode().IsRegular() {
			if b, _ := os.ReadFile(p); bytes.Contains(b, []byte("very-secret")) {
				t.Error("the secret is in", p)
			}
		}
		return nil
	})
}

func TestAUT07_T02_TimeLimitEndsEverything(t *testing.T) {
	m := module(t)
	w := work("r1", "sleep 30 & sleep 30")
	w.LimitMs = 1000
	began := time.Now()
	if s := finish(t, m, w); s.Reason != unit.ByTime || time.Since(began) > 8*time.Second {
		t.Errorf("%+v %v", s, time.Since(began))
	}
}

func TestAUT08_T08_Stop(t *testing.T) {
	m := module(t)
	w := work("r1", "sleep 30")
	if s, err := m.Start(t.Context(), w); err != nil || !s.Running {
		t.Fatal(s, err)
	}
	if s, err := m.Stop(t.Context(), w.Run); err != nil || s.Running || s.Reason != unit.ByStop {
		t.Fatal(s, err)
	}
}

func TestAUT03_T02_KeepsTheEndOfALongOutput(t *testing.T) {
	m := module(t)
	s := finish(t, m, work("r1", `i=0; l=$(printf '%1000s' x); while [ $i -lt 12000 ]; do echo "$i$l"; i=$((i+1)); done; echo last`))
	if !s.Cut || s.Size > Output || s.Size < Output/2 || s.Last[len(s.Last)-1] != "last" {
		t.Errorf("cut %v, size %d, last %.40q", s.Cut, s.Size, s.Last[len(s.Last)-1])
	}
}

func TestKeepRemovesOldOutputs(t *testing.T) {
	m := module(t)
	for _, r := range []string{"a", "b", "c"} {
		finish(t, m, work(r, "echo "+r))
	}
	other := work("x", "true")
	other.Run = "aut-s11-x"
	finish(t, m, other)
	o, err := m.Keep(KeepIn{Schedule: "s1", Days: 90, Bytes: 1}) // the latest always stays
	if err != nil || len(o.Removed) != 2 {
		t.Fatal(o, err)
	}
	if o, err = m.Keep(KeepIn{Schedule: "s1"}); err != nil || len(o.Removed) != 1 {
		t.Fatal(o, err)
	}
	if s, _ := m.State(other.Run); !s.Known {
		t.Error("the output of another schedule is gone")
	}
	if _, err := m.Keep(KeepIn{Schedule: "../x"}); code(err) != "NOT-FOUND" {
		t.Error(err)
	}
}

func TestAUT01_T05_UnfittingWork(t *testing.T) {
	m := module(t)
	for name, change := range map[string]func(*Work){
		"run": func(w *Work) { w.Run = "aut-../x" }, "other run": func(w *Work) { w.Run = "shop-web" }, "nothing": func(w *Work) { w.Command = "" }, "both": func(w *Work) { w.Request = &Request{Method: "GET", URL: "http://x"} },
		"zero": func(w *Work) { w.Command = "a\x00b" }, "shell": func(w *Work) { w.Shell = "/tmp/x" }, "folder": func(w *Work) { w.Dir = "etc" }, "no folder": func(w *Work) { w.Dir = "/no/such/folder" },
		"short": func(w *Work) { w.LimitMs = 10 }, "long": func(w *Work) { w.LimitMs = 8 * 86_400_000 }, "priority": func(w *Work) { w.Priority = "root" }, "variable": func(w *Work) { w.Env = map[string]string{"A=B": "x"} },
		"input": func(w *Work) { w.Input = "a\n" + inputEnd + "\nrm x" }, "word": func(w *Work) { w.Watch = []string{""} },
	} {
		w := work("r1", "true")
		change(&w)
		if _, err := m.Start(t.Context(), w); err == nil {
			t.Error(name, "was accepted")
		}
	}
	for _, r := range []Request{{"GET", "file:///etc/passwd", nil, ""}, {"GET", "http://u:p@x/", nil, ""}, {"RUN", "http://x", nil, ""}, {"GET", "http://x/a b", nil, ""}, {"GET", "http://x", map[string]string{"A\r\nB": "c"}, ""}, {"GET", "http://x", map[string]string{"A": "c\r\nX: y"}, ""}} {
		if r.Check() == nil {
			t.Error(r)
		}
	}
}

func TestRequest(t *testing.T) {
	away := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("a header reached another server", r.Header) }))
	defer away.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/bad":
			w.WriteHeader(503)
		case "/away":
			http.Redirect(w, r, away.URL, http.StatusTemporaryRedirect)
		default:
			fmt.Fprintf(w, "%s %s %s", r.Method, r.Header.Get("Authorization"), b)
		}
	}))
	defer srv.Close()
	m := module(t)
	do := func(run, method, path string, h map[string]string) State {
		w := work(run, "")
		w.Request = &Request{Method: method, URL: srv.URL + path, Headers: h, Body: "x=${KEY}"}
		w.Hand = &unit.Hand{Env: map[string]string{"KEY": "token-12345678"}, Hide: []string{"token-12345678"}}
		return finish(t, m, w)
	}
	auth := map[string]string{"Authorization": "Bearer ${KEY}"}
	if s := do("a", "POST", "/", auth); s.Code != 0 || s.Reason != unit.ByExit || !strings.Contains(s.Last[1], "200 OK") || strings.Contains(strings.Join(s.Last, ""), "12345678") {
		t.Errorf("%+v", s)
	}
	if s := do("b", "GET", "/bad", auth); s.Code == 0 || !strings.Contains(s.Last[len(s.Last)-1], "503") {
		t.Errorf("%+v", s)
	}
	if s := do("c", "GET", "/away", auth); s.Code == 0 || !strings.Contains(s.Last[len(s.Last)-1], "another server") {
		t.Errorf("%+v", s)
	}
	if s := do("d", "GET", "/", map[string]string{"X": "${NONE}"}); s.Code == 0 || !strings.Contains(s.Last[len(s.Last)-1], "NONE") {
		t.Errorf("%+v", s)
	}
}

func TestAUT08_LookRunsNothing(t *testing.T) {
	m := module(t)
	l, err := m.Look(t.Context(), work("r", "touch "+m.Home+"/made"))
	if err != nil || !l.DirOK || l.Program != "touch" || !strings.HasSuffix(l.Found, "/touch") {
		t.Errorf("%+v %v", l, err)
	}
	if _, err := os.Stat(m.Home + "/made"); err == nil {
		t.Error("the command has run")
	}
	if l, _ = m.Look(t.Context(), work("r", "if true; then")); l.Syntax == "" {
		t.Errorf("%+v", l)
	}
	if l, _ = m.Look(t.Context(), work("r", "A=1 no-such-program-x --y")); l.Program != "no-such-program-x" || l.Found != "" {
		t.Errorf("%+v", l)
	}
	w := work("r", "true")
	w.Dir = "/no/such"
	if l, err = m.Look(t.Context(), w); err != nil || l.DirOK {
		t.Errorf("%+v %v", l, err)
	}
}

func TestAUT02_TablesTakeAndGive(t *testing.T) {
	m := module(t)
	p := filepath.Join(m.Home, "table")
	const text = "A=1\n0 3 * * * /opt/backup >/dev/null 2>&1\n# mine\n5 5 * * * other\n"
	for n, c := range map[string]string{p: text, m.Etc + "/crontab": "25 7 * * * root test -x /usr/sbin/anacron || run-parts --report /etc/cron.daily\n", m.Etc + "/cron.d/app": "0 * * * * www-data /srv/app/tick\n", m.Etc + "/cron.d/app.dpkg-old": "0 * * * * root no\n", m.Etc + "/cron.daily/logrotate": "#!/bin/sh\n"} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(n), 0o755), os.WriteFile(n, []byte(c), 0o755)); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	l, err := m.Tables(ctx)
	if err != nil || len(l) != 4 || l[0].Kind != "own" || len(l[0].Entries) != 2 || l[2].Entries[0].Account != "www-data" || len(l[1].Entries) != 0 {
		t.Fatalf("%+v %v", l, err)
	}
	if d := l[3]; d.Kind != "folder" || d.Entries[0].When != "25 7 * * *" {
		t.Errorf("%+v", d)
	}
	e := l[0].Entries[0]
	take := TakeIn{Print: l[0].Print, Line: e.Line, Text: e.Text, Schedule: "s1"}
	if err := m.Take(ctx, take); err != nil {
		t.Fatal(err)
	}
	if err := m.Take(ctx, take); err != nil { // after a lost answer
		t.Fatal(err)
	}
	if l, _ := m.Tables(ctx); l[0].Entries[0].Taken != "s1" || l[0].Entries[1].Taken != "" {
		t.Errorf("%+v", l[0])
	}
	if o, err := m.Give(ctx, GiveIn{Schedule: "s1", Text: e.Text}); err != nil || o.Appended {
		t.Fatal(o, err)
	}
	if b, _ := os.ReadFile(p); string(b) != text {
		t.Fatalf("%q", b)
	}
	// Whatever goes wrong, the table is as it was.
	touch := func(x string) { _ = os.WriteFile(p+x, nil, 0o600) }
	touch(".refuse")
	if err := m.Take(ctx, take); code(err) != "AUT-TABLE-REFUSED" {
		t.Error(err)
	}
	os.Remove(p + ".refuse")
	touch(".lossy")
	if err := m.Take(ctx, take); code(err) != "AUT-TABLE-REFUSED" {
		t.Error(err)
	}
	if b, _ := os.ReadFile(p); string(b) != text {
		t.Fatalf("%q", b)
	}
	take.Print = "old"
	if err := m.Take(ctx, take); code(err) != "AUT-TABLE-CHANGED" {
		t.Error(err)
	}
	touch(".denied")
	if err := m.Take(ctx, take); code(err) != "AUT-TABLE-CLOSED" {
		t.Error(err)
	}
	for _, x := range []GiveIn{{"s1", "a\nb"}, {"s1", ""}, {"../x", "a"}} {
		if _, err := m.Give(ctx, x); code(err) == "" {
			t.Error(x)
		}
	}
	if c, _ := os.ReadDir(m.Copies + "/crontab"); len(c) == 0 {
		t.Error("no copy of the former table")
	}
}
