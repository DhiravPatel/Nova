package redact

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Invented values in realistic forms. They are put together here so that
// scanners of code hosts do not take them for real ones.
var (
	az   = "aB3dE5fG7hJ9kL2mN4pQ6rS8tU1vW0xY3zA5bC7d"
	ghp  = "gh" + "p_" + az[:36]
	pat  = "github" + "_pat_11ABCDEFG0" + az + "_" + az
	aws  = "AK" + "IA" + "IOSFODNN7EXAMPLE"
	awsS = "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"
	jwtS = "ey" + "JhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0." + az
	slk  = "xo" + "xb-2345678901-2345678901-" + az[:24]
	strp = "sk" + "_live_" + az[:24]
	ant  = "sk" + "-ant-api03-" + az + "-" + az[:20]
	oai  = "sk" + "-" + az
	goog = "AI" + "za" + az[:35]
	pem  = "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7VJTUt9Us8cKj"
)

func TestLOG10_T01_KnownKinds(t *testing.T) {
	r := New(nil)
	// Each line contains the marked secret between ‹ and ›.
	for _, l := range []string{
		"pushing with ‹" + ghp + "› to origin", "remote: https://x-access-token:‹" + ghp + "›@github.com/acme/shop.git", "token ‹" + pat + "›", "key ‹" + aws + "› used from 10.0.0.5",
		"AWS_SECRET_ACCESS_KEY=‹" + awsS + "›", `{"aws_secret_access_key":"‹` + awsS + `›","region":"eu-central-1"}`, "sent ‹" + slk + "›", "charge failed for ‹" + strp + "›: declined", "ANTHROPIC ‹" + ant + "›", "using ‹" + oai + "›.", "maps ‹" + goog + "›",
		"Authorization: Bearer ‹" + jwtS + "›", "authorization: Basic ‹dXNlcjpodW50ZXIy›", `"Authorization":"Bearer ‹abc123def456ghi›"`, "session ‹" + jwtS + "› expired", "curl -H 'X-Api-Key: ‹k9f8d7s6a5›' https://x",
		"DB_PASSWORD=‹hunter2›", "db.password = ‹hunter2›", "password: ‹hunter2›", "password: ‹correcthorse›", `password="‹two words here›" user=bob`, `{"user":"bob","password":"‹p\"w,d›","n":1}`, `{\"password\":\"‹hunter2›\",\"n\":1}`,
		"--password ‹hunter2› --user bob", "--token=‹abcd1234› run", "ALTER USER bob PASSWORD '‹hunter2›';", "postgres://shop:‹s3cr3t›@db:5432/shop?sslmode=disable", "redis://:‹s3cr3t›@cache:6379/0", "mysql://root:‹pa/ss@word›@db/x", "amqp://a:‹b›@mq",
		"GET /cb?code=1&access_token=‹abcdef123456›&x=1 200", "Cookie: ‹sid=abc; theme=dark›", "clientSecret: '‹abc›'", "secretKeyBase=‹abc123›", "API_KEY=‹abc›", "Set-Cookie: ‹sid=abc123; Path=/; HttpOnly›", "PGPASSWORD=‹x1› psql",
		`key="-----BEGIN PRIVATE KEY-----‹\n` + pem + `\n›-----END PRIVATE KEY-----"`, "npm_" + "‹›" + "config_cache=/root/.npm",
	} {
		a, b := strings.Index(l, "‹"), strings.Index(l, "›")
		secret := l[a+len("‹") : b]
		out := r.Text(strings.NewReplacer("‹", "", "›", "").Replace(l))
		if secret == "" {
			if strings.Contains(out, "[hidden") {
				t.Errorf("false find: %s", out)
			}
			continue
		}
		if strings.Contains(out, secret) || !strings.Contains(out, "[hidden: ") || !strings.HasPrefix(out, l[:min(a, 3)]) || !strings.HasSuffix(out, l[b+len("›"):]) {
			t.Errorf("%s\n→ %s", l, out)
		}
	}
}

func TestLOG10_T01_NothingWrong(t *testing.T) {
	r := New(nil)
	for _, l := range []string{
		"2026-12-27T10:00:00Z INFO listening on :8080", "password authentication failed for user \"bob\"", "password: incorrect for user bob", "token: unexpected end of input", "used 512 tokens, tokens=512", "token=512", "invalid token: missing",
		"password_file=/run/secrets/db", "PWD=/srv/shop", "token_type=bearer expires_in=3600", "Secret not found: shop/db", "password=${DB_PASSWORD}", "password=****", "passwd: password updated successfully",
		"sha256:850f8d5ddea5167d5818f023fbbf809d9dcffc9d3c844e597e26b27b401ab7d5", "commit 8f14e45fceea167a5a36dedd4bea2543a9b1c2d3", "id 550e8400-e29b-41d4-a716-446655440000", "GET http://shop.example:8080/a@b/c 200", "see https://docs.example.com/x?y=1#z",
		"mail bob@example.com sent", "sk-learn-something-long-without-numbers-here", "task-runner started", "eyJust a word", "-----BEGIN CERTIFICATE-----", "author: Bearer of bad news", "The secret of success: work", "monkey=5", "keyboard: us", "turkey: 12", "x-powered-by: Express",
		"credentials: include", "the cookie jar is full", "signature mismatch", "10.0.0.5 - - [27/Dec/2026:10:00:00 +0000] \"GET /login HTTP/1.1\" 200 512", "", " ", "=", ":", "\"", "://", "password", "password=", "password:", "password: ", "--password",
	} {
		if out := r.Text(l); out != l {
			t.Errorf("%q\n→ %q", l, out)
		}
	}
	// Doing it twice changes nothing more.
	once := r.Text("password=hunter2 " + ghp)
	if twice := r.Text(once); twice != once {
		t.Errorf("%s → %s", once, twice)
	}
}

