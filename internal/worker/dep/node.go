package dep

import (
	"encoding/json"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

var (
	managerRule = regexp.MustCompile(`^(npm|pnpm|yarn|bun)@(\d+\.\d+\.\d+)(?:[+-].*)?$`)
	outDir      = regexp.MustCompile(`\boutDir\s*:\s*["'](?:\./)?([A-Za-z0-9_][A-Za-z0-9_./-]*?)/?["']`)
	exports     = regexp.MustCompile(`\boutput\s*:\s*["']export["']`)
	standalone  = regexp.MustCompile(`\boutput\s*:\s*["']standalone["']`)
	simpleNode  = regexp.MustCompile(`^(?:NODE_ENV=production\s+)?node(?:\s+--[a-z-]+(?:=\S+)?)*\s+[A-Za-z0-9_./-]+$`)
	noTest      = regexp.MustCompile(`no test specified`)
	pnpmVersion = regexp.MustCompile(`(?m)^lockfileVersion:\s*['"]?(\d+)`)
)

// lock finds the lock file of the application, or of the workspace around it.
func (s *site) lock() (manager, text string, inside bool) {
	for i, d := range []*safefs.Dir{s.d, s.root} {
		for _, l := range [][2]string{{"package-lock.json", "npm"}, {"npm-shrinkwrap.json", "npm"}, {"pnpm-lock.yaml", "pnpm"}, {"yarn.lock", "yarn"}, {"bun.lock", "bun"}, {"bun.lockb", "bun"}} {
			if st, err := d.Lstat(safefs.Name(l[0])); err == nil && st.Kind == safefs.File {
				b, _ := rt.ReadFile(d, safefs.Name(l[0]), 64<<10)
				if len(b) == 0 { // longer than that: only its first lines matter
					if f, _, err := d.OpenFile(safefs.Name(l[0])); err == nil {
						b = make([]byte, 4096)
						n, _ := f.Read(b)
						b = b[:n]
						f.Close()
					}
				}
				return l[1], string(b), i == 0
			}
		}
		if s.app.Dir == "" {
			break
		}
	}
	return "", "", true
}

// install writes how packages are fetched. Only npm comes with Node.js; the
// others are fetched by it in the version that the project names.
func (s *site) install() (step1 release.Step, run string, sure bool) {
	m, text, inside := s.lock()
	exact := managerRule.FindStringSubmatch(s.pkg.Manager)
	version := func(name, other string) string {
		if exact != nil && exact[1] == name {
			return exact[2]
		}
		return other
	}
	cmd := ""
	run = "npm run "
	switch m {
	case "npm":
		cmd = "npm ci"
	case "pnpm":
		v := "9"
		if x := pnpmVersion.FindStringSubmatch(text); x != nil && x[1] < "9" && len(x[1]) == 1 {
			v = "8"
		}
		p := "npx --yes pnpm@" + version("pnpm", v)
		cmd, run = p+" install --frozen-lockfile", p+" run "
	case "yarn":
		if strings.Contains(text, "yarn lockfile v1") {
			p := "npx --yes yarn@" + version("yarn", "1.22.22")
			cmd, run = p+" install --frozen-lockfile", p+" run "
		} else {
			p := "npx --yes @yarnpkg/cli-dist@" + version("yarn", "4")
			cmd, run = p+" install --immutable", p+" run "
		}
	case "bun":
		cmd = "npx --yes bun@" + version("bun", "1") + " install --frozen-lockfile"
	default:
		cmd = "npm install --no-audit --no-fund"
	}
	return step("install", "Fetch packages", cmd), run, inside && m != ""
}

// Generators of finished pages. The output is the usual one; a setting in the
// project's own file wins.
var generators = []struct {
	dep, why, name, output string
	assets                 []string
	config                 string
}{
	{"react-scripts", "react", "Create React App", "build", []string{"static"}, ""},
	{"@vue/cli-service", "vue", "Vue CLI", "dist", []string{"js", "css"}, "vue.config"},
	{"@docusaurus/core", "docusaurus", "Docusaurus", "build", []string{"assets"}, ""},
	{"gatsby", "gatsby", "Gatsby", "public", nil, ""},
	{"@11ty/eleventy", "eleventy", "Eleventy", "_site", nil, ""},
	{"vitepress", "vitepress", "VitePress", ".vitepress/dist", []string{"assets"}, ""},
	{"parcel", "parcel", "Parcel", "dist", nil, ""},
	{"webpack", "webpack", "webpack", "dist", nil, ""},
	{"vite", "vite", "Vite", "dist", []string{"assets"}, "vite.config"},
}

func (s *site) config(name string) string {
	if name == "" {
		return ""
	}
	_, t := s.first(name+".js", name+".mjs", name+".ts", name+".mts", name+".cjs", name+".cts")
	return t
}

func (s *site) node() []release.Choice {
	p := s.pkg
	versions, known := s.runtime("node")
	install, run, sure := s.install()
	doubt := 0
	if !known {
		doubt += 20
	}
	if !sure {
		doubt += 5
	}
	build := []release.Step{}
	if len(p.Dependencies)+len(p.Dev) > 0 {
		build = append(build, install)
	}
	if p.Scripts["build"] != "" {
		build = append(build, step("build", "Build", run+"build"))
	}
	with := func(more ...release.Step) []release.Step { return append(slices.Clone(build), more...) }
	needsBuild := func(cmd string) []release.Step {
		if p.Scripts["build"] != "" {
			return build
		}
		return with(step("build", "Build", cmd))
	}
	main, code := s.entry()
	test := (*release.Step)(nil)
	if t := p.Scripts["test"]; t != "" && !noTest.MatchString(t) {
		x := step("test", "Own tests", run+"test")
		test = &x
	}
	database := s.nodeDatabase(run)
	kept := func(more ...release.Kept) []release.Kept {
		l := s.kept(code, s.read("prisma/schema.prisma"), s.config("knexfile"), s.config("drizzle.config"))
		for i := range l { // Prisma counts from its own folder
			if t := s.read("prisma/schema.prisma"); strings.Contains(t, "file:./"+l[i].Path) || strings.Contains(t, `"file:`+l[i].Path) {
				l[i].Path = path.Join("prisma", l[i].Path)
			}
		}
		return append(l, more...)
	}
	folder := func(why, name string, weight int, steps []release.Step, start, health string, assets []string, more ...release.Kept) release.Choice {
		return release.Choice{Name: name, Why: why, Weight: max(weight-doubt, 1), Health: health, Test: test, Database: database,
			Plan: release.Plan{Style: release.Folder, Method: release.Automatic, Runtimes: versions, Steps: steps, Start: start, Assets: assets, Kept: kept(more...)}}
	}
	static := func(why, name string, weight int, steps []release.Step, output string, one bool, assets []string) release.Choice {
		return release.Choice{Name: name, Why: why, Weight: max(weight-doubt, 1), Health: "/", Test: test,
			Plan: release.Plan{Style: release.Static, Method: release.Automatic, Runtimes: versions, Steps: steps, Output: output, Single: one, Assets: assets}}
	}
	out := []release.Choice{}

	switch {
	case p.uses("next"):
		cfg := s.config("next.config")
		steps := needsBuild("node_modules/.bin/next build")
		if exports.MatchString(cfg) {
			return append(out, static("next-export", "Next.js", 92, steps, "out", false, []string{"_next/static"}))
		}
		start, assets := `exec node_modules/.bin/next start --hostname 127.0.0.1 --port "$PORT"`, []string{".next/static"}
		cache := release.Kept{Path: ".next/cache"}
		if standalone.MatchString(cfg) && s.app.Dir == "" {
			steps = append(slices.Clone(steps), step("collect", "Collect files", "mkdir -p .next/standalone/.next && cp -R .next/static .next/standalone/.next/ && if [ -d public ]; then cp -R public .next/standalone/; fi"))
			start, assets = "exec node .next/standalone/server.js", []string{".next/standalone/.next/static"}
			cache.Path = ".next/standalone/.next/cache"
		}
		h := ""
		for _, f := range []string{"app/api/health/route.ts", "app/api/health/route.js", "src/app/api/health/route.ts", "src/app/api/health/route.js", "pages/api/health.ts", "pages/api/health.js", "src/pages/api/health.ts"} {
			if s.has(f) {
				h = "/api/health"
			}
		}
		return append(out, folder("next", "Next.js", 92, steps, start, h, assets, cache))
	case p.uses("nuxt"):
		if strings.Contains(p.Scripts["build"], "generate") {
			return append(out, static("nuxt", "Nuxt", 90, build, ".output/public", false, []string{"_nuxt"}))
		}
		return append(out, folder("nuxt", "Nuxt", 90, needsBuild("node_modules/.bin/nuxt build"), "exec node .output/server/index.mjs", "", []string{".output/public/_nuxt"}))
	case p.uses("astro"):
		cfg := s.config("astro.config")
		steps := needsBuild("node_modules/.bin/astro build")
		if p.uses("@astrojs/node") && strings.Contains(cfg, "@astrojs/node") {
			return append(out, folder("astro-server", "Astro", 90, steps, "exec node dist/server/entry.mjs", "", []string{"dist/client/_astro"}))
		}
		return append(out, static("astro", "Astro", 90, steps, "dist", false, []string{"_astro"}))
	case p.uses("@sveltejs/kit"):
		steps := needsBuild("node_modules/.bin/vite build")
		if p.uses("@sveltejs/adapter-static") {
			return append(out, static("sveltekit", "SvelteKit", 90, steps, "build", false, []string{"_app/immutable"}))
		}
		w := 90
		if !p.uses("@sveltejs/adapter-node") {
			w = 45 // without this adapter there is no program to start
		}
		return append(out, folder("sveltekit-server", "SvelteKit", w, steps, "exec node build", "", []string{"build/client/_app/immutable"}))
	case p.uses("@angular/core"):
		o, one := s.angular()
		return append(out, static("angular", "Angular", 88, needsBuild("node_modules/.bin/ng build"), o, one, nil))
	}

	// A program that listens, and pages that a tool makes. A project with both
	// is offered both ways.
	server := ""
	for _, l := range [][2]string{{"@nestjs/core", "nest"}, {"fastify", "fastify"}, {"express", "express"}, {"koa", "koa"}, {"hono", "hono"}} {
		if p.uses(l[0]) {
			server = l[1]
			break
		}
	}
	start := p.Scripts["start"]
	devServer := regexp.MustCompile(`\b(?:vite|react-scripts|vue-cli-service|webpack|parcel|nodemon|gatsby|docusaurus|eleventy)\b`).MatchString(start)
	listens := strings.Contains(code, "listen(") || strings.Contains(code, "createServer(")
	if server != "" || listens || start != "" && !devServer {
		w := 40
		if server != "" {
			w = 70
		}
		if listens {
			w += 15
		}
		cmd := ""
		switch {
		case start != "" && !devServer && simpleNode.MatchString(strings.TrimSpace(start)):
			// Without npm between NOVA and the program: less memory, and the
			// request to end reaches the right one.
			cmd = "exec " + strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(start), "NODE_ENV=production "))
		case start != "" && !devServer:
			cmd = run + "start"
		case server == "nest":
			cmd = "exec node dist/main.js"
		case main != "":
			cmd = "exec node " + quote(main)
		}
		why, name := "node", "Node.js"
		if server != "" {
			why, name = server, map[string]string{"nest": "NestJS", "fastify": "Fastify", "express": "Express", "koa": "Koa", "hono": "Hono"}[server]
		}
		if cmd != "" {
			out = append(out, folder(why, name, w, build, cmd, health(code), nil))
		}
	}
	for _, g := range generators {
		if !p.uses(g.dep) {
			continue
		}
		steps := build
		if p.Scripts["build"] == "" {
			if g.dep == "vite" || g.dep == "react-scripts" || g.dep == "gatsby" || g.dep == "vitepress" {
				steps = with(step("build", "Build", "node_modules/.bin/"+g.dep+" build"))
			} else {
				continue // nothing says how
			}
		}
		o := g.output
		if m := outDir.FindStringSubmatch(s.config(g.config)); m != nil {
			o = m[1]
		}
		one := g.dep == "react-scripts" || p.uses("react-router", "react-router-dom", "vue-router", "@tanstack/react-router", "wouter", "svelte-routing", "@solidjs/router", "preact-router")
		w := 85
		if g.dep == "webpack" || g.dep == "parcel" {
			w = 50
		}
		if g.dep == "vite" && !s.has("index.html") {
			w = 35 // rather a library for the other packages
		}
		if server != "" && len(out) > 0 {
			w = min(w, out[0].Weight-5) // the pages of a server
		}
		out = append(out, static(g.why, g.name, w, steps, o, one, slices.Clone(g.assets)))
		break
	}
	return out
}

