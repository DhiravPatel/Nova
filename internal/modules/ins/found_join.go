package ins

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// From evidence to conclusion: a website forwards to a port, a program listens
// there, it works in a folder, and the folder is a project. Each link can be
// wrong, so each is shown, and the result says how certain it is. Everything in
// here is text of strangers; it is only compared and shown, never carried out.

// Sign is one piece of evidence. Says is the key of a sentence in the interface.
type Sign struct {
	Says string `json:"says"`
	Name string `json:"name,omitempty"`
	File string `json:"file,omitempty"`
	Port int    `json:"port,omitempty"`
	// Doubt: this link points to something that is not there now.
	Doubt bool `json:"doubt,omitempty"`
}

// Item is one thing that was found.
type Item struct {
	Key      string `json:"key"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Location string `json:"location"` // as the owning module knows it; a folder for projects
	Place    string `json:"place"`    // the same for people
	About    string `json:"about,omitempty"`
	Account  string `json:"account,omitempty"`
	Running  bool   `json:"running"`
	Ports    []int  `json:"ports"`
	// Certainty: sure, likely or unsure.
	Certainty string   `json:"certainty"`
	Evidence  []Sign   `json:"evidence"`
	With      []string `json:"with"` // keys of what belongs to a project
	Project   *Ref     `json:"project,omitempty"`
	Adopted   bool     `json:"adopted"`
	Ignored   bool     `json:"ignored"`
}

// Claim is one of several that want the same port.
type Claim struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Running bool   `json:"running"`
}

// Clash is a port that two configurations use (INS-13-E3).
type Clash struct {
	Port   int     `json:"port"`
	Claims []Claim `json:"claims"`
}

// Unread is a file of a web server that could not be understood (INS-13-E2).
type Unread struct {
	File string `json:"file"`
	Line int    `json:"line,omitempty"`
}

// View is one message of ins.found.watch.
type View struct {
	Seq     int          `json:"seq"`
	Done    bool         `json:"done"`
	Partial bool         `json:"partial"` // a limit was reached
	Folders int          `json:"folders"`
	Late    *fault.Fault `json:"late,omitempty"`    // INS-13-E1
	Unclear *fault.Fault `json:"unclear,omitempty"` // INS-13-E2
	Unread  []Unread     `json:"unread"`
	Double  *fault.Fault `json:"double,omitempty"` // INS-13-E3
	Clashes []Clash      `json:"clashes"`
	Missing []Missing    `json:"missing"`
	Items   []Item       `json:"items"`
}

func (v *View) item(key string) *Item {
	for i := range v.Items {
		if v.Items[i].Key == key {
			return &v.Items[i]
		}
	}
	return nil
}

// keyOf names a thing so that it is found again in the next search.
func keyOf(kind, location string) string {
	if len(location) > keyMax-50 {
		h := sha256.Sum256([]byte(location))
		location = location[:200] + "#" + hex.EncodeToString(h[:16])
	}
	return kind + ":" + safefs.Name(location).Wire()
}

// say makes text of strangers fit for a screen.
func say(s string) string {
	s = safefs.Name(s).Display()
	if r := []rune(s); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return s
}

// holder is what answers at a port.
type holder struct {
	key  string // of its item, if it has one
	name string
	dir  string // of the program, if this account may know
}

type joiner struct {
	f       facts
	v       *View
	index   map[string]int
	links   map[string][]string          // key of a part -> folders it points to
	signs   map[string]map[string][]Sign // part -> folder -> evidence
	holders map[int]holder
	stacks  map[string]string // name or identity of a container -> key
}

func (j *joiner) add(x Item) *Item {
	x.Key = keyOf(x.Kind, x.Location)
	if i, ok := j.index[x.Key]; ok {
		return &j.v.Items[i]
	}
	if x.Place == "" {
		x.Place = x.Location
	}
	x.Name, x.Place, x.About = say(x.Name), say(x.Place), say(x.About)
	x.Ports, x.Evidence, x.With = append([]int{}, x.Ports...), append([]Sign{}, x.Evidence...), []string{}
	if x.Certainty == "" {
		x.Certainty = "sure"
	}
	j.index[x.Key] = len(j.v.Items)
	j.v.Items = append(j.v.Items, x)
	return &j.v.Items[len(j.v.Items)-1]
}

// point says that a part has to do with a folder.
func (j *joiner) point(key, dir string, signs ...Sign) {
	if key == "" || !strings.HasPrefix(dir, "/") {
		return
	}
	dir = path.Clean(dir)
	if j.signs[key] == nil {
		j.signs[key] = map[string][]Sign{}
	}
	if _, ok := j.signs[key][dir]; !ok {
		j.links[key] = append(j.links[key], dir)
	}
	for _, s := range signs {
		s.Name, s.File = say(s.Name), say(s.File)
		if !slices.Contains(j.signs[key][dir], s) {
			j.signs[key][dir] = append(j.signs[key][dir], s)
		}
	}
}

// join makes the proposals. It has no effects, so it is made anew for each look.
func join(f facts) View {
	v := View{Unread: []Unread{}, Clashes: []Clash{}, Missing: append([]Missing{}, f.missing...), Items: []Item{}, Folders: f.folders, Partial: f.partial}
	slices.SortFunc(v.Missing, func(a, b Missing) int { return strings.Compare(a.Kind, b.Kind) })
	j := &joiner{f: f, v: &v, index: map[string]int{}, links: map[string][]string{}, signs: map[string]map[string][]Sign{}, holders: map[int]holder{}, stacks: map[string]string{}}
	j.folders()
	j.containers()
	j.services()
	j.whoListens()
	j.databases()
	j.websites()
	j.tasks()
	j.connect()
	j.clashes()
	if len(v.Unread) > 0 {
		v.Unclear = fault.Spec("INS-13-E2")
	}
	if len(v.Clashes) > 0 {
		v.Double = fault.Spec("INS-13-E3")
	}
	v.Items = slices.DeleteFunc(v.Items, func(x Item) bool { return !slices.Contains(f.kinds, x.Kind) })
	rank := map[string]int{}
	for i, k := range allKinds {
		rank[k] = i
	}
	there := map[string]bool{}
	for _, x := range v.Items {
		there[x.Key] = true
	}
	for i := range v.Items {
		v.Items[i].With = slices.DeleteFunc(v.Items[i].With, func(k string) bool { return !there[k] })
	}
	slices.SortFunc(v.Items, func(a, b Item) int {
		return cmp.Or(rank[a.Kind]-rank[b.Kind], strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.Key, b.Key))
	})
	return v
}

func (j *joiner) folders() {
	for _, p := range j.f.projects {
		x := Item{Kind: projects, Name: p.Name, Location: string(p.Dir), Place: p.Dir.Display(), About: cmp.Or(p.Framework, p.Language), Account: p.Account, Certainty: "likely"}
		if p.Weight >= 70 {
			x.Certainty = "sure"
		} else if p.Weight < 40 {
			x.Certainty = "unsure"
		}
		for _, e := range p.Evidence {
			s := Sign{Says: "file", File: say(e.File)}
			if e.Says == "dependency" {
				s.Says, s.Name = "dependency", say(e.Value)
			}
			if !slices.Contains(x.Evidence, s) {
				x.Evidence = append(x.Evidence, s)
			}
		}
		if p.Git {
			x.Evidence = append(x.Evidence, Sign{Says: "repository"})
		}
		j.add(x)
	}
}

func (j *joiner) containers() {
	type group struct {
		x      Item
		images []string
		dir    string
	}
	groups := map[string]*group{}
	for _, r := range j.f.containers {
		if r.Release != nil {
			continue // of NOVA's own releases
		}
		loc, name := r.Engine+"/"+r.Name, r.Name
		if r.Project != "" {
			loc, name = r.Engine+"/stack/"+r.Project, r.Project
		}
		g := groups[loc]
		if g == nil {
			g = &group{x: Item{Kind: containers, Name: name, Location: loc, Place: r.Engine}, dir: r.Folder}
			groups[loc] = g
		}
		g.x.Running = g.x.Running || r.Status == "running"
		if !slices.Contains(g.images, r.Image) {
			g.images = append(g.images, r.Image)
		}
		for _, p := range r.Ports {
			if p.Port > 0 && !slices.Contains(g.x.Ports, p.Port) {
				g.x.Ports = append(g.x.Ports, p.Port)
			}
			if p.Port > 0 && r.Status == "running" && p.Protocol != "udp" {
				j.holders[p.Port] = holder{key: keyOf(containers, loc), name: name}
			}
		}
		for _, n := range []string{r.Name, r.ID} {
			if n != "" {
				j.stacks[n] = keyOf(containers, loc)
			}
		}
	}
	for _, loc := range sorted(groups) {
		g := groups[loc]
		slices.Sort(g.x.Ports)
		slices.Sort(g.images)
		g.x.About = strings.Join(g.images, ", ")
		x := j.add(g.x)
		j.point(x.Key, g.dir, Sign{Says: "container-folder", Name: g.x.Name})
	}
}

func (j *joiner) services() {
	dirs := map[string][]safefs.Name{}
	area := func(unit string, own bool) string {
		if own {
			return "personal/" + unit // another area with its own names
		}
		return unit
	}
	for _, u := range j.f.units {
		dirs[area(u.Name, u.Own)] = u.Dirs
	}
	for _, s := range j.f.services {
		if s.Group != "mine" && s.Group != "applications" && s.Group != "personal" || engineUnits[s.Unit] {
			continue
		}
		timer := ""
		for _, t := range s.Triggers {
			if t.Armed && strings.HasSuffix(t.Name, ".timer") {
				timer = t.Name
			}
		}
		if s.State != "running" && s.State != "failed" && s.AtStart != "enabled" && timer == "" {
			continue
		}
		loc := area(s.Unit, s.Group == "personal")
		if _, added := dirs[loc]; s.Group == "personal" && !added {
			continue // every account has it from the system
		}
		keys := []string{j.add(Item{Kind: services, Name: cmp.Or(s.Name, s.Unit), Location: loc, Place: s.Unit, About: s.Title, Running: s.State == "running"}).Key}
		if timer != "" {
			keys = append(keys, j.add(Item{Kind: schedules, Name: cmp.Or(s.Name, s.Unit), Location: "timer/" + loc, Place: timer, About: s.Title, Running: true}).Key)
		}
		for _, d := range dirs[loc] {
			for _, k := range keys {
				j.point(k, string(d), Sign{Says: "service-folder", Name: s.Name})
			}
		}
	}
}

func (j *joiner) whoListens() {
	dirs := map[int]string{}
	for _, p := range j.f.programs {
		dirs[p.Port] = string(p.Dir)
	}
	for _, p := range j.f.ports {
		if _, ok := j.holders[p.Port]; ok {
			continue // the engine only passes on what a container offers
		}
		h := holder{name: p.Program, dir: dirs[p.Port]}
		switch p.Unit.Kind {
		case "service":
			if k := keyOf(services, serviceName(p.Unit.Name)); j.has(k) {
				h.key = k
				h.name = p.Unit.Name
			}
		case "container":
			if k := j.stacks[strings.TrimPrefix(p.Unit.ID, "container:")]; k != "" {
				h.key = k
			}
		}
		j.holders[p.Port] = h
		if h.key != "" {
			x := &j.v.Items[j.index[h.key]]
			if !slices.Contains(x.Ports, p.Port) {
				x.Ports = append(x.Ports, p.Port)
				slices.Sort(x.Ports)
			}
			if h.dir != "" {
				j.point(h.key, h.dir, Sign{Says: "program-folder", Name: h.name, Port: p.Port})
			}
		}
	}
	for port, dir := range dirs { // ports could be unknown to this person
		if _, ok := j.holders[port]; !ok {
			j.holders[port] = holder{dir: dir}
		}
	}
}

func (j *joiner) has(key string) bool { _, ok := j.index[key]; return ok }

// follow passes on where the part behind another one points to.
func (j *joiner) follow(key, over string, first ...Sign) {
	for _, d := range slices.Clone(j.links[over]) {
		j.point(key, d, append(slices.Clone(first), j.signs[over][d]...)...)
	}
}

func (j *joiner) databases() {
	for _, d := range j.f.databases {
		x := Item{Kind: databases, Name: d.Name, Location: d.ID, Place: d.Where, About: strings.TrimSpace(d.Kind + " " + d.Version), Running: d.Running}
		if d.Port > 0 {
			x.Ports = []int{d.Port}
		}
		if d.Where == "file" {
			x.Place = d.Path
		}
		k := j.add(x).Key
		switch d.Where {
		case "container":
			if c := j.stacks[d.Container]; c != "" {
				j.follow(k, c)
			}
		case "file":
			j.point(k, d.Path, Sign{Says: "database-file", Name: d.Name})
		}
	}
}

// target takes "127.0.0.1:3000" or "http://localhost:3000/x" apart.
func target(s string) (host string, port int, ok bool) {
	if _, rest, yes := strings.Cut(s, "://"); yes {
		s = rest
	}
	s, _, _ = strings.Cut(s, "/")
	h, p, err := net.SplitHostPort(s)
	if err != nil {
		return "", 0, false
	}
	n, err := strconv.Atoi(p)
	return h, n, err == nil && n > 0 && n < 65536
}

func here(host string) bool {
	ip := net.ParseIP(host)
	return host == "" || host == "localhost" || ip != nil && (ip.IsLoopback() || ip.IsUnspecified())
}

func (j *joiner) websites() {
	for _, w := range j.f.web {
		if w.Broken != nil {
			j.v.Unread = append(j.v.Unread, Unread{File: w.Broken.File, Line: w.Broken.Line})
		}
		for _, s := range w.Sites {
			name := "*"
			if len(s.Names) > 0 {
				name = s.Names[0]
			}
			x := Item{Kind: websites, Name: name, Location: w.Kind + ":" + s.File + ":" + strings.Join(s.Names, ","), Place: s.File, About: strings.Join(s.Targets, ", "), Running: w.Running, Ports: s.Ports}
			if name == "*" && len(s.Ports) > 0 {
				x.Location += ":" + strconv.Itoa(s.Ports[0])
			}
			k := j.add(x).Key
			for _, t := range s.Targets {
				if strings.HasPrefix(t, "/") {
					j.point(k, t, Sign{Says: "site-folder", Name: name, File: s.File})
					continue
				}
				host, port, ok := target(t)
				if !ok {
					continue
				}
				sign := Sign{Says: "site-port", Name: name, File: s.File, Port: port}
				if c := j.stacks[host]; c != "" {
					j.follow(k, c, sign)
					continue
				}
				if !here(host) {
					continue
				}
				h, listens := j.holders[port]
				if !listens {
					// An old rule can point to a port that nobody uses any more.
					x := &j.v.Items[j.index[k]]
					x.Certainty = "unsure"
					x.Evidence = append(x.Evidence, Sign{Says: "port-silent", Port: port, Doubt: true})
					j.parked(k, port, sign)
					continue
				}
				if h.key != "" {
					j.follow(k, h.key, sign, Sign{Says: "port-holder", Name: h.name, Port: port})
				}
				if h.dir != "" {
					j.point(k, h.dir, sign, Sign{Says: "program-folder", Name: h.name, Port: port})
				}
			}
		}
	}
}

// parked connects a site with a container that is stopped now but would offer
// the port.
func (j *joiner) parked(k string, port int, sign Sign) {
	sign.Doubt = true
	for _, x := range slices.Clone(j.v.Items) {
		if x.Kind == containers && !x.Running && slices.Contains(x.Ports, port) {
			j.follow(k, x.Key, sign)
		}
	}
}

func (j *joiner) tasks() {
	for _, t := range j.f.tasks {
		k := j.add(Item{Kind: schedules, Name: path.Base(t.Program), Location: t.Key(), Place: t.Place(), About: t.When, Account: t.Account, Running: true}).Key
		for _, d := range t.Dirs {
			j.point(k, string(d), Sign{Says: "task-folder", Name: path.Base(t.Program), File: t.File})
		}
	}
}

// connect puts every part to the nearest project around a folder it points to.
func (j *joiner) connect() {
	at := map[string]string{} // folder -> key
	for _, p := range j.f.projects {
		at[string(p.Dir)] = keyOf(projects, string(p.Dir))
	}
	around := func(dir string) string {
		for ; dir != "/" && dir != "."; dir = path.Dir(dir) {
			if k, ok := at[dir]; ok {
				return k
			}
		}
		return ""
	}
	running := map[string]bool{}
	for _, p := range j.f.programs {
		if k := around(string(p.Dir)); k != "" {
			running[k] = true
			x := &j.v.Items[j.index[k]]
			x.Evidence = addSign(x.Evidence, Sign{Says: "program-folder", Name: say(p.Name), Port: p.Port})
			if !slices.Contains(x.Ports, p.Port) {
				x.Ports = append(x.Ports, p.Port)
			}
		}
	}
	for _, key := range sorted(j.links) {
		for _, dir := range j.links[key] {
			for _, s := range j.signs[key][dir] {
				own := &j.v.Items[j.index[key]]
				own.Evidence = addSign(own.Evidence, s)
			}
		}
		part := j.v.Items[j.index[key]]
		for _, dir := range j.links[key] {
			k := around(dir)
			if k == "" {
				continue
			}
			x := &j.v.Items[j.index[k]]
			if !slices.Contains(x.With, key) {
				x.With = append(x.With, key)
			}
			doubt := false
			for _, s := range j.signs[key][dir] {
				x.Evidence = addSign(x.Evidence, s)
				doubt = doubt || s.Doubt
			}
			if part.Kind == containers || part.Kind == services {
				running[k] = running[k] || part.Running
				for _, p := range part.Ports {
					if !slices.Contains(x.Ports, p) {
						x.Ports = append(x.Ports, p)
					}
				}
			}
			if x.Certainty == "likely" && !doubt {
				x.Certainty = "sure" // files and something that uses them agree
			}
		}
	}
	for k, on := range running {
		x := &j.v.Items[j.index[k]]
		x.Running = on
	}
	for i := range j.v.Items {
		slices.Sort(j.v.Items[i].Ports)
		slices.Sort(j.v.Items[i].With)
	}
}

func addSign(l []Sign, s Sign) []Sign {
	if slices.Contains(l, s) || len(l) >= 30 {
		return l
	}
	return append(l, s)
}

// clashes finds ports that two configurations want while not more than one has
// it. Two that run side by side use different addresses and are in order.
func (j *joiner) clashes() {
	claims := map[int]map[string]Claim{}
	claim := func(port int, key string, c Claim) {
		if claims[port] == nil {
			claims[port] = map[string]Claim{}
		}
		if old, ok := claims[port][key]; ok {
			c.Running = c.Running || old.Running
		}
		c.Name = say(c.Name)
		claims[port][key] = c
	}
	for _, r := range j.f.containers {
		for _, p := range r.Ports {
			if p.Port > 0 && p.Protocol != "udp" {
				claim(p.Port, "container:"+r.Engine+"/"+r.Name, Claim{"container", r.Name, r.Status == "running"})
			}
		}
	}
	for _, p := range j.f.ports {
		if u := serviceName(p.Unit.Name); p.Unit.Kind == "service" && !engineUnits[u] {
			claim(p.Port, "service:"+u, Claim{"service", p.Unit.Name, true})
		}
	}
	for _, d := range j.f.databases {
		if u, ok := strings.CutPrefix(d.ID, "service:"); ok && d.Port > 0 {
			claim(d.Port, "service:"+serviceName(u), Claim{"service", d.Name, d.Running})
		}
	}
	for _, w := range j.f.web {
		if strings.HasPrefix(w.Unit, "container ") || j.stacks[w.Unit] != "" {
			continue // counted as a container
		}
		for _, s := range w.Sites {
			for _, p := range s.Ports {
				claim(p, "service:"+serviceName(w.Unit), Claim{"service", w.Unit, w.Running})
			}
		}
	}
	for port, l := range claims {
		on := 0
		for _, c := range l {
			if c.Running {
				on++
			}
		}
		if len(l) < 2 || on > 1 {
			continue
		}
		c := Clash{Port: port, Claims: []Claim{}}
		for _, k := range sorted(l) {
			c.Claims = append(c.Claims, l[k])
		}
		slices.SortStableFunc(c.Claims, func(a, b Claim) int {
			if a.Running == b.Running {
				return 0
			}
			if a.Running {
				return -1
			}
			return 1
		})
		j.v.Clashes = append(j.v.Clashes, c)
	}
	slices.SortFunc(j.v.Clashes, func(a, b Clash) int { return a.Port - b.Port })
}