func TestLOG10_T01_KeysOverManyLines(t *testing.T) {
	body := pem + "\n" + strings.Repeat("A1b2", 16) + "\nshortEnd==\n"
	s := "before\n-----BEGIN RSA PRIVATE KEY-----\n" + body + "-----END RSA PRIVATE KEY-----\nafter Aa1Bb2Cc3Dd4Ee5F\n"
	out := New(nil).Text(s)
	if strings.Contains(out, pem[:20]) || strings.Contains(out, "A1b2") || strings.Contains(out, "shortEnd") || !strings.HasSuffix(out, "\nafter Aa1Bb2Cc3Dd4Ee5F\n") || strings.Count(out, "\n") != strings.Count(s, "\n") {
		t.Error(out)
	}
	st := New(nil).Stream()
	for i, l := range []string{"web-1 | -----BEGIN PRIVATE KEY-----", "web-1 | " + pem, "web-1 | -----END PRIVATE KEY----- password=hunter2"} {
		if out, _ := st.Line(l); strings.Contains(out, pem) || strings.Contains(out, "hunter2") || !strings.HasPrefix(out, "web-1 | ") {
			t.Error(i, out)
		}
	}
}

// A secret is cut at every possible place, between chunks and between lines.
func TestLOG10_T01_CutAnywhere(t *testing.T) {
	r := New(nil)
	for _, secret := range []string{ghp, aws, goog, jwtS} {
		text := "using " + secret + " now\nnext line\n"
		for i := range len(text) {
			var b bytes.Buffer
			w := r.Writer(&b)
			_, _ = w.Write([]byte(text[:i]))
			_, _ = w.Write([]byte(text[i:]))
			w.Close()
			if strings.Contains(b.String(), secret[len(secret)-8:]) || !strings.HasSuffix(b.String(), " now\nnext line\n") {
				t.Fatalf("chunk at %d: %q", i, b.String())
			}
		}
	}
	for _, secret := range []string{ghp, aws, goog} {
		for i := 1; i < len(secret); i++ {
			st := r.Stream()
			a, _ := st.Line("using " + secret[:i])
			b, _ := st.Line(secret[i:] + " now")
			out := a + b
			// Some characters next to the cut may stay visible, a usable key never.
			seen := 0
			for n := 1; n <= len(secret); n++ {
				if strings.Contains(out, secret[:n]) || strings.Contains(out, secret[len(secret)-n:]) {
					seen = n
				}
			}
			if seen > 8 {
				t.Errorf("line at %d of %s: %q %q", i, secret[:4], a, b)
			}
		}
	}
	// The next line of a log is not swallowed.
	st := r.Stream()
	for _, l := range []string{"password=hunter2", "2026-12-27T10:00:00Z ready", "Authorization: Bearer abc123def456", "listening on 8080", "token " + ghp, "started0"} {
		out, _ := st.Line(l)
		if strings.HasPrefix(l, "2026") && out != l || strings.HasPrefix(l, "listening") && out != l || l == "started0" && out != l {
			t.Error(out)
		}
	}
	// A line without an end.
	var b bytes.Buffer
	w := r.Writer(&b)
	for range 5 {
		_, _ = w.Write([]byte(strings.Repeat("x", 40_000) + " " + ghp + " "))
	}
	w.Close()
	if strings.Contains(b.String(), ghp[10:]) || strings.Count(b.String(), "[hidden") != 5 {
		t.Error("long line")
	}
}

