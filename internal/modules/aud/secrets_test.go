package aud_test

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules"
	"github.com/nova-desktop/nova/internal/modules/bkp"
	"github.com/nova-desktop/nova/internal/modules/bkp/copies"
)

// Chapter 3.9: known secrets are planted into every field of every action of
// every module that is named like one, and then searched in the audit log,
// events, jobs, settings with their history, logs, faults and in a copy of
// the records. A new action takes part without anybody thinking of it.
func TestNoModuleLeaksASecret(t *testing.T) {
	k := coretest.New(t, modules.Register, func(k *core.Kernel) error {
		k.IDs = nil // the invented people of the test, not those of IAM
		return nil
	})
	names := []string{}
	for _, a := range k.Actions() {
		names = append(names, a.Name)
	}
	slices.Sort(names)
	owner, planted, fields := k.As("Owner"), []string{}, 0
	for _, a := range names {
		if strings.HasPrefix(a, "jobs.") {
			continue
		}
		in, n := k.PlantInput(a)
		if n == 0 {
			continue
		}
		planted, fields = append(planted, a), fields+n
		// Once as it comes, once with a confirmation, so that the body of the
		// action is reached. What it answers does not matter here.
		_, err := owner.Try(a, in, "")
		if err != nil {
			_, _ = owner.Confirmed().Try(a, in, target(err))
		}
		_, _ = k.As("Viewer").Try(a, in, "")
	}
	t.Logf("%d of %d actions take a secret, in %d fields: %s", len(planted), len(names), fields, strings.Join(planted, " "))
	if len(planted) < 5 {
		t.Fatal("this test reaches nothing any more")
	}
	password(t, k)
	c, ok := core.Use[bkp.Copier](k.Kernel, "bkp.records")
	if !ok {
		t.Fatal("no copies")
	}
	x, err := c.CopyRecords(t.Context(), copies.ByHand)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(copies.Dir(k.Dirs), x.Name))
	if err != nil {
		t.Fatal(err)
	}
	k.AlsoSearch("a copy of the records", b)
	k.NoLeaks()
}

// password goes the whole way of a password, right and wrong, because its
// fields only match by chance above.
func password(t *testing.T, k *coretest.Kit) {
	for _, q := range []string{
		`INSERT INTO iam_identity (id,login,name,state,account,full_control,handle,created_at) VALUES ('Owner','sam','Sam','active','sam','[]',zeroblob(32),'2026-01-01T00:00:00.000Z')`,
		`INSERT INTO iam_session (id,token,person,state,method,device,ip,mode,stay,must,created_at,seen_at) VALUES ('session-Owner',x'01','Owner','active','password','Firefox','127.0.0.1','tunnel',0,'','2026-01-01T00:00:00.000Z','2099-01-01T00:00:00.000Z')`,
	} {
		if _, err := k.Records.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	right, wrong := k.Plant("the right password"), k.Plant("a wrong password")
	k.As("Owner").Confirmed().Do("iam.password.set", map[string]any{"password": right, "repeat": right}, "", nil)
	enter := func(login, password string) error {
		in, _ := json.Marshal(map[string]any{"login": login, "password": password})
		_, err := k.Do(t.Context(), core.Wish{Action: "iam.password.sign-in", Input: in, Meta: core.Meta{IP: netip.MustParseAddr("127.0.0.1"), Host: "localhost:8443"}})
		if err != nil {
			k.AlsoSearch("the answer of the sign-in", []byte(fmt.Sprintf("%#v", fault.From(err))))
		}
		return err
	}
	if err := enter("sam", wrong); err == nil {
		t.Fatal("a wrong password was accepted")
	}
	if err := enter("sam", right); err != nil {
		t.Fatal(err)
	}
	// In the wrong field, as it happens to everybody once.
	if err := enter(wrong, "x"); err == nil {
		t.Fatal("accepted")
	}
}

func target(err error) string {
	b, _ := json.Marshal(err)
	var f struct{ Data struct{ Object string } }
	_ = json.Unmarshal(b, &f)
	return f.Data.Object
}
