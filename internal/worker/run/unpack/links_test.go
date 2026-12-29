package unpack

import (
	"archive/tar"
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A link may look harmless as a text and still lead outside through another
// link.
func TestLinksThroughLinks(t *testing.T) {
	type e struct{ name, to string }
	for name, c := range map[string]struct {
		l   []e
		bad bool
	}{
		"parent is a link":       {[]e{{"p/q/a", "../.."}, {"p/q/a/z", "../../../out"}}, true},
		"target climbs from one": {[]e{{"p/q/a", "../.."}, {"p/q/b", "a/../out"}}, true},
		"the other order":        {[]e{{"p/q/b", "a/../out"}, {"p/q/a", "../.."}}, true},
		"plain":                  {[]e{{"bin/npm", "../lib/npm/cli.js"}, {"lib/x", "./y"}, {"python", "python3"}}, false},
		"through one, downwards": {[]e{{"p/a", "../lib"}, {"p/b", "a/x"}}, false},
	} {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		for _, x := range c.l {
			if err := w.WriteHeader(&tar.Header{Name: x.name, Linkname: x.to, Typeflag: tar.TypeSymlink}); err != nil {
				t.Fatal(err)
			}
		}
		w.Close()
		top := t.TempDir()
		to := filepath.Join(top, "in")
		if err := errors.Join(os.Mkdir(to, 0o755), os.WriteFile(filepath.Join(top, "out"), nil, 0o600)); err != nil {
			t.Fatal(err)
		}
		r, err := os.OpenRoot(to)
		if err != nil {
			t.Fatal(err)
		}
		err = Tar(&b, r, 0, Limits{1000, 10})
		r.Close()
		if c.bad != errors.Is(err, ErrUnsafe) || !c.bad && err != nil {
			t.Errorf("%s: %v", name, err)
		}
		real, _ := filepath.EvalSymlinks(top)
		_ = filepath.WalkDir(to, func(p string, _ os.DirEntry, _ error) error {
			if q, err := filepath.EvalSymlinks(p); err == nil && !strings.HasPrefix(q+"/", real+"/in/") {
				t.Errorf("%s: %s leads to %s", name, p, q)
			}
			return nil
		})
	}
}
