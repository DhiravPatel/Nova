package dep

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/release"
	"github.com/nova-desktop/nova/internal/worker/git"
	"github.com/nova-desktop/nova/internal/worker/prj"
	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	lookTime = 4 * time.Second // the limit of DEP-02 is five
	fileMax  = 1 << 20
	near     = 10 // weights this close are the same (DEP-02-E1)
)

// Look finds the applications of a project and complete plans for each. It
// reads files and never runs anything of the project.
func (m *Module) Look(ctx context.Context, in release.LookIn) (release.Look, error) {
	out := release.Look{Apps: []release.LookApp{}, Deployed: []string{}}
	if in.Sub != "" && safefs.Name(in.Sub).CheckRelative() != nil {
		return out, fault.Invalid("sub", "The folder lies inside of the project.")
	}
	d, err := safefs.Open(in.Dir)
	if err != nil {
		return out, safefs.Fault(err, in.Dir)
	}
	defer d.Close()
	ctx, cancel := context.WithTimeout(ctx, lookTime)
	defer cancel()

	// Git may be slow in a large repository. It works beside the rest, and
	// what is not known in time is left out.
	found := make(chan release.Look, 1)
	go func() { found <- m.repository(ctx, in.Dir) }()

	apps := []prj.App{}
	files := map[string]string{} // folders with a build file
	prj.Walk(ctx, d, func(x *safefs.Dir, rel string) {
		if in.Sub != "" && rel != in.Sub {
			return
		}
		if a, ok := prj.Recognise(x, rel); ok && len(apps) < 30 {
			apps = append(apps, a)
		}
		for _, f := range []string{"Dockerfile", "Containerfile"} {
			if i, err := x.Lstat(safefs.Name(f)); err == nil && i.Kind != safefs.Folder && len(files) < 30 {
				files[rel] = f
				break
			}
		}
	})
	if in.Sub != "" {
		// Chosen by the person, so it is not a piece of something else, and it
		// may lie deeper than the walk goes.
		if s, err := d.Walk(safefs.Name(in.Sub), nil); err != nil {
			return out, safefs.Fault(err, safefs.Name(in.Sub))
		} else {
			if a, ok := prj.Recognise(s, in.Sub); ok && len(apps) == 0 {
				apps = append(apps, a)
			}
			if i, err := s.Lstat("Dockerfile"); err == nil && i.Kind != safefs.Folder {
				files[in.Sub] = "Dockerfile"
			}
			s.Close()
		}
	} else {
		all := apps
		apps = prj.Settle(slices.Clone(all), in.Dir)
		// For working on a project an application without a command to start it
		// is none. For a release it counts, if it is clear how it is built.
		for _, a := range all {
			if a.Dir == "" || len(a.Parts) > 0 || slices.ContainsFunc(apps, func(x prj.App) bool { return x.Dir == a.Dir }) {
				continue
			}
			if x, err := d.Walk(safefs.Name(a.Dir), nil); err == nil {
				if c := m.choices(d, x, a, files[a.Dir]); len(c) > 0 && c[0].Weight >= 60 && c[0].Why != "plain-files" {
					apps = append(apps, a)
				}
				x.Close()
			}
		}
	}
	for _, a := range slices.Sorted(keys(files)) { // applications in a language that is not known
		if !slices.ContainsFunc(apps, func(x prj.App) bool { return x.Dir == a }) {
			apps = append(apps, prj.App{Dir: a})
		}
	}
	slices.SortStableFunc(apps, func(a, b prj.App) int { return strings.Compare(a.Dir, b.Dir) })
	for _, a := range apps {
		x, err := d.Walk(safefs.Name(a.Dir), nil)
		if err != nil {
			continue
		}
		l := release.LookApp{Dir: a.Dir, Choices: m.choices(d, x, a, files[a.Dir])}
		x.Close()
		if len(l.Choices) > 0 || len(a.Parts) > 0 {
			out.Apps = append(out.Apps, l)
		}
	}
	out.Deployed = m.deployed(d, in.Dir)
	r := <-found
	out.Repository, out.Remote, out.Branch, out.Commit, out.Unsent = r.Repository, r.Remote, r.Branch, r.Commit, r.Unsent
	return out, nil
}

