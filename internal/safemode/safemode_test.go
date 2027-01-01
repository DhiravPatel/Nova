package safemode

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/paths"
)

func place(t *testing.T) paths.Dirs {
	t.Helper()
	d := paths.Dev(t.TempDir())
	if err := os.MkdirAll(d.Core(), 0o700); err != nil {
		t.Fatal(err)
	}
	return d
}

func TestUPD06_ThreeFailedStartsLeadToSafeMode(t *testing.T) {
	d := place(t)
	for i := range Starts {
		if Begin(d, true, time.Now()).Active {
			t.Fatalf("already at start %d", i+1)
		}
		Bad(d, errors.New("module CTR: broken"))
	}
	if Begin(d, false, time.Now()).Active {
		t.Fatal("while an update is watched, the version before has to come back")
	}
	m := Begin(d, true, time.Now())
	if !m.Active || m.Now.By != "" || !strings.Contains(m.Now.Reason, "module CTR: broken") {
		t.Fatalf("%+v", m)
	}
	if err := Save(d, Mark{Last: &m.Now}); err != nil {
		t.Fatal(err)
	}
	if Begin(d, true, time.Now()).Active {
		t.Fatal("root ended it, and it is still there")
	}
}

func TestUPD06_AGoodStartCountsAnew(t *testing.T) {
	d := place(t)
	for range 10 {
		if Begin(d, true, time.Now()).Active {
			t.Fatal("good starts were counted")
		}
		Good(d)
	}
}

func TestUPD06_DamagedMarksDoNotPreventAStart(t *testing.T) {
	d := place(t)
	for _, p := range []string{Path(d), Own(d), startsPath(d)} {
		if err := os.WriteFile(p, []byte("\x00\x00"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if m := Begin(d, true, time.Now()); m.Active || len(m.Off) != 0 {
		t.Fatalf("%+v", m)
	}
}

func TestUPD06_TheCauseStaysOffWithItsNote(t *testing.T) {
	d, m := place(t), Mark{}
	m.TurnOff("CTR", "first", time.Now())
	m.TurnOff("CTR", "the engine hangs", time.Now())
	if err := Save(d, m); err != nil {
		t.Fatal(err)
	}
	if m = Load(d); len(m.Off) != 1 || m.Off[0].Note != "the engine hangs" || m.Without()[0] != "CTR" {
		t.Fatalf("%+v", m)
	}
	if m.TurnOn("CTR"); len(m.Off) != 0 {
		t.Fatal("still off")
	}
}
