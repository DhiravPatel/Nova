package iam

import (
	"crypto/hmac"
	"crypto/sha1" //nolint:gosec // RFC 6238 as every authenticator app has it
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

const (
	totpPeriod = 30
	totpDigits = 6
	totpSecret = 20
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func stepOf(t time.Time) int64 { return t.Unix() / totpPeriod }

// totpCode is RFC 6238 with SHA-1, six digits and 30 seconds.
func totpCode(secret []byte, step int64) string {
	m := hmac.New(sha1.New, secret)
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(step))
	m.Write(b[:])
	h := m.Sum(nil)
	o := h[len(h)-1] & 15
	n := binary.BigEndian.Uint32(h[o:]) & 0x7fffffff
	return fmt.Sprintf("%06d", n%1_000_000)
}

// totpMatch returns the step whose code was typed, within `around` steps.
func totpMatch(secret []byte, code string, now, around int64) (step int64, ok bool) {
	for d := -around; d <= around; d++ {
		if subtle.ConstantTimeCompare([]byte(totpCode(secret, now+d)), []byte(code)) == 1 {
			step, ok = now+d, true
		}
	}
	return step, ok
}

// tidyDigits removes spaces and returns "" if the rest is not six digits.
func tidyDigits(s string) string {
	s = strings.NewReplacer(" ", "", "-", "", "\u00a0", "").Replace(s)
	if len(s) != totpDigits || strings.Trim(s, "0123456789") != "" {
		return ""
	}
	return s
}

// totpURI is what the picture contains.
func totpURI(secret []byte, server, login string) string {
	v := url.Values{"secret": {b32.EncodeToString(secret)}, "issuer": {"NOVA " + server}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"}}
	return "otpauth://totp/" + url.PathEscape("NOVA "+server+":"+login) + "?" + strings.ReplaceAll(v.Encode(), "+", "%20")
}

// grouped makes a secret readable for people who type it.
func grouped(s string) string {
	var b strings.Builder
	for i, r := range s {
		if i > 0 && i%4 == 0 {
			b.WriteByte(' ')
		}
		b.WriteRune(r)
	}
	return b.String()
}
