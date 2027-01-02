package app

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/modules/app/shelf"
	"github.com/nova-desktop/nova/internal/updater"
)

func ids(l []Card) (out []string) {
	for _, c := range l {
		out = append(out, c.ID)
	}
	return out
}

func TestAPP01_T01_FindsByPurpose(t *testing.T) {
	b := start(t)
	for q, want := range map[string]string{"something for passwords": "vaultwarden", "read news feeds": "miniflux", "VAULT": "vaultwarden", "push notifications": "gotify"} {
		var out StoreOut
		b.boss.Do("store.list", SearchIn{Text: q, All: true}, "", &out)
		if l := ids(out.Cards); len(l) == 0 || !strings.Contains(strings.Join(l[:min(3, len(l))], " "), want) {
			t.Errorf("%q: %v, want %s", q, l, want)
		}
	}
	var out StoreOut
	b.boss.Do("store.list", SearchIn{Text: "submarine", All: true}, "", &out)
	if len(out.Cards) != 0 || out.Cards == nil {
		t.Errorf("%v", ids(out.Cards))
	}
}

func TestAPP01_T02_ShowsWhatFitsAndWhyNot(t *testing.T) {
	b := start(t)
	good, foreign, ended, rights := notes(version("1.0.0", "2026-01-01", false)), notes(version("1.0.0", "2026-01-01", false)), notes(version("1.0.0", "2020-01-01", false)), notes(version("1.0.0", "2026-01-01", false))
	foreign.ID, foreign.Name, foreign.Arch = "foreign", "Foreign", []string{"s390x"}
	ended.ID, ended.Name, ended.Ended = "ended", "Abandoned", true
	rights.ID, rights.Name, rights.Wants = "rights", "Rights", []string{"server"}
	b.offer(ended, foreign, good, rights)
	var out StoreOut
	b.boss.Do("store.list", SearchIn{}, "", &out)
	sameStrings(t, "shown", ids(out.Cards), []string{"notes", "ended"}) // what nobody maintains is at the end
	if out.Hidden != 2 || out.Cards[1].Days < 2000 || out.Cards[0].Limit != 256<<20 || !out.Cards[0].Data {
		t.Errorf("%d %+v", out.Hidden, out.Cards[0])
	}
	b.boss.Do("store.list", SearchIn{All: true}, "", &out)
	sameStrings(t, "all", ids(out.Cards), []string{"foreign", "notes", "rights", "ended"})
	if out.Cards[0].Why[0].What != "processor" || out.Cards[2].Why[0].What != "rights" {
		t.Errorf("%v %v", out.Cards[0].Why, out.Cards[2].Why)
	}
	b.boss.Refused("store.install", InstallIn{Entry: "foreign", Version: "1.0.0", Name: "foreign"}, "foreign", "APP-PROCESSOR")
	e := notes(version("1.0.0", "2026-01-01", false))
	e.Checked = &shelf.Checked{At: "2026-01-02", Version: "1.0.0", Arch: machine(), Rest: 100, Most: 900, Space: 2000}
	why := b.m.reasons(&e, 1<<40, room{500 << 20, 1 << 30})
	if len(why) != 2 || why[0] != (Short{"memory", 900 << 20, 500 << 20}) || why[1] != (Short{"space", 2000 << 20, 1 << 30}) {
		t.Errorf("%v", why)
	}
}

func TestAPP01_E1_OnlySignedAndNewerLists(t *testing.T) {
	b := start(t)
	pub, key, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	b.m.key = func() (string, error) { return base64.StdEncoding.EncodeToString(pub), nil }
	b.time = time.Date(2027, 1, 20, 12, 0, 0, 0, time.UTC)
	var head StoreOut
	b.boss.Do("store.list", SearchIn{}, "", &head)
	if head.Warning == nil || head.Warning.Code != "APP-01-E1" || head.Origin != "nova" {
		t.Errorf("%+v", head.ListHead)
	}
	list := func(serial int64, day string, l ...shelf.Entry) shelf.List {
		return shelf.List{Serial: serial, Day: day, Entries: l}
	}
	signed := func(kind string, l shelf.List, k ed25519.PrivateKey) ImportIn {
		raw, _ := json.Marshal(l)
		env, _ := json.Marshal(updater.Sign(kind, raw, k))
		return ImportIn{string(env)}
	}
	good := list(30000000, "2027-01-19", notes(version("1.0.0", "2026-01-01", false)))
	evil := notes(version("1.0.0", "2026-01-01", false))
	evil.Versions[0].Compose = file("1.0.0", "    privileged: true\n")
	for name, x := range map[string]struct {
		in   ImportIn
		code string
	}{
		"another key":      {signed(updater.KindStore, good, other), "APP-LIST-SIGNATURE"},
		"another kind":     {signed(updater.KindCalendar, good, key), "APP-LIST-SIGNATURE"},
		"no signature":     {ImportIn{`{"serial":30000000}`}, "APP-LIST-SIGNATURE"},
		"nothing":          {ImportIn{""}, "APP-LIST-SIGNATURE"},
		"older":            {signed(updater.KindStore, list(5, "2026-01-01", good.Entries...), key), "APP-LIST-OLD"},
		"from the future":  {signed(updater.KindStore, list(30000000, "2027-02-19", good.Entries...), key), "APP-LIST"},
		"a dangerous file": {signed(updater.KindStore, list(30000000, "2027-01-19", evil), key), "APP-LIST"},
	} {
		if f := b.boss.Refused("store.list.import", x.in, "", x.code); f == nil {
			t.Error(name)
		}
	}
	var h ListHead
	b.boss.Do("store.list.import", signed(updater.KindStore, good, key), "", &h)
	if h.Origin != "file" || h.Count != 1 || h.Warning != nil {
		t.Errorf("%+v", h)
	}
	// Whoever changes the records does not change what is offered.
	if _, err := b.Records.Exec(t.Context(), `UPDATE app_list SET raw=replace(raw, 'a', 'b'), at='x'`); err != nil {
		t.Fatal(err)
	}
	b.boss.Do("store.list", SearchIn{All: true}, "", &head)
	if head.Origin != "nova" || len(head.Cards) < 2 {
		t.Errorf("%+v", head.ListHead)
	}
	if _, err := b.As("Developer").Try("store.list.import", signed(updater.KindStore, good, key), ""); err == nil {
		t.Error("a developer changed the list for everybody")
	}
}