func (m *Module) repository(ctx context.Context, dir safefs.Name) (l release.Look) {
	r, err := m.open(ctx, dir)
	var f *fault.Fault
	if errors.As(err, &f) && f.Code == "GIT-NO-REPOSITORY" {
		return l
	}
	if l.Repository = true; err != nil {
		return l // its settings are refused; fetching says why
	}
	if _, at := m.Git.Host(ctx, r); at != nil {
		l.Remote = at.URL
	}
	l.Branch = m.Git.Line(ctx, r, "symbolic-ref", "--quiet", "--short", "HEAD")
	l.Commit = m.Git.Line(ctx, r, "rev-parse", "--verify", "--quiet", "HEAD^{commit}")
	if s, err := m.Git.Status(ctx, r); err == nil {
		l.Unsent = slices.ContainsFunc(s.Files, func(f git.File) bool { return !strings.HasPrefix(string(f.Path.Base()), ".env") })
	}
	return l
}

// deployed looks for signs that the project runs in another way already.
func (m *Module) deployed(d *safefs.Dir, dir safefs.Name) []string {
	out := []string{}
	has := func(l ...string) bool {
		return slices.ContainsFunc(l, func(n string) bool { i, err := d.Lstat(safefs.Name(n)); return err == nil && i.Kind == safefs.File })
	}
	if has("ecosystem.config.js", "ecosystem.config.cjs", "ecosystem.config.json", "ecosystem.json", "pm2.json", "pm2.config.js") {
		out = append(out, "pm2")
	}
	if has("compose.yaml", "compose.yml", "docker-compose.yml", "docker-compose.yaml", "compose.prod.yaml", "docker-compose.prod.yml") {
		out = append(out, "compose")
	}
	// WorkingDirectory=/srv/shop, ExecStart=/usr/bin/node /srv/shop/server.js
	inside := regexp.MustCompile(`(?m)^\s*(?:WorkingDirectory|ExecStart|EnvironmentFile|RootDirectory)\s*=[^\n]*?` + regexp.QuoteMeta(string(dir)) + `(?:[/\s"']|$)`)
	for _, s := range m.Services {
		sd, err := safefs.Open(safefs.Name(s))
		if err != nil {
			continue
		}
		n := 0
		_ = sd.Each(func(e safefs.Entry) error {
			if n++; n > 2000 {
				return context.Canceled
			}
			if e.Kind != safefs.File || !strings.HasSuffix(string(e.Name), ".service") {
				return nil
			}
			if b, err := rt.ReadFile(sd, e.Name, 256<<10); err == nil && inside.Match(b) && len(out) < 20 {
				out = append(out, "service:"+e.Name.Display())
			}
			return nil
		})
		sd.Close()
	}
	return out
}

// ---- Choices -----------------------------------------------------------------

// site is one application while its plans are made.
type site struct {
	m       *Module
	root, d *safefs.Dir
	app     prj.App
	pkg     packageJSON
	py      map[string]bool // names of packages of Python
}

type packageJSON struct {
	Main         string            `json:"main"`
	Manager      string            `json:"packageManager"`
	Scripts      map[string]string `json:"scripts"`
	Dependencies map[string]string `json:"dependencies"`
	Dev          map[string]string `json:"devDependencies"`
	there        bool
}

func (p packageJSON) uses(names ...string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return p.Dependencies[n] != "" || p.Dev[n] != "" })
}

func (s *site) read(n string) string {
	d, x, err := at(s.d, safefs.Name(n), false)
	if err != nil {
		return ""
	}
	defer d.Close()
	b, _ := rt.ReadFile(d, x, fileMax)
	return string(b)
}

