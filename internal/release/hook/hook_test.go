package hook

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/release"
)

const (
	secret = "a-secret-for-signing"
	one    = "1111111111111111111111111111111111111111"
	two    = "2222222222222222222222222222222222222222"
	three  = "3333333333333333333333333333333333333333"
	four   = "4444444444444444444444444444444444444444"
	zero   = "0000000000000000000000000000000000000000"
)

func sum(body string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(body))
	return hex.EncodeToString(m.Sum(nil))
}

// The forms follow the examples in the documentation of the three hosts.
const (
	githubPush = `{"ref":"refs/heads/main","before":"` + one + `","after":"` + two + `","created":false,"deleted":false,"forced":true,"base_ref":null,
"commits":[{"id":"` + two + `","tree_id":"x","distinct":true,"message":"Fix the door\n\nmore","timestamp":"2026-01-01T00:00:00Z","added":["web/a.ts"],"removed":["old.txt"],"modified":["api/b.go"]}],
"repository":{"id":1,"full_name":"Octo/Shop","html_url":"https://github.com/Octo/Shop","clone_url":"https://github.com/Octo/Shop.git","ssh_url":"git@github.com:Octo/Shop.git","url":"https://api.github.com/repos/Octo/Shop","fork":true},
"pusher":{"name":"octo","email":"o@example.com"},"sender":{"login":"octo"}}`
	gitlabPush = `{"object_kind":"push","event_name":"push","before":"` + one + `","after":"` + two + `","ref":"refs/heads/main","checkout_sha":"` + two + `","user_name":"John Smith","user_username":"jsmith","user_email":"j@example.com",
"project":{"id":15,"web_url":"https://gitlab.example.com/group/sub/shop","git_ssh_url":"git@gitlab.example.com:group/sub/shop.git","git_http_url":"https://gitlab.example.com/group/sub/shop.git","path_with_namespace":"group/sub/shop"},
"commits":[{"id":"` + two + `","message":"x [skip ci]","title":"x","added":["CHANGELOG"],"modified":["app/a.rb"],"removed":[]}],"total_commits_count":4,
"repository":{"name":"Shop","url":"git@gitlab.example.com:group/sub/shop.git","homepage":"https://gitlab.example.com/group/sub/shop"}}`
	gitlabTag = `{"object_kind":"tag_push","before":"` + zero + `","after":"` + two + `","ref":"refs/tags/v1.0.0","checkout_sha":"` + two + `","user_username":"jsmith",
"project":{"web_url":"https://gitlab.example.com/group/shop","git_ssh_url":"git@gitlab.example.com:group/shop.git","git_http_url":"https://gitlab.example.com/group/shop.git"},"commits":[],"total_commits_count":0}`
	giteaPush = `{"ref":"refs/heads/main","before":"` + one + `","after":"` + two + `","compare_url":"","commits":[{"id":"` + two + `","message":"a","added":[],"removed":[],"modified":["README.md"]}],"total_commits":1,
"head_commit":null,"repository":{"id":1,"full_name":"me/shop","fork":false,"html_url":"https://git.example.com:3000/me/shop","ssh_url":"ssh://git@git.example.com:2222/me/shop.git","clone_url":"https://git.example.com:3000/me/shop.git"},
"pusher":{"id":1,"login":"me","full_name":"Me"},"sender":{"login":"me"}}`
)

func github(body string) Headers {
	return Headers{Type: "application/json", GitHub: "push", Signature: "sha256=" + sum(body)}
}

func gitea(body string) Headers {
	h := github(body)
	h.Gitea, h.GiteaSignature = "push", sum(body)
	return h
}

