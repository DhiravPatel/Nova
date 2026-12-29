package rt

import (
	"context"
	"os"
	"testing"
	"time"
)

// Downloads real versions: NOVA_REAL=1, in the Linux machine.
func TestRUN01_T01_Real(t *testing.T) {
	if os.Getenv("NOVA_REAL") == "" {
		t.Skip("set NOVA_REAL to download real versions")
	}
	root := os.Getenv("NOVA_REAL")
	s := New(root)
	for _, l := range s.Catalogue.Languages {
		r, _ := l.Best(Range{groups: [][]bound{{}}})
		at := time.Now()
		i, err := s.Install(context.Background(), l.ID, r.Version, func(n string, d, total int64) {})
		if err != nil {
			t.Fatal(l.ID, err)
		}
		t.Logf("%s %s in %v, %d MB, %s", l.ID, i.Version, time.Since(at), i.Size>>20, i.Path)
	}
	n, err := s.Refresh(context.Background())
	t.Log("newer:", n, err)
}
