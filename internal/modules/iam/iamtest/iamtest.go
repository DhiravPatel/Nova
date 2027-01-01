// Package iamtest gives tests a browser with cookies and a device with
// passkeys. Only tests import it.
package iamtest

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC 6238
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Browser talks to Core as the Front Door does and keeps the cookies.
type Browser struct {
	K      *core.Kernel
	Meta   core.Meta
	Token  string
	MaxAge time.Duration
	Ctx    context.Context // ends when the browser leaves; nil means that it stays
}

// Tunnel is a browser that came through SSH, at the address "localhost".
func Tunnel(k *core.Kernel) *Browser {
	return &Browser{K: k, Meta: core.Meta{IP: netip.MustParseAddr("127.0.0.1"), Host: "localhost:8443", Origin: "http://localhost:8443", Agent: "Mozilla/5.0 (X11; Linux x86_64) Chrome/140.0.0.0"}}
}

// Internet is a browser that came over a public address with a certificate.
func Internet(k *core.Kernel, ip string) *Browser {
	return &Browser{K: k, Meta: core.Meta{IP: netip.MustParseAddr(ip), Host: "nova.example.com", Origin: "https://nova.example.com", TLS: true, Public: true, Agent: "Mozilla/5.0 (Macintosh) Firefox/140.0"}}
}

// Program is a program on another computer with an access token.
func Program(k *core.Kernel, token, ip string) *Browser {
	return &Browser{K: k, Token: token, Meta: core.Meta{IP: netip.MustParseAddr(ip), Host: "nova.example.com", Origin: "https://nova.example.com", TLS: true, Public: true, Agent: "curl/8.9", Program: true}}
}

// Try sends a wish. confirm is the name of the object, if the action asks.
func (b *Browser) Try(action string, in any, confirm ...string) (json.RawMessage, error) {
	return b.send(core.OpWish, action, in, confirm...)
}

func (b *Browser) send(op, action string, in any, confirm ...string) (json.RawMessage, error) {
	if in == nil {
		in = struct{}{}
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	w := core.Wish{Token: b.Token, Action: action, Input: raw, Meta: b.Meta}
	if len(confirm) > 0 {
		w.Confirm.Object = confirm[0]
	}
	p, err := json.Marshal(w)
	if err != nil {
		return nil, err
	}
	me, ctx := uint32(os.Getuid()), b.Ctx
	if ctx == nil {
		ctx = context.Background()
	}
	res, err := b.K.Handler(me)(ctx, rpc.Peer{UID: me}, rpc.Request{Op: op, Params: p}, nil)
	if err != nil {
		return nil, err
	}
	r := res.(core.Reply)
	if r.Clear {
		b.Token = ""
	}
	if r.Session != nil {
		b.Token, b.MaxAge = r.Session.Token, r.Session.MaxAge
	}
	if r.Device != "" {
		b.Meta.Device = r.Device
	}
	return json.Marshal(r.Data)
}

// Do must succeed.
func (b *Browser) Do(t testing.TB, action string, in, out any, confirm ...string) {
	t.Helper()
	raw, err := b.Try(action, in, confirm...)
	if err != nil {
		t.Fatalf("%s: %+v", action, fault.From(err))
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			t.Fatal(err)
		}
	}
}

// Refused must fail with the code and returns the fault.
func (b *Browser) Refused(t testing.TB, code, action string, in any, confirm ...string) *fault.Fault {
	t.Helper()
	raw, err := b.Try(action, in, confirm...)
	if err == nil {
		t.Fatalf("%s: succeeded with %s, wanted %s", action, raw, code)
	}
	f := fault.From(err)
	if f.Code != code {
		t.Fatalf("%s: got %+v, wanted %s", action, f, code)
	}
	return f
}

// Console is root on the server.
func Console(t testing.TB, k *core.Kernel, action string, in, out any) error {
	t.Helper()
	raw, err := (&Browser{K: k, Meta: core.Meta{IP: netip.IPv4Unspecified()}}).send(core.OpLocal, action, in)
	if err == nil && out != nil {
		err = json.Unmarshal(raw, out)
	}
	return err
}

