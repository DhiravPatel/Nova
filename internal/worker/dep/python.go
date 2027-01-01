package dep

import (
	"archive/tar"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/nova-desktop/nova/internal/builder"
	"github.com/nova-desktop/nova/internal/builder/relocate"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// An environment of Python holds absolute paths: of itself, and of the version
// of the language. During the build both lie in the sandbox of the Builder.

// under returns what follows a folder of the sandbox. macOS names its folder
// for temporary files in two ways.
func under(p, folder string) (string, bool) {
	p = strings.TrimPrefix(path.Clean(p), "/private")
	if p == folder {
		return "", true
	}
	return strings.CutPrefix(p, folder+"/")
}

// absolute judges a link with a complete path. Only the places of the build
// are known; a link to anything else is refused by the caller.
func (s *storing) absolute(h *tar.Header, n string) (bool, error) {
	if s.static {
		return false, nil
	}
	for _, r := range s.in.Plan.Runtimes {
		if rest, ok := under(h.Linkname, builder.RuntimeDir(r.Lang)); ok {
			s.later = append(s.later, laterLink{n, r.Lang, rest})
			return true, nil
		}
	}
	if rest, ok := under(h.Linkname, builder.AppDir(s.in.Plan)); ok && rest != "" {
		// Inside of the application: the same as a relative link, which the
		// caller checks like every other one.
		h.Linkname = strings.Repeat("../", strings.Count(n, "/")) + rest
	}
	return false, nil
}

// runtimeDir is the folder of an installed version, with bin/ inside.
func (m *Module) runtimeDir(lang, version string) (string, bool) {
	for _, i := range m.Runtimes.Own(lang) {
		if i.Version == version {
			return filepath.Dir(i.Path), true
		}
	}
	return "", false
}

func noRuntime(lang, version string) error {
	return fault.New(409, "DEP-NO-RUNTIME", "Version "+version+" of "+lang+" is not installed for this account.", "Install it under Versions, and try again.").With("lang", lang).With("version", version)
}

// python puts the links to the language into place and corrects the paths. to
// is where the release will lie.
func (s *storing) python(top *safefs.Dir, to string) error {
	if s.static {
		return nil
	}
	p, err := top.Path()
	if err != nil {
		return err
	}
	dirs := map[string]string{}
	for _, r := range s.in.Plan.Runtimes {
		d, ok := s.m.runtimeDir(r.Lang, r.Version)
		if !ok {
			if r.Lang == "python" || len(s.later) > 0 {
				return noRuntime(r.Lang, r.Version)
			}
			continue // a finished program of Node.js holds no path; Start asks again
		}
		dirs[r.Lang] = d
	}
	if dirs["python"] != "" {
		err := relocate.Relocate(string(p), builder.AppDir(s.in.Plan), to)
		if err == nil {
			err = relocate.Relocate(string(p), builder.RuntimeDir("python"), dirs["python"])
		}
		if err != nil {
			return fault.New(409, "DEP-PYTHON", "The environment of Python in this release could not be moved to its place.", "Open the details; they name the reason.").WithDetail(err.Error())
		}
	}
	for _, l := range s.later {
		target := filepath.Join(dirs[l.lang], l.rest)
		if _, err := os.Stat(target); err != nil {
			return unsafeArchive(errors.New(safefs.Name(l.name).Display() + " leads to a part of the language that does not exist here"))
		}
		d, n, err := at(top, safefs.Name(l.name), true)
		if err != nil {
			return words(err, safefs.Name(l.name))
		}
		if _, err = d.Lstat(n); errors.Is(err, fs.ErrNotExist) {
			err = d.Symlink(safefs.Name(target), n)
		}
		d.Close()
		if err != nil {
			return words(err, n)
		}
	}
	return nil
}
