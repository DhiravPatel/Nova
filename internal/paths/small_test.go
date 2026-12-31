package paths

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSmall(t *testing.T) {
	exe, _ := os.Executable()
	exe, _ = filepath.EvalSymlinks(exe)
	keeper := filepath.Join(filepath.Dir(exe), "nova-keeper")
	check := func(role string, want ...string) {
		t.Helper()
		if got := Small(role); !slices.Equal(got, want) {
			t.Errorf("%q: %v, want %v", role, got, want)
		}
	}
	check("part", exe, "part")
	check("", exe, "keeper")
	if err := os.WriteFile(keeper, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(keeper)
	check("part", exe, "part")                      // not a program
	if err := os.Chmod(keeper, 0o700); err != nil { //nolint:gosec // a program
		t.Fatal(err)
	}
	check("part", keeper, "part")
	check("", keeper)
}
