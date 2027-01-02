package sec

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/accounts"
	"github.com/nova-desktop/nova/internal/helper/sec/secapi"
	"github.com/nova-desktop/nova/internal/ops"
)

func TestSEC07_T01_FourKindsOfLines(t *testing.T) {
	at := time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)
	all := []accounts.Account{{Name: "root", UID: 0}, {Name: "robin", UID: 1001}}
	var l []record
	add := func(ref string, uid int, comm, text string) {
		at = at.Add(time.Second)
		l = append(l, record{line{"m", at, text}, uid, comm, ref})
	}
	add("a", 0, "sshd", "Accepted publickey for robin from 203.0.113.9 port 51000 ssh2: ED25519 SHA256:F/58PoiRDJCJ5SjWt/fibSrlVaOH98Zc+CUbK4yxIt0")
	add("a", 0, "sshd", "pam_unix(sshd:session): session opened for user robin(uid=1001) by robin(uid=0)")
	add("b", 1001, "sudo", "robin : TTY=pts/0 ; PWD=/home/robin ; USER=root ; COMMAND=/usr/bin/mysql -psecret-word")
	add("b", 1001, "sudo", "pam_unix(sudo:session): session opened for user root(uid=0) by robin(uid=1001)")
	add("b", 1001, "sudo", "pam_unix(sudo:session): session closed for user root")
	// Somebody claims that it was another account: the number tells.
	add("c", 1001, "sudo", "root : TTY=pts/0 ; PWD=/ ; USER=root ; COMMAND=/bin/sh")
	add("d", 1001, "sudo", "robin : 3 incorrect password attempts ; TTY=pts/0 ; PWD=/ ; USER=root ; COMMAND=/usr/bin/id")
	add("e", 0, "su", "(to root) robin on pts/1")
	add("e", 0, "su", "pam_unix(su:session): session opened for user root(uid=0) by robin(uid=1001)")
	add("f", 1001, "su", "pam_unix(su:session): session opened for user root(uid=0) by root(uid=0)") // forged
	add("g", 0, "login", "pam_unix(login:session): session opened for user root(uid=0) by LOGIN(uid=0)")
	add("g", 0, "login", "ROOT LOGIN ON tty1")
	add("h", 0, "login", "FAILED LOGIN (1) ON '/dev/tty1' FOR 'my-password', Authentication failure")
	add("a", 0, "sshd", "pam_unix(sshd:session): session closed for user robin")
	add("i", 0, "sshd", "Failed password for root from 198.51.100.7 port 4000 ssh2")
	add("i", 0, "sshd", "Failed password for invalid user x from 198.51.100.7 port 4000 ssh2")
	in, ends, tried := readSignins(l, all)
	b, _ := json.Marshal(in)
	if strings.Contains(string(b), "secret-word") || strings.Contains(string(b), "my-password") {
		t.Errorf("typed words are in the answer: %s", b)
	}
	if len(in) != 7 {
		t.Fatalf("%d: %s", len(in), b)
	}
	if x := in[0]; x.Kind != secapi.ViaSSH || x.Method != "publickey" || x.Fingerprint == "" || x.Ref != "a" {
		t.Errorf("%+v", x)
	}
	if x := in[1]; x.Program != "/usr/bin/mysql" || x.As != "root" || x.Account != "robin" || x.Failed {
		t.Errorf("%+v", x)
	}
	if in[2].Account != "robin" {
		t.Errorf("a forged account was believed: %+v", in[2])
	}
	if !in[3].Failed || in[4].Program != "su" || in[4].Account != "robin" {
		t.Errorf("%+v %+v", in[3], in[4])
	}
	if in[5].TTY != "tty1" || in[5].Kind != secapi.ViaConsole || !in[6].Failed || in[6].Account != "" {
		t.Errorf("%+v %+v", in[5], in[6])
	}
	if len(ends) != 2 || len(tried) != 1 || tried[0].Count != 2 || tried[0].Accounts != 2 {
		t.Errorf("%+v %+v", ends, tried)
	}
}

func talk(t *testing.T) *ops.Call {
	return &ops.Call{Context: t.Context(), Log: slog.New(slog.DiscardHandler)}
}

func TestSEC07_E1_GapsAndHostileValues(t *testing.T) {
	now := time.Now()
	old := now.Add(-time.Hour)
	var ran [][]string
	h := scratch(t, "", nil)
	h.run = func(_ context.Context, _ string, argv ...string) (string, error) {
		ran = append(ran, argv)
		if strings.Contains(strings.Join(argv, " "), "+1") {
			b, _ := json.Marshal(map[string]string{"__REALTIME_TIMESTAMP": itoa64(old.UnixMicro())})
			return string(b) + "\n", nil
		}
		return "", nil
	}
	in := secapi.GapsIn{Spans: []secapi.Span{{From: now.Add(-3 * time.Hour), To: now.Add(-2 * time.Hour)}, {From: now.Add(-30 * time.Minute), To: now.Add(-20 * time.Minute)}}}
	out, err := h.gaps(talk(t), in)
	if err != nil || len(out.Empty) != 1 || !out.Empty[0].From.Equal(in.Spans[1].From) || out.Lasting {
		t.Fatalf("%+v %v", out, err)
	}
	for _, s := range []secapi.Span{{}, {From: now, To: now.Add(-time.Hour)}, {From: now.Add(-48 * time.Hour), To: now}, {From: now, To: now.Add(time.Hour)}} {
		if _, err := h.gaps(talk(t), secapi.GapsIn{Spans: []secapi.Span{s}}); err == nil {
			t.Errorf("accepted %+v", s)
		}
	}
	if _, err := h.gaps(talk(t), secapi.GapsIn{Spans: make([]secapi.Span, mostSpans+1)}); err == nil {
		t.Error("too many spans")
	}
	ran = nil
	for _, x := range []secapi.SigninsIn{{}, {Since: now.AddDate(-2, 0, 0)}, {After: "--vacuum-time=1s"}, {After: "s=ab;i=1\n--rotate"}, {After: strings.Repeat("s=a;", 200)}} {
		if _, err := h.signins(talk(t), x); err == nil {
			t.Errorf("accepted %+v", x)
		}
	}
	if len(ran) != 0 {
		t.Errorf("ran %v", ran)
	}
	h.run = func(context.Context, string, ...string) (string, error) { return "", errors.New("no journal") }
	if _, err := h.signins(talk(t), secapi.SigninsIn{Since: old}); err == nil {
		t.Error("unreadable records counted as no sign-ins")
	}
}

func itoa64(n int64) string { b, _ := json.Marshal(n); return string(b) }

func TestSEC17_T05_HostileValues(t *testing.T) {
	h := scratch(t, "", nil)
	h.run = func(_ context.Context, in string, argv ...string) (string, error) {
		t.Errorf("ran %v with %s", argv, in)
		return "", nil
	}
	for _, x := range []secapi.IdentitySet{{}, {Mode: "open"}, {Mode: secapi.IdentityWatch, Accounts: []string{"robin"}}, {Mode: secapi.IdentityOff, Containers: true}, {Mode: secapi.IdentityGuard, Accounts: []string{"1001 } accept"}},
		{Mode: secapi.IdentityGuard, Accounts: []string{"nobody-there"}}, {Mode: secapi.IdentityGuard, Accounts: make([]string, 201)}} {
		if _, err := h.identitySet(talk(t), x); err == nil {
			t.Errorf("accepted %+v", x)
		}
	}
}
