// Package rt looks after language versions: the catalogue, downloads that are
// checked before they are unpacked, several versions side by side in the
// person's own folder, and the choice for a project by its version files.
package rt

import (
	_ "embed"
	"encoding/json"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

//go:embed catalogue.json
var catalogueJSON []byte

type File struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type Release struct {
	Version     string          `json:"version"`
	Released    string          `json:"released"`
	Name        string          `json:"name"`
	LTS         bool            `json:"lts"`
	Recommended bool            `json:"recommended"`
	End         string          `json:"end"` // day on which the support ends
	Files       map[string]File `json:"files"`
	// Libraries of the system that the program needs and that not every
	// server has.
	Libraries []string `json:"libraries,omitempty"`
}

type Language struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Source   string    `json:"source"`
	Versions []Release `json:"versions"`
}

type Catalogue struct {
	Checked   string     `json:"checked"`
	Languages []Language `json:"languages"`
}

// Built is the catalogue that ships with NOVA. It is part of the signed
// program, and with it every checksum.
func Built() Catalogue {
	var c Catalogue
	if err := json.Unmarshal(catalogueJSON, &c); err != nil {
		panic(err)
	}
	return c
}

func (c Catalogue) Language(id string) (Language, bool) {
	for _, l := range c.Languages {
		if l.ID == id {
			return l, true
		}
	}
	return Language{}, false
}

func (l Language) Find(version string) (Release, bool) {
	for _, r := range l.Versions {
		if r.Version == version {
			return r, true
		}
	}
	return Release{}, false
}

func machine() string { return runtime.GOOS + "/" + runtime.GOARCH }

// named reports whether a release belongs to a line such as lts/krypton.
func named(r Release, line string) bool {
	switch line {
	case "node", "stable", "latest", "current":
		return true
	case "lts", "lts/*":
		return r.LTS
	}
	n, ok := strings.CutPrefix(line, "lts/")
	return ok && r.LTS && strings.EqualFold(n, r.Name)
}

// Fits reports whether a release fulfils the wish of a project.
func (l Language) Fits(r Range, version string) bool {
	if r.Name != "" {
		if x, ok := l.Find(version); ok {
			return named(x, r.Name)
		}
		// Another patch of a line that the catalogue knows.
		v, err := ParseVersion(version)
		if err != nil {
			return false
		}
		return slices.ContainsFunc(l.Versions, func(x Release) bool {
			w, err := ParseVersion(x.Version)
			return err == nil && w[0] == v[0] && named(x, r.Name)
		})
	}
	v, err := ParseVersion(version)
	return err == nil && r.Match(v)
}

// Best is the release of the catalogue for a wish. What runs on this server
// comes first, then the recommended one, then lines with long support, then
// the newest.
func (l Language) Best(r Range) (Release, bool) {
	var best Release
	found := false
	rank := func(x Release) int {
		n := 0
		if x.Missing() == "" {
			n += 4
		}
		if x.Recommended {
			n += 2
		}
		if x.LTS {
			n++
		}
		return n
	}
	for _, x := range l.Versions {
		if !l.Fits(r, x.Version) {
			continue
		}
		a, _ := ParseVersion(x.Version)
		b, _ := ParseVersion(best.Version)
		if d := rank(x) - rank(best); !found || d > 0 || d == 0 && a.Compare(b) > 0 {
			best, found = x, true
		}
	}
	return best, found
}

// Missing names a library that this server does not have, or "".
func (r Release) Missing() string {
	if runtime.GOOS != "linux" {
		return ""
	}
	for _, n := range r.Libraries {
		if filepath.Base(n) != n {
			return n
		}
		ok := false
		for _, d := range []string{"/lib/*/", "/usr/lib/*/", "/lib64/", "/usr/lib64/", "/lib/", "/usr/lib/", "/usr/local/lib/"} {
			m, _ := filepath.Glob(d + n)
			ok = ok || len(m) > 0
		}
		if !ok {
			return n
		}
	}
	return ""
}

// Supported reports whether a release still gets corrections on a day.
func (r Release) Supported(now time.Time) bool { return now.Format(time.DateOnly) <= r.End }
