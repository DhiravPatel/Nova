package compose

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type File struct {
	Name string `json:"name"`
	Text string `json:"text"`
}

// Input is everything that a stack depends on.
type Input struct {
	// Name is the name of the stack; a name in the file counts only if this
	// one is empty.
	Name     string
	Files    []File // a later one goes before an earlier one
	Profiles []string
	Values   map[string]string
	// Secrets names the Values that are secrets.
	Secrets map[string]bool
	// Dir is the folder of the project, "" for a stack without files beside it.
	Dir string
	// Sub is the folder of the files below Dir. Paths in them begin there.
	Sub string
	// Beside holds the files that the last Result asked for, by their path
	// below Dir.
	Beside map[string]string
	// Private publishes ports without an address only on this server.
	Private bool
}

// Issue is something about a file. Only hints let a stack run.
type Issue struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Column  int    `json:"column,omitempty"`
	Code    string `json:"code"`
	Message string `json:"message"`
	Next    string `json:"next,omitempty"`
	Service string `json:"service,omitempty"`
	Word    string `json:"word,omitempty"`
	Suggest string `json:"suggest,omitempty"` // what was probably meant
	Hint    bool   `json:"hint,omitempty"`
}

type Result struct {
	// Stack is nil if an issue is more than a hint.
	Stack     *Stack     `json:"-"`
	Name      string     `json:"name"`
	Issues    []Issue    `json:"issues"`
	Variables []Variable `json:"variables"`
	Profiles  []string   `json:"profiles"` // all in the files
	Services  []string   `json:"services"` // all in the files, also those of other profiles
	// Beside are files below Dir whose content is needed: for env_file,
	// secrets and configs. Optional ones may be missing.
	Beside []Beside `json:"beside"`
}

type Beside struct {
	Path     string `json:"path"`
	Optional bool   `json:"optional,omitempty"`
	Secret   bool   `json:"secret,omitempty"`
}

func (r *Result) Missing() []Variable {
	return slices.DeleteFunc(slices.Clone(r.Variables), func(v Variable) bool { return !v.Missing })
}

