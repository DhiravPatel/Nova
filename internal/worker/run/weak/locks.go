// Package weak reads the lock files of a project without running anything and
// compares the exact versions in them with a public source of known
// weaknesses. NOVA ships no weakness data of its own.
package weak

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/nova-desktop/nova/internal/worker/run/rt"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Package is one exact version in a lock file.
type Package struct {
	Eco     string `json:"eco"`
	Name    string `json:"name"`
	Version string `json:"version"`
	File    string `json:"file"`
	Manager string `json:"manager"`
	// Dev: only the tools for development need it.
	Dev    bool `json:"dev"`
	Direct bool `json:"direct"`
	// Through are the direct dependencies that bring it along.
	Through []string `json:"through,omitempty"`
	// Private: not from a public registry, so nobody is asked about it.
	Private bool `json:"private"`
}

// Lock is what one lock file says.
type Lock struct {
	File     string    `json:"file"`
	Manager  string    `json:"manager"`
	Packages []Package `json:"packages"`
	// Problem: why the file could not be used. Loose: lines without an exact
	// version, which cannot be compared.
	Problem string `json:"problem,omitempty"`
	Loose   int    `json:"loose,omitempty"`
}

const lockMax = 64 << 20

type node struct {
	name, version string
	private       bool
	deps          []int
}

// graph is a lock file in one form, whoever wrote it.
type graph struct {
	eco       string
	nodes     []node
	prod, dev []int
}

func (g *graph) add(n node) int { g.nodes = append(g.nodes, n); return len(g.nodes) - 1 }

func (g *graph) reach(from []int) []bool {
	seen := make([]bool, len(g.nodes))
	todo := slices.Clone(from)
	for len(todo) > 0 {
		i := todo[len(todo)-1]
		todo = todo[:len(todo)-1]
		if seen[i] {
			continue
		}
		seen[i] = true
		todo = append(todo, g.nodes[i].deps...)
	}
	return seen
}

var (
	nodeName    = regexp.MustCompile(`^(@[A-Za-z0-9._~-]+/)?[A-Za-z0-9._~!'()*-]+$`)
	pythonName  = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]*[A-Za-z0-9])?$`)
	versionRule = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z.!+_-]{0,127}$`)
)

var joints = regexp.MustCompile(`[-_.]+`)

// normal is the one form of the names of Python packages (PEP 503).
func normal(name string) string { return strings.ToLower(joints.ReplaceAllString(name, "-")) }

// packages turns a graph into the list. The same version in several places is
// one entry.
func (g *graph) packages(file, manager string) []Package {
	prod := g.reach(g.prod)
	dev := g.reach(g.dev)
	direct := map[int]bool{}
	for _, i := range append(slices.Clone(g.prod), g.dev...) {
		direct[i] = true
	}
	// Who brings a package along: the names of the direct ones are carried
	// down, at most a few for each.
	const names = 5
	through := make([][]string, len(g.nodes))
	seen := make([]int, len(g.nodes)) // the last direct one that came by
	for k, r := range slices.Concat(g.prod, g.dev) {
		seen[r] = k + 1
		todo := slices.Clone(g.nodes[r].deps)
		for len(todo) > 0 {
			i := todo[len(todo)-1]
			todo = todo[:len(todo)-1]
			if seen[i] == k+1 {
				continue
			}
			seen[i] = k + 1
			if n := g.nodes[r].name; len(through[i]) < names && !slices.Contains(through[i], n) {
				through[i] = append(through[i], n)
			}
			todo = append(todo, g.nodes[i].deps...)
		}
	}
	rule := nodeName
	if g.eco == PyPI {
		rule = pythonName
	}
	at := map[string]int{}
	out := []Package{}
	for i, n := range g.nodes {
		if !rule.MatchString(n.name) || len(n.name) > 214 || !versionRule.MatchString(n.version) {
			continue
		}
		p := Package{Eco: g.eco, Name: n.name, Version: n.version, File: file, Manager: manager, Dev: dev[i] && !prod[i], Direct: direct[i], Through: through[i], Private: n.private}
		if direct[i] {
			p.Through = nil
		}
		if j, ok := at[n.name+" "+n.version]; ok {
			o := &out[j]
			o.Dev, o.Direct, o.Private = o.Dev && p.Dev, o.Direct || p.Direct, o.Private || p.Private
			for _, t := range p.Through {
				if len(o.Through) < names && !slices.Contains(o.Through, t) {
					o.Through = append(o.Through, t)
				}
			}
			continue
		}
		at[n.name+" "+n.version] = len(out)
		out = append(out, p)
	}
	slices.SortFunc(out, func(a, b Package) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.Version, b.Version)
	})
	return out
}

