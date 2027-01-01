package helpers

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf16"

	"github.com/nova-desktop/nova/internal/worker/edt"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// The protocol has many forms for the same thing. This file turns them into
// the few that the editor uses. Lines and columns count from 0.

type Pos struct {
	Line int `json:"line"`
	Col  int `json:"character"`
}

type Range struct {
	Start Pos `json:"start"`
	End   Pos `json:"end"`
}

func (r Range) edit(text string) edt.Edit {
	return edt.Edit{Line: r.Start.Line, Col: r.Start.Col, EndLine: r.End.Line, EndCol: r.End.Col, Text: text}
}

type textEdit struct {
	Range   *Range `json:"range"`
	Insert  *Range `json:"insert"`
	Replace *Range `json:"replace"`
	NewText string `json:"newText"`
}

func (e textEdit) at() *Range {
	if e.Range != nil {
		return e.Range
	}
	return e.Insert
}

// Item is one proposal while typing.
type Item struct {
	Label  string     `json:"label"`
	Kind   int        `json:"kind,omitempty"` // as in the protocol
	Detail string     `json:"detail,omitempty"`
	Insert string     `json:"insert,omitempty"`
	Snip   bool       `json:"snippet,omitempty"`
	Sort   string     `json:"sort,omitempty"`
	Filter string     `json:"filter,omitempty"`
	Edit   *edt.Edit  `json:"edit,omitempty"`
	More   []edt.Edit `json:"more,omitempty"`
	Old    bool       `json:"old,omitempty"` // deprecated
	// N is the number for the question for details.
	N    int    `json:"n"`
	Docs string `json:"docs,omitempty"` // Markdown
}

type rawItem struct {
	Label        string `json:"label"`
	LabelDetails struct {
		Detail      string `json:"detail"`
		Description string `json:"description"`
	} `json:"labelDetails"`
	Kind   int             `json:"kind"`
	Detail string          `json:"detail"`
	Docs   json.RawMessage `json:"documentation"`
	Sort   string          `json:"sortText"`
	Filter string          `json:"filterText"`
	Insert string          `json:"insertText"`
	Format int             `json:"insertTextFormat"`
	Edit   *textEdit       `json:"textEdit"`
	More   []textEdit      `json:"additionalTextEdits"`
	Tags   []int           `json:"tags"`
	Old    bool            `json:"deprecated"`
}

func (r rawItem) item(n int) Item {
	out := Item{Label: short(r.Label, 300), Kind: r.Kind, Detail: short(r.Detail, 1000), Insert: r.Insert, Snip: r.Format == 2, Sort: r.Sort, Filter: r.Filter, N: n, Docs: markdown(r.Docs), Old: r.Old || slices.Contains(r.Tags, 1)}
	if out.Detail == "" {
		out.Detail = short(strings.TrimSpace(r.LabelDetails.Detail+" "+r.LabelDetails.Description), 300)
	}
	if r.Edit != nil && r.Edit.at() != nil {
		e := r.Edit.at().edit(r.Edit.NewText)
		out.Edit = &e
	}
	for _, e := range r.More {
		if e.Range != nil {
			out.More = append(out.More, e.Range.edit(e.NewText))
		}
	}
	return out
}

func short(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}

// markdown reads text, {kind, value}, {language, value} or a list of them.
func markdown(b json.RawMessage) string {
	if len(b) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(b, &s) == nil {
		return short(s, 20_000)
	}
	var l []json.RawMessage
	if json.Unmarshal(b, &l) == nil {
		out := []string{}
		for _, x := range l {
			if t := markdown(x); t != "" {
				out = append(out, t)
			}
		}
		return short(strings.Join(out, "\n\n"), 20_000)
	}
	var m struct{ Kind, Language, Value string }
	if json.Unmarshal(b, &m) != nil {
		return ""
	}
	if m.Language != "" {
		return short("```"+m.Language+"\n"+m.Value+"\n```", 20_000)
	}
	return short(m.Value, 20_000)
}

type location struct {
	URI       string `json:"uri"`
	Range     Range  `json:"range"`
	TargetURI string `json:"targetUri"`
	Target    *Range `json:"targetSelectionRange"`
}

// locations reads one place, a list of places or a list of links.
func locations(b json.RawMessage) (out []location) {
	if json.Unmarshal(b, &out) != nil {
		var one location
		if json.Unmarshal(b, &one) != nil {
			return nil
		}
		out = []location{one}
	}
	for i := range out {
		if out[i].TargetURI != "" {
			out[i].URI = out[i].TargetURI
			if out[i].Target != nil {
				out[i].Range = *out[i].Target
			}
		}
	}
	return slices.DeleteFunc(out, func(l location) bool { return l.URI == "" })
}

func uriOf(path string) string { return (&url.URL{Scheme: "file", Path: path}).String() }

func pathOf(uri string) string {
	u, err := url.Parse(uri)
	if err != nil || u.Scheme != "file" || u.Host != "" || !filepath.IsAbs(u.Path) || strings.ContainsRune(u.Path, 0) {
		return ""
	}
	return filepath.Clean(u.Path)
}

type workspaceEdit struct {
	Changes   map[string][]textEdit `json:"changes"`
	Documents []struct {
		Kind     string `json:"kind"` // create, rename, delete
		Document struct {
			URI string `json:"uri"`
		} `json:"textDocument"`
		Edits []textEdit `json:"edits"`
	} `json:"documentChanges"`
}

// byPath returns the changes for each file. ok is false if the helper wants
// something else than changing text.
func (w workspaceEdit) byPath() (out map[string][]edt.Edit, ok bool) {
	out = map[string][]edt.Edit{}
	add := func(uri string, l []textEdit) {
		p := pathOf(uri)
		if p == "" {
			ok = false
			return
		}
		for _, e := range l {
			if e.Range == nil {
				ok = false
				return
			}
			out[p] = append(out[p], e.Range.edit(e.NewText))
		}
	}
	ok = true
	for u, l := range w.Changes {
		add(u, l)
	}
	if w.Changes == nil {
		for _, d := range w.Documents {
			if d.Kind != "" {
				return out, false
			}
			add(d.Document.URI, d.Edits)
		}
	}
	return out, ok
}

// part returns the text of a range within one line, or "" if there is none.
func part(lines []string, e edt.Edit) string {
	if e.Line != e.EndLine || e.Line < 0 || e.Line >= len(lines) {
		return ""
	}
	u := utf16.Encode([]rune(lines[e.Line]))
	if e.Col < 0 || e.EndCol > len(u) || e.Col > e.EndCol {
		return ""
	}
	return string(utf16.Decode(u[e.Col:e.EndCol]))
}

func splitLines(s string) []string {
	return strings.Split(strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n"), "\n")
}

// relative is the path below the project, or "" if it lies outside.
func relative(root, path string) safefs.Name {
	r, ok := strings.CutPrefix(path, strings.TrimSuffix(root, "/")+"/")
	if !ok {
		return ""
	}
	return safefs.Name(r)
}

var heavy = []string{"node_modules", "vendor", "venv", ".venv", "site-packages", "target", "dist", "build"}

func dependency(rel safefs.Name) bool {
	for p := range strings.SplitSeq(string(rel), "/") {
		if slices.Contains(heavy, p) {
			return true
		}
	}
	return rel == ""
}
