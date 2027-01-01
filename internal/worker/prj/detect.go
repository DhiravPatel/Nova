package prj

import (
	"cmp"
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Evidence is one sign and where it was found.
type Evidence struct {
	File string `json:"file"`
	// Says: file (it exists), dependency, script, code, entry.
	Says  string `json:"says"`
	Value string `json:"value,omitempty"`
}

// Guess is one answer with its weight from 0 to 100.
type Guess struct {
	Language  string     `json:"language"`
	Framework string     `json:"framework"`
	Weight    int        `json:"weight"`
	Evidence  []Evidence `json:"evidence"`
	Parts     []Part     `json:"parts"`
}

// App is one application in a folder.
type App struct {
	Dir   string `json:"dir"` // below the project's folder, "" for itself
	Name  string `json:"name"`
	Guess        // the best
	// Others are nearly as likely; the person has to choose (PRJ-05-E1).
	Others   []Guess  `json:"others"`
	Services []string `json:"services"` // that it talks to: postgresql, redis, ...
	Manager  string   `json:"manager,omitempty"`
	Compose  string   `json:"compose,omitempty"` // file that describes containers
}

type Detection struct {
	Apps      []App         `json:"apps"`
	Variables []Variable    `json:"variables"`
	Running   []unit.Holder `json:"running"`
	Partial   bool          `json:"partial"`
	Ms        int64         `json:"ms"`
}

const (
	markerMax = 1 << 20
	folderMax = 1500
	near      = 10 // weights this close are the same
)

// Detect reads the usual files. It never runs anything of the project.
func (m *Module) Detect(ctx context.Context, n safefs.Name) (Detection, error) {
	began := time.Now()
	out := Detection{Apps: []App{}, Running: []unit.Holder{}}
	d, err := safefs.Open(n)
	if err != nil {
		return out, safefs.Fault(err, n)
	}
	defer d.Close()
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	out.Partial = Walk(ctx, d, func(d *safefs.Dir, rel string) {
		if a, ok := look(d, rel); ok && len(out.Apps) < 30 {
			out.Apps = append(out.Apps, a)
		}
	})
	out.Apps = settle(out.Apps, n)
	out.Variables = variables(ctx, d)
	for _, h := range unit.Holders() {
		if safefs.Name(h.Dir).Within(n) {
			out.Running = append(out.Running, h)
		}
	}
	out.Ms = time.Since(began).Milliseconds()
	return out, nil
}

// Recognise looks at one folder: Detect is made of it.
func Recognise(d *safefs.Dir, rel string) (App, bool) { return look(d, rel) }

// Leave tells which folders never hold a project: hidden ones and those of tools.
func Leave(n safefs.Name) bool { return leave(n) }

// Settle removes what is only a piece of the application around it.
func Settle(all []App, n safefs.Name) []App { return settle(all, n) }

// Walk visits a project's folder and the folders below in which applications
// usually lie. partial: there are more than it has seen.
func Walk(ctx context.Context, d *safefs.Dir, fn func(d *safefs.Dir, rel string)) (partial bool) {
	left := folderMax
	var walk func(d *safefs.Dir, rel string, depth int)
	walk = func(d *safefs.Dir, rel string, depth int) {
		fn(d, rel)
		if depth >= 3 {
			return
		}
		subs := []safefs.Name{}
		_ = d.Each(func(e safefs.Entry) error {
			if e.Kind == safefs.Folder && !leave(e.Name) && !e.Name.Hidden() {
				subs = append(subs, e.Name)
			}
			if len(subs) > 300 {
				partial = true
				return context.Canceled
			}
			return nil
		})
		slices.Sort(subs)
		for _, s := range subs {
			if left--; left < 0 || ctx.Err() != nil {
				partial = true
				return
			}
			if x, err := d.Sub(s, true); err == nil {
				walk(x, strings.TrimPrefix(rel+"/"+string(s), "/"), depth+1)
				x.Close()
			}
		}
	}
	walk(d, "", 0)
	return partial
}

// settle removes what is only a piece of the application around it and gives
// every part an own identity.
func settle(all []App, n safefs.Name) []App {
	out := []App{}
	for _, a := range all {
		inside := slices.ContainsFunc(all, func(b App) bool {
			return b.Dir != a.Dir && (b.Dir == "" || strings.HasPrefix(a.Dir, b.Dir+"/")) && len(b.Parts) > 0 && (b.Framework != "node" || a.Language == "html")
		})
		// A folder with pages below an application belongs to it.
		if inside && (a.Language == "html" || a.Weight < 40) {
			continue
		}
		if len(a.Parts) == 0 && a.Dir != "" {
			continue
		}
		out = append(out, a)
	}
	// The folder around several applications is not one itself.
	if len(out) > 1 && out[0].Dir == "" && len(out[0].Parts) == 0 {
		out = out[1:]
	}
	seen := map[string]int{}
	for i := range out {
		if out[i].Dir == "" {
			out[i].Name = n.Base().Display()
		} else {
			out[i].Name = safefs.Name(out[i].Dir).Base().Display()
		}
		for j := range out[i].Parts {
			p := &out[i].Parts[j]
			p.Dir = out[i].Dir
			if len(out) > 1 && p.ID == "web" {
				p.Name = out[i].Name
				p.ID = PartID(p.Name)
			}
			if k := seen[p.ID]; k > 0 {
				seen[p.ID]++
				p.ID += string(rune('0' + min(k+1, 9)))
			}
			seen[p.ID]++
		}
	}
	return out
}

// PartID makes an identity out of a name.
func PartID(name string) string {
	id := regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(name), "")
	if id = id[:min(len(id), 24)]; id == "" || id == "task" {
		return "part"
	}
	return id
}

