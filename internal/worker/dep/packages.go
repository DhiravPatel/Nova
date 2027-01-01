package dep

import (
	"encoding/json"
	"path"
	"regexp"
	"strings"

	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const packagesMax = 5000

var (
	pinned    = regexp.MustCompile(`(?m)^\s*([A-Za-z0-9][A-Za-z0-9._-]*)(?:\[[^\]\n]*\])?\s*==\s*([^\s;#\\]+)`)
	section   = regexp.MustCompile(`(?m)^\[\[package\]\]\s*\nname = "([^"\n]+)"\s*\nversion = "([^"\n]+)"`)
	pnpmKey   = regexp.MustCompile(`(?m)^  '?/?((?:@[^/@\s']+/)?[^/@\s']+)[@/]([0-9][^\s:('_]*)[^\n]*:\s*$`)
	yarnBlock = regexp.MustCompile(`(?m)^"?((?:@[^/@\s"]+/)?[^@\s",]+)@[^\n]*:\n\s+version:? "?([^"\s]+)"?`)
	distInfo  = regexp.MustCompile(`^(.+)-([^-]+)\.dist-info$`)
)

// packages reads names and versions from the lock files of an application, or
// of the repository around it. It is only for comparing two releases.
func packages(top *safefs.Dir, dir string) map[string]string {
	out := map[string]string{}
	add := func(name, version string) {
		if name != "" && version != "" && len(name)+len(version) < 300 && len(out) < packagesMax && out[name] == "" {
			out[name] = version
		}
	}
	for _, at := range []string{dir, ""} {
		if d, err := top.Walk(safefs.Name(at), nil); err == nil {
			locks(d, add)
			d.Close()
		}
		if len(out) > 0 {
			break
		}
	}
	return out
}

func locks(d *safefs.Dir, add func(name, version string)) {
	read := func(n string) string { b, _ := rt.ReadFile(d, safefs.Name(n), 32<<20); return string(b) }
	pairs := func(r *regexp.Regexp, text string, name func(string) string) {
		for _, m := range r.FindAllStringSubmatch(text, packagesMax) {
			add(name(m[1]), m[2])
		}
	}
	same := func(s string) string { return s }
	for _, f := range []string{"npm-shrinkwrap.json", "package-lock.json"} {
		var l struct {
			Packages map[string]struct {
				Version string `json:"version"`
				Link    bool   `json:"link"`
			} `json:"packages"`
			Dependencies map[string]struct {
				Version string `json:"version"`
			} `json:"dependencies"` // of old npm
		}
		if t := read(f); t == "" || json.Unmarshal([]byte(t), &l) != nil {
			continue
		}
		// What the application itself uses comes before what lies deeper.
		for _, deep := range []bool{false, true} {
			for p, x := range l.Packages {
				i := strings.LastIndex(p, "node_modules/")
				if i >= 0 && !x.Link && deep == (i > 0) {
					add(p[i+len("node_modules/"):], x.Version)
				}
			}
		}
		for n, x := range l.Dependencies {
			add(n, x.Version)
		}
		break
	}
	pairs(pnpmKey, read("pnpm-lock.yaml"), same)
	pairs(yarnBlock, read("yarn.lock"), same)
	low := func(s string) string { return strings.ReplaceAll(strings.ToLower(s), "_", "-") }
	// What was really installed says more than a list with conditions.
	if v, err := d.Walk(".venv/lib", nil); err == nil {
		_ = v.Each(func(e safefs.Entry) error {
			s, err := v.Walk(safefs.Name(path.Join(string(e.Name), "site-packages")), nil)
			if err != nil {
				return nil //nolint:nilerr // not the folder of a version
			}
			defer s.Close()
			return s.Each(func(e safefs.Entry) error {
				if m := distInfo.FindStringSubmatch(string(e.Name)); m != nil {
					add(low(m[1]), m[2])
				}
				return nil
			})
		})
		v.Close()
	}
	pairs(section, read("uv.lock"), low)
	pairs(section, read("poetry.lock"), low)
	pairs(pinned, read("requirements.txt"), low)
}
