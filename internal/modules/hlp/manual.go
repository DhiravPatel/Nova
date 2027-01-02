package hlp

import (
	"embed"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"
)

// The manual is part of the program, so it always fits the version that is
// installed (HLP-R2) and needs no internet. Its form is a small part of
// Markdown:
//
//	## Heading            ? A question whose answer is the next paragraph
//	- point               1. step
//	**Label**             a word that stands on the screen like this
//	`text`                a command or a value
//	[words](app:files?path=/srv)   opens an application
//	[words](do:files/new)          runs a command of an application
//	[words](setting:fil.hidden-files), (error:FIL-08-E1), (article:roles)
//	{value:fil.trash-keeping-time} the present value of a setting
//	{keys:search}                  the present shortcut of this person
//
// The tests compare every one of these with the product.

//go:embed manual data
var files embed.FS

// Article is one page of the manual.
type Article struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// App is the application that the article belongs to.
	App    string `json:"app,omitempty"`
	Module string `json:"module,omitempty"`
	// View names the view in which everything of it can be seen, if it is not
	// the calm one.
	View   string  `json:"view,omitempty"`
	Blocks []Block `json:"blocks"`

	words string
}

// Block is a part of an article.
type Block struct {
	Kind  string   `json:"kind"` // text, heading, question, points, steps
	Parts []Span   `json:"parts,omitempty"`
	Items [][]Span `json:"items,omitempty"`
}

// Span is a piece of text in one form.
type Span struct {
	Kind string `json:"kind"` // text, label, code, link, value, keys
	Text string `json:"text"`
	To   string `json:"to,omitempty"`
}

var span = regexp.MustCompile("\\*\\*([^*]+)\\*\\*|`([^`]+)`|\\[([^\\]]+)\\]\\(([a-z]+:[^)\\s]+)\\)|\\{(value|keys):([a-zA-Z0-9.-]+)\\}")

func spans(s string) []Span {
	out := []Span{}
	at := 0
	text := func(t string) {
		if t != "" {
			out = append(out, Span{Kind: "text", Text: t})
		}
	}
	for _, m := range span.FindAllStringSubmatchIndex(s, -1) {
		text(s[at:m[0]])
		g := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return s[m[2*i]:m[2*i+1]]
		}
		switch {
		case m[2] >= 0:
			out = append(out, Span{Kind: "label", Text: g(1)})
		case m[4] >= 0:
			out = append(out, Span{Kind: "code", Text: g(2)})
		case m[6] >= 0:
			out = append(out, Span{Kind: "link", Text: g(3), To: g(4)})
		default:
			out = append(out, Span{Kind: g(5), Text: g(6)})
		}
		at = m[1]
	}
	text(s[at:])
	return out
}

var step = regexp.MustCompile(`^\d+\. `)

func parse(name, src string) (*Article, error) {
	head, body, ok := strings.Cut(src, "\n\n")
	if !ok {
		return nil, fmt.Errorf("%s: no text", name)
	}
	a := &Article{Blocks: []Block{}}
	for l := range strings.Lines(head) {
		k, v, _ := strings.Cut(strings.TrimSpace(l), ": ")
		switch k {
		case "title":
			a.Title = v
		case "app":
			a.App = v
		case "module":
			a.Module = v
		case "view":
			a.View = v
		case "words":
			a.words = v
		default:
			return nil, fmt.Errorf("%s: unknown line %q", name, l)
		}
	}
	a.ID = name
	if a.Title == "" {
		return nil, fmt.Errorf("%s: no title", name)
	}
	for p := range strings.SplitSeq(strings.TrimSpace(body), "\n\n") {
		p = strings.TrimSpace(p)
		switch {
		case p == "":
		case strings.HasPrefix(p, "## "):
			a.Blocks = append(a.Blocks, Block{Kind: "heading", Parts: spans(p[3:])})
		case strings.HasPrefix(p, "? "):
			a.Blocks = append(a.Blocks, Block{Kind: "question", Parts: spans(p[2:])})
		case strings.HasPrefix(p, "- "), step.MatchString(p):
			b := Block{Kind: "points", Items: [][]Span{}}
			if p[0] != '-' {
				b.Kind = "steps"
			}
			for l := range strings.Lines(p) {
				l = strings.TrimSpace(l)
				if b.Kind == "steps" {
					l = step.ReplaceAllString(l, "")
				} else {
					l = strings.TrimPrefix(l, "- ")
				}
				b.Items = append(b.Items, spans(l))
			}
			a.Blocks = append(a.Blocks, b)
		default:
			a.Blocks = append(a.Blocks, Block{Kind: "text", Parts: spans(strings.ReplaceAll(p, "\n", " "))})
		}
	}
	return a, nil
}

// flat is the text as people read it, for the search. The value of a setting
// depends on who asks, so its place stays marked until then.
func flat(l []Span) string {
	var b strings.Builder
	for _, s := range l {
		switch s.Kind {
		case "value":
			b.WriteString("{value:" + s.Text + "}")
		case "keys":
			b.WriteString("the shortcut")
		default:
			b.WriteString(s.Text)
		}
	}
	return b.String()
}

func articles() (map[string]*Article, error) {
	out := map[string]*Article{}
	err := fs.WalkDir(files, "manual", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := files.ReadFile(p)
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(d.Name(), ".md")
		a, err := parse(name, string(b))
		if err != nil {
			return err
		}
		if out[name] != nil {
			return fmt.Errorf("two articles are called %s", name)
		}
		out[name] = a
		return nil
	})
	return out, err
}

// rows reads a list with one thing in each line and its parts between bars. A
// bar that belongs to the text is written \|.
func rows(name string, least int) ([][]string, error) {
	b, err := files.ReadFile("data/" + name)
	if err != nil {
		return nil, err
	}
	out := [][]string{}
	for l := range strings.Lines(string(b)) {
		l = strings.TrimRight(l, "\n")
		if l == "" || l[0] == '#' {
			continue
		}
		p := strings.Split(l, " | ")
		if len(p) == 1 || least == 0 {
			out = append(out, p)
			continue
		}
		for i := range p {
			p[i] = strings.TrimSpace(strings.ReplaceAll(strings.TrimSuffix(p[i], " |"), `\|`, "|"))
		}
		if len(p) < least {
			return nil, fmt.Errorf("%s: %q has %d parts", name, l, len(p))
		}
		out = append(out, p)
	}
	return out, nil
}

func sorted(m map[string]*Article) []*Article {
	out := make([]*Article, 0, len(m))
	for _, a := range m {
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b *Article) int { return strings.Compare(a.Title, b.Title) })
	return out
}
