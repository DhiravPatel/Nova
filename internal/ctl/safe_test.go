package ctl

import (
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/modules/upd"
	"github.com/nova-desktop/nova/internal/safemode"
)

func TestUPD06_OnlyRealPartsCanBeSwitched(t *testing.T) {
	if l, err := codes("ctr, PRJ,ctr"); err != nil || strings.Join(l, " ") != "CTR PRJ" {
		t.Fatal(l, err)
	}
	for _, bad := range []string{"IAM", "UPD", "../x", "CTR;reboot", "FIL"} {
		if _, err := codes(bad); err == nil {
			t.Errorf("%s is accepted", bad)
		}
	}
}

func TestUPD06_EndKeepsTheCauseOff(t *testing.T) {
	now := time.Now()
	m := ended(safemode.Mark{Active: true, On: []string{"PRJ"}, Now: safemode.Span{Since: now.Add(-time.Hour), By: "anna"}}, []string{"CTR"}, "anna", "", now)
	if m.Active || m.On != nil || m.Last == nil || m.Last.Until.IsZero() || len(m.Off) != 1 || m.Off[0].Note == "" {
		t.Fatalf("%+v", m)
	}
}

func TestUPD05_SameCheckAsText(t *testing.T) {
	now := time.Now()
	old := now.Add(-4 * 24 * time.Hour)
	l := selfFindings(upd.Self{Parts: []upd.Part{{ID: "broker", Message: "The part for container access does not answer."}},
		Memory: upd.Memory{Over: true, Used: 300 << 20, Promised: 110 << 20, Cause: "history"}, Records: upd.RecordsNow{Copy: &old, TooOld: true}}, now)
	text := ""
	for _, f := range l {
		text += f.Text + "\n"
	}
	for _, want := range []string{"container access does not answer", "300 MB", "110 MB", "a large history", "4 days old"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in\n%s", want, text)
		}
	}
	if l := selfFindings(upd.Self{}, now); len(l) != 1 || l[0].Level != install.Fine {
		t.Errorf("%+v", l)
	}
}
