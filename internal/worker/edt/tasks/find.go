// Package tasks finds the tasks that a project names in its own files and runs
// them as the person (EDT-18). Reading never runs anything.
package tasks

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Task is something that a project can do.
type Task struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// Command is what runs, Does what the file says about it.
	Command string `json:"command"`
	Does    string `json:"does,omitempty"`
	From    string `json:"from"`          // the file that names it, or "own"
	Dir     string `json:"dir,omitempty"` // below the folder of the project
	// Group: start, test, build, check, format or other.
	Group string `json:"group"`
	// Server: the name or the command says that it does not end by itself.
	Server bool `json:"server,omitempty"`
}

type FindOut struct {
	Tasks []Task `json:"tasks"`
	// Partial: the project has more folders or tasks than were read.
	Partial bool `json:"partial,omitempty"`
}

const tasksMax = 300

// ID is the same as long as the task is named in the same place.
func ID(from, dir, name string) string {
	h := sha256.Sum256([]byte(from + "\x00" + dir + "\x00" + name))
	return hex.EncodeToString(h[:6])
}

var (
	servers = regexp.MustCompile(`(?:^|[\s/:&;-])(?:vite(?:$|\s+(?:dev|--|serve|preview))|next\s+(?:dev|start)|nuxt\s+dev|astro\s+dev|webpack\s+serve|webpack-dev-server|nodemon|ts-node-dev|tsx\s+watch|node\s+--watch|http-server|serve|live-server|ng\s+serve|react-scripts\s+start|remix\s+dev|svelte-kit\s+dev|storybook|runserver|uvicorn|gunicorn|flask\s+run|hypercorn|streamlit\s+run|rails\s+s|artisan\s+serve|php\s+-S|hugo\s+server|air|--watch|-w)(?:$|[\s;&])`)
	quick   = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)
)

// group sorts a task by its name.
func group(name string) string {
	n := strings.ToLower(name)
	first, _, _ := strings.Cut(n, ":")
	switch {
	case slices.Contains([]string{"start", "dev", "serve", "develop", "run", "up", "watch", "runserver"}, first) || slices.Contains([]string{"start", "dev"}, n):
		return "start"
	case strings.HasPrefix(first, "test") || first == "e2e" || first == "spec" || first == "coverage":
		return "test"
	case strings.HasPrefix(first, "build") || first == "compile" || first == "dist" || first == "all" || first == "release":
		return "build"
	case strings.HasPrefix(first, "lint") || strings.HasPrefix(first, "check") || strings.HasPrefix(first, "type") || first == "vet" || first == "clippy" || first == "audit":
		return "check"
	case strings.HasPrefix(first, "fmt") || strings.HasPrefix(first, "format") || first == "prettier":
		return "format"
	}
	return "other"
}

// Group sorts a task by its name: start, test, build, check, format or other.
func Group(name string) string { return group(name) }

// Serves tells whether a command looks like one that does not end by itself.
func Serves(command string) bool { return servers.MatchString(command) }