func TestDEP03_T03_Signature(t *testing.T) {
	old := gitea(giteaPush)
	old.Signature = ""
	for name, c := range map[string]struct {
		h    Headers
		body string
		ok   bool
	}{
		"github":               {github(githubPush), githubPush, true},
		"gitea":                {gitea(giteaPush), giteaPush, true},
		"older gitea":          {old, giteaPush, true},
		"gitlab":               {Headers{GitLab: "Push Hook", Token: secret}, gitlabPush, true},
		"changed body":         {github(githubPush), githubPush + " ", false},
		"none":                 {Headers{GitHub: "push"}, githubPush, false},
		"empty sum":            {Headers{GitHub: "push", Signature: "sha256="}, githubPush, false},
		"other sum":            {Headers{GitHub: "push", Signature: "sha1=" + sum(githubPush)}, githubPush, false},
		"short sum":            {Headers{GitHub: "push", Signature: "sha256=" + sum(githubPush)[:10]}, githubPush, false},
		"gitlab, wrong":        {Headers{GitLab: "Push Hook", Token: secret + "x"}, gitlabPush, false},
		"gitlab, none":         {Headers{GitLab: "Push Hook"}, gitlabPush, false},
		"token for github":     {Headers{GitHub: "push", Token: secret}, githubPush, false},
		"signature for gitlab": {Headers{GitLab: "Push Hook", Signature: "sha256=" + sum(gitlabPush)}, gitlabPush, false},
		"no kind":              {Headers{Signature: "sha256=" + sum(githubPush), Token: secret}, githubPush, false},
	} {
		if Verify(secret, c.h, []byte(c.body)) != c.ok {
			t.Error(name)
		}
	}
	m := hmac.New(sha256.New, nil)
	if Verify("", Headers{GitHub: "push", Signature: "sha256=" + hex.EncodeToString(m.Sum(nil))}, nil) || Verify("", Headers{GitLab: "Push Hook"}, nil) {
		t.Error("an empty secret was accepted")
	}
}

func TestHeadersOf(t *testing.T) {
	h := http.Header{}
	h.Set("X-GitHub-Event", "push")
	h.Set("X-Gitea-Event", "push")
	h.Set("X-Gitea-Signature", "ab")
	h.Set("X-Gitlab-Token", strings.Repeat("x", 301))
	h.Set("Cookie", "nova_session=1")
	got := HeadersOf(h.Get)
	if got != (Headers{GitHub: "push", Gitea: "push", GiteaSignature: "ab"}) || got.Kind() != Gitea {
		t.Errorf("%+v", got)
	}
}

func TestDEP03_T01_Read(t *testing.T) {
	p, err := Read(github(githubPush), []byte(githubPush))
	if err != nil || p.Branch() != "main" || p.Before != one || p.After != two || !p.Forced || !p.Fork || p.Partial || p.Author != "octo" || len(p.Repository) != 3 || len(p.Commits) != 1 || len(p.Commits[0].Files) != 3 {
		t.Errorf("%+v %v", p, err)
	}
	p, err = Read(Headers{GitLab: "Push Hook"}, []byte(gitlabPush))
	if err != nil || p.Author != "jsmith" || !p.Partial || !p.Commits[0].Skip || !SameRepository("ssh://git@gitlab.example.com/Group/Sub/Shop", p) {
		t.Errorf("%+v %v", p, err)
	}
	p, err = Read(Headers{GitLab: "Tag Push Hook"}, []byte(gitlabTag))
	if err != nil || p.Tag != "v1.0.0" || p.Branch() != "" || p.Before != "" || p.Partial || p.Deleted {
		t.Errorf("%+v %v", p, err)
	}
	p, err = Read(gitea(giteaPush), []byte(giteaPush))
	if err != nil || p.Author != "me" || p.Partial || p.Fork {
		t.Errorf("%+v %v", p, err)
	}
	form := "payload=" + url.QueryEscape(githubPush)
	h := github(form)
	h.Type = "application/x-www-form-urlencoded; charset=utf-8"
	if p, err = Read(h, []byte(form)); err != nil || p.After != two || !Verify(secret, h, []byte(form)) {
		t.Errorf("%+v %v", p, err)
	}
	if _, err := Read(Headers{GitHub: "ping"}, []byte(`{"zen":"x"}`)); !errors.Is(err, ErrOther) {
		t.Error(err)
	}
	gone := strings.Replace(githubPush, `"after":"`+two, `"after":"`+zero, 1)
	if p, err := Read(github(gone), []byte(gone)); err != nil || !p.Deleted || p.After != "" {
		t.Errorf("%+v %v", p, err)
	}
	for name, body := range map[string]string{
		"no JSON":       "x",
		"empty":         "{}",
		"list":          "[]",
		"odd branch":    strings.Replace(githubPush, "refs/heads/main", "refs/heads/../x", 1),
		"option":        strings.Replace(githubPush, "refs/heads/main", "refs/heads/--upload-pack=x", 1),
		"other ref":     strings.Replace(githubPush, "refs/heads/main", "refs/pull/1/head", 1),
		"odd commit":    strings.Replace(githubPush, `"after":"`+two, `"after":"--help`, 1),
		"no repository": strings.Replace(githubPush, `"repository"`, `"other"`, 1),
	} {
		if p, err := Read(github(body), []byte(body)); err == nil {
			t.Errorf("%s: %+v", name, p)
		}
	}
	if _, err := Read(github(""), make([]byte, MaxBody+1)); err == nil {
		t.Error("too long")
	}
}

