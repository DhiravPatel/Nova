package git

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
)

// withHelper writes a credential helper into the settings of the server and of
// the person, in general and for the one host.
func withHelper(t *testing.T, m *Module, host, script string) {
	t.Helper()
	dir := t.TempDir()
	helper := filepath.Join(dir, "helper")
	if err := os.WriteFile(helper, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	put(t, dir, "system", "[credential]\n\thelper = "+helper+"\n")
	put(t, m.Home, ".gitconfig", "[credential]\n\thelper = "+helper+"\n[credential \""+host+"\"]\n\thelper = "+helper+"\n")
	env := slices.DeleteFunc(slices.Clone(m.Env), func(s string) bool { return s == noSettings })
	env = append(env, "GIT_CONFIG_SYSTEM="+filepath.Join(dir, "system"))
	// Apple's git has built-in settings with a helper for the Keychain, which no
	// variable replaces. There the settings of the person have to be enough.
	for _, g := range []string{m.Git, "/opt/homebrew/bin/git", "/usr/local/bin/git"} {
		if _, err := os.Stat(g); err != nil {
			continue
		}
		try := &Module{Git: g, Home: m.Home, Allow: m.Allow, Env: env}
		a, err := try.run(bg, call{dir: "/", args: []string{"config", "--get-all", "credential.helper"}})
		if err == nil && strings.TrimSpace(string(a.out)) == helper+"\n"+helper {
			m.Git, m.Env = g, env
			return
		}
	}
	t.Log("the settings of the server cannot be replaced here; only those of the person are tested")
}

func text(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

// GIT-R2: what a person gives to NOVA for one operation reaches no helper.
func TestGIT01_R2_HelpersGetNothing(t *testing.T) {
	m := module(t)
	h := serve(t, m)
	inner := h.add(t, m, "private/inner.git", repo(t, m, map[string]string{"i": "1\n"}))
	src := repo(t, m, map[string]string{"a": "1\n", ".gitmodules": "[submodule \"in\"]\n\tpath = in\n\turl = " + inner + "\n"})
	head := sh(t, m, h.root+"/private/inner.git", "rev-parse", "HEAD")
	sh(t, m, src, "update-index", "--add", "--cacheinfo", "160000,"+head+",in")
	sh(t, m, src, "commit", "-qm", "module")
	private := h.add(t, m, "private/shop.git", src)
	log := filepath.Join(t.TempDir(), "log")
	withHelper(t, m, h.URL, "echo \"$1\" >> '"+log+"'\ncat >> '"+log+"'\n")

	in := CloneIn{Address: private, Parent: "p", Name: "one", Access: Access{User: "chen", Secret: "wrong-secret"}}
	if _, err := m.Clone(bg, in, nil); code(err) != "GIT-01-E1" {
		t.Fatalf("%+v", fault.From(err))
	}
	in.Access = Access{User: "chen", Secret: "right-secret", Keep: true}
	out, err := m.Clone(bg, in, nil)
	if err != nil || len(out.Modules) != 1 || get(t, string(out.Path), "in/i") != "1\n" {
		t.Fatalf("%+v %+v", out, fault.From(err))
	}
	in.Access, in.Name = Access{}, "two" // from memory
	if _, err := m.Clone(bg, in, nil); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	r, err := m.open(bg, Ref{Dir: out.Path})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Fetch(bg, r, SyncIn{Access: Access{User: "chen", Secret: "right-secret"}}, nil); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
	if s := text(log); s != "" {
		t.Fatalf("a helper was called:\n%s", s)
	}

	// The proof is worth something only if the helper would have got them.
	d, env, err := m.door(Address{Kind: "https", Host: strings.TrimPrefix(h.URL, "https://")}, Access{User: "chen", Secret: "right-secret"})
	if err != nil {
		t.Fatal(err)
	}
	defer d.close()
	if a, err := m.run(bg, call{dir: "/", args: []string{"ls-remote", private}, env: env}); err != nil || a.code != 0 {
		t.Fatalf("%v %s", err, a.msg)
	}
	if s := text(log); !strings.Contains(s, "store") || !strings.Contains(s, "right-secret") {
		t.Fatalf("the helper does not work, so the test proves nothing:\n%s", s)
	}
}

// Without access data from NOVA the person's own helper answers, as it does in
// their terminal.
func TestGIT01_R2_OwnHelperMayAnswer(t *testing.T) {
	m := module(t)
	h := serve(t, m)
	private := h.add(t, m, "private/shop.git", repo(t, m, map[string]string{"a": "1\n"}))
	withHelper(t, m, h.URL, "[ \"$1\" = get ] && printf 'username=chen\\npassword=right-secret\\n'\nexit 0\n")
	if _, err := m.Clone(bg, CloneIn{Address: private, Parent: "p"}, nil); err != nil {
		t.Fatalf("%+v", fault.From(err))
	}
}

// A helper that waits forever, and does not listen to a friendly signal, ends
// with git: after a stop, at the limit, and when nothing is said any more.
func TestGIT01_HangingHelperEnds(t *testing.T) {
	m := module(t)
	h := serve(t, m)
	private := h.add(t, m, "private/shop.git", repo(t, m, map[string]string{"a": "1\n"}))
	file := filepath.Join(t.TempDir(), "pid")
	withHelper(t, m, h.URL, "trap '' TERM\necho $$ > '"+file+".new'\nmv '"+file+".new' '"+file+"'\nexec sleep 50\n")
	for _, x := range []struct {
		name string
		call call
		want string
	}{{"stop", call{}, ""}, {"limit", call{limit: 2 * time.Second}, "GIT-SLOW"}, {"silence", call{still: 2 * time.Second}, "GIT-SLOW"}} {
		t.Run(x.name, func(t *testing.T) {
			_ = os.Remove(file)
			ctx, cancel := context.WithCancel(bg)
			defer cancel()
			if x.name == "stop" {
				go func() {
					for i := 0; i < 1000 && text(file) == ""; i++ {
						time.Sleep(10 * time.Millisecond)
					}
					cancel()
				}()
			}
			x.call.dir, x.call.args = "/", []string{"ls-remote", private}
			began := time.Now()
			_, err := m.run(ctx, x.call)
			if x.want == "" && !errors.Is(err, context.Canceled) || x.want != "" && code(err) != x.want {
				t.Fatalf("%v", err)
			}
			if d := time.Since(began); d > 12*time.Second {
				t.Fatalf("%s", d)
			}
			pid, _ := strconv.Atoi(strings.TrimSpace(text(file)))
			if pid == 0 {
				t.Fatal("the helper was never called")
			}
			for i := 0; ; i++ {
				if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
					return
				}
				if i > 100 {
					t.Fatalf("the helper %d still runs", pid)
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
}