func (s *site) has(n string) bool { k := s.kind(n); return k == safefs.File }

func (s *site) kind(n string) safefs.Kind {
	d, x, err := at(s.d, safefs.Name(n), false)
	if err != nil {
		return ""
	}
	defer d.Close()
	i, _ := d.Lstat(x)
	return i.Kind
}

// first returns the content of the first of these files that exists.
func (s *site) first(names ...string) (string, string) {
	for _, n := range names {
		if s.has(n) {
			return n, s.read(n)
		}
	}
	return "", ""
}

func (m *Module) choices(root, d *safefs.Dir, a prj.App, file string) []release.Choice {
	s := &site{m: m, root: root, d: d, app: a, py: map[string]bool{}}
	if t := s.read("package.json"); t != "" {
		s.pkg.there = json.Unmarshal([]byte(t), &s.pkg) == nil
	}
	out := []release.Choice{}
	if s.pkg.there {
		out = append(out, s.node()...)
	}
	out = append(out, s.python()...)
	if len(out) == 0 || !s.pkg.there {
		out = append(out, s.plain()...)
	}
	if file != "" {
		c := s.container(file)
		if c.Broken == "" {
			for i := range out { // the author's own way comes first and is not in doubt
				out[i].Weight = min(out[i].Weight, c.Weight-2*near)
			}
			if len(out) > 0 { // what the framework knows is also right in the image
				c.Health = out[0].Health
			}
		}
		out = append(out, c)
	}
	slices.SortStableFunc(out, func(a, b release.Choice) int { return b.Weight - a.Weight })
	good := []release.Choice{}
	for _, c := range out {
		c.Plan.Dir = a.Dir
		if c.Plan.Steps == nil {
			c.Plan.Steps = []release.Step{}
		}
		if c.Plan.Runtimes == nil {
			c.Plan.Runtimes = []release.Runtime{}
		}
		if c.Plan.Kept == nil {
			c.Plan.Kept = []release.Kept{}
		}
		if c.Plan.Assets == nil {
			c.Plan.Assets = []string{}
		}
		if c.Health == "" {
			c.Health = "/"
		}
		c.Plan.Store = len(c.Plan.Steps) > 0
		// A plan that no part could carry out is not offered.
		if c.Plan.Check() == nil {
			good = append(good, c)
		}
	}
	return good
}

func (s *site) container(file string) release.Choice {
	c := release.Choice{Name: file, Why: "build-file", Weight: 95, Plan: release.Plan{Style: release.Container, Method: release.File, File: file}}
	f := dockerfile{broken: "The file cannot be read."}
	if s.has(file) {
		if t := s.read(file); strings.TrimSpace(t) != "" {
			f = readDockerfile(t)
		} else {
			f.broken = "The file is empty."
		}
	}
	port := f.env
	if len(f.ports) > 0 && !slices.Contains(f.ports, port) {
		port = f.ports[0]
	}
	if port == 0 {
		port = 8080
		if s.pkg.there {
			port = 3000
		} else if s.app.Language == "python" {
			port = 8000
		} else if s.app.Language == "html" {
			port = 80
		}
	}
	c.Plan.Port, c.Port = port, port
	for _, v := range f.volumes {
		c.Plan.Kept = append(c.Plan.Kept, release.Kept{Path: v})
	}
	if f.broken != "" {
		c.Broken, c.Weight = f.broken, 5
	}
	return c
}

// plain are finished files: no build and no program.
func (s *site) plain() []release.Choice {
	places, weight := []string{"", "public", "dist", "build", "_site", "site", "docs", "www", "html"}, 60
	if l := s.app.Language; l != "" && l != "html" {
		places, weight = places[:1], 25 // a page of a program in another language
	}
	for _, o := range places {
		if !s.has(path.Join(o, "index.html")) {
			continue
		}
		return []release.Choice{{Name: "Files", Why: "plain-files", Weight: weight, Health: "/", Plan: release.Plan{Style: release.Static, Method: release.Plain, Output: o}}}
	}
	return nil
}