func TestLOG10_T04_StoredValuesAndEncodings(t *testing.T) {
	p := NewPrints()
	v := "Sommer in Köln 24!"
	p.Add("shop/db", v)
	p.Add("short", "abc")
	r := New(nil, *p)
	for _, x := range []string{v, hex.EncodeToString([]byte(v)), url.QueryEscape(v), base64.StdEncoding.EncodeToString([]byte(v)), base64.StdEncoding.EncodeToString([]byte("bob:" + v)), base64.StdEncoding.EncodeToString([]byte("al:" + v + "\n")), base64.URLEncoding.EncodeToString([]byte("bob12:" + v + "zz"))} {
		out := r.Text("login with " + x + " failed abc")
		if !strings.Contains(out, "[hidden: shop/db]") || !strings.HasSuffix(out, " failed abc") || strings.Contains(out, x[4:]) {
			t.Errorf("%s → %s", x, out)
		}
	}
	if s := fmt.Sprintf("%+v", p.List); strings.Contains(s, "Sommer") {
		t.Error("the fingerprint contains the value")
	}
	if out := New(nil).With(*p).Text(v); strings.Contains(out, "Köln") {
		t.Error(out)
	}
	for _, n := range []string{"DB_PASSWORD", "STRIPE_KEY", "clientSecret", "SECRET_KEY_BASE", "GITHUB_TOKEN", "DATABASE_URL", "PASSWORD_HASH"} {
		if !SecretName(n) {
			t.Error(n)
		}
	}
	for _, n := range []string{"PATH", "HOME", "POSTGRES_PASSWORD_FILE", "NODE_ENV", "PORT", "KEYCLOAK_URL"} {
		if SecretName(n) {
			t.Error(n)
		}
	}
}

func TestLOG10_T01_OwnPatterns(t *testing.T) {
	r := New([]Pattern{{"customer-number", regexp.MustCompile(`KD-\d{6}`)}, {"nothing", regexp.MustCompile(`x*`)}})
	if out := r.Text("order of KD-123456 password=KD-123456"); out != "order of [hidden: customer-number] password=[hidden: password]" {
		t.Error(out)
	}
}

func lines(n int) (out []string, size int) {
	rnd := rand.New(rand.NewPCG(1, 2))
	kinds := []string{
		`10.0.0.%d - - [27/Dec/2026:10:00:00 +0000] "GET /products/shoes?id=%d&page=2 HTTP/1.1" 200 5123 "https://shop.example.com/" "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36"`,
		`{"level":"info","ts":"2026-12-27T10:00:00.%dZ","msg":"request finished","path":"/api/orders/%d","status":200,"durationMs":12,"user":"bob"}`,
		`2026-12-27 10:00:00.%d INFO  [worker-%d] com.example.shop.OrderService : order stored, sending confirmation to the queue`,
		`postgres[%d]: checkpoint complete: wrote %d buffers (0.1%%); 0 WAL file(s) added, 0 removed, 0 recycled`,
	}
	for i := range n {
		l := fmt.Sprintf(kinds[i%len(kinds)], rnd.IntN(200), rnd.IntN(100000))
		out = append(out, l)
		size += len(l)
	}
	return out, size
}

func TestLOG10_T07_Cost(t *testing.T) {
	l, size := lines(20_000)
	p := NewPrints()
	for i := range 100 {
		p.Add("stored", fmt.Sprintf("value-%d-%d", i, i*7919))
	}
	st := New(nil, *p).Stream()
	best := time.Hour
	for range 5 {
		at := time.Now()
		for _, x := range l {
			if _, k := st.Line(x); k != nil {
				t.Fatalf("false find: %s", x)
			}
		}
		best = min(best, time.Since(at))
	}
	t.Logf("%.0f MB/s, %.0f ns for a line", float64(size)/best.Seconds()/1e6, float64(best.Nanoseconds())/float64(len(l)))
	if best > slack*200*time.Millisecond { // 100,000 lines a second even on a loaded computer
		t.Errorf("20,000 lines took %v", best)
	}
}

func BenchmarkLine(b *testing.B) {
	l, size := lines(1000)
	b.SetBytes(int64(size))
	b.ReportAllocs()
	st := New(nil).Stream()
	for b.Loop() {
		for _, x := range l {
			st.Line(x)
		}
	}
}

// Whatever the text and wherever it is cut: no panic, the lines stay lines,
// and the known token is gone.
func FuzzRedact(f *testing.F) {
	f.Add("password=hunter2 \n-----BEGIN PRIVATE KEY-----\nabc", 7)
	f.Add(`{"token":"\"`, 3)
	f.Add("a://b:c@d Authorization: x", 9)
	p := NewPrints()
	p.Add("stored", "known-value")
	r := New([]Pattern{{"own", regexp.MustCompile(`z+`)}}, *p)
	f.Fuzz(func(t *testing.T, s string, cut int) {
		if len(s) > 4000 {
			return
		}
		s += " " + ghp + " known-value \n"
		cut = min(max(cut, 0), len(s))
		var b bytes.Buffer
		w := r.Writer(&b)
		_, _ = w.Write([]byte(s[:cut]))
		_, _ = w.Write([]byte(s[cut:]))
		w.Close()
		if o := b.String(); strings.Contains(o, ghp) || strings.Contains(o, "known-value") || strings.Count(o, "\n") != strings.Count(s, "\n") {
			t.Fatalf("%q → %q", s, o)
		} else if o != r.Text(s) {
			t.Fatalf("the cut changed the result: %q, %q", o, r.Text(s))
		}
	})
}
