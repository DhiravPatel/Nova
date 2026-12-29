package prj

import (
	"context"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Variable is a name that the project asks for. Values never leave the worker.
type Variable struct {
	Name   string `json:"name"`
	Set    bool   `json:"set"`
	Needed bool   `json:"needed"` // cannot start without it
	File   string `json:"file,omitempty"`
	Line   int    `json:"line,omitempty"`
}

var (
	soft = regexp.MustCompile(`process\.env\.([A-Z_][A-Z0-9_]*)|process\.env\[['"]([A-Z_][A-Z0-9_]*)['"]\]|import\.meta\.env\.([A-Z_][A-Z0-9_]*)|os\.getenv\(\s*['"]([A-Z_][A-Z0-9_]*)['"]|os\.environ\.get\(\s*['"]([A-Z_][A-Z0-9_]*)['"]|os\.Getenv\("([A-Z_][A-Z0-9_]*)"\)|getenv\(\s*['"]([A-Z_][A-Z0-9_]*)['"]`)
	hard = regexp.MustCompile(`os\.environ\[\s*['"]([A-Z_][A-Z0-9_]*)['"]\s*\](?:\s*[^=\s]|\s*$)|ENV\.fetch\(\s*['"]([A-Z_][A-Z0-9_]*)['"]\s*\)`)
	// given by NOVA, the system or the framework
	given = []string{"PORT", "HOST", "HOSTNAME", "HOME", "PATH", "USER", "NODE_ENV", "CI", "DEBUG", "MODE", "DEV", "PROD", "SSR", "BASE_URL", "TZ", "LANG", "PWD", "TMPDIR", "NEXT_RUNTIME", "NEXT_PHASE", "VERCEL", "VERCEL_ENV"}
	// placeholders in example files mean that a value is needed
	filler = regexp.MustCompile(`(?i)^$|^<.*>$|^\$\{.*\}$|change.?me|replace.?me|your[-_ ]|^x{3,}$|^\.\.\.$|^todo$`)
)

const (
	scanFiles = 3000
	scanFile  = 256 << 10
	scanTime  = 2 * time.Second
)

// skipped folders hold code of others or results.
var skipped = map[string]bool{"node_modules": true, "vendor": true, "dist": true, "build": true, "target": true, "venv": true, "env": true, "__pycache__": true, "coverage": true, "out": true, "bower_components": true, "site-packages": true, "Pods": true}

func leave(n safefs.Name) bool { return n.Hidden() || skipped[string(n)] }

// variables compares the example file, the places in the code and the values
// that are there.
func variables(ctx context.Context, d *safefs.Dir) []Variable {
	set := map[string]bool{}
	for _, f := range []string{".env", ".env.local", ".env.development", ".env.development.local"} {
		if b, err := rt.ReadFile(d, safefs.Name(f), unit.EnvMax); err == nil {
			_, v := unit.ParseEnv(strings.NewReader(string(b)))
			for n, x := range v {
				set[n] = set[n] || x != ""
			}
		}
	}
	all := map[string]*Variable{}
	order := []string{}
	add := func(n, file string, line int, needed bool) {
		if slices.Contains(given, n) || strings.HasPrefix(n, "npm_") {
			return
		}
		v := all[n]
		if v == nil {
			if len(all) >= 300 {
				return
			}
			v = &Variable{Name: n, Set: set[n], File: file, Line: line}
			all[n], order = v, append(order, n)
		} else if strings.HasPrefix(v.File, ".env") && !strings.HasPrefix(file, ".env") {
			v.File, v.Line = file, line // the place in the code says more
		}
		v.Needed = v.Needed || needed && !set[n]
	}
	for _, f := range []string{".env.example", ".env.sample", ".env.template", "env.example", ".env.dist"} {
		b, err := rt.ReadFile(d, safefs.Name(f), unit.EnvMax)
		if err != nil {
			continue
		}
		names, values := unit.ParseEnv(strings.NewReader(string(b)))
		for _, n := range names {
			line := 0
			for i, l := range strings.Split(string(b), "\n") {
				if strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "export ")), n) {
					line = i + 1
					break
				}
			}
			add(n, f, line, filler.MatchString(values[n]))
		}
		break
	}
	left, end := scanFiles, time.Now().Add(scanTime)
	var walk func(d *safefs.Dir, rel string, depth int)
	walk = func(d *safefs.Dir, rel string, depth int) {
		_ = d.Each(func(e safefs.Entry) error {
			if left <= 0 || ctx.Err() != nil || time.Now().After(end) {
				return io.EOF
			}
			n := string(e.Name)
			switch {
			case e.Kind == safefs.Folder && depth < 8 && !leave(e.Name):
				if s, err := d.Sub(e.Name, true); err == nil {
					walk(s, rel+n+"/", depth+1)
					s.Close()
				}
			case e.Kind == safefs.File && source(n):
				left--
				b, err := rt.ReadFile(d, e.Name, scanFile)
				if err != nil {
					return nil //nolint:nilerr // an unreadable file asks for nothing
				}
				line := 0
				for l := range strings.Lines(string(b)) {
					line++
					if !strings.Contains(l, "env") && !strings.Contains(l, "ENV") {
						continue
					}
					for i, rx := range []*regexp.Regexp{hard, soft} {
						for _, m := range rx.FindAllStringSubmatch(l, 20) {
							for _, x := range m[1:] {
								if x != "" {
									add(x, safefs.Name(rel+n).Display(), line, i == 0)
								}
							}
						}
					}
				}
			}
			return nil
		})
	}
	walk(d, "", 0)
	out := []Variable{}
	for _, n := range order {
		out = append(out, *all[n])
	}
	slices.SortStableFunc(out, func(a, b Variable) int {
		if a.Needed != b.Needed {
			if a.Needed {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return out
}

func source(n string) bool {
	i := strings.LastIndexByte(n, '.')
	return i > 0 && slices.Contains([]string{".js", ".mjs", ".cjs", ".ts", ".mts", ".tsx", ".jsx", ".vue", ".svelte", ".astro", ".py", ".go", ".rb", ".php"}, n[i:]) && !strings.HasSuffix(n, ".min.js") && !strings.Contains(n, ".test.")
}

type SetVariableIn struct {
	Dir   safefs.Name `json:"dir"`
	Name  string      `json:"name"`
	Value string      `json:"value"`
}

// setVariable writes one line of the project's .env file and leaves the others
// as they are.
func setVariable(in SetVariableIn) error {
	if !unit.EnvName(in.Name) {
		return fault.Invalid("name", "Use letters, digits and underscores.")
	}
	if len(in.Value) > 32<<10 || strings.ContainsRune(in.Value, 0) {
		return fault.Invalid("value", "This value is too long.")
	}
	d, err := safefs.Open(in.Dir)
	if err != nil {
		return safefs.Fault(err, in.Dir)
	}
	defer d.Close()
	o := safefs.WriteOptions{Mode: 0o600}
	old, err := rt.ReadFile(d, ".env", unit.EnvMax)
	if err == nil {
		if i, err := d.Lstat(".env"); err == nil {
			o.IfVersion = i.Version()
		}
	} else if _, e := d.Lstat(".env"); e == nil {
		return safefs.Fault(err, ".env")
	} else {
		o.New = true
	}
	v := in.Value
	if v != "" && !regexp.MustCompile(`^[A-Za-z0-9_./:@%+,=-]+$`).MatchString(v) {
		v = `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(v) + `"`
	}
	line, done, out := in.Name+"="+v, false, []string{}
	for l := range strings.Lines(string(old)) {
		k, _, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(l), "export ")), "=")
		if ok && strings.TrimSpace(k) == in.Name {
			if !done {
				out, done = append(out, line), true
			}
			continue
		}
		out = append(out, strings.TrimSuffix(l, "\n"))
	}
	if !done {
		out = append(out, line)
	}
	_, err = d.WriteFile(".env", strings.NewReader(strings.Join(out, "\n")+"\n"), o)
	if err != nil {
		return safefs.Fault(err, ".env")
	}
	return nil
}
