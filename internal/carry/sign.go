package carry

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
	"time"
)

type access struct{ key, secret, region string }

func hmacSum(key []byte, s string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(s))
	return h.Sum(nil)
}

func hashOf(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// sign adds Signature Version 4 for object storage. The path and the query of
// r must already have the form that escape gives, the query in order. Every
// header set so far is part of the signature, except those that proxies change.
func sign(r *http.Request, payload string, a access, now time.Time) {
	at := now.UTC().Format("20060102T150405Z")
	r.Header.Set("X-Amz-Date", at)
	r.Header.Set("X-Amz-Content-Sha256", payload)
	signed, sig := signature(r, payload, a, at)
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+a.key+"/"+scope(at, a.region)+",SignedHeaders="+signed+",Signature="+sig)
}

func scope(at, region string) string { return at[:8] + "/" + region + "/s3/aws4_request" }

func signature(r *http.Request, payload string, a access, at string) (signed, sig string) {
	host := r.Host
	if host == "" {
		host = r.URL.Host
	}
	lines := []string{"host:" + host}
	names := []string{"host"}
	for k, v := range r.Header {
		k = strings.ToLower(k)
		if k == "authorization" || k == "user-agent" || k == "expect" {
			continue
		}
		names = append(names, k)
		lines = append(lines, k+":"+strings.TrimSpace(strings.Join(v, ",")))
	}
	slices.Sort(names)
	slices.SortFunc(lines, func(x, y string) int {
		a, _, _ := strings.Cut(x, ":")
		b, _, _ := strings.Cut(y, ":")
		return strings.Compare(a, b)
	})
	signed = strings.Join(names, ";")
	all := strings.Join([]string{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, strings.Join(lines, "\n") + "\n", signed, payload}, "\n")
	text := "AWS4-HMAC-SHA256\n" + at + "\n" + scope(at, a.region) + "\n" + hashOf([]byte(all))
	k := []byte("AWS4" + a.secret)
	for _, part := range []string{at[:8], a.region, "s3", "aws4_request"} {
		k = hmacSum(k, part)
	}
	return signed, hex.EncodeToString(hmacSum(k, text))
}

// escape writes a text as the signature demands. slash keeps "/".
func escape(s string, slash bool) string {
	const digits = "0123456789ABCDEF"
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-._~", c) >= 0 || slash && c == '/' {
			b.WriteByte(c)
		} else {
			b.Write([]byte{'%', digits[c>>4], digits[c&15]})
		}
	}
	return b.String()
}

// query joins pairs of names and values; the names must be in order.
func query(pairs ...string) string {
	var b strings.Builder
	for i := 0; i+1 < len(pairs); i += 2 {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(escape(pairs[i], false) + "=" + escape(pairs[i+1], false))
	}
	return b.String()
}
