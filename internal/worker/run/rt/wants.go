package rt

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Want is what one file of a project says about a version.
type Want struct {
	Lang string `json:"lang"`
	File string `json:"file"`
	Text string `json:"text"`
}

const fileMax = 1 << 20

// ReadFile reads a small ordinary file of a folder, never through a link.
func ReadFile(d *safefs.Dir, n safefs.Name, limit int64) ([]byte, error) {
	f, st, err := d.OpenFile(n)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if st.Size > limit {
		return nil, fs.ErrInvalid
	}
	return io.ReadAll(io.LimitReader(f, limit))
}

// simple files hold nothing but the version; NOVA may write them.
var simple = map[string][]string{"node": {".nvmrc", ".node-version"}, "python": {".python-version"}}

// Wants reads the version files of a project. For each language the first one
// decides.
func Wants(d *safefs.Dir) []Want {
	var out []Want
	text := func(n string) string {
		b, err := ReadFile(d, safefs.Name(n), fileMax)
		if err != nil {
			return ""
		}
		return string(b)
	}
	first := func(s string) string {
		for l := range strings.Lines(s) {
			l, _, _ = strings.Cut(l, "#")
			if l = strings.TrimSpace(l); l != "" {
				return l
			}
		}
		return ""
	}
	add := func(lang, file, v string) {
		if v = strings.TrimSpace(v); v != "" && len(v) <= 200 && !strings.ContainsAny(v, "\n\r\x00") {
			out = append(out, Want{lang, file, v})
		}
	}
	tools := map[string]string{}
	s := bufio.NewScanner(strings.NewReader(text(".tool-versions")))
	for s.Scan() {
		if f := strings.Fields(s.Text()); len(f) > 1 {
			tools[f[0]] = f[1]
		}
	}
	for _, lang := range []string{"node", "python"} {
		for _, n := range simple[lang] {
			add(lang, n, first(text(n)))
		}
	}
	add("node", ".tool-versions", tools["nodejs"])
	add("python", ".tool-versions", tools["python"])
	var p struct {
		Engines struct {
			Node string `json:"node"`
		} `json:"engines"`
	}
	if json.Unmarshal([]byte(text("package.json")), &p) == nil {
		add("node", "package.json", p.Engines.Node)
	}
	if v := first(text("runtime.txt")); strings.HasPrefix(v, "python-") {
		add("python", "runtime.txt", strings.TrimPrefix(v, "python-"))
	}
	add("python", "pyproject.toml", tomlValue(text("pyproject.toml"), "project", "requires-python"))
	return out
}

// tomlValue finds one plain text value in one section. It is no reader of
// TOML; what it does not understand it leaves out.
func tomlValue(s, section, key string) string {
	in := false
	for l := range strings.Lines(s) {
		l = strings.TrimSpace(l)
		if strings.HasPrefix(l, "[") {
			in = l == "["+section+"]"
			continue
		}
		k, v, ok := strings.Cut(l, "=")
		if !in || !ok || strings.TrimSpace(k) != key {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) > 1 && (v[0] == '"' || v[0] == '\'') {
			if i := strings.IndexByte(v[1:], v[0]); i >= 0 {
				return v[1 : 1+i]
			}
		}
	}
	return ""
}

// SetWant writes a version into the file that the community of the language
// uses. Files of the same kind that exist already are aligned. It returns the
// files and what they held before.
func SetWant(d *safefs.Dir, lang, version string) (before []Want, err error) {
	names := simple[lang]
	if names == nil {
		return nil, errors.New("no version file for " + lang)
	}
	wrote := false
	for i, n := range names {
		old, err := ReadFile(d, safefs.Name(n), fileMax)
		if errors.Is(err, fs.ErrNotExist) {
			if i != len(names)-1 && exists(d, names[i+1:]) || wrote {
				continue
			}
		} else if err != nil {
			return before, err
		}
		if version == "" { // back to no file
			if err == nil {
				if err := d.Unlink(safefs.Name(n)); err != nil {
					return before, err
				}
				before = append(before, Want{lang, n, strings.TrimSpace(string(old))})
			}
			continue
		}
		if _, err := d.WriteFile(safefs.Name(n), strings.NewReader(version+"\n"), safefs.WriteOptions{}); err != nil {
			return before, err
		}
		before = append(before, Want{lang, n, strings.TrimSpace(string(old))})
		wrote = true
	}
	return before, nil
}

// Restore puts back what SetWant has returned, if the files still hold the
// version that was written.
func Restore(d *safefs.Dir, lang, version string, before []Want) error {
	for _, w := range before {
		if !slices.Contains(simple[lang], w.File) || strings.ContainsAny(w.Text, "\r\n") {
			return safefs.ErrChanged
		}
		b, err := ReadFile(d, safefs.Name(w.File), fileMax)
		if err != nil || strings.TrimSpace(string(b)) != version {
			return safefs.ErrChanged
		}
	}
	for _, w := range before {
		var err error
		if w.Text == "" {
			err = d.Unlink(safefs.Name(w.File))
		} else {
			_, err = d.WriteFile(safefs.Name(w.File), strings.NewReader(w.Text+"\n"), safefs.WriteOptions{})
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func exists(d *safefs.Dir, names []string) bool {
	for _, n := range names {
		if _, err := d.Lstat(safefs.Name(n)); err == nil {
			return true
		}
	}
	return false
}
