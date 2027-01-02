package hlp_test

import (
	"encoding/json"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/core/coretest"
	"github.com/nova-desktop/nova/internal/modules"
	"github.com/nova-desktop/nova/internal/modules/hlp"
)

// Help has to be true (HLP-R2). These tests compare everything that it names
// with the product: applications, their commands and labels, settings, errors,
// actions with their fields, and commands of the console.

const (
	root = "../../.."
	web  = root + "/web/src"
)

// app is what index.ts of an application says about it.
type app struct {
	module   string
	commands []string
	labels   map[string]bool
}

func texts(t *testing.T, files ...string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			out[v] = true
		case map[string]any:
			for _, x := range v {
				walk(x)
			}
		}
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var v any
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(f, err)
		}
		walk(v)
	}
	return out
}

var (
	module  = regexp.MustCompile(`module: '([A-Z]{3})'`)
	command = regexp.MustCompile(`\{ id: '([a-z0-9-]+)', title: 'app\.command\.`)
)

func apps(t *testing.T) map[string]app {
	t.Helper()
	out := map[string]app{}
	dirs, err := filepath.Glob(web + "/apps/*/index.ts")
	if err != nil || len(dirs) < 30 {
		t.Fatalf("%v, %d applications", err, len(dirs))
	}
	for _, f := range dirs {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		a := app{labels: texts(t, filepath.Dir(f)+"/en.json")}
		if m := module.FindSubmatch(b); m != nil {
			a.module = string(m[1])
		}
		for _, m := range command.FindAllSubmatch(b, -1) {
			a.commands = append(a.commands, string(m[1]))
		}
		out[filepath.Base(filepath.Dir(f))] = a
	}
	return out
}

var (
	said  = regexp.MustCompile(`(?i)\b(simply|just|please wait|oops|obviously|easily)\b`)
	nova  = regexp.MustCompile(`^(?:sudo )?nova ([a-z-]+)((?: --[a-z-]+)*)$`)
	entry = regexp.MustCompile(`add\("([a-z-]+)", Command`)
)

