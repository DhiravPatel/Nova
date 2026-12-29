package core_test

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/paths"
)

func withKey(t *testing.T) string {
	dir := t.TempDir()
	d := paths.Dev(dir)
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	if err := errors.Join(os.MkdirAll(filepath.Dir(d.MasterKey()), 0o700), os.WriteFile(d.MasterKey(), b, 0o600)); err != nil {
		t.Fatal(err)
	}
	return dir
}

func write(t testing.TB, a *core.Audit, name string) {
	t.Helper()
	if err := a.System(context.Background(), "t.x", "FIL-08", core.Object{Name: name}, nil); err != nil {
		t.Fatal(err)
	}
}

func examine(t testing.TB, a *core.Audit) core.Chain {
	t.Helper()
	r, err := a.Examine(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Another process on the same records, such as the console, must not fork the
// chain. TestMain is not needed: the test starts itself again.
func TestAUD01_TwoProcessesKeepOneChain(t *testing.T) {
	if p := os.Getenv("NOVA_TEST_SECOND"); p != "" {
		s, err := core.OpenStore(p)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		a := core.OpenAudit(s, "")
		for i := range 60 {
			write(t, a, fmt.Sprint("second ", i))
		}
		return
	}
	k := coretest.New(t)
	c := exec.Command(os.Args[0], "-test.run=^TestAUD01_TwoProcessesKeepOneChain$")
	c.Env = append(os.Environ(), "NOVA_TEST_SECOND="+k.Dirs.Records())
	var out strings.Builder
	c.Stdout, c.Stderr = &out, &out
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Go(func() {
			for i := range 40 {
				write(t, k.Audit, fmt.Sprint("first ", w, i))
			}
		})
	}
	wg.Wait()
	if err := c.Wait(); err != nil {
		t.Fatal(err, out.String())
	}
	if r := examine(t, k.Audit); r.Checked != 220 || len(r.Breaks) != 0 {
		t.Fatalf("%+v", r)
	}
	// The database itself refuses a second continuation of the same row, and
	// a replacement of a row.
	const cols = `id,phase,at,person,person_name,session,ip,action,feature,risk,object_kind,object_id,object_name,project,detail,prev,hash`
	for _, q := range []string{
		`INSERT INTO audit (` + cols + `) SELECT ` + cols + ` FROM audit WHERE seq=100`,
		`INSERT OR REPLACE INTO audit (seq,` + cols + `) SELECT 100,` + strings.Replace(cols, "prev", "(SELECT hash FROM audit ORDER BY seq DESC LIMIT 1)", 1) + ` FROM audit WHERE seq=101`,
	} {
		if _, err := k.Records.Exec(t.Context(), q); err == nil {
			t.Error("the database allowed", q[:30])
		}
	}
	if r := examine(t, k.Audit); r.Checked != 220 || len(r.Breaks) != 0 {
		t.Fatalf("%+v", r)
	}
}

// One entry that the database refuses does not take its neighbours with it.
func TestAUD01_GroupSurvivesABadEntry(t *testing.T) {
	k := coretest.New(t)
	if _, err := k.Records.Exec(t.Context(), `CREATE TRIGGER bad BEFORE INSERT ON audit WHEN NEW.object_name='bad' BEGIN SELECT RAISE(ABORT,'no'); END`); err != nil {
		t.Fatal(err)
	}
	var failed atomic.Int32
	var wg sync.WaitGroup
	for i := range 200 {
		wg.Go(func() {
			n := "good"
			if i%10 == 0 {
				n = "bad"
			}
			if err := k.Audit.System(context.Background(), "t.x", "FIL-08", core.Object{Name: n}, nil); (err != nil) != (n == "bad") {
				t.Error(n, err)
			} else if err != nil {
				failed.Add(1)
			}
		})
	}
	wg.Wait()
	if r := examine(t, k.Audit); r.Checked != 180 || failed.Load() != 20 || len(r.Breaks) != 0 {
		t.Fatalf("%+v %d", r, failed.Load())
	}
}

func TestAUD01_KeptTimeLeavesAnAnchor(t *testing.T) {
	k := coretest.NewIn(t, withKey(t))
	for i := range 50 {
		write(t, k.Audit, fmt.Sprint(i))
	}
	time.Sleep(5 * time.Millisecond)
	cut := core.Now()
	for i := range 10 {
		write(t, k.Audit, fmt.Sprint("new ", i))
	}
	// A reader in the middle of the work never sees the table without its rule.
	r, err := k.Audit.Remove(t.Context(), cut)
	if err != nil || r.Count != 50 {
		t.Fatalf("%+v %v", r, err)
	}
	c := examine(t, k.Audit)
	if c.Checked != 10 || c.Removed != 50 || c.First != 51 || len(c.Breaks) != 0 {
		t.Fatalf("%+v", c)
	}
	for _, q := range []string{`DELETE FROM audit WHERE seq=51`, `DELETE FROM audit_anchor`, `UPDATE audit_anchor SET upto=52`} {
		if _, err := k.Records.Exec(t.Context(), q); err == nil {
			t.Error("the database allowed", q)
		}
	}
	// Everything older than now: the last row always stays, and the anchors add up.
	if r, err = k.Audit.Remove(t.Context(), core.FormatTime(time.Now().Add(time.Hour))); err != nil || r.Count != 9 {
		t.Fatalf("%+v %v", r, err)
	}
	write(t, k.Audit, "after")
	if c = examine(t, k.Audit); c.Removed != 59 || c.Checked != 2 || len(c.Breaks) != 0 {
		t.Fatalf("%+v", c)
	}
}

// Somebody with direct access to the file tries to look like the kept time.
func TestAUD04_Tampering(t *testing.T) {
	break1 := func(t *testing.T, kind string, missing int64, q ...string) {
		t.Helper()
		k := coretest.NewIn(t, withKey(t))
		for i := range 20 {
			write(t, k.Audit, fmt.Sprint(i))
		}
		err := k.Tx(t.Context(), func(tx *sql.Tx) error {
			var rule string
			if err := tx.QueryRow(`SELECT sql FROM sqlite_master WHERE name='audit_no_delete'`).Scan(&rule); err != nil {
				return err
			}
			for _, x := range append(q, rule) {
				if _, err := tx.Exec(x); err != nil && !strings.Contains(err.Error(), "already exists") {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(kind, err)
		}
		r := examine(t, k.Audit)
		if len(r.Breaks) != 1 || r.Breaks[0].Kind != kind || r.Missing != missing {
			t.Errorf("%s: %+v", kind, r)
		}
		if _, err := k.Audit.Remove(t.Context(), core.FormatTime(time.Now().Add(time.Hour))); err == nil && kind != core.BreakGuard {
			// The end of the chain is not part of what is removed.
			if r := examine(t, k.Audit); len(r.Breaks) == 0 {
				t.Error(kind, "the kept time has wiped away the evidence")
			}
		}
	}
	const drop, update = `DROP TRIGGER audit_no_delete`, `DROP TRIGGER audit_no_update`
	restore := `CREATE TRIGGER audit_no_update BEFORE UPDATE ON audit BEGIN SELECT RAISE(ABORT, 'the audit log cannot be changed'); END`
	break1(t, core.BreakMissing, 3, drop, `DELETE FROM audit WHERE seq IN (7,8,9)`)
	break1(t, core.BreakMissing, 5, drop, `DELETE FROM audit WHERE seq > 15`)
	break1(t, core.BreakMissing, 4, drop, `DELETE FROM audit WHERE seq < 5`)
	break1(t, core.BreakChanged, 0, update, `UPDATE audit SET person_name='Somebody else' WHERE seq=7`, restore)
	break1(t, core.BreakGuard, 0, update)
	break1(t, core.BreakAnchor, 0, drop, `INSERT INTO audit_anchor (at,upto,hash,count,first_at,last_at,seal) SELECT at,seq,hash,seq,at,at,x'01020304' FROM audit WHERE seq=5`, `DELETE FROM audit WHERE seq<=5`)
}

func TestAUD_R3_NoteCoversSecrets(t *testing.T) {
	var ran atomic.Int32
	k := coretest.New(t, sample(&ran), func(k *core.Kernel) error {
		core.Handle(k, core.Action{Name: "t.careless", Feature: "FIL-08"}, func(c *core.Ctx, in target) (struct{}, error) {
			c.Note("password", in.Name)
			c.Note("list", []any{map[string]any{"token": in.Name}, "https://robin:" + in.Name + "@git.example/x"})
			c.Note("big", int64(9007199254740993))
			return struct{}{}, nil
		})
		return nil
	})
	v := k.Plant("password")
	k.PlantValue("password", v)
	k.As("Developer").Do("t.careless", target{v}, "", nil)
	l, _ := k.Audit.Query(t.Context(), "WHERE phase='done'")
	if d := string(l[0].Detail); strings.Contains(d, v) || !strings.Contains(d, "9007199254740993") || !strings.Contains(d, "[hidden:") {
		t.Fatal(d)
	}
}

func TestAUD01_RefusedLooksAreKept(t *testing.T) {
	k := coretest.New(t, func(k *core.Kernel) error {
		core.Handle(k, core.Action{Name: "t.look", Feature: "FIL-02"}, func(*core.Ctx, struct{}) (struct{}, error) { return struct{}{}, nil })
		return nil
	})
	for range 5 {
		k.As("Guest").Refused("t.look", struct{}{}, "", "NO-PERMISSION")
	}
	k.As("Developer").Do("t.look", struct{}{}, "", nil)
	if l, _ := k.Audit.Query(t.Context(), ""); len(l) != 1 || l[0].Phase != "refused" {
		t.Fatalf("%+v", l)
	}
}
