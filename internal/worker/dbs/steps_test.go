package dbs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/worker/safefs"
)

func TestDBS11_StepFiles(t *testing.T) {
	for _, x := range []struct {
		tool   string
		files  []string
		writes bool
		want   string // part of the path
	}{
		{"", []string{"README.md"}, false, ""},
		{"prisma", []string{"prisma/schema.prisma", "prisma/migrations/20250101000000_first/migration.sql"}, true, "_add_column_customers/migration.sql"},
		{"migrate", []string{"migrations/000009_first.up.sql", "migrations/000009_first.down.sql"}, true, "migrations/000010_add_column_customers.up.sql"},
		{"flyway", []string{"src/main/resources/db/migration/V9__a.sql", "src/main/resources/db/migration/V10__b.sql"}, true, "V11__add_column_customers.sql"},
		{"dbmate", []string{"db/migrations/20250101000000_first.sql"}, true, "_add_column_customers.sql"},
		{"laravel", []string{"artisan", "database/migrations/2025_01_01_000000_create.php"}, false, ""},
	} {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range x.files {
			p := filepath.Join(dir, f)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		l, err := stepsLook(safefs.Name(dir))
		if err != nil || l.Tool != x.tool || l.Writes != x.writes {
			t.Errorf("%s: %+v, %v", x.tool, l, err)
			continue
		}
		w, err := stepsWrite(nil, StepsWrite{Dir: safefs.Name(dir), Name: "add-column-Customers; ../..", Up: "UP;\n", Down: "DOWN;\n"})
		if !x.writes {
			if err == nil {
				t.Errorf("%s: a step was written", x.tool)
			}
			continue
		}
		want := strings.Replace(x.want, "customers", "customers", 1)
		if err != nil || !strings.HasSuffix(w.Path, want) {
			t.Errorf("%s: %q, %v", x.tool, w.Path, err)
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, w.Path))
		if err != nil || !strings.Contains(string(b), "UP;") {
			t.Errorf("%s: %q, %v", x.tool, b, err)
		}
	}
}

// A link must not lead the file out of the project.
func TestDBS11_StepFilesStayInside(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err := os.WriteFile(filepath.Join(out, "1_a.up.sql"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out, filepath.Join(dir, "migrations")); err != nil {
		t.Fatal(err)
	}
	if l, err := stepsLook(safefs.Name(dir)); err != nil || l.Tool != "" {
		t.Fatalf("%+v, %v", l, err)
	}
}
