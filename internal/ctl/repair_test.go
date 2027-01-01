package ctl

import (
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
)

func TestINS15_T02_SaysWhenTheLastGoodCopyWasMade(t *testing.T) {
	now := time.Date(2026, 5, 2, 9, 0, 0, 0, time.Local)
	for want, at := range map[string]time.Time{
		"NOVA's records are damaged. The last good copy is from yesterday at 02:00.": time.Date(2026, 5, 1, 2, 0, 0, 0, time.Local),
		"NOVA's records are damaged. The last good copy is from today at 02:00.":     time.Date(2026, 5, 2, 2, 0, 0, 0, time.Local),
		"NOVA's records are damaged. The last good copy is from 28 April at 02:00.":  time.Date(2026, 4, 28, 2, 0, 0, 0, time.Local),
	} {
		if got := damaged(core.FormatTime(at), now).Message; got != want {
			t.Errorf("%s\n%s", got, want)
		}
	}
	if got := damaged("", now).Message; got != "NOVA's records are damaged. There is no good copy on this server." {
		t.Error(got)
	}
}
