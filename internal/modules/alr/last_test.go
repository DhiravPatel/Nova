package alr

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/mon"
)

// A restart within the seconds in which alerts are gathered loses no message,
// and the next start does not tell it twice.
func TestALR08_RestartWhileGathering(t *testing.T) {
	dir := t.TempDir()
	t.Run("before", func(t *testing.T) {
		b := setupIn(t, dir)
		b.proven("slack", Warning, Config{}, Secret{URL: hook})
		b.disk = 96
		for range 40 {
			b.step()
			if len(b.overview().Open) > 0 {
				break
			}
			b.pass(5 * time.Second)
		}
		if o := b.overview(); len(o.Open) != 1 || len(b.m.group) == 0 {
			t.Fatalf("%+v", o)
		}
	})
	t.Run("after", func(t *testing.T) {
		b := setupIn(t, dir)
		b.disk = 96
		b.run(time.Minute)
		if l := b.sent(); len(l) != 1 || !strings.Contains(string(l[0].Body), "96 percent") {
			t.Fatalf("%d messages", len(l))
		}
	})
	b := setupIn(t, dir)
	b.disk = 96
	b.run(time.Minute)
	if l := b.sent(); len(l) != 0 {
		t.Fatalf("told again: %s", l[0].Body)
	}
}

// The end of an alert is not lost either.
func TestALR08_RestartBeforeTheGoodNews(t *testing.T) {
	dir := t.TempDir()
	t.Run("before", func(t *testing.T) {
		b := setupIn(t, dir)
		b.proven("slack", Warning, Config{}, Secret{URL: hook})
		b.disk = 96
		b.run(2 * time.Minute)
		b.disk = 40
		for range 40 {
			b.step()
			if len(b.overview().Open) == 0 {
				return
			}
			b.pass(5 * time.Second)
		}
		t.Fatal("it stays open")
	})
	b := setupIn(t, dir)
	b.run(time.Minute)
	if l := b.sent(); len(l) != 1 || !strings.Contains(string(l[0].Body), "Solved") {
		t.Fatalf("%d messages", len(l))
	}
}

func (b *bench) store(ch string, n int, kind, sev string) {
	b.T.Helper()
	for i := range n {
		msg := b.m.message(kind, []told{{Alert{ID: core.NewID(), Rule: diskWill, Severity: sev, Title: "Number " + string(rune('A'+i)) + ".", Began: core.FormatTime(b.now), First: "x"}, "open"}})
		if kind == "summary" {
			msg = b.m.message(kind, nil)
			msg.Title, msg.Severity = "Your quiet time has ended.", sev
		}
		if err := b.m.enqueue(context.Background(), ch, msg); err != nil {
			b.T.Fatal(err)
		}
	}
}

// After a night without a network everything arrives, but not as a flood: also
// messages that cannot be joined stay within the limit.
func TestALR08_AfterANightWithoutNetwork(t *testing.T) {
	b := setup(t)
	ch := b.proven("slack", Notice, Config{}, Secret{URL: hook})
	b.mu.Lock()
	b.fail = fault.New(503, "ALR-UNREACHABLE", "Nobody answers.", "").With("again", true)
	b.mu.Unlock()
	b.store(ch.ID, 25, "alert", Warning)
	b.store(ch.ID, 24, "alert", Critical)
	b.store(ch.ID, 15, "summary", Notice)
	b.run(10 * time.Hour)
	if len(b.sent()) != 0 {
		t.Fatal("sent")
	}
	b.mu.Lock()
	b.fail = nil
	b.mu.Unlock()
	b.run(9 * time.Hour) // the longest pause
	l, all := b.sent(), ""
	for _, p := range l {
		all += string(p.Body)
	}
	for i := range 24 {
		if c := "Number " + string(rune('A'+i)) + "."; strings.Count(all, "Critical: "+c)+strings.Count(all, "[Critical]") == 0 {
			t.Errorf("%s is missing", c)
		}
	}
	// A moment after the other, never more than ten in one hour below critical.
	var sent []string
	rows, err := b.DB().Query(`SELECT sent_at FROM alr_delivery WHERE channel=? AND state='sent' AND severity<>'critical' ORDER BY sent_at`, ch.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		sent = append(sent, s)
	}
	for i := 10; i < len(sent); i++ {
		if core.ParseTime(sent[i]).Sub(core.ParseTime(sent[i-10])) < time.Hour {
			t.Fatalf("more than ten in an hour: %s and %s", sent[i-10], sent[i])
		}
	}
	var open int
	if err := b.DB().QueryRow(`SELECT count(*) FROM alr_delivery WHERE channel=? AND state IN ('waiting','failed')`, ch.ID).Scan(&open); err != nil || open != 0 {
		t.Fatalf("%d are left, %v", open, err)
	}
}