func TestTheManualIsTrue(t *testing.T) {
	k := coretest.New(t, func(k *core.Kernel) error {
		people := k.IDs // the test decides who asks, not IAM
		err := modules.Register(k)
		k.IDs = people
		return err
	})
	all := apps(t)
	lib, err := hlp.Load()
	if err != nil {
		t.Fatal(err)
	}
	list, err := hlp.Articles()
	if err != nil {
		t.Fatal(err)
	}
	common := texts(t, web+"/i18n/en.json", web+"/shell/en.json", web+"/apps/help/en.json")
	for _, r := range catalog.Roles {
		common[r] = true
	}
	settings := map[string]bool{}
	for _, d := range k.Settings.Defs() {
		settings[d.Key] = true
	}
	console := map[string]string{} // command: its source
	files, _ := filepath.Glob(root + "/internal/ctl/*.go")
	for _, f := range files {
		b, _ := os.ReadFile(f)
		for _, m := range entry.FindAllStringSubmatch(string(b), -1) {
			console[m[1]] = string(b)
		}
	}
	keys, err := os.ReadFile(web + "/shell/keymap.ts")
	if err != nil {
		t.Fatal(err)
	}

	covered := map[string]bool{}
	for id, a := range list {
		if a.App != "" {
			x, ok := all[a.App]
			if !ok {
				t.Errorf("%s: there is no application %s", id, a.App)
			} else if id == a.App {
				covered[id] = true
				if x.module != a.Module {
					t.Errorf("%s belongs to %s and not to %s", id, x.module, a.Module)
				}
			}
		}
		// Words on the screen may stand in the application itself, or in one to
		// which the same article leads.
		near := []map[string]bool{common, all[a.App].labels}
		spans := []hlp.Span{}
		asked := 0
		for i, b := range a.Blocks {
			spans = append(spans, b.Parts...)
			for _, l := range b.Items {
				spans = append(spans, l...)
			}
			if b.Kind == "question" {
				if asked++; i+1 == len(a.Blocks) || a.Blocks[i+1].Kind != "text" {
					t.Errorf("%s: a question has no answer", id)
				}
				if q := b.Parts[len(b.Parts)-1].Text; !strings.ContainsAny(q, "?") {
					t.Errorf("%s: %q is no question", id, q)
				}
			}
		}
		if asked == 0 || asked > 7 && id != "glossary" {
			t.Errorf("%s answers %d questions", id, asked)
		}
		for _, s := range spans {
			if kind, to, _ := strings.Cut(s.To, ":"); s.Kind == "link" && (kind == "app" || kind == "do") {
				name, _, _ := strings.Cut(strings.NewReplacer("?", "/").Replace(to), "/")
				near = append(near, all[name].labels)
			}
		}
		for _, s := range spans {
			if w := said.FindString(s.Text); w != "" {
				t.Errorf("%s says %q", id, w)
			}
			switch s.Kind {
			case "text":
				if strings.ContainsAny(s.Text, "*`{}[]") {
					t.Errorf("%s: a mark is left over in %q", id, s.Text)
				}
			case "label":
				if !slices.ContainsFunc(near, func(m map[string]bool) bool { return m[s.Text] }) {
					t.Errorf("%s: nothing on the screen is called %q", id, s.Text)
				}
			case "value":
				if !settings[s.Text] {
					t.Errorf("%s: there is no setting %s", id, s.Text)
				}
			case "keys":
				if !regexp.MustCompile(`\b` + s.Text + `: '`).Match(keys) {
					t.Errorf("%s: there is no shortcut %s", id, s.Text)
				}
			case "code":
				if regexp.MustCompile(`^[A-Z]{3}-\d\d-E\d+$`).MatchString(s.Text) && !lib.Has(s.Text) {
					t.Errorf("%s: there is no error %s", id, s.Text)
				}
				if !strings.Contains(s.Text, "nova") {
					continue
				}
				m := nova.FindStringSubmatch(s.Text)
				if m == nil || console[m[1]] == "" {
					t.Errorf("%s: the console does not know %q", id, s.Text)
					continue
				}
				for f := range strings.FieldsSeq(m[2]) {
					if !strings.Contains(console[m[1]], `"`+f[2:]+`"`) {
						t.Errorf("%s: %q has no %s", id, s.Text, f)
					}
				}
			case "link":
				kind, to, _ := strings.Cut(s.To, ":")
				ok := false
				switch kind {
				case "app":
					_, ok = all[strings.SplitN(to, "?", 2)[0]]
				case "do":
					name, c, _ := strings.Cut(to, "/")
					ok = slices.Contains(all[name].commands, c)
				case "article":
					ok = list[to] != nil
				case "setting":
					ok = settings[to]
				case "error":
					ok = lib.Has(to)
				}
				if !ok {
					t.Errorf("%s: %q leads nowhere", id, s.To)
				}
			}
		}
	}
	for id := range all {
		if !covered[id] {
			t.Errorf("the application %s has no article", id)
		}
	}

	// With the values of an ordinary server every sentence still reads well.
	if testing.Verbose() {
		o := k.As("Owner")
		for _, id := range slices.Sorted(maps.Keys(list)) {
			var a hlp.Article
			o.Do("hlp.article", map[string]string{"id": id}, "", &a)
			for _, b := range a.Blocks {
				for _, l := range append([][]hlp.Span{b.Parts}, b.Items...) {
					text, has := "", false
					for _, s := range l {
						text += s.Text
						has = has || s.Kind == "value"
					}
					if has {
						t.Logf("%s: %s", id, text)
					}
				}
			}
		}
	}
}

func TestExplanationsNameWhatExists(t *testing.T) {
	all := apps(t)
	lib, err := hlp.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range lib.Apps() {
		if _, ok := all[a]; !ok {
			t.Errorf("an explanation leads to %s, which does not exist", a)
		}
	}
	for _, s := range lib.Texts() {
		if w := said.FindString(s); w != "" {
			t.Errorf("%q says %q", s, w)
		}
	}
	news, err := hlp.LoadNews()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range news {
		name, _, _ := strings.Cut(p.Open, "?")
		if _, ok := all[name]; p.Open != "" && !ok {
			t.Errorf("news lead to %s, which does not exist", p.Open)
		}
		if _, ok := catalog.Permissions[p.Permission]; p.Permission != "" && !ok {
			t.Errorf("news need %s, which does not exist", p.Permission)
		}
	}
}