// Read reads all lock files of a folder. home is the person's folder, for the
// names of their own registries.
func Read(d *safefs.Dir, home *safefs.Dir) []Lock {
	out := []Lock{}
	get := func(n string) []byte {
		b, err := rt.ReadFile(d, safefs.Name(n), lockMax)
		if err != nil {
			return nil
		}
		return b
	}
	have := func(n string) bool { i, err := d.Lstat(safefs.Name(n)); return err == nil && i.Kind == safefs.File }
	add := func(file, manager string, read func([]byte) (*graph, int, error)) {
		l := Lock{File: file, Manager: manager, Packages: []Package{}}
		b, err := rt.ReadFile(d, safefs.Name(file), lockMax)
		if errors.Is(err, fs.ErrInvalid) {
			l.Problem = "large"
		}
		if err == nil {
			g, loose, e := read(b)
			if err = e; err == nil {
				l.Packages, l.Loose = g.packages(file, manager), loose
			}
		}
		if err != nil && l.Problem == "" {
			l.Problem = "unreadable"
		}
		out = append(out, l)
	}
	reg := registries(get(".npmrc"), file(home, ".npmrc"))
	// The lock file that the package manager itself prefers, as in run.Sets.
	for _, x := range []struct {
		file, manager string
		read          func([]byte) (*graph, int, error)
	}{
		{"npm-shrinkwrap.json", "npm", reg.npm}, {"package-lock.json", "npm", reg.npm}, {"pnpm-lock.yaml", "pnpm", reg.pnpm},
		{"yarn.lock", "yarn", func(b []byte) (*graph, int, error) { return reg.yarn(b, get("package.json")) }},
		{"bun.lock", "bun", reg.bun},
	} {
		if have(x.file) {
			add(x.file, x.manager, x.read)
			break
		}
	}
	if have("bun.lockb") && len(out) == 0 {
		out = append(out, Lock{File: "bun.lockb", Manager: "bun", Packages: []Package{}, Problem: "binary"})
	}
	pip := indexes(string(file(home, ".config/pip/pip.conf")) + "\n" + string(file(home, ".pip/pip.conf")))
	switch {
	case have("uv.lock"):
		add("uv.lock", "uv", func(b []byte) (*graph, int, error) { return uv(b) })
	case have("poetry.lock"):
		add("poetry.lock", "poetry", func(b []byte) (*graph, int, error) { return poetry(b, get("pyproject.toml")) })
	case have("Pipfile.lock"):
		add("Pipfile.lock", "pipenv", pipenv)
	case have("requirements.txt"):
		add("requirements.txt", "pip", func(b []byte) (*graph, int, error) { return requirements(d, string(b), pip) })
	}
	return out
}

func file(d *safefs.Dir, path string) []byte {
	if d == nil {
		return nil
	}
	dir, n := safefs.Name(path).Parent(), safefs.Name(path).Base()
	if dir != "" && dir != "." {
		s, err := d.Walk(dir, nil)
		if err != nil {
			return nil
		}
		defer s.Close()
		d = s
	}
	b, err := rt.ReadFile(d, n, 1<<20)
	if err != nil {
		return nil
	}
	return b
}

// ---- Registries of npm -------------------------------------------------------

// registry knows which packages come from the public registry.
type registry struct {
	public bool            // the usual one is
	scopes map[string]bool // @scope: is it public
}

func publicNode(address string) bool {
	u, err := url.Parse(strings.Trim(strings.TrimSpace(address), `"'`))
	return err == nil && u.Scheme == "https" && (u.Host == "registry.npmjs.org" || u.Host == "registry.yarnpkg.com")
}