func TestReadIsLimited(t *testing.T) {
	files := `"` + strings.Repeat(`a","`, 60000) + `a"`
	body := strings.Replace(githubPush, `"old.txt"`, files, 1)
	p, err := Read(github(body), []byte(body))
	if err != nil || !p.Partial || len(p.Commits[0].Files) > maxFiles {
		t.Error(err, p.Partial)
	}
	body = strings.Replace(githubPush, "Fix the door", strings.Repeat("é", 5000)+" [skip release]", 1)
	if p, err = Read(github(body), []byte(body)); err != nil || len(p.Commits[0].Message) > maxMessage || !p.Commits[0].Skip {
		t.Error("a mark at the end of a long message was lost", err)
	}
}

func TestDEP03_T06_Trigger(t *testing.T) {
	good := []Trigger{{When: "checks", Branch: "main", How: "message"}, {When: "tag", How: "ask"}, {When: "tag", Tags: "v[0-9]*", How: "ask"}, {When: "push", Branch: "feature/x", How: "ask", Paths: []string{"./apps/web/", "apps/web", "go.mod"}}}
	for _, g := range good {
		if err := g.Check(); err != nil {
			t.Errorf("%+v: %v", g, err)
		}
	}
	if g := good[3]; g.Check() != nil || strings.Join(g.Paths, " ") != "apps/web go.mod" {
		t.Error(g.Paths)
	}
	for _, b := range []Trigger{{}, {When: "always", Branch: "main", How: "ask"}, {When: "push", How: "ask"}, {When: "push", Branch: "a b", How: "ask"}, {When: "push", Branch: "-x", How: "ask"}, {When: "push", Branch: "main", How: "mail"},
		{When: "tag", Tags: "v[", How: "ask"}, {When: "push", Branch: "main", How: "ask", Paths: []string{"../x"}}, {When: "push", Branch: "main", How: "ask", Paths: []string{"/etc"}}, {When: "push", Branch: "main", How: "ask", Paths: []string{""}}, {When: "push", Branch: "main", How: "ask", Paths: []string{"."}}} {
		if b.Check() == nil {
			t.Errorf("%+v", b)
		}
	}
}