// Device holds one passkey. The switches make it misbehave.
type Device struct {
	key        *ecdsa.PrivateKey
	ID, Handle []byte
	RPID       string
	Count      uint32

	Origin   string // instead of the real one
	Absent   bool   // nobody touched it
	NoVerify bool   // touched, but no fingerprint or code
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func (d *Device) auth(rp string) []byte {
	h := sha256.Sum256([]byte(rp))
	flags := byte(0)
	if !d.Absent {
		flags |= 1
	}
	if !d.NoVerify {
		flags |= 4
	}
	return binary.BigEndian.AppendUint32(append(h[:], flags), d.Count)
}

func (d *Device) client(kind, challenge, origin string) []byte {
	if d.Origin != "" {
		origin = d.Origin
	}
	b, _ := json.Marshal(map[string]any{"type": kind, "challenge": challenge, "origin": origin, "crossOrigin": false})
	return b
}

// Create answers creation options at the address origin.
func Create(t testing.TB, options json.RawMessage, origin string) (*Device, json.RawMessage) {
	t.Helper()
	var o struct {
		Challenge string              `json:"challenge"`
		RP        struct{ ID string } `json:"rp"`
		User      struct{ ID string } `json:"user"`
	}
	if err := json.Unmarshal(options, &o); err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	d := &Device{key: key, ID: make([]byte, 32), RPID: o.RP.ID}
	_, _ = rand.Read(d.ID)
	if d.Handle, err = base64.RawURLEncoding.DecodeString(o.User.ID); err != nil {
		t.Fatal(err)
	}
	pub, err := key.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	cose, err := webauthncbor.Marshal(map[int]any{1: 2, 3: -7, -1: 1, -2: pub[1:33], -3: pub[33:]})
	if err != nil {
		t.Fatal(err)
	}
	auth := d.auth(o.RP.ID)
	auth[32] |= 0x40
	auth = append(auth, make([]byte, 16)...)
	auth = binary.BigEndian.AppendUint16(auth, uint16(len(d.ID)))
	auth = append(append(auth, d.ID...), cose...)
	att, err := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": auth})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"id": b64(d.ID), "rawId": b64(d.ID), "type": "public-key", "clientExtensionResults": map[string]any{},
		"response": map[string]any{"clientDataJSON": b64(d.client("webauthn.create", o.Challenge, origin)), "attestationObject": b64(att), "transports": []string{"internal"}}})
	return d, raw
}

// Sign answers request options at the address origin.
func (d *Device) Sign(t testing.TB, options json.RawMessage, origin string) json.RawMessage {
	t.Helper()
	var o struct{ Challenge string }
	if err := json.Unmarshal(options, &o); err != nil {
		t.Fatal(err)
	}
	return d.SignChallenge(t, o.Challenge, origin)
}

func (d *Device) SignChallenge(t testing.TB, challenge, origin string) json.RawMessage {
	t.Helper()
	d.Count++
	auth := d.auth(d.RPID)
	client := d.client("webauthn.get", challenge, origin)
	ch := sha256.Sum256(client)
	sum := sha256.Sum256(append(append([]byte{}, auth...), ch[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, d.key, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{"id": b64(d.ID), "rawId": b64(d.ID), "type": "public-key", "clientExtensionResults": map[string]any{},
		"response": map[string]any{"clientDataJSON": b64(client), "authenticatorData": b64(auth), "signature": b64(sig), "userHandle": b64(d.Handle)}})
	return raw
}

// Code is what an authenticator app shows; written again so that a test does
// not trust the code that it checks.
func Code(t testing.TB, secret string, at time.Time) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ReplaceAll(secret, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	h := hmac.New(sha1.New, key)
	_ = binary.Write(h, binary.BigEndian, at.Unix()/30)
	s := h.Sum(nil)
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(s[s[19]&15:])&0x7fffffff)%1000000)
}
