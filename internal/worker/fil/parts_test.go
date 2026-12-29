package fil

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/worker/fil/filapi"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func TestFIL_OldPartsGo(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{".nova-part-0011", ".nova-part-0022", "mine.txt"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, ".nova-part-folder"), 0o700); err != nil {
		t.Fatal(err)
	}
	d, err := safefs.Open(Name(dir))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	s := newScan(d, filapi.Listing{Path: Name(dir), Limit: 100, Sort: filapi.ByName})
	if err := s.run(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(s.parts) != 3 {
		t.Fatalf("found %v", s.parts)
	}
	if n := dropParts(d, s.parts, time.Now().Add(partsLife-time.Hour)); n != 0 {
		t.Fatalf("%d young parts were removed", n)
	}
	if n := dropParts(d, s.parts, time.Now().Add(partsLife+time.Hour)); n != 2 {
		t.Fatalf("%d old parts were removed, not 2", n)
	}
	l, _ := os.ReadDir(dir)
	if len(l) != 2 {
		t.Fatalf("left: %v", l)
	}
}