// What the packages do: their services and projects are quiet, everything
// beside them is not, and what stays broken is told at the end (ALR-06).
func TestALR06_UpdateOfPackages(t *testing.T) {
	b := setup(t)
	b.proven("slack", Warning, Config{}, Secret{URL: hook})
	nginx, db := core.Object{Kind: "service", ID: "nginx.service", Name: "nginx"}, core.Object{Kind: "service", ID: "mariadb.service", Name: "mariadb"}
	shop := core.Object{Kind: "service", ID: "nova-shop.service", Name: "nova-shop", Project: "p1"}
	w := Work{Key: "packages", Objects: []core.Object{{Kind: "service", ID: nginx.ID}, {Kind: "project", ID: "p1"}}, For: time.Hour, Reason: "the update of packages", By: "Kim"}
	b.m.Pause(context.Background(), w)
	// Core began again and takes the job up: still one quiet time.
	end := b.m.Pause(context.Background(), w)
	var l []windowOut
	b.As("Owner").Do("alerts.windows", struct{}{}, "", &l)
	if len(l) != 1 || !l[0].Open {
		t.Fatalf("%+v", l)
	}
	for _, o := range []core.Object{nginx, shop, db} {
		b.m.Raise(svcFailed, o, 0, "")
	}
	b.run(5 * time.Minute)
	if o := b.overview(); len(o.Open) != 1 || o.Open[0].Object.ID != db.ID || len(b.sent()) != 1 {
		t.Fatalf("%d open, %d sent", len(o.Open), len(b.sent()))
	}
	b.m.Clear(svcFailed, shop)
	end()
	b.run(3 * time.Minute)
	o := b.overview()
	if len(o.Open) != 2 || !slices.ContainsFunc(o.Open, func(a *Alert) bool { return a.Object.ID == nginx.ID }) {
		t.Fatalf("%+v", o.Open)
	}
}

// Many quiet times of people leave room for planned work.
func TestALR06_PauseBesideManyWindows(t *testing.T) {
	b := setup(t)
	for range mostWindows {
		b.m.windows = append(b.m.windows, &Window{ID: core.NewID(), For: forServer, From: core.FormatTime(b.now.Add(time.Hour)), Until: core.FormatTime(b.now.Add(2 * time.Hour)), End: core.FormatTime(b.now.Add(2 * time.Hour))})
	}
	defer b.m.Pause(context.Background(), Work{Key: "x", Objects: []core.Object{{Kind: "service", ID: "a.service"}}, For: time.Hour, Reason: "a test"})()
	var n int
	if err := b.DB().QueryRow(`SELECT count(*) FROM alr_window WHERE id<>''`).Scan(&n); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}

// Nobody forgets the ways of a person who has left, and their quiet time does
// not go on.
func TestALR06_SomebodyLeaves(t *testing.T) {
	b := setup(t)
	ch := b.proven("slack", Warning, Config{}, Secret{URL: hook})
	var id string
	if err := b.DB().QueryRow(`SELECT person FROM alr_channel WHERE id=?`, ch.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	b.As("Owner").Do("alerts.window.set", windowIn{For: forPerson, Target: id, Minutes: 60, Reason: "Holiday"}, "", nil)
	b.run(10 * time.Second)
	b.m.gone(context.Background(), core.Event{Object: core.Object{Kind: "person", ID: id, Name: "Sam"}, Data: core.Data{"person": id}})
	if !slices.ContainsFunc(b.notes(), func(n struct{ Title, Body, Severity string }) bool {
		return strings.Contains(n.Title, `"Sam" has left`) && strings.Contains(n.Body, ch.Name) && !strings.Contains(n.Body, "SECRET")
	}) {
		t.Fatalf("%+v", b.notes())
	}
	if b.m.quietFor(id, Warning, b.now.Add(time.Second)) != nil {
		t.Fatal("still quiet")
	}
}

// Names come from the server and from people. None of them can add a line to
// the head of a mail or a further recipient.
func TestALR03_HostileNamesInMails(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	evil := "x\r\nBcc: evil@example.org\r\n\r\nbody\u2028"
	a := Alert{ID: "a1", Rule: svcFailed, Severity: Critical, Title: evil, Detail: evil, First: evil, By: evil, Note: evil, Began: core.FormatTime(now), Object: core.Object{Name: evil}}
	for _, what := range []string{"open", "again", "repeat", "taken", "closed", "resolved"} {
		msg := Message{Kind: "alert", Server: evil, Label: evil, Severity: Critical, Alerts: []AlertInMail{inMail(told{a, what})}}
		b, err := mailBody(msg, "id", "NOVA <nova@example.org>", []string{"Kim <kim@example.org>"}, now)
		if err != nil {
			t.Fatal(err)
		}
		head, _, _ := strings.Cut(string(b), "\r\n\r\n")
		if strings.Contains(strings.ToLower(head), "\nbcc:") || strings.Count(head, "\r\nTo: ") != 1 {
			t.Errorf("%s: %s", what, head)
		}
		for _, l := range strings.Split(strings.TrimSuffix(string(b), "\r\n"), "\r\n") {
			if strings.ContainsAny(l, "\r\n") {
				t.Errorf("%s: a loose end of a line in %q", what, l)
			}
		}
	}
	for _, x := range []string{"a@example.org\r\nRCPT TO:<evil@example.org>", "a@example.org\nBcc: x@y.z", "a@example.org, b@example.org", ""} {
		if _, err := mailBody(Message{Kind: "test"}, "id", "nova@example.org", []string{x}, now); err == nil {
			t.Errorf("accepted %q", x)
		}
		b := setup(t)
		if _, err := b.As("Owner").Confirmed().Try("alerts.channel.save", channelIn{Name: "m", Kind: "email", Severity: Warning,
			Config: Config{Host: "mail.example.org", Port: 587, Security: "starttls", From: "nova@example.org", To: []string{x}}}, ""); err == nil {
			t.Errorf("stored %q", x)
		}
	}
}

// What was refused leaves no trace of the secret, whatever the reason was.
func TestALR03_SecretsInNoRecord(t *testing.T) {
	b := setup(t)
	ch := b.proven("slack", Warning, Config{}, Secret{URL: hook})
	b.mu.Lock()
	b.fail = fault.New(502, "ALR-REFUSED", "The other side refuses the message.", "").With("status", 403)
	b.mu.Unlock()
	b.store(ch.ID, 1, "alert", Warning)
	b.run(time.Minute)
	for _, table := range []string{"alr_delivery", "alr_channel", "alr_alert", "alr_history", "alr_meta"} {
		rows, err := b.DB().Query(`SELECT * FROM ` + table)
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			v := make([]any, len(cols))
			p := make([]any, len(cols))
			for i := range v {
				p[i] = &v[i]
			}
			if err := rows.Scan(p...); err != nil {
				t.Fatal(err)
			}
			if s, _ := json.Marshal(v); strings.Contains(string(s), "SECRETPART") {
				t.Errorf("%s: %s", table, s)
			}
			for _, x := range v {
				if y, ok := x.([]byte); ok && strings.Contains(string(y), "SECRETPART") {
					t.Errorf("%s holds it openly", table)
				}
			}
		}
		rows.Close()
	}
}