func registries(files ...[]byte) registry {
	r := registry{public: true, scopes: map[string]bool{}}
	for _, f := range slices.Backward(files) { // the file of the project wins
		for l := range strings.Lines(string(f)) {
			k, v, ok := strings.Cut(strings.TrimSpace(l), "=")
			if !ok {
				continue
			}
			switch k = strings.TrimSpace(k); {
			case k == "registry":
				r.public = publicNode(v)
			case strings.HasPrefix(k, "@") && strings.HasSuffix(k, ":registry"):
				r.scopes[strings.TrimSuffix(k, ":registry")] = publicNode(v)
			}
		}
	}
	return r
}

// private: resolved is the address in the lock file, or "" if it has none.
func (r registry) private(name, resolved string) bool {
	if resolved != "" {
		return !publicNode(resolved)
	}
	if s, _, ok := strings.Cut(name, "/"); ok {
		if p, known := r.scopes[s]; known {
			return !p
		}
	}
	return !r.public
}

// ---- npm ---------------------------------------------------------------------

type npmEntry struct {
	Name     string            `json:"name"`
	Version  string            `json:"version"`
	Resolved string            `json:"resolved"`
	Link     bool              `json:"link"`
	Deps     map[string]string `json:"dependencies"`
	Optional map[string]string `json:"optionalDependencies"`
	Peer     map[string]string `json:"peerDependencies"`
	Dev      map[string]string `json:"devDependencies"`
}

type npmOld struct {
	Version  string            `json:"version"`
	Resolved string            `json:"resolved"`
	Requires json.RawMessage   `json:"requires"`
	Dev      bool              `json:"dev"`
	Deps     map[string]npmOld `json:"dependencies"`
}

const modules = "node_modules/"