// Quote writes one word for the shell.
func Quote(s string) string {
	if quick.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func task(from, dir, name, command, does string) Task {
	t := Task{ID: ID(from, dir, name), Name: name, Command: command, Does: does, From: from, Dir: dir, Group: group(name)}
	if len(t.Does) > 300 {
		t.Does = strings.ToValidUTF8(t.Does[:300], "") + " …"
	}
	t.Server = servers.MatchString(does) || servers.MatchString(command) || slices.Contains([]string{"dev", "serve", "watch", "start:dev"}, name)
	return t
}

// good says whether a name can be shown and run. Names with line ends or a
// dash in front would be something else for the tool.
func good(n string) bool {
	return n != "" && len(n) <= 200 && !strings.ContainsAny(n, "\x00\r\n\t") && !strings.HasPrefix(n, "-")
}

func content(d *safefs.Dir, n safefs.Name) []byte {
	f, st, err := d.OpenFile(n)
	if err != nil {
		return nil
	}
	defer f.Close()
	if st.Size > 1<<20 {
		return nil
	}
	b, err := io.ReadAll(io.LimitReader(f, 1<<20))
	if err != nil {
		return nil
	}
	return b
}

func has(d *safefs.Dir, n safefs.Name) bool {
	_, err := d.Lstat(n)
	return err == nil
}

// Find reads the usual files of a project.
func Find(ctx context.Context, n safefs.Name) (FindOut, error) {
	out := FindOut{Tasks: []Task{}}
	d, err := safefs.Open(n)
	if err != nil {
		return out, safefs.Fault(err, n)
	}
	defer d.Close()
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	manager := manager(d, "npm")
	out.Partial = prj.Walk(ctx, d, func(d *safefs.Dir, rel string) {
		if len(out.Tasks) < tasksMax {
			out.Tasks = append(out.Tasks, read(d, rel, manager)...)
		}
	})
	if len(out.Tasks) > tasksMax {
		out.Tasks, out.Partial = out.Tasks[:tasksMax], true
	}
	return out, nil
}

// manager is the package manager of a folder with package.json.
func manager(d *safefs.Dir, other string) string {
	var p struct {
		PackageManager string `json:"packageManager"`
	}
	_ = json.Unmarshal(content(d, "package.json"), &p)
	if n, _, _ := strings.Cut(p.PackageManager, "@"); slices.Contains([]string{"npm", "pnpm", "yarn", "bun"}, n) {
		return n
	}
	for _, x := range [][2]string{{"pnpm-lock.yaml", "pnpm"}, {"yarn.lock", "yarn"}, {"bun.lock", "bun"}, {"bun.lockb", "bun"}, {"package-lock.json", "npm"}} {
		if has(d, safefs.Name(x[0])) {
			return x[1]
		}
	}
	return other
}

func read(d *safefs.Dir, rel, above string) (out []Task) {
	add := func(from, name, command, does string) {
		if good(name) {
			out = append(out, task(from, rel, name, command, does))
		}
	}
	if b := content(d, "package.json"); b != nil {
		m := manager(d, above)
		for _, kv := range ordered(b, "scripts") {
			add("package.json", kv[0], m+" run "+Quote(kv[0]), kv[1])
		}
	}
	for _, f := range []safefs.Name{"deno.json", "deno.jsonc"} {
		for _, kv := range ordered(Plain(content(d, f)), "tasks") {
			add(string(f), kv[0], "deno task "+Quote(kv[0]), kv[1])
		}
	}
	for _, kv := range ordered(content(d, "composer.json"), "scripts") {
		if !strings.HasPrefix(kv[0], "post-") && !strings.HasPrefix(kv[0], "pre-") {
			add("composer.json", kv[0], "composer run-script "+Quote(kv[0]), kv[1])
		}
	}
	for _, f := range []safefs.Name{"GNUmakefile", "Makefile", "makefile"} {
		if b := content(d, f); b != nil {
			for _, kv := range targets(string(b)) {
				add(string(f), kv[0], "make "+Quote(kv[0]), kv[1])
			}
			break
		}
	}
	for _, f := range []safefs.Name{"justfile", "Justfile", ".justfile"} {
		if b := content(d, f); b != nil {
			for _, kv := range recipes(string(b)) {
				add(string(f), kv[0], "just "+Quote(kv[0]), kv[1])
			}
			break
		}
	}
	for _, f := range []safefs.Name{"Taskfile.yml", "Taskfile.yaml", "taskfile.yml"} {
		if b := content(d, f); b != nil {
			for _, n := range taskfile(string(b)) {
				add(string(f), n, "task "+Quote(n), "")
			}
			break
		}
	}
	python(d, add)
	if has(d, "Cargo.toml") {
		for _, x := range []string{"run", "test", "build", "clippy", "fmt"} {
			if x == "run" && !has(d, "src") {
				continue
			}
			add("Cargo.toml", x, "cargo "+x, "")
		}
	}
	if has(d, "go.mod") {
		if has(d, "main.go") {
			add("go.mod", "run", "go run .", "")
		}
		add("go.mod", "test", "go test ./...", "")
		add("go.mod", "build", "go build ./...", "")
		add("go.mod", "vet", "go vet ./...", "")
	}
	if rel == "" {
		if s, err := d.Walk(".vscode", nil); err == nil {
			out = append(out, vscode(Plain(content(s, "tasks.json")))...)
			s.Close()
		}
	}
	return out
}

// ordered returns the entries of an object in a JSON file in their order.
func ordered(b []byte, key string) (out [][2]string) {
	var top map[string]json.RawMessage
	if json.Unmarshal(b, &top) != nil {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(top[key]))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return out
		}
		var v any
		if dec.Decode(&v) != nil {
			return out
		}
		name, _ := k.(string)
		switch v := v.(type) {
		case string:
			out = append(out, [2]string{name, v})
		case []any: // composer allows several commands
			l := []string{}
			for _, x := range v {
				if s, ok := x.(string); ok {
					l = append(l, s)
				}
			}
			out = append(out, [2]string{name, strings.Join(l, " && ")})
		case map[string]any: // deno: {command, description}
			s, _ := v["command"].(string)
			out = append(out, [2]string{name, s})
		}
	}
	return out
}

