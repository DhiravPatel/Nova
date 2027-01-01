package companion

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/api"
)

type about struct {
	Version   string        `json:"version"`
	Interface string        `json:"interface"`
	Server    string        `json:"server"`
	Label     string        `json:"label"`
	Person    string        `json:"person"`
	Program   *tokenOfAbout `json:"program,omitempty"`
	Limit     int           `json:"limit"`
}

type tokenOfAbout struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (r *run) flags(name string) *flag.FlagSet {
	f := flag.NewFlagSet("nova "+name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	return f
}

// general takes the options that every call has out of the line. What is left
// are words and the fields of the function.
func (r *run) general(args []string) (rest []string, err error) {
	texts := map[string]*string{"server": &r.o.server, "output": &r.o.output, "confirm": &r.o.confirm, "input": &r.o.input, "to": &r.o.to, "from": &r.o.from, "secret-to": &r.o.secretTo, "idem": &r.o.idem}
	switches := map[string]*bool{"trial": &r.o.trial, "wait": &r.o.wait, "help": &r.o.help}
	for i := 0; i < len(args); i++ {
		name, value, has := strings.Cut(strings.TrimPrefix(args[i], "--"), "=")
		if !strings.HasPrefix(args[i], "--") {
			rest = append(rest, args[i])
			continue
		}
		if b := switches[name]; b != nil {
			if has {
				return nil, misuse("", "--%s takes no value.", name)
			}
			*b = true
			continue
		}
		p := texts[name]
		if p == nil {
			rest = append(rest, args[i])
			// The value of a field can look like anything, also like a word.
			if !has && i+1 < len(args) && !strings.HasPrefix(args[i+1], "--") {
				i++
				rest = append(rest, args[i])
			}
			continue
		}
		if r.o.set[name] {
			return nil, misuse("", "--%s stands there twice.", name)
		}
		if !has {
			if i++; i >= len(args) {
				return nil, misuse("", "--%s needs a value.", name)
			}
			value = args[i]
		}
		*p, r.o.set[name] = value, true
	}
	switch r.o.output {
	case "people", "programs":
	case "json":
		r.o.output = "programs"
	default:
		r.o.output = "people"
		return nil, misuse("Use people or programs.", "There is no such --output.")
	}
	return rest, nil
}

// parse reads the line of one of the companion's own commands.
func (r *run) parse(f *flag.FlagSet, args []string) (words []string, err error) {
	rest, err := r.general(args)
	if err != nil {
		return nil, err
	}
	for len(rest) > 0 {
		if err := f.Parse(rest); err != nil {
			return nil, misuse("Write: nova "+commands[strings.TrimPrefix(f.Name(), "nova ")].use, "%s", err.Error())
		}
		if rest = f.Args(); len(rest) > 0 {
			words, rest = append(words, rest[0]), rest[1:]
		}
	}
	return words, nil
}

// cache holds what the server can do, so that a call needs one request.
type cache struct {
	At        time.Time              `json:"at"`
	By        string                 `json:"by"` // version of the companion
	Functions []api.Function         `json:"functions"`
	Gone      []api.Gone             `json:"gone"`
	Details   map[string]*api.Detail `json:"details"`

	fresh bool // asked in this call
}

func (r *run) cacheFile() string {
	// Two tokens can see different functions.
	h := sha256.Sum256([]byte(r.link.Address + " " + r.link.Token))
	return filepath.Join(r.Dir, "functions-"+hex.EncodeToString(h[:8])+".json")
}

const cacheLife = time.Hour

func (r *run) known(renew bool) (*cache, error) {
	if err := r.open(); err != nil {
		return nil, err
	}
	var c cache
	if !renew && r.Dir != "" {
		if b, err := os.ReadFile(r.cacheFile()); err == nil && json.Unmarshal(b, &c) == nil && c.By == r.Version && time.Since(c.At) < cacheLife && time.Since(c.At) >= 0 && c.Details != nil {
			return &c, nil
		}
	}
	var l api.Functions
	if err := r.api.wish(r, "api.functions.list", nil, nil, "", &l); err != nil {
		return nil, err
	}
	if l.Interface != Interface {
		return nil, fault.New(409, "API-INTERFACE", "This server speaks version "+l.Interface+" of the interface, and this companion speaks version "+Interface+".", "Use the companion that came with the server.")
	}
	c = cache{At: time.Now(), By: r.Version, Functions: l.Functions, Gone: l.Gone, Details: map[string]*api.Detail{}, fresh: true}
	r.keep(&c)
	return &c, nil
}

func (r *run) keep(c *cache) {
	if r.Dir == "" {
		return
	}
	if b, err := json.Marshal(c); err == nil {
		_ = r.write(r.cacheFile(), b) // without it the next call asks again
	}
}

func (r *run) detail(c *cache, name string) (*api.Detail, error) {
	if d := c.Details[name]; d != nil {
		return d, nil
	}
	var d api.Detail
	if err := r.api.wish(r, "api.functions.get", map[string]string{"name": name}, nil, "", &d); err != nil {
		return nil, err
	}
	c.Details[name] = &d
	r.keep(c)
	return &d, nil
}

// singular also takes the forms of the screen: "service" for "services".
func same(word, object string) bool {
	if word == object {
		return true
	}
	one := func(s string) string {
		switch {
		case strings.HasSuffix(s, "ies"):
			return strings.TrimSuffix(s, "ies") + "y"
		case strings.HasSuffix(s, "ses"), strings.HasSuffix(s, "xes"):
			return strings.TrimSuffix(s, "es")
		}
		return strings.TrimSuffix(s, "s")
	}
	return one(word) == one(object)
}

// match finds the functions behind a verb and an object. The whole object
// counts before its last part, so that a name that is exact stays exact when
// new functions are added.
func match(l []api.Function, verb, object string) []api.Function {
	var exact, short []api.Function
	for _, f := range l {
		v, o, _ := strings.Cut(f.Words, " ")
		if v != verb {
			continue
		}
		if same(object, o) {
			exact = append(exact, f)
		} else if i := strings.LastIndex(o, "-"); i >= 0 && same(object, o[i+1:]) {
			short = append(short, f)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return short
}

func (r *run) words(args []string) error {
	rest, err := r.general(args)
	if err != nil {
		return err
	}
	if len(rest) < 2 || strings.HasPrefix(rest[0], "--") || strings.HasPrefix(rest[1], "--") {
		return misuse("Write a verb and an object, for example `nova restart service nginx`. Search with: nova functions WORDS", "“nova %s” is not complete, or there is no such command.", rest[0])
	}
	return r.find(func(c *cache) ([]api.Function, error) {
		l := match(c.Functions, rest[0], rest[1])
		if len(l) > 1 {
			var names []string
			for _, f := range l {
				names = append(names, "nova "+f.Words)
			}
			return nil, misuse("Write one of: "+strings.Join(names, ", ")+".", "“%s %s” can mean several things.", rest[0], rest[1])
		}
		return l, nil
	}, rest[0]+" "+rest[1], rest[2:])
}

func (r *run) call(args []string) error {
	rest, err := r.general(args)
	if err != nil {
		return err
	}
	if len(rest) == 0 || strings.HasPrefix(rest[0], "--") {
		return misuse("Write: nova "+commands["call"].use, "Name the function.")
	}
	return r.find(func(c *cache) ([]api.Function, error) {
		if i := slices.IndexFunc(c.Functions, func(f api.Function) bool { return f.Name == rest[0] }); i >= 0 {
			return c.Functions[i : i+1], nil
		}
		return nil, nil
	}, rest[0], rest[1:])
}

func (r *run) find(look func(*cache) ([]api.Function, error), typed string, fields []string) error {
	c, err := r.known(false)
	if err != nil {
		return err
	}
	l, err := look(c)
	if err == nil && len(l) == 0 && !c.fresh {
		if c, err = r.known(true); err != nil {
			return err
		}
		l, err = look(c)
	}
	if err != nil {
		return err
	}
	if len(l) == 0 {
		return r.missing(c, typed)
	}
	d, err := r.detail(c, l[0].Name)
	if err != nil {
		return err
	}
	if r.o.help {
		return r.show(d)
	}
	return r.do(d, fields)
}

// missing says what is known about a function that does not exist.
func (r *run) missing(c *cache, typed string) error {
	for _, g := range c.Gone {
		if g.Name == typed || api.Words(g.Name) == typed {
			next := ""
			if g.Ends.Use != "" {
				next = "Use “nova " + api.Words(g.Ends.Use) + "” instead."
			}
			return fault.New(410, "API-07-E1", "This function ended with version "+g.Ends.Version+".", next)
		}
	}
	var near []string
	parts := strings.FieldsFunc(typed, func(c rune) bool { return c == ' ' || c == '-' || c == '.' })
	for _, f := range c.Functions {
		if len(near) < 12 && slices.ContainsFunc(strings.FieldsFunc(f.Words, func(c rune) bool { return c == ' ' || c == '-' }), func(w string) bool {
			return slices.ContainsFunc(parts[min(1, len(parts)-1):], func(p string) bool { return same(p, w) })
		}) {
			near = append(near, "nova "+f.Words)
		}
	}
	works := "Run `nova functions` to see what works."
	if len(near) > 0 {
		works = "These work: " + strings.Join(near, ", ") + "."
	}
	var a about
	if err := r.api.wish(r, "api.about", nil, nil, "", &a); err == nil && newer(r.Version, a.Version) {
		return worded(fault.Spec("API-02-E1").WithDetail("companion "+r.Version+", server "+a.Version).With("works", near), "", works)
	}
	return misuse(works, "The server has no function “%s”.", typed)
}

// worded gives a copy of an error the words for this case.
func worded(f *fault.Fault, message, next string) *fault.Fault {
	if message != "" {
		f.Message = message
	}
	if next != "" {
		f.Next = next
	}
	return f
}

// newer compares main and side versions: 1.2.x is newer than 1.1.y.
func newer(a, b string) bool {
	x, y := numbers(a), numbers(b)
	return slices.Compare(x[:], y[:]) > 0
}

func numbers(v string) (out [3]int) {
	v, _, _ = strings.Cut(v, "-")
	for i, s := range strings.SplitN(v, ".", 3) {
		out[i], _ = strconv.Atoi(s)
	}
	return out
}

func (r *run) about(args []string) error {
	if _, err := r.parse(r.flags("about"), args); err != nil {
		return err
	}
	if err := r.open(); err != nil {
		return err
	}
	var raw json.RawMessage
	if err := r.api.wish(r, "api.about", nil, nil, "", &raw); err != nil {
		return err
	}
	if r.programs() {
		return r.json(raw)
	}
	var a about
	if err := json.Unmarshal(raw, &a); err != nil {
		return err
	}
	rows := [][2]string{{"Server", r.link.called()}, {"Address", r.link.Address}, {"NOVA", a.Version}, {"Companion", r.Version}, {"Person", a.Person}}
	if a.Program != nil {
		rows = append(rows, [2]string{"Access token", a.Program.Name})
	}
	rows = append(rows, [2]string{"Requests a minute", strconv.Itoa(a.Limit)})
	r.pairs(rows)
	return nil
}

func (r *run) functions(args []string) error {
	rest, err := r.parse(r.flags("functions"), args)
	if err != nil {
		return err
	}
	c, err := r.known(true)
	if err != nil {
		return err
	}
	out := []api.Function{}
	for _, f := range c.Functions {
		text := strings.ToLower(f.Words + " " + f.Name + " " + f.Title + " " + f.Allows + " " + f.Module)
		if !slices.ContainsFunc(rest, func(w string) bool { return !strings.Contains(text, strings.ToLower(w)) }) {
			out = append(out, f)
		}
	}
	if r.programs() {
		return r.json(out)
	}
	if len(out) == 0 {
		r.say("No function matches.")
		return nil
	}
	var rows [][]string
	for _, f := range out {
		mark := f.Title
		if f.State != "stable" {
			mark += " [" + f.State + "]"
		}
		if !f.May {
			mark += " [you lack the right]"
		}
		rows = append(rows, []string{"nova " + f.Words, f.Risk, mark})
	}
	r.table([]string{"COMMAND", "RISK", "WHAT"}, rows)
	return nil
}

func (r *run) describe(args []string) error {
	rest, err := r.general(args)
	if err != nil {
		return err
	}
	if len(rest) == 0 {
		return misuse("Write: nova "+commands["describe"].use, "Name the function.")
	}
	r.o.help = true
	if len(rest) > 1 {
		return r.words(rest)
	}
	return r.call(rest)
}

func (r *run) help(d *api.Detail) {
	main := mainField(d)
	line := "nova " + d.Words
	if main != "" {
		line += " " + strings.ToUpper(main)
	}
	r.say("%s [--field VALUE]", line)
	r.say("  %s", d.Title)
	r.say("  Exact name: %s. Risk: %s.", d.Name, d.Risk)
	if d.Allows != "" {
		r.say("  Needs the right to %s.", strings.ToLower(d.Allows[:1])+d.Allows[1:])
	}
	if d.Confirm {
		r.say("  Scripts need --confirm and the name of what is touched.")
	}
	if e := d.Ends; e != nil {
		r.say("  Ends with version %s, not before %s.%s", e.Version, e.After, instead(e))
	}
	s := resolve(d, d.Input)
	if len(s.Properties) > 0 {
		r.say("\nFields:")
		for _, n := range slices.Sorted(maps.Keys(s.Properties)) {
			r.say("  --%-20s %s", n, form(d, s.Properties[n]))
		}
	}
	if len(d.Errors) > 0 {
		r.say("\nErrors:")
		for _, e := range d.Errors {
			r.say("  %-12s %s", e.Code, e.Says)
		}
	}
}

func instead(e *core.Ending) string {
	if e.Use == "" {
		return ""
	}
	return " Use “nova " + api.Words(e.Use) + "” instead."
}

func resolve(d *api.Detail, s *api.Schema) *api.Schema {
	for range 10 {
		if s == nil {
			break
		}
		if len(s.AnyOf) == 2 {
			s = s.AnyOf[0]
		}
		if s.Ref == "" {
			return s
		}
		s = d.Schemas[strings.TrimPrefix(s.Ref, "#/components/schemas/")]
	}
	return &api.Schema{}
}

func kind(s *api.Schema) string {
	switch t := s.Type.(type) {
	case string:
		return t
	case []any: // a type and "null"
		for _, x := range t {
			if x, _ := x.(string); x != "null" {
				return x
			}
		}
	}
	return ""
}

func form(d *api.Detail, s *api.Schema) string {
	s = resolve(d, s)
	switch k := kind(s); k {
	case "string":
		if s.Format == "date-time" {
			return "time, like 2027-01-31T15:00:00Z"
		}
		return "text"
	case "integer", "number":
		return "number"
	case "boolean":
		return "yes or no"
	case "array":
		if kind(resolve(d, s.Items)) == "string" {
			return "text, can be repeated"
		}
	}
	return "JSON"
}

// mainField is the one that needs no name: the thing that is touched.
func mainField(d *api.Detail) string {
	if len(d.Picks) == 1 {
		for f := range d.Picks {
			return f
		}
	}
	p := resolve(d, d.Input).Properties
	if len(p) == 1 {
		for f := range p {
			return f
		}
	}
	for _, f := range []string{"id", "path", "name"} {
		if p[f] != nil {
			return f
		}
	}
	return ""
}

// pick turns the name of a thing into its identity.
func (r *run) pick(kind, value string) (string, error) {
	if kind == "" || value == "" || strings.HasPrefix(value, "/") {
		return value, nil
	}
	var l []core.Object
	if err := r.api.wish(r, "api.objects.list", map[string]string{"kind": kind, "search": value}, nil, "", &l); err != nil {
		return "", err
	}
	var hit []core.Object
	for _, o := range l {
		if strings.EqualFold(o.Name, value) && o.ID != "" {
			hit = append(hit, o)
		}
	}
	if len(hit) > 1 {
		var ids []string
		for _, o := range hit {
			ids = append(ids, o.ID)
		}
		return "", misuse("Use one of these instead of the name: "+strings.Join(ids, ", ")+".", "Several have the name “%s”.", value)
	}
	if len(hit) == 1 {
		return hit[0].ID, nil
	}
	return value, nil // an identity, or something that the server will refuse
}

func (r *run) read(d *api.Detail, args []string) (map[string]any, error) {
	in := map[string]any{}
	if r.o.input != "" {
		text := r.o.input
		if from, ok := strings.CutPrefix(text, "@"); ok {
			var err error
			if text, err = r.secretFrom(from, "Fields as JSON:"); err != nil {
				return nil, err
			}
		}
		if err := json.Unmarshal([]byte(text), &in); err != nil {
			return nil, misuse("Write an object like {\"id\":\"…\"}.", "--input is not correct JSON: %s", err.Error())
		}
	}
	props := resolve(d, d.Input).Properties
	main, used := mainField(d), false
	for i := 0; i < len(args); i++ {
		name, value, has := "", args[i], true
		if strings.HasPrefix(args[i], "--") {
			name, value, has = strings.Cut(args[i][2:], "=")
		} else {
			if used || main == "" {
				return nil, misuse("Put its field in front, for example --"+firstField(props)+".", "“%s” is one word too many.", args[i])
			}
			name, used = main, true
		}
		p := props[name]
		if p == nil {
			known := slices.Sorted(maps.Keys(props))
			next := "This function has no fields."
			if len(known) > 0 {
				next = "Its fields are: " + strings.Join(known, ", ") + "."
			}
			return nil, misuse(next, "“%s” has no field “%s”.", d.Name, name)
		}
		s := resolve(d, p)
		if !has {
			next := i+1 < len(args) && !strings.HasPrefix(args[i+1], "--")
			switch {
			case kind(s) == "boolean" && (!next || !isBool(args[i+1])):
				value = "yes"
			case next:
				i++
				value = args[i]
			default:
				return nil, misuse("", "--%s needs a value.", name)
			}
		}
		v, err := r.value(d, name, value, s)
		if err != nil {
			return nil, err
		}
		if l, ok := v.([]string); ok {
			old, _ := in[name].([]string)
			v = append(old, l...)
		}
		in[name] = v
	}
	return in, nil
}

func firstField(p map[string]*api.Schema) string {
	for _, n := range slices.Sorted(maps.Keys(p)) {
		return n
	}
	return "field"
}

func isBool(s string) bool { _, ok := bools[strings.ToLower(s)]; return ok }

var bools = map[string]bool{"yes": true, "true": true, "on": true, "no": false, "false": false, "off": false}

func secretName(s string) bool {
	s = strings.ToLower(s)
	for _, w := range []string{"password", "passphrase", "secret", "token", "credential", "privatekey"} {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

func (r *run) value(d *api.Detail, name, text string, s *api.Schema) (any, error) {
	k := kind(s)
	if rest, ok := strings.CutPrefix(text, "@@"); ok {
		text = "@" + rest
	} else if from, ok := strings.CutPrefix(text, "@"); ok {
		var err error
		if text, err = r.secretFrom(from, name+":"); err != nil {
			return nil, err
		}
	} else if k == "string" && secretName(name) {
		return nil, misuse("Use --"+name+" @FILE, or --"+name+" @- to type it or to send it through a pipe.", "A secret in the command line can be seen by everybody on this computer.")
	}
	bad := func(what string) error { return misuse("", "--%s needs %s.", name, what) }
	switch k {
	case "string":
		return r.pick(d.Picks[name], text)
	case "integer":
		n, err := strconv.ParseInt(text, 10, 64)
		if err != nil {
			return nil, bad("a whole number")
		}
		return n, nil
	case "number":
		n, err := strconv.ParseFloat(text, 64)
		if err != nil {
			return nil, bad("a number")
		}
		return n, nil
	case "boolean":
		b, ok := bools[strings.ToLower(text)]
		if !ok {
			return nil, bad("yes or no")
		}
		return b, nil
	case "array":
		if kind(resolve(d, s.Items)) == "string" && !strings.HasPrefix(text, "[") {
			return []string{text}, nil
		}
	}
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		if k == "" {
			return text, nil // it can be anything, so it is a text
		}
		return nil, bad("JSON")
	}
	return v, nil
}

// givesSecret tells whether the answer holds something that is shown once.
func givesSecret(d *api.Detail) bool {
	p := resolve(d, d.Output).Properties["secret"]
	return p != nil && kind(resolve(d, p)) == "string"
}

func (r *run) do(d *api.Detail, args []string) error {
	in, err := r.read(d, args)
	if err != nil {
		return err
	}
	if r.o.trial {
		return r.trial(d, in)
	}
	if e := d.Ends; e != nil {
		r.note("This function ends with version %s.%s", e.Version, instead(e))
	}
	mark := r.o.idem
	if mark == "" {
		mark = newMark()
	}
	var confirm *string
	if r.o.set["confirm"] {
		confirm = &r.o.confirm
	}
	switch d.Kind {
	case "down":
		return r.download(d, in)
	case "up":
		return r.upload(d, in, mark)
	}
	secret := givesSecret(d)
	if secret && r.o.secretTo == "" {
		return misuse("Add --secret-to FILE. The file must not exist yet.", "The answer holds a secret that is never shown on a screen.")
	}
	var file *os.File
	if secret {
		// Opened first: a secret that cannot be stored would be lost.
		if file, err = os.OpenFile(r.o.secretTo, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); err != nil {
			return err
		}
		defer func() {
			if st, err := file.Stat(); err == nil && st.Size() == 0 {
				_ = os.Remove(file.Name())
			}
			_ = file.Close()
		}()
	}
	raw, err := r.api.raw(r, d.Name, in, confirm, mark)
	if f := (*fault.Fault)(nil); errors.As(err, &f) && f.Code == "CONFIRM" {
		if confirm, err = r.ask(d, f); err != nil {
			return err
		}
		raw, err = r.api.raw(r, d.Name, in, confirm, newMark())
	}
	if f := (*fault.Fault)(nil); errors.As(err, &f) && f.Code == "NO-PERMISSION" && d.Allows != "" {
		return worded(fault.Spec("API-01-E1").WithStatus(403).With("permission", d.Permission), "This needs the right to "+strings.ToLower(d.Allows[:1])+d.Allows[1:]+".", "")
	}
	if err != nil {
		return err
	}
	if secret {
		var x struct {
			Secret string `json:"secret"`
		}
		if err := json.Unmarshal(raw, &x); err != nil {
			return err
		}
		if _, err := file.WriteString(x.Secret + "\n"); err != nil {
			return err
		}
		r.note("The secret is in %s.", r.o.secretTo)
		var all map[string]any
		if json.Unmarshal(raw, &all) == nil {
			delete(all, "secret")
			raw, _ = json.Marshal(all)
		}
	}
	return r.follow(raw)
}

// ask shows the effect and asks in the same way as the screen. A script gets
// an explanation instead of a question.
func (r *run) ask(d *api.Detail, f *fault.Fault) (*string, error) {
	object, _ := f.Data["object"].(string)
	typed, _ := f.Data["typed"].(bool)
	if !r.People || r.programs() {
		f = f.With("object", object)
		f.Next = "Nothing was done. Add --confirm with the name if that is what you want: --confirm '" + strings.ReplaceAll(object, "'", `'\''`) + "'"
		f.Message = "“" + d.Words + "” (" + d.Risk + ") needs a confirmation for “" + object + "”."
		return nil, f
	}
	fmt.Fprintf(r.ErrOut, "%s: %s on %s, server %s.\n", safe(d.Risk), safe(d.Title), safe(object), safe(r.link.called()))
	if f.Work != "" {
		fmt.Fprintln(r.ErrOut, safe(f.Work))
	}
	if typed {
		s, err := r.line("Type " + object + " to go on:")
		if err != nil || s != object {
			return nil, stopped()
		}
		return &object, nil
	}
	s, err := r.line("Go on? yes or no:")
	if err != nil || !bools[strings.ToLower(s)] {
		return nil, stopped()
	}
	return &object, nil
}

func stopped() error {
	return errors.Join(errNoWord, fault.New(409, "STOPPED", "Nothing was done.", ""))
}

// trial shows what would happen. The server decides with the code that
// decides about real requests, and does nothing.
func (r *run) trial(d *api.Detail, in map[string]any) error {
	var e api.Enough
	if err := r.api.wish(r, "api.enough", map[string]any{"action": d.Name, "input": in}, nil, "", &e); err != nil {
		return err
	}
	if r.programs() {
		err := r.json(map[string]any{"function": d.Name, "risk": d.Risk, "allowed": e.May, "confirm": e.Confirm, "touches": e.Touches, "done": false})
		if err == nil && !e.May {
			return fault.New(403, "NO-PERMISSION", e.Sentence, "")
		}
		return err
	}
	r.say("This would do: %s (%s).", d.Title, d.Risk)
	r.say("Server: %s", r.link.called())
	for _, o := range e.Touches {
		r.say("Touches: %s %s", o.Kind, o.Name)
	}
	if e.Confirm {
		r.say("It asks for a confirmation; a script needs --confirm.")
	}
	r.say("Nothing was done.")
	if !e.May {
		return fault.New(403, "NO-PERMISSION", "It would be refused. "+e.Sentence, "")
	}
	return nil
}

func (r *run) download(d *api.Detail, in map[string]any) (err error) {
	if r.o.to == "" {
		if r.Table {
			return misuse("Add --to FILE.", "The answer is a file.")
		}
		return r.api.down(r, d.Name, in, r.Out)
	}
	f, err := os.CreateTemp(filepath.Dir(r.o.to), ".nova-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := errors.Join(r.api.down(r, d.Name, in, f), f.Close()); err != nil {
		return err
	}
	// An existing file is never replaced.
	if err := os.Link(f.Name(), r.o.to); err != nil {
		if errors.Is(err, os.ErrExist) {
			return misuse("Choose another name.", "%s exists already.", r.o.to)
		}
		if _, serr := os.Lstat(r.o.to); serr == nil {
			return misuse("Choose another name.", "%s exists already.", r.o.to)
		}
		if err := os.Rename(f.Name(), r.o.to); err != nil { // no hard links here
			return err
		}
	}
	r.note("Saved as %s.", r.o.to)
	return nil
}

func (r *run) upload(d *api.Detail, in map[string]any, mark string) error {
	from := r.In
	if r.o.from == "" && r.People {
		return misuse("Add --from FILE.", "This function takes a file.")
	}
	if r.o.from != "" && r.o.from != "-" {
		f, err := os.Open(r.o.from)
		if err != nil {
			return err
		}
		defer f.Close()
		from = f
	}
	raw, err := r.api.up(r, d.Name, in, from, mark)
	if err != nil {
		return err
	}
	return r.follow(raw)
}

type job struct {
	ID      string       `json:"id"`
	State   string       `json:"state"`
	Title   string       `json:"title"`
	Step    string       `json:"step"`
	Done    int64        `json:"done"`
	Total   int64        `json:"total"`
	CanStop *bool        `json:"canStop"`
	Error   *fault.Fault `json:"error"`
}

var over = []string{"succeeded", "failed", "stopped", "interrupted"}

var jobEvery = time.Second

// follow shows an answer. A task that goes on in the background is followed
// for people, and with --wait for programs.
func (r *run) follow(raw json.RawMessage) error {
	var j job
	if !r.o.wait && !r.People {
		return r.show(raw)
	}
	if json.Unmarshal(raw, &j) != nil || j.CanStop == nil || j.ID == "" {
		// Some answers hold the task, or only its number, beside other things.
		var in struct {
			Job json.RawMessage `json:"job"`
		}
		var id string
		if json.Unmarshal(raw, &in) != nil || len(in.Job) == 0 {
			return r.show(raw)
		}
		j = job{}
		if json.Unmarshal(in.Job, &id) == nil && id != "" {
			j = job{ID: id}
		} else if json.Unmarshal(in.Job, &j) != nil || j.CanStop == nil || j.ID == "" {
			return r.show(raw)
		}
	}
	last := ""
	for misses := 0; ; {
		if s := j.Step; s != "" && s != last {
			last = s
			if j.Total > 0 {
				s = fmt.Sprintf("%s (%d%%)", s, j.Done*100/j.Total)
			}
			r.note("  %s", s)
		}
		if slices.Contains(over, j.State) {
			break
		}
		if err := r.pause(jobEvery); err != nil {
			r.note("The task goes on without you: nova call jobs.get %s", j.ID)
			return err
		}
		next, err := r.api.raw(r, "jobs.get", map[string]string{"id": j.ID}, nil, "")
		if err != nil {
			// NOVA may be starting again. A task survives that.
			if f := (*fault.Fault)(nil); misses < 60 && errors.As(err, &f) && f.Code == "NO-ANSWER" {
				misses++
				continue
			}
			return err
		}
		misses, j, raw = 0, job{}, next
		if err := json.Unmarshal(raw, &j); err != nil {
			return err
		}
	}
	if r.programs() {
		if err := r.json(raw); err != nil {
			return err
		}
	}
	if j.State == "succeeded" {
		r.note("Done: %s", j.Title)
		return nil
	}
	if j.Error != nil {
		return j.Error
	}
	return fault.New(409, "TASK", "The task did not succeed: "+j.State+".", "See it with: nova call jobs.get "+j.ID)
}