func (r registry) npm(b []byte) (*graph, int, error) {
	var l struct {
		Packages map[string]npmEntry `json:"packages"`
		Deps     map[string]npmOld   `json:"dependencies"`
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, 0, err
	}
	old := l.Packages == nil && len(l.Deps) > 0
	devs := map[string]bool{}
	if old { // the form of npm 6, without the list of direct ones
		l.Packages = map[string]npmEntry{}
		if err := unfold(l.Packages, devs, "", l.Deps, 0); err != nil {
			return nil, 0, err
		}
	}
	g := &graph{eco: NPM}
	at := map[string]int{}
	paths := make([]string, 0, len(l.Packages))
	for p := range l.Packages {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range paths {
		e := l.Packages[p]
		i := strings.LastIndex(p, modules)
		if e.Link || i < 0 {
			continue
		}
		n := e.Name
		if n == "" {
			n = p[i+len(modules):]
		}
		at[p] = g.add(node{name: n, version: e.Version, private: r.private(n, e.Resolved)})
	}
	find := func(from, name string) (int, bool) {
		for {
			q := modules + name
			if from != "" {
				q = from + "/" + q
			}
			if i, ok := at[q]; ok {
				return i, true
			}
			if from == "" {
				return 0, false
			}
			if i := strings.LastIndex(from, "/"+modules); i >= 0 {
				from = from[:i]
			} else if strings.HasPrefix(from, modules) || !strings.Contains(from, "/") {
				from = ""
			} else {
				from = from[:strings.LastIndex(from, "/")]
			}
		}
	}
	for _, p := range paths {
		e := l.Packages[p]
		i, inside := at[p]
		var deps, dev []int
		for _, m := range []map[string]string{e.Deps, e.Optional, e.Peer} {
			for n := range m {
				if j, ok := find(p, n); ok {
					deps = append(deps, j)
				}
			}
		}
		if inside {
			g.nodes[i].deps = deps
			continue
		}
		for n := range e.Dev {
			if j, ok := find(p, n); ok {
				dev = append(dev, j)
			}
		}
		// The project itself and its workspaces.
		g.prod, g.dev = append(g.prod, deps...), append(g.dev, dev...)
	}
	if old {
		for p, i := range at {
			if devs[p] {
				g.dev = append(g.dev, i)
			} else {
				g.prod = append(g.prod, i)
			}
		}
	}
	return g, 0, nil
}

func unfold(into map[string]npmEntry, devs map[string]bool, at string, deps map[string]npmOld, depth int) error {
	if depth > 200 {
		return errors.New("too deep")
	}
	for n, d := range deps {
		p := at + modules + n
		e := npmEntry{Version: d.Version, Resolved: d.Resolved}
		_ = json.Unmarshal(d.Requires, &e.Deps) // also "true", at the top
		if v, ok := strings.CutPrefix(d.Version, "npm:"); ok {
			if i := strings.LastIndexByte(v, '@'); i > 0 {
				e.Name, e.Version = v[:i], v[i+1:]
			}
		}
		into[p], devs[p] = e, d.Dev
		if err := unfold(into, devs, p+"/", d.Deps, depth+1); err != nil {
			return err
		}
	}
	return nil
}

// ---- pnpm --------------------------------------------------------------------

func (r registry) pnpm(b []byte) (*graph, int, error) {
	type wish struct{ Version string }
	type list map[string]yaml.Node
	type importer struct {
		Deps     list `yaml:"dependencies"`
		Optional list `yaml:"optionalDependencies"`
		Dev      list `yaml:"devDependencies"`
	}
	type entry struct {
		Name       string            `yaml:"name"`
		Version    string            `yaml:"version"`
		Deps       map[string]string `yaml:"dependencies"`
		Optional   map[string]string `yaml:"optionalDependencies"`
		Resolution struct {
			Tarball   string `yaml:"tarball"`
			Integrity string `yaml:"integrity"`
			Type      string `yaml:"type"`
		} `yaml:"resolution"`
	}
	var l struct {
		importer  `yaml:",inline"`
		Importers map[string]importer `yaml:"importers"`
		Packages  map[string]entry    `yaml:"packages"`
		Snapshots map[string]entry    `yaml:"snapshots"`
	}
	if err := yaml.Unmarshal(b, &l); err != nil {
		return nil, 0, err
	}
	g := &graph{eco: NPM}
	at := map[string]int{}
	split := func(k string) (name, version string) {
		k = strings.TrimPrefix(k, "/")
		k, _, _ = strings.Cut(k, "(")
		if i := strings.LastIndexByte(k, '@'); i > 0 {
			return k[:i], k[i+1:]
		}
		if i := strings.LastIndexByte(k, '/'); i > 0 { // the form before version 6
			v, _, _ := strings.Cut(k[i+1:], "_")
			return k[:i], v
		}
		return k, ""
	}
	use := l.Snapshots
	if len(use) == 0 {
		use = l.Packages
	}
	for k := range use {
		n, v := split(k)
		base, _, _ := strings.Cut(k, "(")
		e := l.Packages[k]
		if x, ok := l.Packages[base]; ok && e.Resolution.Integrity == "" {
			e = x
		}
		if e.Version != "" {
			v = e.Version
		}
		if e.Name != "" {
			n = e.Name
		}
		at[k] = g.add(node{name: n, version: v, private: r.private(n, e.Resolution.Tarball) || e.Resolution.Integrity == ""})
	}
	find := func(name, v string) (int, bool) {
		for _, k := range []string{name + "@" + v, "/" + name + "@" + v, v, "/" + name + "/" + v} {
			if i, ok := at[k]; ok {
				return i, true
			}
		}
		return 0, false
	}
	for k, e := range use {
		for _, m := range []map[string]string{e.Deps, e.Optional} {
			for n, v := range m {
				if j, ok := find(n, v); ok {
					g.nodes[at[k]].deps = append(g.nodes[at[k]].deps, j)
				}
			}
		}
	}
	roots := func(m list) (out []int) {
		for n, v := range m {
			var w wish
			if v.Kind == yaml.ScalarNode {
				w.Version = v.Value
			} else if v.Decode(&w) != nil {
				continue
			}
			if j, ok := find(n, w.Version); ok {
				out = append(out, j)
			}
		}
		return out
	}
	if l.Importers == nil {
		l.Importers = map[string]importer{".": l.importer}
	}
	for _, i := range l.Importers {
		g.prod = append(append(g.prod, roots(i.Deps)...), roots(i.Optional)...)
		g.dev = append(g.dev, roots(i.Dev)...)
	}
	return g, 0, nil
}

// ---- yarn --------------------------------------------------------------------

type wishes struct {
	Deps     map[string]string `json:"dependencies"`
	Optional map[string]string `json:"optionalDependencies"`
	Dev      map[string]string `json:"devDependencies"`
}

func (r registry) yarn(b, manifest []byte) (*graph, int, error) {
	type block struct {
		version, resolved, resolution string
		deps                          map[string]string
	}
	blocks, at := []block{}, map[string]int{}
	if bytes.Contains(b, []byte("\n__metadata:")) { // version 2 and later
		var l map[string]struct {
			Version    string            `yaml:"version"`
			Resolution string            `yaml:"resolution"`
			Deps       map[string]string `yaml:"dependencies"`
			Optional   map[string]string `yaml:"optionalDependencies"`
		}
		if err := yaml.Unmarshal(b, &l); err != nil {
			return nil, 0, err
		}
		for k, e := range l {
			if k == "__metadata" {
				continue
			}
			x := block{version: e.Version, resolution: e.Resolution, deps: map[string]string{}}
			for _, m := range []map[string]string{e.Deps, e.Optional} {
				for n, v := range m {
					x.deps[n] = v
				}
			}
			blocks = append(blocks, x)
			for s := range strings.SplitSeq(k, ", ") {
				at[s] = len(blocks) - 1
			}
		}
	} else {
		in := ""
		unquote := func(s string) string { return strings.Trim(strings.TrimSpace(s), `"`) }
		for l := range strings.Lines(string(b)) {
			l = strings.TrimRight(l, "\r\n")
			t := strings.TrimSpace(l)
			switch depth := len(l) - len(strings.TrimLeft(l, " ")); {
			case t == "" || t[0] == '#':
			case depth == 0:
				if !strings.HasSuffix(t, ":") {
					return nil, 0, errors.New("not a lock file of yarn")
				}
				blocks = append(blocks, block{deps: map[string]string{}})
				in = ""
				for s := range strings.SplitSeq(strings.TrimSuffix(t, ":"), ", ") {
					at[unquote(s)] = len(blocks) - 1
				}
			case len(blocks) == 0:
				return nil, 0, errors.New("not a lock file of yarn")
			case depth == 2 && strings.HasSuffix(t, ":"):
				in = t
			case depth == 2:
				k, v, _ := strings.Cut(t, " ")
				in = ""
				switch k {
				case "version":
					blocks[len(blocks)-1].version = unquote(v)
				case "resolved":
					blocks[len(blocks)-1].resolved = unquote(v)
				}
			case in == "dependencies:" || in == "optionalDependencies:":
				var k, v string
				if t[0] == '"' {
					k, v, _ = strings.Cut(t[1:], `"`)
				} else {
					k, v, _ = strings.Cut(t, " ")
				}
				blocks[len(blocks)-1].deps[k] = unquote(v)
			}
		}
	}
	g := &graph{eco: NPM}
	name := make([]string, len(blocks))
	for k, i := range at {
		if j := strings.LastIndexByte(k, '@'); name[i] == "" && j > 0 {
			name[i] = k[:j]
			// "alias@npm:real@^1", and "real@npm:^1" of version 2
			if a := strings.Index(k[1:], "@npm:"); a >= 0 {
				name[i] = k[:a+1]
				if real := k[a+6:]; strings.LastIndexByte(real, '@') > 0 {
					name[i] = real[:strings.LastIndexByte(real, '@')]
				}
			}
		}
	}
	local := map[int]bool{}
	for i, x := range blocks {
		private := r.private(name[i], x.resolved)
		if x.resolution != "" {
			private = private || !strings.Contains(x.resolution, "@npm:") || strings.Contains(x.resolution, "__archiveUrl")
			local[i] = strings.Contains(x.resolution, "@workspace:")
		}
		g.add(node{name: name[i], version: x.version, private: private})
	}
	find := func(n, v string) (int, bool) {
		for _, k := range []string{n + "@" + v, n + "@npm:" + v} {
			if i, ok := at[k]; ok {
				return i, true
			}
		}
		return 0, false
	}
	for i, x := range blocks {
		for n, v := range x.deps {
			if j, ok := find(n, v); ok {
				g.nodes[i].deps = append(g.nodes[i].deps, j)
			}
		}
	}
	var w wishes
	_ = json.Unmarshal(manifest, &w)
	dev := map[int]bool{}
	for n, v := range w.Dev {
		if j, ok := find(n, v); ok {
			g.dev, dev[j] = append(g.dev, j), true
		}
	}
	for _, m := range []map[string]string{w.Deps, w.Optional} {
		for n, v := range m {
			if j, ok := find(n, v); ok {
				g.prod = append(g.prod, j)
			}
		}
	}
	// Workspaces of version 2: their lists do not say what is for development.
	for i := range blocks {
		if local[i] && !strings.HasSuffix(blocks[i].resolution, "@workspace:.") {
			for _, j := range g.nodes[i].deps {
				if !dev[j] {
					g.prod = append(g.prod, j)
				}
			}
		}
		if local[i] {
			g.nodes[i].deps, g.nodes[i].version = nil, ""
		}
	}
	return g, 0, nil
}

// ---- bun ---------------------------------------------------------------------

// plain takes notes and the commas before a closing bracket out of JSON.
func plain(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		switch c := b[i]; {
		case c == '"':
			from := i
			for i++; i < len(b) && b[i] != '"'; i++ {
				if b[i] == '\\' {
					i++
				}
			}
			out = append(out, b[from:min(i+1, len(b))]...)
		case c == '/' && i+1 < len(b) && b[i+1] == '/':
			for i < len(b) && b[i] != '\n' {
				i++
			}
		case c == ',':
			j := i + 1
			for j < len(b) && (b[j] == ' ' || b[j] == '\n' || b[j] == '\r' || b[j] == '\t') {
				j++
			}
			if j >= len(b) || b[j] != '}' && b[j] != ']' {
				out = append(out, c)
			}
		default:
			out = append(out, c)
		}
	}
	return out
}