// Plain removes remarks and commas at the end from JSON as editors write it.
func Plain(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		switch c := b[i]; {
		case c == '"':
			j := i + 1
			for j < len(b) && b[j] != '"' {
				if b[j] == '\\' {
					j++
				}
				j++
			}
			j = min(j, len(b)-1)
			out = append(out, b[i:j+1]...)
			i = j
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			for i < len(b) && b[i] != '\n' {
				i++
			}
			out = append(out, '\n')
		case c == '/' && i+1 < len(b) && b[i+1] == '*':
			k := bytes.Index(b[i+2:], []byte("*/"))
			if k < 0 {
				return out
			}
			i += k + 3
		case c == '}' || c == ']':
			if t := bytes.TrimRight(out, " \t\r\n"); len(t) > 0 && t[len(t)-1] == ',' {
				out = t[:len(t)-1]
			}
			out = append(out, c)
		default:
			out = append(out, c)
		}
	}
	return out
}

var (
	target = regexp.MustCompile(`^([A-Za-z0-9][\w./-]*(?:\s+[A-Za-z0-9][\w./-]*)*)\s*::?(?:[^=]|$)([^#]*)(?:##\s*(.*))?`)
	recipe = regexp.MustCompile(`^@?([A-Za-z_][\w-]*)((?:\s+[^:]+?)?)\s*:(?:[^=]|$)`)
	yamlID = regexp.MustCompile(`^(\s+)["']?([\w:.-]+)["']?:(?:\s|$)`)
)

func targets(s string) (out [][2]string) {
	seen := map[string]bool{}
	remark := ""
	for l := range strings.SplitSeq(s, "\n") {
		if r, ok := strings.CutPrefix(l, "## "); ok {
			remark = strings.TrimSpace(r)
			continue
		}
		m := target.FindStringSubmatch(l)
		if m == nil {
			if !strings.HasPrefix(l, ".") { // .PHONY between the remark and its target
				remark = ""
			}
			continue
		}
		about := strings.TrimSpace(m[3])
		if about == "" {
			about = remark
		}
		remark = ""
		for _, n := range strings.Fields(m[1]) {
			// Files that are made are targets too, but nobody looks for them here.
			if seen[n] || strings.ContainsAny(n, "./") || n == "FORCE" {
				continue
			}
			seen[n] = true
			out = append(out, [2]string{n, about})
		}
	}
	return out
}

func recipes(s string) (out [][2]string) {
	remark, private := "", false
	for l := range strings.SplitSeq(s, "\n") {
		if r, ok := strings.CutPrefix(l, "# "); ok {
			remark = strings.TrimSpace(r)
			continue
		}
		if strings.HasPrefix(l, "[") {
			private = private || strings.Contains(l, "private")
			continue
		}
		m := recipe.FindStringSubmatch(l)
		if m != nil && !private && !strings.HasPrefix(m[1], "_") && !slices.Contains([]string{"set", "alias", "export", "import", "mod"}, m[1]) {
			needs := false
			for p := range strings.FieldsSeq(m[2]) {
				needs = needs || !strings.Contains(p, "=") && !strings.HasPrefix(p, "*")
			}
			if !needs {
				out = append(out, [2]string{m[1], remark})
			}
		}
		remark, private = "", false
	}
	return out
}

func taskfile(s string) (out []string) {
	in, depth := false, ""
	for l := range strings.SplitSeq(s, "\n") {
		if l != "" && l[0] != ' ' && l[0] != '#' {
			in, depth = strings.HasPrefix(l, "tasks:"), ""
			continue
		}
		if m := yamlID.FindStringSubmatch(l); in && m != nil {
			if depth == "" {
				depth = m[1]
			}
			if m[1] == depth {
				out = append(out, m[2])
			} else if m[2] == "internal" && strings.Contains(l, "true") && len(out) > 0 {
				out = out[:len(out)-1]
			}
		}
	}
	return out
}