func quote(s string) string {
	if regexp.MustCompile(`^[A-Za-z0-9_./-]+$`).MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// entry finds the file with which a program begins, and its text.
func (s *site) entry() (file, text string) {
	l := []string{}
	if m := regexp.MustCompile(`\bnode(?:\s+--\S+)*\s+([A-Za-z0-9_./-]+)`).FindStringSubmatch(s.pkg.Scripts["start"]); m != nil {
		l = append(l, m[1], m[1]+".js")
	}
	l = append(l, s.pkg.Main, "server.js", "index.js", "app.js", "main.js", "server.mjs", "index.mjs", "src/index.js", "src/server.js", "src/app.js", "src/main.js")
	for _, f := range l {
		if f = strings.TrimPrefix(f, "./"); f == "" || safefs.Name(f).CheckRelative() != nil {
			continue
		}
		if t := s.read(f); t != "" {
			return f, t
		}
	}
	// A program in TypeScript shows how it answers, but is started otherwise.
	for _, f := range []string{"src/index.ts", "src/server.ts", "src/main.ts", "src/app.ts", "server.ts", "index.ts"} {
		if t := s.read(f); t != "" {
			return "", t
		}
	}
	return "", ""
}

func (s *site) angular() (output string, single bool) {
	var a struct {
		Projects map[string]struct {
			Type      string `json:"projectType"`
			Architect struct {
				Build struct {
					Builder string `json:"builder"`
					Options struct {
						Output json.RawMessage `json:"outputPath"`
					} `json:"options"`
				} `json:"build"`
			} `json:"architect"`
		} `json:"projects"`
	}
	_ = json.Unmarshal([]byte(s.read("angular.json")), &a)
	for _, n := range slices.Sorted(maps.Keys(a.Projects)) {
		p := a.Projects[n]
		if p.Type == "library" {
			continue
		}
		var o string
		if json.Unmarshal(p.Architect.Build.Options.Output, &o) != nil || o == "" {
			o = "dist/" + n
		}
		if strings.HasSuffix(p.Architect.Build.Builder, ":application") {
			o += "/browser"
		}
		return path.Clean(o), true
	}
	return "dist", true
}

func (s *site) nodeDatabase(run string) *release.Step {
	x := release.Step{}
	switch {
	case s.pkg.uses("prisma", "@prisma/client") && s.kind("prisma/migrations") == safefs.Folder:
		x = step("database", "Prisma migrations", "node_modules/.bin/prisma migrate deploy")
	case s.pkg.uses("drizzle-kit") && s.config("drizzle.config") != "":
		x = step("database", "Drizzle migrations", "node_modules/.bin/drizzle-kit migrate")
	case s.pkg.uses("knex") && s.config("knexfile") != "":
		x = step("database", "Knex migrations", "node_modules/.bin/knex migrate:latest")
	case s.pkg.uses("sequelize-cli"):
		x = step("database", "Sequelize migrations", "node_modules/.bin/sequelize-cli db:migrate")
	default:
		for _, n := range []string{"db:deploy", "migrate:deploy", "db:migrate", "migrate"} {
			// A command for development may throw data away.
			if t := s.pkg.Scripts[n]; t != "" && !regexp.MustCompile(`\b(?:dev|reset|push|fresh|refresh)\b`).MatchString(t) {
				x = step("database", "Database steps of the project", run+n)
				break
			}
		}
	}
	if x.ID == "" {
		return nil
	}
	return &x
}