type packageJSON struct {
	Main         string            `json:"main"`
	Scripts      map[string]string `json:"scripts"`
	Dependencies map[string]string `json:"dependencies"`
	Dev          map[string]string `json:"devDependencies"`
}

var (
	appRule    = regexp.MustCompile(`(?m)^([A-Za-z_][A-Za-z0-9_]*)\s*(?::[^=\n]+)?=\s*(FastAPI|Flask|Starlette)\(`)
	pyName     = regexp.MustCompile(`(?mi)^\s*["']?([a-z0-9][a-z0-9._-]*)`)
	listenRule = regexp.MustCompile(`\.listen\(|createServer\(`)
)

// look recognises one folder.
func look(d *safefs.Dir, rel string) (App, bool) {
	a := App{Dir: rel, Others: []Guess{}, Services: []string{}}
	has := func(n string) bool { i, err := d.Lstat(safefs.Name(n)); return err == nil && i.Kind == safefs.File }
	read := func(n string) string { b, _ := rt.ReadFile(d, safefs.Name(n), markerMax); return string(b) }
	guesses := []Guess{}
	add := func(lang, fw string, weight int, parts []Part, ev ...Evidence) {
		guesses = append(guesses, Guess{lang, fw, min(weight, 100), ev, parts})
	}
	web := func(cmd, health string) []Part {
		return []Part{{ID: "web", Name: "web", Command: cmd, Port: true, Health: health}}
	}
	names := map[string]bool{} // of dependencies

	if has("package.json") {
		var p packageJSON
		marker := Evidence{File: "package.json", Says: "file"}
		if json.Unmarshal([]byte(read("package.json")), &p) != nil {
			// Damaged or not what it claims to be: it only counts as a name.
			p = packageJSON{}
		}
		for n := range p.Dependencies {
			names[n] = true
		}
		for n := range p.Dev {
			names[n] = true
		}
		script := func() (string, string) {
			for _, s := range []string{"dev", "start:dev", "develop", "start", "serve"} {
				if p.Scripts[s] != "" {
					return s, p.Scripts[s]
				}
			}
			return "", ""
		}
		s, text := script()
		run := "npm run " + s
		type fw struct{ id, dep, word, config, args string }
		for _, f := range []fw{
			{"nextjs", "next", "next", "next.config", ` -- --hostname 127.0.0.1 --port "$PORT"`},
			{"nuxt", "nuxt", "nuxt", "nuxt.config", ` -- --host 127.0.0.1 --port "$PORT"`},
			{"astro", "astro", "astro", "astro.config", ` -- --host 127.0.0.1 --port "$PORT"`},
			{"sveltekit", "@sveltejs/kit", "vite", "svelte.config", ` -- --host 127.0.0.1 --port "$PORT" --strictPort`},
			{"angular", "@angular/core", "ng ", "angular", ` -- --host 127.0.0.1 --port "$PORT"`},
			{"vite", "vite", "vite", "vite.config", ` -- --host 127.0.0.1 --port "$PORT" --strictPort`},
		} {
			w, ev := 0, []Evidence{}
			if names[f.dep] {
				w, ev = 45, append(ev, Evidence{"package.json", "dependency", f.dep})
			}
			uses := s != "" && strings.Contains(text+" ", f.word) && names[f.dep]
			if uses {
				w, ev = w+35, append(ev, Evidence{"package.json", "script", s + ": " + text})
			}
			for _, x := range []string{".js", ".mjs", ".ts", ".mts", ".json"} {
				if has(f.config + x) {
					w, ev = w+20, append(ev, Evidence{File: f.config + x, Says: "file"})
					break
				}
			}
			if w < 45 {
				continue
			}
			var parts []Part
			switch {
			case uses && strings.HasPrefix(strings.TrimSpace(text), strings.TrimSpace(f.word)) && !strings.ContainsAny(text, "&|;"):
				parts = web(run+f.args, "")
			case s != "":
				parts = web(run, "")
			}
			add("node", f.id, w, parts, ev...)
		}
		// A plain program, with or without a known library for services.
		w, ev, id := 30, []Evidence{marker}, "node"
		for _, l := range []string{"fastify", "express", "@nestjs/core", "koa", "hono"} {
			if names[l] {
				w, id = 65, strings.TrimSuffix(strings.TrimPrefix(l, "@"), "js/core")
				ev = append(ev, Evidence{"package.json", "dependency", l})
				break
			}
		}
		entry := ""
		for _, f := range []string{p.Main, "server.js", "index.js", "app.js", "main.js", "server.mjs", "src/index.js", "src/server.js"} {
			if f == "" || safefs.Name(f).CheckRelative() != nil {
				continue
			}
			base, sub := f, d
			if i := strings.LastIndexByte(f, '/'); i > 0 {
				dir := f[:i]
				base = f[i+1:]
				x, err := d.Walk(safefs.Name(dir), nil)
				if err != nil {
					continue
				}
				defer x.Close()
				sub = x
			}
			b, err := rt.ReadFile(sub, safefs.Name(base), markerMax)
			if err == nil && listenRule.Match(b) {
				entry, w = f, w+20
				ev = append(ev, Evidence{f, "code", "listen"})
				break
			}
		}
		if s != "" && strings.Contains(text, "node") || strings.Contains(text, "tsx") || strings.Contains(text, "nest ") {
			w, ev = w+15, append(ev, Evidence{"package.json", "script", s + ": " + text})
		}
		var parts []Part
		switch {
		case s != "":
			parts = web(run, "")
		case entry != "":
			parts = web("node "+quote(entry), "")
		}
		if parts == nil && w <= 30 {
			w = 20 // only a list of tools
		}
		add("node", id, w, parts, ev...)
		for f, n := range map[string]string{"package-lock.json": "npm", "pnpm-lock.yaml": "pnpm", "yarn.lock": "yarn", "bun.lock": "bun"} {
			if has(f) {
				a.Manager = n
			}
		}
	}

	reqs, pyproject := has("requirements.txt"), has("pyproject.toml")
	pyfiles := map[string]string{}
	for _, f := range []string{"manage.py", "main.py", "app.py", "wsgi.py", "server.py"} {
		if has(f) {
			pyfiles[f] = read(f)
		}
	}
	if reqs || pyproject || len(pyfiles) > 0 {
		text, file := read("requirements.txt"), "requirements.txt"
		if pyproject {
			if file != "" && !reqs {
				file = "pyproject.toml"
			}
			text += "\n" + strings.NewReplacer("[", "\n", ",", "\n").Replace(read("pyproject.toml"))
		}
		for _, m := range pyName.FindAllStringSubmatch(text, 5000) {
			names["py:"+strings.ToLower(m[1])] = true
		}
		py := "python3"
		if reqs || pyproject {
			py = ".venv/bin/python"
			a.Manager = "pip"
			if has("uv.lock") {
				a.Manager = "uv"
			} else if has("poetry.lock") {
				a.Manager = "poetry"
			}
		}
		if t, ok := pyfiles["manage.py"]; ok && (names["py:django"] || strings.Contains(t, "django")) {
			add("python", "django", 90, web(py+` manage.py runserver "$HOST:$PORT"`, ""), Evidence{File: "manage.py", Says: "file"})
		}
		found := false
		for _, f := range []string{"main.py", "app.py", "server.py", "wsgi.py"} {
			m := appRule.FindStringSubmatch(pyfiles[f])
			if m == nil {
				continue
			}
			mod := strings.TrimSuffix(f, ".py")
			ev := []Evidence{{f, "code", m[2]}}
			w := 70
			id := map[string]string{"FastAPI": "fastapi", "Flask": "flask", "Starlette": "starlette"}[m[2]]
			if names["py:"+id] {
				w, ev = w+25, append(ev, Evidence{file, "dependency", id})
			}
			if id == "flask" {
				add("python", id, w, web(py+" -m flask --app "+mod+":"+m[1]+` run --host "$HOST" --port "$PORT"`, ""), ev...)
			} else {
				add("python", id, w, web(py+" -m uvicorn "+mod+":"+m[1]+` --reload --host "$HOST" --port "$PORT"`, ""), ev...)
			}
			found = true
			break
		}
		if !found {
			for _, f := range []string{"main.py", "app.py", "server.py"} {
				if _, ok := pyfiles[f]; ok {
					add("python", "python", 45, []Part{{ID: "app", Name: "app", Command: py + " " + f}}, Evidence{File: f, Says: "file"})
					found = true
					break
				}
			}
		}
		if !found {
			add("python", "python", 30, nil, Evidence{File: file, Says: "file"})
		}
	}

	for _, x := range []struct{ file, lang, fw, cmd string }{
		{"go.mod", "go", "go", "go run ."}, {"Cargo.toml", "rust", "rust", "cargo run"},
		{"artisan", "php", "laravel", `php artisan serve --host="$HOST" --port="$PORT"`}, {"composer.json", "php", "php", `php -S "$HOST:$PORT"`},
		{"config.ru", "ruby", "rack", `bundle exec rackup --host "$HOST" --port "$PORT"`}, {"pom.xml", "java", "maven", ""}, {"build.gradle", "java", "gradle", ""},
		{"build.gradle.kts", "java", "gradle", ""}, {"deno.json", "deno", "deno", "deno task dev"},
	} {
		if !has(x.file) {
			continue
		}
		w := 60
		var parts []Part
		if x.cmd != "" {
			parts = web(x.cmd, "")
		}
		if x.lang == "go" && !has("main.go") {
			parts, w = nil, 50
		}
		if x.fw == "laravel" {
			w = 90
		}
		add(x.lang, x.fw, w, parts, Evidence{File: x.file, Says: "file"})
	}

	if has("index.html") {
		w := 60
		if len(guesses) > 0 {
			w = 25 // an entrance page of an application
		}
		add("html", "static", w, []Part{{ID: "web", Name: "web", Kind: "static", Port: true, Health: "/"}}, Evidence{File: "index.html", Says: "file"})
	}
	for _, f := range []string{"compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml"} {
		if has(f) {
			a.Compose = f
			break
		}
	}
	if len(guesses) == 0 && (a.Compose != "" || has("Dockerfile")) {
		f := cmp.Or(a.Compose, "Dockerfile")
		add("", "container", 50, nil, Evidence{File: f, Says: "file"})
	}

	// A Procfile names the parts itself and says more than any guess.
	if has("Procfile") && len(guesses) > 0 {
		if parts := procfile(read("Procfile")); len(parts) > 0 {
			for i := range guesses {
				guesses[i].Parts = slices.Clone(parts)
				guesses[i].Evidence = append(guesses[i].Evidence, Evidence{File: "Procfile", Says: "entry"})
			}
		}
	}

	if len(guesses) == 0 {
		return a, rel == "" && a.Compose != ""
	}
	slices.SortStableFunc(guesses, func(a, b Guess) int { return b.Weight - a.Weight })
	for i := range guesses {
		if guesses[i].Parts == nil {
			guesses[i].Parts = []Part{}
		}
	}
	a.Guess = guesses[0]
	for _, g := range guesses[1:] {
		if g.Weight >= a.Weight-near && len(g.Parts) > 0 {
			a.Others = append(a.Others, g)
		}
	}
	for _, s := range []struct {
		id   string
		deps []string
	}{
		{"postgresql", []string{"pg", "postgres", "py:psycopg", "py:psycopg2", "py:psycopg2-binary", "py:asyncpg"}},
		{"mysql", []string{"mysql", "mysql2", "py:mysqlclient", "py:pymysql"}},
		{"mongodb", []string{"mongodb", "mongoose", "py:pymongo", "py:motor"}},
		{"redis", []string{"redis", "ioredis", "bullmq", "py:redis", "py:celery"}},
	} {
		if slices.ContainsFunc(s.deps, func(n string) bool { return names[n] }) {
			a.Services = append(a.Services, s.id)
		}
	}
	return a, true
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func procfile(text string) []Part {
	out := []Part{}
	for l := range strings.Lines(text) {
		n, c, ok := strings.Cut(strings.TrimSpace(l), ":")
		if !ok || strings.HasPrefix(n, "#") || len(out) >= 10 {
			continue
		}
		p := Part{ID: PartID(n), Name: n, Command: strings.TrimSpace(c), Port: n == "web"}
		if p.Check() == nil && !slices.ContainsFunc(out, func(x Part) bool { return x.ID == p.ID }) {
			out = append(out, p)
		}
	}
	return out
}
