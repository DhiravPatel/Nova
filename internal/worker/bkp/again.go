package bkp

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// unfinished names belong to files that NOVA is still writing.
func unfinished(n Name) bool { return strings.HasPrefix(string(n), safefs.TempPrefix) }

const cacheTag = "Signature: 8a477f597d28d172789f06886806bc55" // bford.info/cachedir

// maker is a tool of package.json that creates a folder.
type maker struct{ folder, dep, run, why string }

// Folders with a run are common words. They count only if a script of the
// project creates them with this tool and Git ignores them.
var makers = []maker{
	{".nuxt", "nuxt", "", "build"}, {".output", "nuxt", "", "build"}, {".svelte-kit", "@sveltejs/kit", "", "build"},
	{".parcel-cache", "parcel", "", "cache"}, {".turbo", "turbo", "", "cache"},
	{"dist", "vite", "vite build", "build"}, {"dist", "astro", "astro build", "build"}, {"dist", "@angular/core", "ng build", "build"},
	{"dist", "@vue/cli-service", "vue-cli-service build", "build"}, {"dist", "@nestjs/cli", "nest build", "build"},
	{"dist", "parcel", "parcel build", "build"}, {"build", "react-scripts", "react-scripts build", "build"},
}

// again says why the folder n can be created again, or "" if that is not
// certain. sub is the folder itself, d and beside are what lies around it.
func (w *walker) again(d, sub *safefs.Dir, beside []safefs.Entry, n, abs Name) string {
	has := func(names ...string) bool {
		return slices.ContainsFunc(names, func(s string) bool {
			i, ok := slices.BinarySearchFunc(beside, s, func(e safefs.Entry, s string) int { return strings.Compare(string(e.Name), s) })
			return ok && beside[i].Kind == safefs.File
		})
	}
	holds := func(d *safefs.Dir, n Name) bool { i, err := d.Lstat(n); return err == nil && i.Kind == safefs.File }
	if _, err := sub.Lstat(".git"); err == nil {
		return "" // work with a history of its own
	}
	switch n {
	case "node_modules":
		if has("package.json") {
			return "dependencies"
		}
	case ".venv", "venv":
		if holds(sub, "pyvenv.cfg") {
			return "dependencies"
		}
	case "vendor":
		if c, err := sub.Sub("composer", true); err == nil {
			ok := has("composer.json") && holds(c, "installed.json")
			c.Close()
			if ok {
				return "dependencies"
			}
		}
	case "__pycache__":
		return "cache"
	case "cache":
		if abs.Base() == ".next" {
			return "cache"
		}
	case ".cache":
		if abs == w.home || abs == "/root" || abs.Parent() == "/home" {
			return "cache"
		}
	case "trash":
		if strings.HasSuffix(string(abs), "/.local/share/nova") {
			return "cache"
		}
	case "target":
		if has("Cargo.toml", "pom.xml") {
			return "build"
		}
	case ".gradle":
		if has("build.gradle", "build.gradle.kts", "settings.gradle", "settings.gradle.kts") {
			return "cache"
		}
	case "build":
		if has("build.gradle", "build.gradle.kts") {
			return "build"
		}
	}
	if strings.HasPrefix(string(n), ".nova-trash-") {
		return "cache"
	}
	if has("package.json") && slices.ContainsFunc(makers, func(m maker) bool { return m.folder == string(n) }) {
		if why := made(d, n); why != "" {
			return why
		}
	}
	if b, err := rt.ReadFile(sub, "CACHEDIR.TAG", 64<<10); err == nil && strings.HasPrefix(string(b), cacheTag) {
		return "cache"
	}
	return ""
}

func made(d *safefs.Dir, n Name) string {
	var p struct {
		Scripts      map[string]string `json:"scripts"`
		Dependencies map[string]string `json:"dependencies"`
		Dev          map[string]string `json:"devDependencies"`
	}
	b, err := rt.ReadFile(d, "package.json", 1<<20)
	if err != nil || json.Unmarshal(b, &p) != nil {
		return ""
	}
	for _, m := range makers {
		if m.folder != string(n) || (p.Dependencies[m.dep] == "" && p.Dev[m.dep] == "") {
			continue
		}
		if m.run == "" {
			return m.why
		}
		for _, s := range p.Scripts {
			if strings.Contains(s, m.run) && ignored(d, string(n)) {
				return m.why
			}
		}
	}
	return ""
}

func ignored(d *safefs.Dir, n string) bool {
	b, _ := rt.ReadFile(d, ".gitignore", 1<<20)
	yes := false
	for l := range strings.Lines(string(b)) {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "!"+n) || strings.HasPrefix(l, "!/"+n) {
			return false
		}
		yes = yes || strings.Trim(l, "/") == n
	}
	return yes
}