func (r registry) bun(b []byte) (*graph, int, error) {
	var l struct {
		Workspaces map[string]wishes            `json:"workspaces"`
		Packages   map[string][]json.RawMessage `json:"packages"`
	}
	if err := json.Unmarshal(plain(b), &l); err != nil {
		return nil, 0, err
	}
	g := &graph{eco: NPM}
	at, info := map[string]int{}, map[string]wishes{}
	for k, e := range l.Packages {
		var id, from string
		if len(e) == 0 || json.Unmarshal(e[0], &id) != nil {
			return nil, 0, errors.New("not a lock file of bun")
		}
		i := strings.LastIndexByte(id, '@')
		if i < 1 {
			continue
		}
		// Of the registry: name@version, address, details, checksum.
		private := len(e) != 4
		if len(e) > 1 {
			_ = json.Unmarshal(e[1], &from)
		}
		var w wishes
		for _, x := range e[1:] {
			if len(x) > 0 && x[0] == '{' {
				_ = json.Unmarshal(x, &w)
			}
		}
		info[k] = w
		at[k] = g.add(node{name: id[:i], version: id[i+1:], private: private || r.private(id[:i], from)})
	}
	find := func(path, name string) (int, bool) {
		for {
			k := name
			if path != "" {
				k = path + "/" + name
			}
			if i, ok := at[k]; ok {
				return i, true
			}
			if path == "" {
				return 0, false
			}
			i := strings.LastIndexByte(path, '/')
			if i < 0 {
				path = ""
				continue
			}
			path = path[:i]
			if j := strings.LastIndexByte(path, '/'); strings.HasPrefix(path[j+1:], "@") { // the scope belongs to the name
				path = path[:max(j, 0)]
			}
		}
	}
	all := func(path string, lists ...map[string]string) (out []int) {
		for _, m := range lists {
			for n := range m {
				if i, ok := find(path, n); ok {
					out = append(out, i)
				}
			}
		}
		return out
	}
	for k, w := range info {
		if i, ok := at[k]; ok {
			g.nodes[i].deps = all(k, w.Deps, w.Optional)
		}
	}
	for _, w := range l.Workspaces {
		g.prod, g.dev = append(g.prod, all("", w.Deps, w.Optional)...), append(g.dev, all("", w.Dev)...)
	}
	return g, 0, nil
}

