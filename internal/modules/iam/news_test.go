package iam

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/modules/dsk"
	"github.com/nova-desktop/nova/internal/modules/iam/iamtest"
)

// post stands in for the alerts module.
type post struct {
	channels int
	arrived  bool
	sent     []string
}

func (p *post) Personal(_ context.Context, _, title, note, _ string) (ids []string, _ error) {
	for range p.channels {
		p.sent, ids = append(p.sent, title+" "+note), append(ids, core.NewID())
	}
	return ids, nil
}
func (p *post) Arrived(context.Context, []string) (bool, error) { return p.arrived, nil }
func (p *post) ChannelsOf(context.Context, string) (int, error) { return p.channels, nil }

func newsKit(t testing.TB, channels int) (x *kit, b *iamtest.Browser, d *iamtest.Device, p *post) {
	t.Helper()
	p = &post{channels: channels}
	x = newKitWith(t, t.TempDir(), func(k *core.Kernel) {
		if err := dsk.Register(k); err != nil {
			t.Fatal(err)
		}
		k.Provide("alerts", p)
	})
	x.person("dana", "Owner")
	b = iamtest.Tunnel(x.Kernel)
	x.password(b, "dana")
	d = x.key(b, func(a string) { x.confirmPassword(b, a) })
	return x, b, d, p
}

func (x *kit) notes(q string) (s string) {
	x.t.Helper()
	if err := x.m.k.Volatile.Read().QueryRow(q).Scan(&s); err != nil {
		x.t.Fatal(err)
	}
	return s
}

func (x *kit) devicesOf(b *iamtest.Browser) (out DevicesOut) {
	x.t.Helper()
	b.Do(x.t, "iam.devices.list", nil, &out)
	return out
}

func TestIAM15_T01_AFalseAlarmAndARealOne(t *testing.T) {
	x, b, d, p := newsKit(t, 1)
	if l := x.devicesOf(b); len(l.News) != 0 || len(l.Devices) != 1 || !l.Devices[0].Here || !l.Channel || l.When != "device" {
		t.Fatalf("the first sign-in is no news: %+v", l)
	}
	// The same browser again, then a new one.
	x.byKey(b, d)
	if len(p.sent) != 0 {
		t.Fatal(p.sent)
	}
	began := time.Now()
	c := iamtest.Tunnel(x.Kernel)
	x.byKey(c, d)
	if len(p.sent) != 1 || time.Since(began) > 10*time.Second || !strings.Contains(p.sent[0], "Chrome, Linux, through the SSH tunnel") || strings.Contains(p.sent[0], "http") {
		t.Fatalf("%q", p.sent)
	}
	n := x.devicesOf(b).News[0]
	if n.State != "open" || n.Sent != "waiting" || n.Strong || !n.Active || n.Here {
		t.Fatalf("%+v", n)
	}
	// The new device cannot wave itself through with its session alone.
	c.Refused(t, "IDENTITY", "iam.devices.mine", idIn{n.ID})
	b.Do(t, "iam.devices.mine", idIn{n.ID}, nil)
	c.Do(t, "me.get", nil, nil)
	// It can still turn out to be somebody else.
	c.Refused(t, "IDENTITY", "iam.devices.other", idIn{n.ID})
	x.confirmKey(b, d, "iam.devices.other")
	var out OtherOut
	b.Do(t, "iam.devices.other", idIn{n.ID}, &out)
	if out.Ended != 1 || len(out.Blocked) != 1 || out.Blocked[0] != "passkey" || out.Must != "" {
		t.Fatalf("%+v", out)
	}
	c.Refused(t, "SIGNED-OUT", "me.get", nil)
	b.Refused(t, "IAM-ANSWERED", "iam.devices.mine", idIn{n.ID})
	if _, err := c.Try("iam.passkey.sign-in", PasskeyIn{Passkey: d.Sign(t, x.challenge(c), c.Meta.Origin)}); err == nil {
		t.Fatal("the blocked passkey still works")
	}
	if len(x.entries("iam.devices.other", "done")) != 1 {
		t.Error("the answer is missing in the audit log")
	}
}

func TestIAM15_OnlyAPasswordIsLeft(t *testing.T) {
	x := newKitWith(t, t.TempDir(), nil)
	x.person("dana", "Owner")
	b, c := iamtest.Tunnel(x.Kernel), iamtest.Tunnel(x.Kernel)
	x.password(b, "dana")
	x.password(c, "dana")
	n := x.devicesOf(b).News[0]
	x.confirmPassword(b, "iam.devices.other")
	var out OtherOut
	b.Do(t, "iam.devices.other", idIn{n.ID}, &out)
	if out.Must != "password" || len(out.Blocked) != 1 || out.Blocked[0] != "password" {
		t.Fatalf("%+v", out)
	}
	var me MeOut
	b.Do(t, "me.get", nil, &me)
	if me.Must != "password" || len(me.Permissions) != 0 {
		t.Fatalf("%+v", me)
	}
	c.Refused(t, "IAM-02-E1", "iam.password.sign-in", PasswordIn{Login: "dana", Password: secretWord})
	// The stolen one never comes back, a new one works at once.
	b.Refused(t, "INVALID", "iam.password.set", passwordSet{Password: secretWord, Repeat: secretWord})
	b.Do(t, "iam.password.set", passwordSet{Password: "another lantern road 5", Repeat: "another lantern road 5"}, nil)
	b.Do(t, "me.get", nil, &me)
	c.Do(t, "iam.password.sign-in", PasswordIn{Login: "dana", Password: "another lantern road 5"}, nil)
}

