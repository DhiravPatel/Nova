package core

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

func TestSpareStoreBeginsAnew(t *testing.T) {
	p := filepath.Join(t.TempDir(), "x.db")
	steps := []string{`CREATE TABLE a (n INTEGER) STRICT`}
	for i, damage := range []bool{false, true} {
		if damage {
			for _, x := range []string{"", "-wal", "-shm"} {
				if err := os.WriteFile(p+x, []byte("this is no database, and it is longer than a header of one hundred bytes, which SQLite looks at first of all"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
		}
		s, err := OpenSpare(p, slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(i, err)
		}
		if err := s.Migrate(context.Background(), "x", steps); err != nil {
			t.Error(i, err)
		}
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Stat(p + ".damaged"); err != nil {
		t.Error("the damaged file was not kept", err)
	}
}