// ---- Python ------------------------------------------------------------------

var publicIndex = map[string]bool{"pypi.org": true, "files.pythonhosted.org": true, "pypi.python.org": true, "download.pytorch.org": true}

func publicPython(address string) bool {
	u, err := url.Parse(strings.Trim(strings.TrimSpace(address), `"'`))
	return err == nil && u.Scheme == "https" && publicIndex[u.Host]
}

var indexRule = regexp.MustCompile(`(?m)^\s*(?:-i|--index-url|--extra-index-url|(?:extra-)?index-url\s*=)[\s=]*(\S+)`)

// indexes reports whether all named indexes are public. With a private one
// beside the public one nobody can tell whose a name is.
func indexes(s string) bool {
	for _, m := range indexRule.FindAllStringSubmatch(s, 50) {
		if !publicPython(m[1]) {
			return false
		}
	}
	return true
}

var (
	pinned = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9._-]*)\s*(?:\[[^\]]*\])?\s*===?\s*([0-9A-Za-z.!+_-]+)\s*(?:;.*|--hash.*|\\)?$`)
	via    = regexp.MustCompile(`^#\s*(?:via)?\s*(.*)$`)
)

// requirements reads the list of pip, also the notes of pip-compile about who
// needs a package, and other lists of the same project that it names.
func requirements(d *safefs.Dir, s string, public bool) (*graph, int, error) {
	g := &graph{eco: PyPI}
	loose, at, needs := 0, map[string]int{}, map[int][]string{}
	seen := map[string]bool{"requirements.txt": true}
	var read func(s string, depth int)
	read = func(s string, depth int) {
		if !indexes(s) {
			public = false
		}
		now := -1
		for l := range strings.Lines(strings.ReplaceAll(s, "\\\n", " ")) {
			l = strings.TrimSpace(l)
			if m := via.FindStringSubmatch(l); m != nil {
				if now >= 0 && m[1] != "" && !strings.HasPrefix(m[1], "-r ") {
					for n := range strings.SplitSeq(m[1], ",") {
						needs[now] = append(needs[now], normal(strings.TrimSpace(n)))
					}
				}
				continue
			}
			l, note, _ := strings.Cut(l, " #")
			if l = strings.TrimSpace(l); l == "" {
				continue
			}
			if f := strings.Fields(l); f[0] == "-r" || f[0] == "--requirement" {
				if n := strings.TrimPrefix(f[len(f)-1], "./"); len(f) == 2 && !seen[n] && depth < 5 && safefs.Name(n).Check() == nil {
					seen[n] = true
					if b, err := rt.ReadFile(d, safefs.Name(n), 4<<20); err == nil {
						read(string(b), depth+1)
					}
				}
				continue
			}
			if l[0] == '-' {
				continue
			}
			m := pinned.FindStringSubmatch(l)
			if m == nil {
				now = -1
				loose++
				continue
			}
			now = g.add(node{name: m[1], version: m[2]})
			at[normal(m[1])] = now
			if n, ok := strings.CutPrefix(strings.TrimSpace(note), "via "); ok {
				needs[now] = append(needs[now], normal(n))
			}
		}
	}
	read(s, 0)
	for i := range g.nodes {
		g.nodes[i].private = !public
		direct := true
		for _, n := range needs[i] {
			if j, ok := at[n]; ok && j != i {
				g.nodes[j].deps = append(g.nodes[j].deps, i)
				direct = false
			}
		}
		if direct {
			g.prod = append(g.prod, i)
		}
	}
	return g, loose, nil
}