func (f *fullMon) Limited(from float64) (out []mon.Near, ok bool) {
	for _, n := range f.near {
		if n.Percent >= from {
			out = append(out, n)
		}
	}
	return out, !f.blind
}

func (f *fullMon) Undecided() []string { return f.undecided }

// CTR-09: a container that comes close to its own limit.
func TestALR01_ContainerNearItsLimit(t *testing.T) {
	b, f := full(t)
	b.proven("slack", Warning, Config{}, Secret{URL: hook})
	at := func(p float64) {
		f.near = []mon.Near{{Object: box(1), Percent: p, Used: uint64(p * 5 * (1 << 20)), Limit: 500 << 20}, {Object: box(2), Percent: 30, Limit: 500 << 20}}
	}
	at(89)
	b.run(10 * time.Minute)
	if o := b.overview(); len(o.Open) != 0 {
		t.Fatalf("%+v", o.Open[0])
	}
	at(93)
	b.run(4 * time.Minute)
	if len(b.overview().Open) != 0 {
		t.Fatal("a short peak is no alert")
	}
	b.run(2 * time.Minute)
	o := b.overview()
	if len(o.Open) != 1 || o.Open[0].Rule != nearLimit || o.Open[0].Object.ID != box(1).ID || o.Open[0].Severity != Warning || !strings.Contains(o.Open[0].Title, "93 percent") || o.Open[0].Detail != "It uses 465 MB of 500 MB. At the limit the system stops a program in it." {
		t.Fatalf("%+v", o.Open)
	}
	if l := b.sent(); len(l) != 1 || !strings.Contains(string(l[0].Body), "93 percent") {
		t.Fatalf("%d messages", len(l))
	}
	// Around the value it does not ring again and again, and nobody knows is
	// not the same as solved.
	at(87)
	b.run(5 * time.Minute)
	f.near, f.blind = nil, true
	b.run(10 * time.Minute)
	if len(b.overview().Open) != 1 {
		t.Fatal("it ended")
	}
	f.blind = false
	b.run(2 * time.Minute)
	if len(b.overview().Open) != 0 || len(b.sent()) != 2 {
		t.Fatalf("%d messages", len(b.sent()))
	}
	// The value can be changed like that of every other rule.
	b.As("Owner").Do("alerts.rule.set", map[string]any{"id": nearLimit, "threshold": 70.0, "on": true}, "", nil)
	at(75)
	b.run(6 * time.Minute)
	if len(b.overview().Open) != 1 {
		t.Fatal("the own value does not count")
	}
}

// An alert about the allowance lives through a restart.
func TestALR01_UndecidedIsNotSolved(t *testing.T) {
	b, f := full(t)
	f.trouble = []mon.Trouble{{Rule: burst, Object: core.Object{Kind: "server", ID: "server"}}}
	b.run(time.Minute)
	f.trouble, f.undecided = nil, []string{burst}
	b.run(5 * time.Minute)
	if len(b.overview().Open) != 1 {
		t.Fatal("it ended although nobody had looked")
	}
	f.undecided = nil
	b.run(2 * time.Minute)
	if len(b.overview().Open) != 0 {
		t.Fatal("it stays")
	}
}
