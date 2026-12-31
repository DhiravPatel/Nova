//go:build !race

package dbs

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/db"
)

// The race detector makes everything several times slower, so the time is only
// judged without it.
func TestDBS13_T20_Speed(t *testing.T) {
	each(t, func(t *testing.T, a db.Address) {
		k := start(t, a, Test)
		var b strings.Builder
		b.WriteString("id,name,email,city\n")
		for i := 1; i <= 100_000; i++ {
			fmt.Fprintf(&b, "%d,Name %d,a%d@example.com,Oslo\n", i, i, i)
		}
		file := k.send(k.dev, "people.csv", b.String())
		at := time.Now()
		out, f := k.bring(ImportIn{TableIn: TableIn{Name: "customers"}, ImportFrom: ImportFrom{File: file}, Map: customers})
		took := time.Since(at)
		t.Logf("100,000 lines in %s", took.Round(time.Millisecond))
		if f != nil || out.Rows != 100_000 || k.one(`SELECT count(*) FROM customers`) != "100000" {
			t.Fatalf("%+v %v", out, f)
		}
		if took > 10*time.Second {
			t.Errorf("too slow")
		}
	})
}
