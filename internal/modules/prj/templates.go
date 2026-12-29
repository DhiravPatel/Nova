package prj

import (
	"embed"
	"encoding/json"
	"html"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/prj"
)

//go:embed all:templates
var gallery embed.FS

// Question is asked before a template is used.
type Question struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Start string `json:"start"`
}

// Template is data: files with blanks and parts. It has no commands of its own
// beside the start line of its parts, which are shown.
type Template struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
	Stack   struct {
		Language  string `json:"language"`
		Framework string `json:"framework"`
	} `json:"stack"`
	MemoryMB int `json:"memoryMB"`
	BuildMB  int `json:"buildMB"`
	Seconds  int `json:"seconds"`
	Runtime  *struct {
		Lang  string `json:"lang"`
		Range string `json:"range"`
	} `json:"runtime,omitempty"`
	Questions    []Question  `json:"questions"`
	Dependencies []string    `json:"dependencies"`
	Parts        []prj.Part  `json:"parts"`
	Contains     []string    `json:"contains"`
	Files        []SeenFile  `json:"files,omitempty"`
	files        []plainFile // with their blanks
}

type SeenFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type plainFile struct{ path, text string }

// Names that begin with a dot are stored without it, so that no tool of this
// repository takes them for its own.
var dotted = map[string]string{"gitignore": ".gitignore", "dockerignore": ".dockerignore", "env.example": ".env.example", "python-version": ".python-version"}

var order = []string{"static", "node-service", "react", "nextjs", "python-service", "empty"}

func loadTemplates() ([]Template, error) {
	out := []Template{}
	for _, id := range order {
		b, err := gallery.ReadFile("templates/" + id + "/template.json")
		if err != nil {
			return nil, err
		}
		var t Template
		if err := json.Unmarshal(b, &t); err != nil {
			return nil, err
		}
		if t.Dependencies == nil {
			t.Dependencies = []string{}
		}
		root := "templates/" + id + "/files"
		err = fs.WalkDir(gallery, root, func(p string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			b, err := gallery.ReadFile(p)
			rel := strings.TrimPrefix(p, root+"/")
			if n := dotted[path.Base(rel)]; n != "" {
				rel = path.Join(path.Dir(rel), n)
			}
			t.files = append(t.files, plainFile{rel, string(b)})
			return err
		})
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

func (m *Module) template(id string) (Template, error) {
	i := slices.IndexFunc(m.gallery, func(t Template) bool { return t.ID == id })
	if i < 0 {
		return Template{}, fault.Invalid("template", "Choose a template from the gallery.")
	}
	return m.gallery[i], nil
}

var blankRule = regexp.MustCompile(`\{\{([a-z]+)(?:\|(html|json))?\}\}`)

// fill puts the answers into the blanks. Each blank says into what kind of
// text it goes, so an answer never becomes a part of the program.
func (t Template) fill(name string, answers map[string]string) ([]prj.NewFile, map[string]string, error) {
	values := map[string]string{"name": strings.ToLower(name)}
	for _, q := range t.Questions {
		v := strings.TrimSpace(answers[q.ID])
		if v == "" {
			v = strings.ReplaceAll(q.Start, "{name}", name)
		}
		if len(v) > 100 || strings.ContainsFunc(v, func(r rune) bool {
			return r < ' ' || r == 0x7f || r >= 0x202a && r <= 0x202e || r >= 0x2066 && r <= 0x2069
		}) {
			return nil, nil, fault.Invalid("answers", "“"+q.Label+"” takes one line with up to 100 characters.")
		}
		values[q.ID] = v
	}
	for id := range answers {
		if values[id] == "" || id == "name" {
			return nil, nil, fault.Invalid("answers", "This template does not ask that.")
		}
	}
	out := []prj.NewFile{}
	for _, f := range t.files {
		out = append(out, prj.NewFile{Path: f.path, Content: blankRule.ReplaceAllStringFunc(f.text, func(s string) string {
			x := blankRule.FindStringSubmatch(s)
			v, ok := values[x[1]]
			if !ok {
				return s
			}
			switch x[2] {
			case "html":
				return html.EscapeString(v)
			case "json":
				b, _ := json.Marshal(v)
				return string(b[1 : len(b)-1])
			}
			return v
		})})
	}
	return out, values, nil
}