func text(v any) string { s, _ := v.(string); return s }

func sub(v any, keys ...string) any {
	for _, k := range keys {
		m, _ := v.(map[string]any)
		v = m[k]
	}
	return v
}

// named lists the packages of [{name = "x"}] and of {x = ">1"}.
func named(v any) (out []string) {
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if n := text(sub(e, "name")); n != "" {
				out = append(out, normal(n))
			}
		}
	case map[string]any:
		for n := range x {
			out = append(out, normal(n))
		}
	}
	return out
}

func uv(b []byte) (*graph, int, error) {
	t, err := toml(string(b))
	if err != nil {
		return nil, 0, err
	}
	g := &graph{eco: PyPI}
	at := map[string][]int{}
	list, _ := t["package"].([]any)
	index := make([]int, len(list))
	own := make([]bool, len(list))
	for i, e := range list {
		n := text(sub(e, "name"))
		src, _ := sub(e, "source").(map[string]any)
		own[i] = src["virtual"] != nil || src["editable"] != nil
		if own[i] {
			continue
		}
		index[i] = g.add(node{name: n, version: text(sub(e, "version")), private: !publicPython(text(src["registry"]))})
		at[normal(n)] = append(at[normal(n)], index[i])
	}
	all := func(names []string) (out []int) {
		for _, n := range names {
			out = append(out, at[n]...)
		}
		return out
	}
	for i, e := range list {
		deps := all(named(sub(e, "dependencies")))
		more, _ := sub(e, "optional-dependencies").(map[string]any)
		for _, l := range more {
			deps = append(deps, all(named(l))...)
		}
		if !own[i] {
			g.nodes[index[i]].deps = deps
			continue
		}
		g.prod = append(g.prod, deps...)
		for _, k := range []string{"dev-dependencies", "dependency-groups"} {
			more, _ := sub(e, k).(map[string]any)
			for _, l := range more {
				g.dev = append(g.dev, all(named(l))...)
			}
		}
	}
	return g, 0, nil
}