var tomlEntry = regexp.MustCompile(`^["']?([\w:.-]+)["']?\s*=\s*(.+)$`)

// python knows the three usual places in pyproject.toml, tests and Django.
func python(d *safefs.Dir, add func(from, name, command, does string)) {
	b := string(content(d, "pyproject.toml"))
	before := ""
	switch {
	case has(d, "uv.lock"):
		before = "uv run "
	case has(d, "poetry.lock"):
		before = "poetry run "
	}
	tool, tests := "", strings.Contains(b, "[tool.pytest")
	for l := range strings.SplitSeq(b, "\n") {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			tool = ""
			for head, t := range map[string]string{"[tool.poe.tasks": "poe ", "[tool.taskipy.tasks]": "task ", "[tool.pdm.scripts": "pdm run "} {
				if l == head+"]" || l == head {
					tool = t
				} else if n, ok := strings.CutPrefix(l, head+"."); ok {
					n = strings.Trim(strings.TrimSuffix(n, "]"), `"' `)
					add("pyproject.toml", n, pre(before, t)+Quote(n), "")
				}
			}
			continue
		}
		if m := tomlEntry.FindStringSubmatch(l); m != nil && tool != "" && !strings.HasPrefix(l, "#") {
			add("pyproject.toml", m[1], pre(before, tool)+Quote(m[1]), strings.Trim(m[2], `"'`))
		}
	}
	if has(d, "manage.py") {
		add("manage.py", "runserver", before+"python manage.py runserver", "")
		add("manage.py", "test", before+"python manage.py test", "")
		add("manage.py", "migrate", before+"python manage.py migrate", "")
	}
	if tests || has(d, "pytest.ini") || has(d, "conftest.py") || strings.Contains(string(content(d, "requirements-dev.txt"))+string(content(d, "requirements.txt")), "pytest") {
		add("pytest", "test", before+"python -m pytest", "")
	}
}

func pre(before, tool string) string {
	if tool == "pdm run " {
		return tool
	}
	return before + tool
}

// vscode reads the tasks that the desktop editor knows, as far as they need
// nothing but a command.
func vscode(b []byte) (out []Task) {
	var f struct {
		Tasks []struct {
			Label   string          `json:"label"`
			Type    string          `json:"type"`
			Script  string          `json:"script"`
			Command string          `json:"command"`
			Args    json.RawMessage `json:"args"`
			Group   json.RawMessage `json:"group"`
			Back    bool            `json:"isBackground"`
			Options struct {
				Dir string `json:"cwd"`
			} `json:"options"`
		} `json:"tasks"`
	}
	if json.Unmarshal(b, &f) != nil {
		return nil
	}
	for _, t := range f.Tasks {
		c := t.Command
		if t.Type == "npm" && t.Script != "" {
			continue // package.json names it already
		}
		if t.Label == "" {
			t.Label = c
		}
		var args []any
		_ = json.Unmarshal(t.Args, &args)
		for _, a := range args {
			s, ok := a.(string)
			if m, isMap := a.(map[string]any); isMap {
				s, ok = m["value"].(string)
			}
			if !ok {
				c = ""
				break
			}
			c += " " + Quote(s)
		}
		dir := strings.TrimPrefix(strings.TrimPrefix(t.Options.Dir, "${workspaceFolder}"), "/")
		c = strings.ReplaceAll(c, "${workspaceFolder}", ".")
		if strings.TrimSpace(c) == "" || strings.Contains(c, "${") || strings.ContainsAny(c, "\r\n\x00") || !good(t.Label) || dir != "" && safefs.Name(path.Clean(dir)).CheckRelative() != nil {
			continue
		}
		x := task(".vscode/tasks.json", dir, t.Label, c, c)
		x.Server = x.Server || t.Back
		for _, g := range []string{"test", "build"} {
			if x.Group == "other" && bytes.Contains(t.Group, []byte(g)) {
				x.Group = g
			}
		}
		out = append(out, x)
	}
	return out
}