func TestIAM15_T02_WithoutAChannel(t *testing.T) {
	x, b, d, _ := newsKit(t, 0)
	c := iamtest.Tunnel(x.Kernel)
	x.byKey(c, d)
	l := x.devicesOf(b)
	if l.Channel || l.Missing == nil || l.Missing.Code != "IAM-15-E1" || l.News[0].Sent != "nowhere" {
		t.Fatalf("%+v", l)
	}
	// It waits in the notification centre, and after the next sign-in.
	if x.notes(`SELECT count(*) FROM dsk_note WHERE title LIKE 'New sign-in%' AND body LIKE '%until you add a channel%'`) != "1" {
		t.Error("nothing waits in the notification centre")
	}
	var in SignInOut
	b.Do(t, "iam.passkey.sign-in", PasskeyIn{Passkey: d.Sign(t, x.challenge(b), b.Meta.Origin)}, &in)
	if len(in.News) != 1 || in.News[0].ID != l.News[0].ID {
		t.Fatalf("%+v", in)
	}
	b.Do(t, "iam.devices.mine", idIn{l.News[0].ID}, nil)
	if x.notes(`SELECT count(*) FROM dsk_note WHERE title LIKE 'New sign-in%' AND settled_at = ''`) != "0" {
		t.Error("the answered notice is still open")
	}
}

func TestIAM15_T03_TheMessageDoesNotArrive(t *testing.T) {
	x, b, d, p := newsKit(t, 1)
	x.byKey(iamtest.Tunnel(x.Kernel), d)
	x.m.sweep(t.Context())
	if s := x.devicesOf(b).News[0].Sent; s != "waiting" {
		t.Fatal(s)
	}
	x.pass(61 * time.Minute)
	x.m.sweep(t.Context())
	if s := x.devicesOf(b).News[0].Sent; s != "failed" {
		t.Fatal(s)
	}
	if x.notes(`SELECT count(*) FROM dsk_note WHERE title = 'The notice could not be sent.'`) != "1" {
		t.Error("the Owner does not know")
	}
	p.arrived = true
	x.byKey(iamtest.Tunnel(x.Kernel), d)
	x.m.sweep(t.Context())
	if s := x.devicesOf(b).News[0].Sent; s != "sent" {
		t.Fatal(s)
	}
}

func TestIAM15_T04_ClearsTheBrowserEveryDay(t *testing.T) {
	x, b, d, _ := newsKit(t, 1)
	app := x.app(b, func(a string) { x.confirmKey(b, d, a) })
	for range 3 {
		x.pass(time.Minute)
		c := iamtest.Internet(x.Kernel, "203.0.113.7")
		var half SignInOut
		c.Do(t, "iam.password.sign-in", PasswordIn{Login: "dana", Password: secretWord}, &half)
		c.Do(t, "iam.second-factor", SecondIn{Ticket: half.Ticket, Kind: "app", Code: iamtest.Code(t, app, x.m.now())}, nil)
		if x.devicesOf(c).Suggest {
			t.Fatal("too early")
		}
		b.Do(t, "iam.devices.mine", idIn{x.devicesOf(b).News[0].ID}, nil)
	}
	c := iamtest.Internet(x.Kernel, "203.0.113.7")
	x.pass(time.Minute)
	var half SignInOut
	c.Do(t, "iam.password.sign-in", PasswordIn{Login: "dana", Password: secretWord}, &half)
	c.Do(t, "iam.second-factor", SecondIn{Ticket: half.Ticket, Kind: "app", Code: iamtest.Code(t, app, x.m.now())}, nil)
	if l := x.devicesOf(c); !l.Suggest {
		t.Fatalf("%+v", l)
	}
	if x.devicesOf(b).Suggest {
		t.Error("there is a passkey for this address already")
	}
	// Somebody else has the app and the password: both are blocked.
	n := x.devicesOf(b).News[0]
	x.confirmKey(b, d, "iam.devices.other")
	var out OtherOut
	b.Do(t, "iam.devices.other", idIn{n.ID}, &out)
	if strings.Join(out.Blocked, " ") != "password app" {
		t.Fatalf("%+v", out)
	}
}

func TestIAM15_TheQuieterSetting(t *testing.T) {
	x, _, d, p := newsKit(t, 1)
	me := x.one(`SELECT person FROM iam_session LIMIT 1`)
	if _, err := x.m.k.Settings.Set(context.Background(), me, me, newsWhen, "always"); err == nil {
		t.Fatal("an unfitting value was stored")
	}
	if _, err := x.m.k.Settings.Set(context.Background(), me, me, newsWhen, "device-and-place"); err != nil {
		t.Fatal(err)
	}
	x.byKey(iamtest.Tunnel(x.Kernel), d)
	if len(p.sent) != 0 {
		t.Fatal(p.sent)
	}
}

func TestIAM15_AnswersOfOthers(t *testing.T) {
	x, b, d, _ := newsKit(t, 1)
	x.byKey(iamtest.Tunnel(x.Kernel), d)
	id := x.devicesOf(b).News[0].ID
	x.person("eli", "Administrator")
	e := iamtest.Tunnel(x.Kernel)
	e.Refused(t, "SIGNED-OUT", "iam.devices.mine", idIn{id})
	x.password(e, "eli")
	e.Refused(t, "NOT-FOUND", "iam.devices.mine", idIn{id})
	x.confirmPassword(e, "iam.devices.other")
	e.Refused(t, "NOT-FOUND", "iam.devices.other", idIn{id})
	e.Refused(t, "NOT-FOUND", "iam.devices.forget", idIn{x.devicesOf(b).Devices[0].ID})
	b.Do(t, "iam.devices.forget", idIn{x.devicesOf(b).Devices[1].ID}, nil)
}
