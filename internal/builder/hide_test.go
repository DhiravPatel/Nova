package builder

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/rand/v2"
	"net/url"
	"strings"
	"testing"
	"time"
)

const mark = "[hidden: secret]"

func through(f *forms, lines ...string) string {
	w := newFlow(f)
	var out []string
	for _, l := range lines {
		out = append(out, w.Line(l)...)
	}
	return strings.Join(append(out, w.Flush()...), "\n")
}

func TestDEP05_T13_SecretsAreHidden(t *testing.T) {
	v := "s3cr/t+Wört=er 42&x"
	f := newForms([]string{v, "short", "", "corr\nupt horse"})
	j, _ := json.Marshal(v)
	for name, s := range map[string]string{
		"plain": v, "hex": hex.EncodeToString([]byte(v)), "HEX": strings.ToUpper(hex.EncodeToString([]byte(v))),
		"query": url.QueryEscape(v), "path": url.PathEscape(v), "small": lowerEscapes(url.QueryEscape(v)), "json": string(j),
	} {
		if got := through(f, "a "+s+" b"); !strings.Contains(got, mark) || strings.Contains(got, s) || !strings.HasPrefix(got, "a ") || !strings.HasSuffix(got, " b") {
			t.Errorf("%s: %q", name, got)
		}
	}
	for pad := range 6 {
		for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.URLEncoding, base64.RawStdEncoding} {
			s := enc.EncodeToString([]byte(strings.Repeat("p", pad) + v + "tail"))
			got := through(f, s)
			// What remains must not decode to a part of the value.
			for _, rest := range strings.Split(got, mark) {
				if len(rest) > 10 {
					t.Errorf("pad %d: %q", pad, got)
				}
			}
			if !strings.Contains(got, mark) {
				t.Errorf("pad %d: %q", pad, got)
			}
		}
	}
	if got := through(f, "short words stay, corr and s3 too"); got != "short words stay, corr and s3 too" {
		t.Error(got)
	}
	if got := through(f, "xcorr", "upt horse."); got != "x"+mark+"\n"+mark+"." {
		t.Errorf("%q", got)
	}
}

func TestDEP05_T13_SecretsOverManyLines(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	letters := "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789+/"
	for range 300 {
		b := make([]byte, 6+r.IntN(1500))
		for i := range b {
			b[i] = letters[r.IntN(len(letters))]
		}
		v := string(b)
		f := newForms([]string{v})
		for _, s := range []string{v, base64.StdEncoding.EncodeToString([]byte("user:" + v + "\n")), hex.EncodeToString(b)} {
			width := 1 + r.IntN(90)
			lines := []string{"before"}
			for i := 0; i < len(s); i += width {
				lines = append(lines, "  "+s[i:min(len(s), i+width)])
			}
			got := through(f, append(lines, "after")...)
			clean := strings.Join(strings.Fields(strings.ReplaceAll(got, mark, " ")), "")
			clean = strings.TrimSuffix(strings.TrimPrefix(clean, "before"), "after")
			if len(clean) > 20 { // "user:" and the edges
				t.Fatalf("%d characters in lines of %d: %q is left", len(v), width, clean)
			}
			if n := strings.Count(got, "\n"); n != len(lines) {
				t.Fatalf("%d lines became %d", len(lines)+1, n+1)
			}
		}
	}
}

func TestDEP05_T13_WaitingEnds(t *testing.T) {
	f := newForms([]string{"correcthorse"})
	w := newFlow(f)
	if got := w.Line("the correct"); len(got) != 0 {
		t.Fatalf("passed on too early: %q", got)
	}
	if got := w.Flush(); len(got) != 1 || got[0] != "the "+mark {
		t.Fatalf("%q", got)
	}
	if got := w.Line("horse runs"); len(got) != 1 || got[0] != mark+" runs" {
		t.Fatalf("%q", got)
	}
	if got := append(w.Line("this is c"), w.Flush()...); len(got) != 1 || got[0] != "this is c" {
		t.Fatalf("%q", got)
	}
}

func TestHidingIsFast(t *testing.T) {
	f := newForms([]string{strings.Repeat("k3y", 2000), "anothersecret"})
	w := newFlow(f)
	l := "node_modules/some-package/lib/index.js 12.3 kB gzip: 4.5 kB built in 300 ms"
	began, n := time.Now(), 0
	for n < 5<<20 {
		w.Line(l)
		n += len(l)
	}
	if d := time.Since(began); d > 10*time.Second {
		t.Errorf("5 MB took %s", d)
	} else {
		t.Logf("5 MB took %s", d)
	}
}