func TestDEP03_T01_Matches(t *testing.T) {
	push := func(change func(*Push)) Push {
		p := Push{Ref: "refs/heads/main", After: two, Commits: []Commit{{ID: two, Files: []string{"web/a.ts"}}}}
		if change != nil {
			change(&p)
		}
		return p
	}
	tag := func(n string) Push { return Push{Ref: "refs/tags/" + n, Tag: n, After: two} }
	main := Trigger{When: OnChecks, Branch: "main"}
	web, api := main, main
	web.Paths, api.Paths = []string{"web"}, []string{"api", "we"}
	for name, c := range map[string]struct {
		t    Trigger
		p    Push
		want Verdict
	}{
		"branch":            {main, push(nil), Verdict{OK: true}},
		"other branch":      {main, push(func(p *Push) { p.Ref = "refs/heads/main2" }), Verdict{Why: "branch"}},
		"tag called main":   {main, tag("main"), Verdict{Why: "kind"}},
		"folder":            {web, push(nil), Verdict{OK: true}},
		"other folder":      {api, push(nil), Verdict{Why: "paths"}},
		"perhaps":           {api, push(func(p *Push) { p.Partial = true }), Verdict{OK: true, Look: true}},
		"rewritten":         {api, push(func(p *Push) { p.Forced = true }), Verdict{OK: true, Look: true}},
		"skip":              {main, push(func(p *Push) { p.Commits[0].Skip = true }), Verdict{Why: "skip"}},
		"skip, not all":     {main, push(func(p *Push) { p.Commits = []Commit{{ID: one}, {ID: two, Skip: true}} }), Verdict{OK: true}},
		"skip, perhaps all": {main, push(func(p *Push) { p.Commits[0].Skip, p.Partial = true, true }), Verdict{OK: true, Look: true}},
		"deleted":           {main, push(func(p *Push) { p.Deleted = true }), Verdict{Why: "deleted"}},
		"any tag":           {Trigger{When: OnTag}, tag("release/1"), Verdict{OK: true}},
		"tag":               {Trigger{When: OnTag, Tags: "v*"}, tag("v1.2"), Verdict{OK: true}},
		"other tag":         {Trigger{When: OnTag, Tags: "v*"}, tag("x1.2"), Verdict{Why: "tag"}},
		"branch for tags":   {Trigger{When: OnTag}, push(nil), Verdict{Why: "kind"}},
	} {
		if got := Matches(c.t, c.p); got != c.want {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestSkip(t *testing.T) {
	for s, want := range map[string]bool{"a [skip release]": true, "[No Deploy] b": true, "[ci skip]": true, "x\n\n[skip-ci]": true, "[skip nova]": true, "skip release": false, "[skip]": false, "[skipper ci]": false} {
		if Skip(s) != want {
			t.Error(s)
		}
	}
}

func TestSameRepository(t *testing.T) {
	p := Push{Repository: []string{"https://git.example.com:3000/me/shop.git", "ssh://git@git.example.com:2222/me/shop.git"}}
	hub := Push{Repository: []string{"https://github.com/Octo/Shop", "git@github.com:Octo/Shop.git"}}
	for s, want := range map[string]bool{
		"https://github.com/octo/shop.git": true, "https://GitHub.com/OCTO/SHOP/": true, "git@github.com:octo/shop": true, "ssh://git@ssh.github.com:443/octo/shop.git": true,
		"https://user:pass@github.com/octo/shop": true, "https://github.com:443/octo/shop": true, "github.com:/octo/shop.git": true,
		"https://github.com/other/shop": false, "https://github.com/octo/shop2": false, "https://github.com/octo": false, "https://github.com.evil.example/octo/shop": false,
		"https://evil.example/github.com/octo/shop": false, "https://github.com@evil.example/octo/shop": false, "https://github.com/octo/x/../shop": false, "https://github.com/octo%2Fshop": false,
		"file:///octo/shop": false, "/octo/shop": false, "": false, "https://github.com/octo/shop?x=1": false, "https://github.com/octo/\u212ahop": false,
	} {
		if SameRepository(s, hub) != want {
			t.Error(s)
		}
	}
	for s, want := range map[string]bool{"https://git.example.com:3000/Me/Shop": true, "ssh://git@git.example.com:2222/me/shop": true, "git@git.example.com:me/shop": true, "git@git.example.com:you/shop": false, "https://example.com:3000/me/shop": false} {
		if SameRepository(s, p) != want {
			t.Error(s)
		}
	}
	// \u212a is the sign for Kelvin, whose small form is a k.
	if SameRepository("https://github.com/octo/\u212a", Push{Repository: []string{"https://github.com/octo/k"}}) {
		t.Error("letters that only look the same")
	}
}

func commits(ids ...string) (l []release.CommitInfo) {
	for _, id := range ids {
		s, skip := strings.CutSuffix(id, "!")
		l = append(l, release.CommitInfo{ID: s, Skip: skip})
	}
	return l
}

func ids(p Pick) string {
	s := p.Commit
	for _, c := range p.Skipped {
		s += " " + c.ID
	}
	return s
}

func TestDEP03_T04_OnlyTheNewest(t *testing.T) {
	for name, c := range map[string]struct {
		last string
		in   release.Commits
		want string
		jump bool
	}{
		"nothing new":      {"a", release.Commits{Commit: "a"}, "", false},
		"nothing at all":   {"a", release.Commits{}, "", false},
		"one":              {"a", release.Commits{Commit: "b", Commits: commits("b")}, "b", false},
		"many":             {"a", release.Commits{Commit: "d", Commits: commits("d", "c", "b")}, "d c b", false},
		"newest skips":     {"a", release.Commits{Commit: "d", Commits: commits("d!", "c", "b!")}, "c d b", false},
		"all skip":         {"a", release.Commits{Commit: "c", Commits: commits("c!", "b!")}, " c b", false},
		"other folders":    {"a", release.Commits{Commit: "c"}, "", false},
		"first time":       {"", release.Commits{Commit: "d", Commits: commits("d", "c", "b")}, "d", false},
		"includes last":    {"b", release.Commits{Commit: "d", Commits: commits("d", "c", "b", "a")}, "d c", false},
		"T05 rewritten":    {"x", release.Commits{Commit: "d", Commits: commits("d", "c"), Jump: true}, "d c", true},
		"T05 last is gone": {"x", release.Commits{Commit: "d", Commits: commits("d"), Gone: true}, "d", true},
		"T05 set back":     {"x", release.Commits{Commit: "d", Commits: commits("x", "y"), Back: true}, "d", true},
	} {
		if p := Newest(c.last, c.in); ids(p) != c.want || p.Jump != c.jump {
			t.Errorf("%s: %q %v", name, ids(p), p.Jump)
		}
	}
}

func TestDEP03_T02_Asking(t *testing.T) {
	for n, want := range map[int]time.Duration{-1: time.Minute, 0: time.Minute, 1: 2 * time.Minute, 3: 8 * time.Minute, 4: 15 * time.Minute, 1 << 30: 15 * time.Minute} {
		if Wait(n) != want {
			t.Error(n, Wait(n))
		}
	}
	now := time.Unix(1e9, 0)
	if !Next(now, 0, time.Time{}).Equal(now.Add(time.Minute)) || !Next(now, 0, now.Add(30*time.Minute)).Equal(now.Add(30*time.Minute)) || !Next(now, 0, now.Add(99*time.Hour)).Equal(now.Add(time.Hour)) || !Next(now, 1, now).Equal(now.Add(2*time.Minute)) {
		t.Error("next")
	}
}

func TestInput(t *testing.T) {
	b, _ := json.Marshal(In{ID: "abcdefgh1", Headers: github("{}"), Body: []byte("{}")})
	var in In
	if json.Unmarshal(b, &in) != nil || in.Check() != nil || string(in.Body) != "{}" || in.Headers != github("{}") {
		t.Error(string(b))
	}
	if (In{ID: "../../x"}).Check() == nil || (In{ID: "abcdefgh1", Body: make([]byte, MaxBody+1)}).Check() == nil {
		t.Error("accepted")
	}
}

func FuzzRead(f *testing.F) {
	f.Add(byte(0), []byte(githubPush))
	f.Add(byte(1), []byte(gitlabPush))
	f.Add(byte(2), []byte(gitlabTag))
	f.Add(byte(3), []byte(giteaPush))
	f.Add(byte(4), []byte("payload="+url.QueryEscape(githubPush)))
	f.Fuzz(func(t *testing.T, kind byte, body []byte) {
		h := []Headers{{GitHub: "push"}, {GitLab: "Push Hook"}, {GitLab: "Tag Push Hook"}, {Gitea: "push"}, {GitHub: "push", Type: "application/x-www-form-urlencoded"}}[kind%5]
		if Verify(secret, h, body) {
			t.Fatal("genuine without a signature")
		}
		p, err := Read(h, body)
		if err != nil {
			return
		}
		if (p.Branch() == "") == (p.Tag == "") || strings.HasPrefix(p.Branch()+p.Tag, "-") || p.After != "" && !release.Commit(p.After) || len(p.Repository) == 0 || (p.After == "") != (p.After == "" && p.Deleted) {
			t.Fatalf("%+v", p)
		}
		for _, a := range p.Repository {
			if !SameRepository(a, p) {
				t.Fatal(a)
			}
		}
		Matches(Trigger{When: OnPush, Branch: "main", Paths: []string{"web"}}, p)
	})
}

func FuzzSameRepository(f *testing.F) {
	for _, s := range []string{"https://github.com/octo/shop.git", "git@github.com:octo/shop", "ssh://[::1]:22/x", "[::1]:x", "https://github.com:/octo/shop"} {
		f.Add(s)
	}
	hub := Push{Repository: []string{"https://github.com/octo/shop"}}
	f.Fuzz(func(t *testing.T, s string) {
		if !SameRepository(s, hub) {
			return
		}
		l := strings.ToLower(s)
		if u, err := url.PathUnescape(l); err == nil {
			l = u
		}
		if !strings.Contains(l, "github.com") || !strings.Contains(l, "octo/shop") {
			t.Fatal(s)
		}
	})
}
