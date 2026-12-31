package paths

import (
	"os"
	"path/filepath"
	"strings"
)

// Small is the command for a role that stays in memory for a long time and
// needs little of NOVA: nova-keeper if it lies beside the running program,
// and otherwise the program itself. "" is the keeper of a shell.
func Small(role string) []string {
	exe, err := os.Executable()
	if err != nil {
		exe = "/usr/bin/nova"
	}
	// After an update the running file has no name any more; the new one is used.
	exe = strings.TrimSuffix(exe, " (deleted)")
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	small := filepath.Join(filepath.Dir(exe), "nova-keeper")
	if st, err := os.Stat(small); err == nil && st.Mode().IsRegular() && st.Mode()&0o111 != 0 {
		if role == "" {
			return []string{small}
		}
		return []string{small, role}
	}
	if role == "" {
		role = "keeper"
	}
	return []string{exe, role}
}