// Every command behind a click belongs to an action, and reads only fields
// that this action really has (HLP-01).
func TestCommandsBelongToActions(t *testing.T) {
	k := coretest.New(t, modules.Register)
	feature := map[string]string{}
	for _, a := range k.Actions() {
		feature[a.Name] = a.Feature
	}
	inputs := k.Inputs()
	for name := range hlp.Commands {
		if feature[name] == "" {
			t.Errorf("there is no action %s", name)
			continue
		}
		fields := map[string]bool{}
		collect(inputs[name], "", fields, 0)
		read := map[string]bool{}
		for _, on := range []bool{true, false} {
			for _, word := range []string{"x", "", "podman", "docker"} {
				b, err := json.Marshal(sample(inputs[name], on, word, 0))
				if err != nil {
					t.Fatal(name, err)
				}
				if _, err := hlp.Build(hlp.CommandIn{Action: name, Input: b}, feature[name], read); err != nil {
					t.Errorf("%s: %v", name, err)
				}
			}
		}
		for f := range read {
			if !fields[f] {
				t.Errorf("%s has no field %s, only %v", name, f, slices.Sorted(maps.Keys(fields)))
			}
		}
	}
}

func collect(t reflect.Type, at string, out map[string]bool, deep int) {
	for t != nil && (t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice && t.Elem().Kind() != reflect.Uint8) {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct || deep > 5 {
		return
	}
	for i := range t.NumField() {
		f := t.Field(i)
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if f.Anonymous && name == "" {
			collect(f.Type, at, out, deep+1)
			continue
		}
		if !f.IsExported() || name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		out[at+name] = true
		collect(f.Type, at+name+".", out, deep+1)
	}
}

func sample(t reflect.Type, on bool, word string, deep int) any {
	if t == nil || deep > 5 {
		return nil
	}
	switch t.Kind() {
	case reflect.Pointer:
		return sample(t.Elem(), on, word, deep)
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return word
		}
		return []any{sample(t.Elem(), on, word, deep+1)}
	case reflect.Struct:
		out := map[string]any{}
		for i := range t.NumField() {
			f := t.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if f.Anonymous && name == "" {
				if m, ok := sample(f.Type, on, word, deep+1).(map[string]any); ok {
					maps.Copy(out, m)
				}
				continue
			}
			if f.IsExported() && name != "-" {
				if name == "" {
					name = f.Name
				}
				out[name] = sample(f.Type, on, word, deep+1)
			}
		}
		return out
	case reflect.Bool:
		return on
	case reflect.String:
		return word
	case reflect.Int, reflect.Int64, reflect.Float64, reflect.Int32, reflect.Uint32:
		if on {
			return 3
		}
		return 0
	}
	return nil
}

// The whole manual has to fit into 20 MB (HLP-05).
func TestTheManualIsSmall(t *testing.T) {
	size := int64(0)
	for _, d := range []string{"manual", "data"} {
		if err := filepath.WalkDir(d, func(p string, e fs.DirEntry, err error) error {
			if err == nil && !e.IsDir() {
				i, _ := e.Info()
				size += i.Size()
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if size > 20<<20 {
		t.Errorf("%d MB", size>>20)
	}
	if out, err := exec.Command("grep", "-rlE", `https?://`, "manual").Output(); err == nil {
		t.Errorf("an article needs the internet: %s", out)
	}
}

// The explanation of a window lies beside its application (HLP-02). That its
// parts exist on the screen is checked in web/src/shell/help.test.tsx.
func TestEveryWindowIsExplained(t *testing.T) {
	all := apps(t)
	list, err := hlp.Articles()
	if err != nil {
		t.Fatal(err)
	}
	for id := range all {
		b, err := os.ReadFile(web + "/apps/" + id + "/help.json")
		if err != nil {
			t.Errorf("the window %s is not explained", id)
			continue
		}
		var e struct {
			Intro   string
			Parts   []struct{ At, Text string }
			Words   []struct{ Word, Text string }
			Tasks   []struct{ Text, To string }
			Article string
		}
		if err := json.Unmarshal(b, &e); err != nil {
			t.Errorf("%s: %v", id, err)
			continue
		}
		if e.Intro == "" || len(e.Parts) == 0 || len(e.Parts) > 7 || len(e.Tasks) != 3 {
			t.Errorf("%s: %d parts and %d tasks", id, len(e.Parts), len(e.Tasks))
		}
		if list[e.Article] == nil {
			t.Errorf("%s: there is no article %s", id, e.Article)
		}
		if w := said.Find(b); w != nil {
			t.Errorf("%s says %q", id, w)
		}
		for _, x := range e.Tasks {
			kind, to, _ := strings.Cut(x.To, ":")
			name, c, has := strings.Cut(to, "/")
			ok := kind == "article" && list[to] != nil || kind == "app" && all[name].module != "" || kind == "do" && has && slices.Contains(all[name].commands, c)
			if !ok {
				t.Errorf("%s: %q leads nowhere", id, x.To)
			}
		}
	}
}
