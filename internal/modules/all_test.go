package modules

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
)

// The audit log is read by people, so every action that it records has a
// sentence of its own (AUD-02).
func TestEveryRecordedActionHasASentence(t *testing.T) {
	k := coretest.New(t, Register)
	b, err := os.ReadFile("../../web/src/apps/audit/actions.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range k.Actions() {
		if (a.Risk == core.View && !a.Sensitive) || a.Quiet {
			continue
		}
		if !strings.Contains(string(b), "'"+a.Name+"',") {
			t.Error(a.Name)
		}
	}
}

// Settings are generated from their definitions, so a missing text is only
// seen on the screen.
func TestEverySettingHasTexts(t *testing.T) {
	k := coretest.New(t, Register)
	b, err := os.ReadFile("../../web/src/apps/settings/en.json")
	if err != nil {
		t.Fatal(err)
	}
	var x struct {
		Groups struct{ You, Server map[string]string }
		Say    map[string]string
		Option map[string]string
	}
	if err := json.Unmarshal(b, &x); err != nil {
		t.Fatal(err)
	}
	// These have a page of their own, not a generated one.
	own := map[string]bool{"SET": true, "BKP": true, "DSK": true, "INS": true}
	for _, d := range k.Settings.Defs() {
		if x.Say[d.Key] == "" {
			t.Error("no explanation: ", d.Key)
		}
		for _, o := range d.Options {
			if x.Option[d.Key+"."+o] == "" {
				t.Error("no name: ", d.Key, " ", o)
			}
		}
		code := strings.ToUpper(d.Key[:3])
		g := x.Groups.Server
		if d.Personal {
			g = x.Groups.You
		}
		if g[code] == "" && !own[code] {
			t.Error("no name for the group: ", code)
		}
	}
}