// runtime chooses the exact version of a language: the wish of the project,
// among what NOVA has installed and what it can install. sure is false if the
// wish cannot be fulfilled or understood.
func (s *site) runtime(lang string) (r []release.Runtime, sure bool) {
	l, ok := s.m.Runtimes.Catalogue.Language(lang)
	if !ok {
		return nil, false
	}
	wish := ""
	for _, d := range []*safefs.Dir{s.d, s.root} {
		for _, w := range rt.Wants(d) {
			if w.Lang == lang && wish == "" {
				wish = w.Text
			}
		}
	}
	want, err := rt.ParseRange(lang, wish)
	sure = err == nil
	if !sure {
		want = rt.Range{}
	}
	pick := func(want rt.Range) string {
		best, found := l.Best(want)
		have := ""
		for _, i := range s.m.Runtimes.Own(lang) {
			if l.Fits(want, i.Version) && (have == "" || found && i.Version == best.Version) {
				have = i.Version
			}
		}
		return cmp.Or(have, best.Version)
	}
	v := pick(want)
	if v == "" {
		sure, v = false, pick(rt.Range{})
	}
	if v == "" {
		return nil, false
	}
	return []release.Runtime{{Lang: lang, Version: v}}, sure
}

var healthRule = regexp.MustCompile(`["'` + "`" + `](/(?:api/)?(?:v1/)?(?:healthz?|health[-_]?check|readyz?|livez|ping|_health|up))/?["'` + "`" + `]`)

// health finds an address that the program has for this very question.
func health(text ...string) string {
	for _, t := range text {
		if m := healthRule.FindStringSubmatch(t); m != nil {
			return m[1]
		}
	}
	return ""
}

var (
	uploadRule = regexp.MustCompile(`(?:dest|destination|UPLOAD_FOLDER|uploadDir|UPLOAD_DIR)["']?\]?\s*[:=]\s*(?:path\.join\(__dirname,\s*)?["'](?:\./)?([A-Za-z0-9_][A-Za-z0-9_./-]*?)/?["']`)
	sqliteRule = regexp.MustCompile(`["'](?:sqlite:/{2,4}|file:)?(?:\./)?([A-Za-z0-9_][A-Za-z0-9_./-]*\.(?:sqlite3?|db3?))["']`)
)

// kept names the folders and files that a release must not take along: what
// people have uploaded, and small databases in a file.
func (s *site) kept(texts ...string) []release.Kept {
	out := []release.Kept{}
	add := func(p string) {
		p = path.Clean(p)
		if safefs.Name(p).CheckRelative() != nil || len(out) >= 10 {
			return
		}
		for _, k := range out {
			if safefs.Name(p).Within(safefs.Name(k.Path)) || safefs.Name(k.Path).Within(safefs.Name(p)) {
				return
			}
		}
		out = append(out, release.Kept{Path: p})
	}
	for _, n := range []string{"uploads", "upload", "public/uploads", "static/uploads", "storage", "media", "data"} {
		if s.kind(n) == safefs.Folder {
			add(n)
		}
	}
	for _, t := range texts {
		for _, m := range uploadRule.FindAllStringSubmatch(t, 5) {
			if s.kind(m[1]) != safefs.File {
				add(m[1])
			}
		}
		for _, m := range sqliteRule.FindAllStringSubmatch(t, 5) {
			add(m[1])
		}
	}
	_ = s.d.Each(func(e safefs.Entry) error {
		if e.Kind == safefs.File && isDatabase(string(e.Name)) {
			add(string(e.Name))
		}
		return nil
	})
	return out
}

func step(id, title, command string) release.Step {
	return release.Step{ID: id, Title: title, Command: command}
}
