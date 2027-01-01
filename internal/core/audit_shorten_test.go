package core_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
)

func TestAUD06_ShortAddress(t *testing.T) {
	for in, want := range map[string]string{
		"203.0.113.77": "203.0.113.0/24", "::ffff:203.0.113.77": "203.0.113.0/24", "2001:db8:7:1::9": "2001:db8:7::/48", "fe80::1%en0": "fe80::/48",
		"203.0.113.0/24": "203.0.113.0/24", "": "", "host.example": "",
	} {
		if got := core.ShortAddress(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

// force changes rows past the rules, as somebody with root rights can.
func force(t *testing.T, k *coretest.Kit, q string, args ...any) {
	t.Helper()
	err := k.Records.Tx(t.Context(), func(tx *sql.Tx) error {
		for _, n := range []string{"audit_no_update", "audit_no_delete", "audit_shortened_no_update", "audit_shortened_no_delete"} {
			var rule string
			if err := tx.QueryRow(`SELECT sql FROM sqlite_master WHERE type='trigger' AND name=?`, n).Scan(&rule); err != nil {
				return err
			}
			if _, err := tx.Exec(`DROP TRIGGER ` + n); err != nil {
				return err
			}
			defer tx.Exec(rule) //nolint:errcheck // a check notices it
		}
		_, err := tx.Exec(q, args...)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func signIns(t *testing.T, k *coretest.Kit, n int) {
	t.Helper()
	for i := range n {
		o := core.Object{Kind: "person", ID: fmt.Sprint("p", i)}
		if err := k.Audit.System(context.Background(), "t.in", "IAM-02", o, core.Data{"ip": fmt.Sprintf("203.0.113.%d", i%250+1), "n": i}); err != nil {
			t.Fatal(err)
		}
	}
}

func rowsOf(t *testing.T, k *coretest.Kit) []core.AuditEntry {
	t.Helper()
	l, err := k.Audit.Query(t.Context(), `ORDER BY seq`)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestAUD06_ShortenKeepsTheChain(t *testing.T) {
	k := coretest.NewIn(t, withKey(t))
	signIns(t, k, 2300) // more than two ranges, and more than one step of the check
	hashes := rowsOf(t, k)
	later := core.FormatTime(time.Now().Add(time.Hour))
	n, err := k.Audit.Shorten(t.Context(), later, core.AddressShort)
	if err != nil || n != 2300 {
		t.Fatal(n, err)
	}
	for i, e := range rowsOf(t, k) {
		if !strings.Contains(string(e.Detail), `"ip":"203.0.113.0/24"`) || !strings.Contains(string(e.Detail), fmt.Sprintf(`"n":%d`, i)) || e.Hash != hashes[i].Hash {
			t.Fatalf("%s", e.Detail)
		}
	}
	var salts int
	if err := k.DB().QueryRow(`SELECT count(*) FROM audit WHERE salt<>''`).Scan(&salts); err != nil || salts != 0 {
		t.Fatal(salts, err)
	}
	if r := examine(t, k.Audit); len(r.Breaks) != 0 || r.Checked != 2300 {
		t.Fatalf("%+v", r)
	}
	// New rows go on behind the ranges and are full again.
	signIns(t, k, 3)
	if n, err := k.Audit.Shorten(t.Context(), core.FormatTime(time.Now().Add(-time.Hour)), core.AddressShort); err != nil || n != 0 {
		t.Fatal("young rows stay", n, err)
	}
	if l := rowsOf(t, k); !strings.Contains(string(l[2302].Detail), `"203.0.113.3"`) {
		t.Fatalf("%s", l[2302].Detail)
	}
	// Further: nothing stays.
	if n, err := k.Audit.Shorten(t.Context(), later, core.AddressNone); err != nil || n != 2303 {
		t.Fatal(n, err)
	}
	for _, e := range rowsOf(t, k) {
		if strings.Contains(string(e.Detail), "203.") {
			t.Fatalf("%s", e.Detail)
		}
	}
	if r := examine(t, k.Audit); len(r.Breaks) != 0 || r.Checked != 2303 {
		t.Fatalf("%+v", r)
	}
	if n, err := k.Audit.Shorten(t.Context(), later, core.AddressNone); err != nil || n != 0 {
		t.Fatal("done twice", n, err)
	}
	// The kept time removes whole ranges, and the chain holds after it.
	l := rowsOf(t, k)
	r, err := k.Audit.Remove(t.Context(), l[1500].At)
	if err != nil || r.Count != 1000 && l[1500].At[:10] == l[0].At[:10] {
		t.Fatalf("%+v %v", r, err)
	}
	if r := examine(t, k.Audit); len(r.Breaks) != 0 || r.Removed != 1000 {
		t.Fatalf("%+v", r)
	}
	if r, err := k.Audit.Remove(t.Context(), later); err != nil || r.Count == 0 {
		t.Fatalf("%+v %v", r, err)
	}
	signIns(t, k, 1)
	if r := examine(t, k.Audit); len(r.Breaks) != 0 {
		t.Fatalf("%+v", r)
	}
}

// Changes inside of a shortened range are found as before.
func TestAUD06_ShortenedRangesAreProven(t *testing.T) {
	for name, c := range map[string]struct {
		q    string
		kind string
		seq  int64
	}{
		"changed text":            {`UPDATE audit SET person_name='Somebody' WHERE seq=20`, core.BreakChanged, 1},
		"another address":         {`UPDATE audit SET detail=replace(detail,'203.0.113.0/24','198.51.100.0/24') WHERE seq=20`, core.BreakChanged, 1},
		"changed fingerprint":     {`UPDATE audit SET hash='x' WHERE seq=20`, core.BreakChanged, 21},
		"removed row":             {`DELETE FROM audit WHERE seq=20`, core.BreakMissing, 21},
		"removed end":             {`DELETE FROM audit WHERE seq>20`, core.BreakChanged, 1},
		"removed seal":            {`DELETE FROM audit_shortened`, core.BreakChanged, 1},
		"another range":           {`UPDATE audit_shortened SET last=last+1`, core.BreakChanged, 1},
		"digest without a seal":   {`UPDATE audit_shortened SET digest='x'`, core.BreakChanged, 1},
		"row behind is not in it": {`UPDATE audit SET person_name='x' WHERE seq=31`, core.BreakChanged, 31},
	} {
		t.Run(name, func(t *testing.T) {
			k := coretest.NewIn(t, withKey(t))
			signIns(t, k, 30)
			later := core.FormatTime(time.Now().Add(time.Hour))
			if n, err := k.Audit.Shorten(t.Context(), later, core.AddressShort); err != nil || n != 30 {
				t.Fatal(n, err)
			}
			signIns(t, k, 5)
			force(t, k, c.q)
			r := examine(t, k.Audit)
			if len(r.Breaks) == 0 || r.Breaks[0].Kind != c.kind || r.Breaks[0].Seq != c.seq {
				t.Fatalf("%+v", r.Breaks)
			}
			// Evidence is neither shortened further nor removed.
			before := len(rowsOf(t, k))
			if c.seq != 31 {
				if _, err := k.Audit.Shorten(t.Context(), later, core.AddressNone); !errors.Is(err, core.ErrChain) {
					t.Error("shortened", err)
				}
			}
			if _, err := k.Audit.Remove(t.Context(), later); err != nil && !errors.Is(err, core.ErrChain) {
				t.Error("removed", err)
			}
			if got := len(rowsOf(t, k)); got != before {
				t.Error("rows are gone", got)
			}
		})
	}
}

func TestAUD06_ABrokenChainIsNotShortened(t *testing.T) {
	k := coretest.NewIn(t, withKey(t))
	signIns(t, k, 10)
	force(t, k, `UPDATE audit SET person_name='x' WHERE seq=5`)
	if _, err := k.Audit.Shorten(t.Context(), core.FormatTime(time.Now().Add(time.Hour)), core.AddressShort); !errors.Is(err, core.ErrChain) {
		t.Fatal(err)
	}
	if l := rowsOf(t, k); !strings.Contains(string(l[0].Detail), `"203.0.113.1"`) {
		t.Fatalf("%s", l[0].Detail)
	}
}

func TestAUD06_NoAddresses(t *testing.T) {
	k := coretest.NewIn(t, withKey(t))
	k.Audit.Silent(true)
	signIns(t, k, 1)
	if l := rowsOf(t, k); strings.Contains(string(l[0].Detail), "203.") {
		t.Fatalf("%s", l[0].Detail)
	}
}

// A copy of the records from a version without shortened rows is no damage.
func TestAUD06_OlderCopy(t *testing.T) {
	dir := withKey(t)
	k := coretest.NewIn(t, dir)
	for range 4 { // rows without a network address have no random part
		write(t, k.Audit, "a")
	}
	err := k.Records.Tx(t.Context(), func(tx *sql.Tx) error {
		_, err := tx.Exec(`DROP TABLE audit_shortened; ALTER TABLE audit DROP COLUMN salt`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if r := examine(t, core.OpenAudit(k.Records, k.Dirs.MasterKey())); len(r.Breaks) != 0 || r.Checked != 4 {
		t.Fatalf("%+v", r)
	}
}