// Fingerprint names the content of files.
func Fingerprint(files []File) string {
	h := sha256.New()
	for _, f := range files {
		fmt.Fprintf(h, "%d %s %d ", len(f.Name), f.Name, len(f.Text))
		h.Write([]byte(f.Text))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// NameRule is the form of the name of a stack, a service and the keys.
var (
	NameRule    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)
	serviceRule = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,62}$`)
	thingRule   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
	envRule     = regexp.MustCompile(`^[^=\x00\s]{1,256}$`)
)

// NameOf makes the name of a stack from that of a folder, as Compose does.
func NameOf(folder string) string {
	return strings.TrimLeft(regexp.MustCompile(`[^a-z0-9_-]+`).ReplaceAllString(strings.ToLower(folder), ""), "_-")
}

type reader struct {
	in      Input
	out     Result
	service string
	stack   Stack
	secrets map[string]*node
	configs map[string]*node
	used    map[string]bool // networks and volumes
}

func (r *reader) add(n *node, i Issue) {
	if n != nil {
		i.File, i.Line, i.Column = n.file, n.line, n.col
	}
	i.Service = r.service
	if len(r.out.Issues) < 200 {
		r.out.Issues = append(r.out.Issues, i)
	}
}

func (r *reader) at(n *node, code, message, next string) {
	r.add(n, Issue{Code: code, Message: message, Next: next})
}

func (r *reader) word(n *node, code, word, message, next string) {
	r.add(n, Issue{Code: code, Message: message, Next: next, Word: word})
}

func (r *reader) hint(n *node, code, word, message, next string) {
	r.add(n, Issue{Code: code, Message: message, Next: next, Word: word, Hint: true})
}

// Read understands the files. It never fails: what is wrong is among the
// issues, each with its line.
func Read(in Input) Result {
	r := &reader{in: in, used: map[string]bool{}}
	r.out = Result{Issues: []Issue{}, Variables: []Variable{}, Profiles: []string{}, Services: []string{}, Beside: []Beside{}}
	r.read()
	slices.SortStableFunc(r.out.Issues, func(a, b Issue) int {
		if a.File != b.File {
			return strings.Compare(a.File, b.File)
		}
		return a.Line - b.Line
	})
	slices.SortFunc(r.out.Variables, func(a, b Variable) int { return strings.Compare(a.Name, b.Name) })
	if !slices.ContainsFunc(r.out.Issues, func(i Issue) bool { return !i.Hint }) {
		r.out.Stack = &r.stack
	}
	return r.out
}

func (r *reader) read() {
	if len(r.in.Files) == 0 || len(r.in.Files) > MaxFiles {
		r.at(nil, "files", "Choose 1 to 10 files.", "")
		return
	}
	var top *node
	for _, f := range r.in.Files {
		if len(f.Text) > MaxText {
			r.at(&node{file: f.Name, line: 1}, "large", "This file is larger than 1 MB.", "")
			return
		}
		n := r.load(f)
		if n == nil {
			return
		}
		if n.kind != 'm' {
			r.at(n, "form", "A Compose file consists of names with settings, such as services.", "")
			return
		}
		if top == nil {
			top = n
		} else {
			top = join(top, n, "")
		}
	}
	r.fields(top, "", topFields, map[string]func(*node){})
	if r.stack.Name = r.in.Name; r.stack.Name == "" {
		if n := top.get("name"); n != nil {
			r.fill(n)
			r.stack.Name = r.text(n)
		}
	}
	r.out.Name = r.stack.Name
	if !NameRule.MatchString(r.stack.Name) {
		r.at(top.get("name"), "name", "A stack needs a name of small letters, digits, dashes and underscores.", "")
	}
	r.secrets, r.configs = map[string]*node{}, map[string]*node{}
	for name, into := range map[string]map[string]*node{"secrets": r.secrets, "configs": r.configs} {
		if n := r.named(top.get(name)); n != nil {
			r.fill(n)
			for _, k := range n.keys {
				into[k.name] = k.val
			}
		}
	}
	services := top.get("services")
	if services.none() || services.kind != 'm' || len(services.keys) == 0 {
		r.at(orTop(services, top), "services", "The file describes no services.", "Write the containers below services:.")
		return
	}
	if len(services.keys) > MaxServices {
		r.at(services, "many", "A stack can have up to 100 services.", "")
		return
	}
	active := r.choose(services)
	for _, k := range active {
		r.fill(k.val)
		r.service = k.name
		r.stack.Services = append(r.stack.Services, r.oneService(k))
		r.service = ""
	}
	r.networks(top.get("networks"))
	r.volumes(top.get("volumes"))
	r.relations(active)
}

func orTop(n, top *node) *node {
	if n != nil {
		return n
	}
	return top
}

// choose takes the services of the wanted profiles, and what they need.
func (r *reader) choose(services *node) []key {
	want := func(p []string) bool {
		return len(p) == 0 || slices.Contains(r.in.Profiles, "*") || slices.ContainsFunc(p, func(x string) bool { return slices.Contains(r.in.Profiles, x) })
	}
	var out []key
	for _, k := range services.keys {
		if strings.HasPrefix(k.name, "x-") {
			continue
		}
		at := &node{file: k.val.file, line: k.line, col: k.col}
		if !serviceRule.MatchString(k.name) {
			r.word(at, "name", k.name, `"`+clip(k.name)+`" cannot be the name of a service.`, "Use letters, digits, dots, dashes and underscores.")
			continue
		}
		if k.val.kind != 'm' {
			r.word(at, "form", k.name, `The service "`+k.name+`" has no settings.`, "Give it at least an image.")
			continue
		}
		r.out.Services = append(r.out.Services, k.name)
		p := r.texts(k.val.get("profiles"))
		for _, x := range p {
			if !slices.Contains(r.out.Profiles, x) {
				r.out.Profiles = append(r.out.Profiles, x)
			}
		}
		if want(p) {
			out = append(out, k)
		}
	}
	for _, p := range r.in.Profiles {
		if p != "*" && !slices.Contains(r.out.Profiles, p) {
			r.word(nil, "profile", p, `The files have no profile "`+clip(p)+`".`, "Choose one of those in the files.")
		}
	}
	if len(out) == 0 && len(r.out.Issues) == 0 {
		r.at(services, "services", "No service belongs to the chosen profiles.", "Choose a profile.")
	}
	return out
}

// ---- Simple values -------------------------------------------------------------

type fields map[string]string // "": known; otherwise why NOVA does not carry it out

// fields looks at all names of a level. Unknown ones get a suggestion.
func (r *reader) fields(n *node, where string, known fields, each map[string]func(*node)) {
	if n.none() {
		return
	}
	if n.kind != 'm' {
		r.at(n, "form", strings.TrimSpace(where+" needs names with settings."), "")
		return
	}
	for _, k := range n.keys {
		at := &node{file: n.file, line: k.line, col: k.col}
		if k.val != nil && k.val.file != "" {
			at.file = k.val.file
		}
		why, ok := known[k.name]
		switch {
		case strings.HasPrefix(k.name, "x-"):
		case !ok:
			s := Closest(k.name, slices.Sorted(maps.Keys(known)))
			i := Issue{Code: "unknown", Word: k.name, Suggest: s, Message: `"` + clip(k.name) + `" is not known here.`, Next: "Remove it, or correct its name."}
			if s != "" {
				i.Message += ` Did you mean "` + s + `"?`
			}
			r.add(at, i)
		case why == "ignored":
			r.hint(at, "ignored", k.name, `"`+k.name+`" has no effect here.`, "")
		case why != "":
			r.word(at, "unsupported", k.name, `NOVA does not carry out "`+k.name+`".`, why)
		default:
			if fn := each[k.name]; fn != nil && !k.val.none() {
				fn(k.val)
			}
		}
	}
}

// Closest finds the name that was probably meant, "" if none is near.
func Closest(s string, in []string) string {
	best, most := "", min(2, max(1, len(s)/3))
	for _, x := range in {
		if d := Distance(s, x); d <= most {
			best, most = x, d-1
		}
	}
	return best
}

// Distance counts the letters to change, add, remove or swap.
func Distance(a, b string) int {
	if a == b {
		return 0
	}
	if len(a) > 200 || len(b) > 200 {
		return 200
	}
	var before, last []int
	for j := 0; j <= len(b); j++ {
		last = append(last, j)
	}
	for i := 1; i <= len(a); i++ {
		now := make([]int, len(b)+1)
		now[0] = i
		for j := 1; j <= len(b); j++ {
			c := 1
			if a[i-1] == b[j-1] {
				c = 0
			}
			now[j] = min(last[j]+1, now[j-1]+1, last[j-1]+c)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				now[j] = min(now[j], before[j-2]+1)
			}
		}
		before, last = last, now
	}
	return last[len(b)]
}

func (r *reader) text(n *node) string {
	if n.none() {
		return ""
	}
	if n.kind != 's' {
		r.at(n, "form", "One text is expected here, not a list.", "")
		return ""
	}
	if strings.ContainsRune(n.text, 0) {
		r.at(n, "form", "This text has a character that cannot be used.", "")
		return ""
	}
	return n.text
}

func (r *reader) texts(n *node) []string {
	if n.none() {
		return nil
	}
	if n.kind == 's' {
		return []string{r.text(n)}
	}
	if n.kind != 'l' {
		r.at(n, "form", "A list is expected here.", "")
		return nil
	}
	out := []string{}
	for _, x := range n.list {
		if x.kind != 's' {
			r.at(x, "form", "This list needs simple texts.", "")
			continue
		}
		out = append(out, r.text(x))
	}
	return out
}

func (r *reader) yes(n *node) bool {
	switch strings.ToLower(r.text(n)) {
	case "true", "yes", "on":
		return true
	case "false", "no", "off", "":
	default:
		r.at(n, "form", "Write true or false.", "")
	}
	return false
}

func (r *reader) number(n *node, least, most int64) int64 {
	v, err := strconv.ParseInt(strings.TrimSpace(r.text(n)), 0, 64)
	if err != nil || v < least || v > most {
		r.at(n, "number", fmt.Sprintf("Write a whole number from %d to %d.", least, most), "")
		return 0
	}
	return v
}

func (r *reader) fraction(n *node) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(r.text(n)), 64)
	if err != nil || v < 0 || v > 4096 {
		r.at(n, "number", "Write a number such as 0.5 or 2.", "")
		return 0
	}
	return v
}

var sizeRule = regexp.MustCompile(`^(\d+(?:\.\d+)?)\s*([kmgtp]?)i?b?$`)

func (r *reader) size(n *node) int64 {
	s := strings.ToLower(strings.TrimSpace(r.text(n)))
	if s == "-1" {
		return -1
	}
	m := sizeRule.FindStringSubmatch(s)
	if m == nil {
		r.at(n, "size", "Write a size such as 512m or 2g.", "")
		return 0
	}
	v, _ := strconv.ParseFloat(m[1], 64)
	v *= float64(int64(1) << (10 * max(0, strings.Index(" kmgtp", m[2]))))
	if m[2] == "" {
		v, _ = strconv.ParseFloat(m[1], 64)
	}
	if v > 1<<50 {
		r.at(n, "size", "This size is too large.", "")
		return 0
	}
	return int64(v)
}

func (r *reader) span(n *node) time.Duration {
	s := strings.TrimSpace(r.text(n))
	d, err := time.ParseDuration(s)
	if err != nil {
		if v, e := strconv.ParseFloat(s, 64); e == nil {
			d, err = time.Duration(v*float64(time.Second)), nil
		}
	}
	if err != nil || d < 0 || d > 30*24*time.Hour {
		r.at(n, "time", "Write a time such as 30s or 1m30s.", "")
		return 0
	}
	return d
}

// pairsOf reads names with values, written either way.
func (r *reader) pairsOf(n *node, what string) (out map[string]string, secret []string) {
	if n.none() {
		return nil, nil
	}
	if n.kind == 's' {
		r.at(n, "form", "Names with values are expected here.", "")
		return nil, nil
	}
	for _, x := range n.list {
		if x.kind != 's' {
			r.at(x, "form", "Write NAME=value.", "")
		}
	}
	out = map[string]string{}
	for _, k := range named(n, what).keys {
		at := &node{file: k.val.file, line: k.line, col: k.col}
		if k.val.kind != 's' && k.val.kind != 'n' {
			r.word(at, "form", k.name, `"`+clip(k.name)+`" needs a simple value.`, "")
			continue
		}
		if k.val.kind == 'n' && what == "environment" {
			v, _, sec := r.value(at, k.name, "-", "") // taken from the environment, left out if it has none
			if _, ok := r.in.Values[k.name]; ok {
				out[k.name] = v
				if sec {
					secret = append(secret, k.name)
				}
			}
			continue
		}
		out[k.name] = r.text(k.val)
		if k.val.secret {
			secret = append(secret, k.name)
		}
	}
	return out, secret
}

// named lets a section be a list of names.
func (r *reader) named(n *node) *node {
	if n.none() {
		return nil
	}
	if n.kind != 'm' {
		r.at(n, "form", "Names with settings are expected here.", "")
		return nil
	}
	return n
}

// words splits a line as a shell does, without any of its other abilities.
func (r *reader) words(n *node) *[]string {
	if n.none() {
		return nil
	}
	if n.kind == 'l' {
		l := r.texts(n)
		return &l
	}
	out := []string{}
	var b strings.Builder
	s, in, open := r.text(n), byte(0), false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case in == '\'' && c != '\'':
			b.WriteByte(c)
		case c == '\\' && in != '\'' && i+1 < len(s) && (in == 0 || s[i+1] == '"' || s[i+1] == '\\' || s[i+1] == '$'):
			i++
			b.WriteByte(s[i])
			open = true
		case in != 0 && c == in:
			in = 0
		case in != 0:
			b.WriteByte(c)
		case c == '"' || c == '\'':
			in, open = c, true
		case c == ' ' || c == '\t' || c == '\n':
			if open {
				out = append(out, b.String())
				b.Reset()
				open = false
			}
		default:
			b.WriteByte(c)
			open = true
		}
	}
	if in != 0 {
		r.at(n, "quote", "A quotation mark is missing in this line.", "")
	}
	if open {
		out = append(out, b.String())
	}
	return &out
}

// below turns a path of the file into one below the folder of the project.
func (r *reader) below(n *node, p string) (string, bool) {
	if r.in.Dir == "" {
		r.at(n, "no-folder", "This stack has no folder, so it cannot use files beside it.", "Use a volume with a name, or keep the file in a project.")
		return "", false
	}
	if !path.IsAbs(p) {
		p = path.Join(r.in.Dir, r.in.Sub, p)
	}
	rel, in := strings.CutPrefix(path.Clean(p), strings.TrimSuffix(path.Clean(r.in.Dir), "/")+"/")
	if !in && path.Clean(p) == path.Clean(r.in.Dir) {
		rel, in = ".", true
	}
	if !in {
		r.at(n, "outside", "This path leads out of the folder of the project.", "Move the file into the project.")
	}
	return rel, in
}

func (r *reader) beside(n *node, p string, optional, secret bool) (content string, ok bool) {
	rel, in := r.below(n, p)
	if !in {
		return "", false
	}
	content, ok = r.in.Beside[rel]
	if i := slices.IndexFunc(r.out.Beside, func(b Beside) bool { return b.Path == rel }); i < 0 {
		r.out.Beside = append(r.out.Beside, Beside{rel, optional, secret})
	} else {
		r.out.Beside[i].Optional = r.out.Beside[i].Optional && optional
		r.out.Beside[i].Secret = r.out.Beside[i].Secret || secret
	}
	if !ok && !optional && r.in.Beside != nil {
		r.word(n, "file", rel, `The file "`+clip(rel)+`" is not there.`, "Create it, or correct the path.")
	}
	return content, ok
}
