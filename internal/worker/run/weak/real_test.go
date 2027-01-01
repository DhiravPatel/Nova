package weak

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// Written by uv and poetry themselves for the same project.
func TestRUN08_T01_RealListsOfPython(t *testing.T) {
	for _, dir := range []string{"uv", "poetry"} {
		files := map[string]string{}
		for _, n := range []string{"pyproject.toml", dir + ".lock"} {
			b, err := os.ReadFile(filepath.Join("testdata", dir, n))
			if err != nil {
				t.Fatal(err)
			}
			files[n] = string(b)
		}
		l := Read(folder(t, files), nil)
		if len(l) != 1 || l[0].Problem != "" || len(l[0].Packages) < 6 {
			t.Fatalf("%+v", l)
		}
		p := l[0].Packages
		if x := find(t, p, "markupsafe"); x.Direct || x.Dev || x.Private || !slices.Equal(x.Through, []string{"jinja2"}) {
			t.Errorf("%s: %+v", dir, x)
		}
		if x := find(t, p, "pluggy"); x.Direct || !x.Dev || !slices.Equal(x.Through, []string{"pytest"}) {
			t.Errorf("%s: %+v", dir, x)
		}
	}
}
