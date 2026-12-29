package core

import (
	"path/filepath"
	"testing"
)

func TestStoreCopyWhileInUse(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenStore(filepath.Join(dir, "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Exec(t.Context(), `CREATE TABLE t (n INTEGER) STRICT; INSERT INTO t VALUES (7)`); err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(dir, "b.db")
	if err := s.Copy(t.Context(), to); err != nil {
		t.Fatal(err)
	}
	c, err := OpenStore(to)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var n int
	if err := c.Read().QueryRow(`SELECT n FROM t`).Scan(&n); err != nil || n != 7 {
		t.Fatal(n, err)
	}
}
