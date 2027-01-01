// Package tools runs the formatters and checkers that a project brings itself
// (EDT-07, EDT-08). Every tool is a guest: it has a limit of memory and time,
// and where the kernel allows it, it reads the project and writes nothing. A
// formatter gets the text from the editor and gives text back.
//
// The settings of these tools are often programs, so nothing here may be
// called for a project that is not trusted. Core asks for that.
package tools

import (
	"encoding/json"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/worker/edt/guest"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Module holds what the operations need.
type Module struct {
	House *guest.House
	Git   string
}

func Default() *Module {
	return &Module{House: guest.Default(), Git: first("/usr/bin/git", "/usr/local/bin/git", "/opt/homebrew/bin/git")}
}

func first(l ...string) string {
	for _, p := range l {
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

var (
	web     = []string{"js", "jsx", "mjs", "cjs", "ts", "tsx", "mts", "cts", "css", "scss", "less", "json", "jsonc", "json5", "html", "vue", "svelte", "astro", "md", "mdx", "yaml", "yml", "graphql", "gql", "hbs"}
	biomes  = []string{"js", "jsx", "mjs", "cjs", "ts", "tsx", "mts", "cts", "css", "json", "jsonc", "graphql", "gql"}
	scripts = []string{"js", "jsx", "mjs", "cjs", "ts", "tsx", "mts", "cts", "vue", "svelte", "astro"}
)

func ext(p string) string { return strings.ToLower(strings.TrimPrefix(path.Ext(p), ".")) }

// place is a project with the folder of one file in it.
type place struct {
	root string
	bins []string // of its runtimes
	up   []string // folders from that of the file to the root
}

func newPlace(root safefs.Name, rel string, bins []string) place {
	p := place{root: string(root), bins: bins}
	for d := path.Dir(rel); ; d = path.Dir(d) {
		p.up = append(p.up, filepath.Join(p.root, d))
		if d == "." || d == "/" {
			break
		}
	}
	return p
}

// file reads a small file of the project; an absent one is empty.
func file(at string) string {
	f, err := os.Open(at)
	if err != nil {
		return ""
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		return ""
	}
	b, _ := io.ReadAll(io.LimitReader(f, 1<<20))
	return string(b)
}

func there(at string) bool { _, err := os.Lstat(at); return err == nil }

// named finds one of the files from the folder of the file upwards.
func (p place) named(names ...string) (at string) {
	for _, d := range p.up {
		for _, n := range names {
			if there(filepath.Join(d, n)) {
				return filepath.Join(d, n)
			}
		}
	}
	return ""
}

// program finds a tool in the packages of the project, then in its runtimes.
func (p place) program(name string, system ...string) string {
	l := []string{}
	for _, d := range p.up {
		l = append(l, filepath.Join(d, "node_modules", ".bin", name), filepath.Join(d, "vendor", "bin", name))
	}
	for _, d := range p.bins {
		l = append(l, filepath.Join(d, name))
	}
	return first(append(l, system...)...)
}

// asks tells whether package.json names a package, or a key at the top.
func (p place) asks(pkg, key string) (dep, set bool) {
	for _, d := range p.up {
		var j struct {
			A map[string]any `json:"dependencies"`
			B map[string]any `json:"devDependencies"`
		}
		b := []byte(file(filepath.Join(d, "package.json")))
		if json.Unmarshal(b, &j) != nil {
			continue
		}
		_, a := j.A[pkg]
		_, c := j.B[pkg]
		dep = dep || a || c
		var top map[string]json.RawMessage
		_ = json.Unmarshal(b, &top)
		_, k := top[key]
		set = set || k && key != ""
	}
	return dep, set
}

func (p place) section(head string) bool {
	for _, d := range p.up {
		if strings.Contains(file(filepath.Join(d, "pyproject.toml")), head) {
			return true
		}
	}
	return false
}

// Tool is a formatter that fits a file.
type Tool struct {
	Name string `json:"name"`
	// Chosen: a settings file of the project names it, not only a package.
	Chosen bool `json:"chosen"`
	// Missing: the project wants it, but it is not installed.
	Missing bool `json:"missing,omitempty"`
	program string
	args    func(rel string) []string
}

func configs(name string, more ...string) []string {
	for _, e := range []string{"js", "mjs", "cjs", "ts", "mts", "cts"} {
		more = append(more, name+".config."+e)
	}
	return more
}

var edition = regexp.MustCompile(`(?m)^edition\s*=\s*"(\d{4})"`)

// formatters lists the formatters of the project for a file, the ones that
// it has chosen first.
func (p place) formatters(rel string) (out []Tool) {
	e := ext(rel)
	add := func(name string, wanted, chosen bool, program string, args func(string) []string) {
		if wanted || chosen {
			out = append(out, Tool{Name: name, Chosen: chosen, Missing: program == "", program: program, args: args})
		}
	}
	if slices.Contains(web, e) {
		dep, key := p.asks("prettier", "prettier")
		set := p.named(configs("prettier", ".prettierrc", ".prettierrc.json", ".prettierrc.yaml", ".prettierrc.yml", ".prettierrc.json5", ".prettierrc.js", ".prettierrc.cjs", ".prettierrc.mjs", ".prettierrc.ts", ".prettierrc.toml")...) != ""
		add("prettier", dep, key || set, p.program("prettier"), func(f string) []string { return []string{"--stdin-filepath", f} })
	}
	if slices.Contains(biomes, e) {
		dep, _ := p.asks("@biomejs/biome", "")
		add("biome", dep, p.named("biome.json", "biome.jsonc") != "", p.program("biome"), func(f string) []string { return []string{"format", "--colors=off", "--stdin-file-path=" + f} })
	}
	switch e {
	case "py", "pyi":
		add("ruff", false, p.named("ruff.toml", ".ruff.toml") != "" || p.section("[tool.ruff"), p.program("ruff", "/usr/bin/ruff", "/usr/local/bin/ruff"), func(f string) []string { return []string{"format", "--no-cache", "--stdin-filename", f, "-"} })
		add("black", false, p.section("[tool.black"), p.program("black", "/usr/bin/black", "/usr/local/bin/black"), func(f string) []string { return []string{"-q", "--stdin-filename", f, "-"} })
	case "go":
		add("gofmt", false, true, p.program("gofmt", "/usr/local/go/bin/gofmt", "/usr/bin/gofmt", "/opt/homebrew/bin/gofmt"), func(string) []string { return nil })
	case "rs":
		year := "2021"
		if at := p.named("Cargo.toml"); at != "" {
			if m := edition.FindStringSubmatch(file(at)); m != nil {
				year = m[1]
			}
		}
		home, _ := os.UserHomeDir()
		add("rustfmt", false, true, p.program("rustfmt", filepath.Join(home, ".cargo/bin/rustfmt"), "/usr/bin/rustfmt"), func(string) []string { return []string{"--emit", "stdout", "--edition", year} })
	}
	slices.SortStableFunc(out, func(a, b Tool) int {
		switch {
		case a.Chosen == b.Chosen:
			return 0
		case a.Chosen:
			return -1
		}
		return 1
	})
	return out
}