var leading = regexp.MustCompile(`^\s*([A-Za-z0-9][A-Za-z0-9._-]*)`)

func poetry(b, manifest []byte) (*graph, int, error) {
	t, err := toml(string(b))
	if err != nil {
		return nil, 0, err
	}
	g := &graph{eco: PyPI}
	at := map[string][]int{}
	list, _ := t["package"].([]any)
	var dev []int
	for _, e := range list {
		n := text(sub(e, "name"))
		src, _ := sub(e, "source").(map[string]any)
		i := g.add(node{name: n, version: text(sub(e, "version")), private: src != nil && !publicPython(text(src["url"]))})
		at[normal(n)] = append(at[normal(n)], i)
		groups, has := sub(e, "groups").([]any)
		if text(sub(e, "category")) == "dev" || has && !slices.ContainsFunc(groups, func(x any) bool { return text(x) == "main" }) {
			dev = append(dev, i)
		}
	}
	for i, e := range list {
		for _, n := range named(sub(e, "dependencies")) {
			g.nodes[i].deps = append(g.nodes[i].deps, at[n]...)
		}
	}
	m, err := toml(string(manifest))
	if err != nil {
		m = nil
	}
	tool := sub(m, "tool", "poetry")
	names := named(sub(tool, "dependencies"))
	for _, k := range []any{sub(m, "project", "dependencies")} {
		l, _ := k.([]any)
		for _, x := range l {
			if y := leading.FindStringSubmatch(text(x)); y != nil {
				names = append(names, normal(y[1]))
			}
		}
	}
	for _, n := range names {
		g.prod = append(g.prod, at[n]...)
	}
	devs := named(sub(tool, "dev-dependencies"))
	groups, _ := sub(tool, "group").(map[string]any)
	for _, x := range groups {
		devs = append(devs, named(sub(x, "dependencies"))...)
	}
	more, _ := sub(m, "dependency-groups").(map[string]any)
	for _, l := range more {
		l, _ := l.([]any)
		for _, x := range l {
			if y := leading.FindStringSubmatch(text(x)); y != nil {
				devs = append(devs, normal(y[1]))
			}
		}
	}
	for _, n := range devs {
		g.dev = append(g.dev, at[n]...)
	}
	if len(g.prod)+len(g.dev) == 0 { // without the list of the project all count
		for i := range g.nodes {
			if slices.Contains(dev, i) {
				g.dev = append(g.dev, i)
			} else {
				g.prod = append(g.prod, i)
			}
		}
	}
	return g, 0, nil
}

func pipenv(b []byte) (*graph, int, error) {
	type entry struct {
		Version string `json:"version"`
		Index   string `json:"index"`
		Git     string `json:"git"`
		Path    string `json:"path"`
		File    string `json:"file"`
	}
	var l struct {
		Meta struct {
			Sources []struct {
				Name string `json:"name"`
				URL  string `json:"url"`
			} `json:"sources"`
		} `json:"_meta"`
		Default map[string]entry `json:"default"`
		Develop map[string]entry `json:"develop"`
	}
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, 0, err
	}
	g := &graph{eco: PyPI}
	public, all := map[string]bool{}, true
	for _, s := range l.Meta.Sources {
		public[s.Name] = publicPython(s.URL)
		all = all && public[s.Name]
	}
	loose := 0
	add := func(m map[string]entry) (out []int) {
		for n, e := range m {
			v, ok := strings.CutPrefix(e.Version, "==")
			if !ok {
				loose++
				continue
			}
			p := !all
			if e.Index != "" {
				p = !public[e.Index]
			}
			out = append(out, g.add(node{name: n, version: v, private: p || e.Git+e.Path+e.File != ""}))
		}
		return out
	}
	g.prod, g.dev = add(l.Default), add(l.Develop)
	return g, loose, nil
}
