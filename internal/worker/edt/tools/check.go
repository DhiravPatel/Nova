package tools

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/worker/edt/guest"
	"github.com/nova-desktop/nova/internal/worker/edt/trouble"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

type CheckIn struct {
	Dir safefs.Name `json:"dir"`
	// Path is one file of the project, or "" for the whole project.
	Path string   `json:"path,omitempty"`
	Bins []string `json:"bins,omitempty"`
}

// Fix is what a checker proposes. Lines and columns count from 0.
type Fix struct {
	Line    int    `json:"line"`
	Col     int    `json:"col"`
	EndLine int    `json:"endLine"`
	EndCol  int    `json:"endCol"`
	Text    string `json:"text"`
}

type Problem struct {
	trouble.Problem
	Fix []Fix `json:"fix,omitempty"`
}

type CheckOut struct {
	Problems []Problem `json:"problems"`
	// Ran are the tools that have looked, Missing those that the project
	// wants and does not have, Failed those that could not do their work.
	Ran     []string `json:"ran"`
	Missing []string `json:"missing"`
	Failed  []Failed `json:"failed"`
	Partial bool     `json:"partial,omitempty"`
}

type Failed struct {
	Tool string `json:"tool"`
	Said string `json:"said"`
}

const problemsMax = 2000

type checker struct {
	name    string
	program string
	args    []string
	// dir is the folder in which it runs, if not the root.
	dir string
	// read turns the output into problems. false: the tool has failed.
	read func(r guest.Result) ([]Problem, bool)
}

// checkers lists the tools that the project has chosen.
func (p place) checkers(rel string) (out []checker) {
	e := ext(rel)
	if rel == "" || slices.Contains(scripts, e) {
		dep, key := p.asks("eslint", "eslintConfig")
		at := p.named(configs("eslint", ".eslintrc", ".eslintrc.js", ".eslintrc.cjs", ".eslintrc.json", ".eslintrc.yml", ".eslintrc.yaml")...)
		if at != "" || key && dep {
			dir := p.root
			if at != "" {
				dir = filepath.Dir(at)
			}
			what := "."
			if rel != "" {
				what, _ = filepath.Rel(dir, filepath.Join(p.root, rel))
			}
			out = append(out, checker{"eslint", p.program("eslint"), []string{"--format", "json", "--no-color", "--", what}, dir, func(r guest.Result) ([]Problem, bool) { return p.eslint(r.Out) }})
		}
		if at := p.named("tsconfig.json"); at != "" && rel == "" {
			out = append(out, checker{"typescript", p.program("tsc"), []string{"--noEmit", "--pretty", "false", "--incremental", "false"}, filepath.Dir(at), p.plain("typescript", filepath.Dir(at))})
		}
	}
	if (rel == "" || e == "py") && (p.named("ruff.toml", ".ruff.toml") != "" || p.section("[tool.ruff")) {
		what := "."
		if rel != "" {
			what = "./" + rel
		}
		out = append(out, checker{"ruff", p.program("ruff", "/usr/bin/ruff", "/usr/local/bin/ruff"), []string{"check", "--no-cache", "--output-format", "json", "--", what}, "", func(r guest.Result) ([]Problem, bool) { return p.ruff(r.Out) }})
	}
	if at := p.named("go.mod"); at != "" && rel == "" {
		dir := filepath.Dir(at)
		out = append(out, checker{"go vet", p.program("go", "/usr/local/go/bin/go", "/usr/bin/go", "/opt/homebrew/bin/go"), []string{"vet", "./..."}, dir, p.plain("go vet", dir)})
	}
	return out
}

func (p place) plain(source, dir string) func(guest.Result) ([]Problem, bool) {
	return func(r guest.Result) ([]Problem, bool) {
		x := trouble.Reader{Root: p.root, Dir: dir, Source: source}
		out := []Problem{}
		for l := range strings.SplitSeq(string(r.Out)+"\n"+r.Said, "\n") {
			for _, q := range x.Line(l) {
				out = append(out, Problem{Problem: q})
			}
		}
		return out, r.Code == 0 || len(out) > 0
	}
}

func (p place) rel(at string) string {
	if !filepath.IsAbs(at) {
		at = filepath.Join(p.root, at)
	}
	rel, ok := strings.CutPrefix(path.Clean(at), p.root+"/")
	if !ok {
		return ""
	}
	return rel
}

// offsets turns places in a text, counted as JavaScript does, into lines.
type offsets struct {
	units  []uint16
	starts []int
}

func newOffsets(s string) *offsets {
	o := &offsets{units: utf16.Encode([]rune(s)), starts: []int{0}}
	for i, c := range o.units {
		if c == '\n' || c == '\r' && (i+1 == len(o.units) || o.units[i+1] != '\n') {
			o.starts = append(o.starts, i+1)
		}
	}
	return o
}

func (o *offsets) at(n int) (line, col int) {
	n = min(max(n, 0), len(o.units))
	line, ok := slices.BinarySearch(o.starts, n)
	if !ok {
		line--
	}
	return line, n - o.starts[line]
}

func (p place) eslint(b []byte) ([]Problem, bool) {
	var files []struct {
		Path     string `json:"filePath"`
		Messages []struct {
			Rule     *string `json:"ruleId"`
			Severity int     `json:"severity"`
			Fatal    bool    `json:"fatal"`
			Message  string  `json:"message"`
			Line     int     `json:"line"`
			Col      int     `json:"column"`
			EndLine  int     `json:"endLine"`
			EndCol   int     `json:"endColumn"`
			Fix      *struct {
				Range [2]int `json:"range"`
				Text  string `json:"text"`
			} `json:"fix"`
		} `json:"messages"`
	}
	if json.Unmarshal(b, &files) != nil {
		return nil, false
	}
	out := []Problem{}
	for _, f := range files {
		rel := p.rel(f.Path)
		if rel == "" {
			continue
		}
		var o *offsets
		for _, m := range f.Messages {
			if len(out) >= problemsMax {
				return out, true
			}
			if m.Rule == nil && !m.Fatal {
				continue // "this file is ignored" and the like
			}
			q := Problem{Problem: trouble.Problem{Path: rel, Line: max(m.Line, 1), Col: m.Col, EndLine: m.EndLine, EndCol: m.EndCol, Severity: "error", Message: m.Message, Source: "eslint"}}
			if m.Severity == 1 {
				q.Severity = "warning"
			}
			if m.Rule != nil {
				q.Code = *m.Rule
			}
			if m.Fix != nil {
				if o == nil {
					o = newOffsets(strings.TrimPrefix(file(filepath.Join(p.root, rel)), "\uFEFF"))
				}
				x := Fix{Text: m.Fix.Text}
				x.Line, x.Col = o.at(m.Fix.Range[0])
				x.EndLine, x.EndCol = o.at(m.Fix.Range[1])
				q.Fix = []Fix{x}
			}
			out = append(out, q)
		}
	}
	return out, true
}

func (p place) ruff(b []byte) ([]Problem, bool) {
	type spot struct {
		Row int `json:"row"`
		Col int `json:"column"`
	}
	var l []struct {
		Code *string `json:"code"`
		File string  `json:"filename"`
		Text string  `json:"message"`
		At   spot    `json:"location"`
		End  spot    `json:"end_location"`
		Fix  *struct {
			Safe  string `json:"applicability"`
			Edits []struct {
				Content string `json:"content"`
				At      spot   `json:"location"`
				End     spot   `json:"end_location"`
			} `json:"edits"`
		} `json:"fix"`
	}
	if json.Unmarshal(b, &l) != nil {
		return nil, false
	}
	out := []Problem{}
	for _, m := range l {
		rel := p.rel(m.File)
		if rel == "" || len(out) >= problemsMax {
			continue
		}
		q := Problem{Problem: trouble.Problem{Path: rel, Line: max(m.At.Row, 1), Col: m.At.Col, EndLine: m.End.Row, EndCol: m.End.Col, Severity: "warning", Message: m.Text, Source: "ruff"}}
		if m.Code == nil || strings.HasPrefix(*m.Code, "E9") || strings.HasPrefix(*m.Code, "F8") {
			q.Severity = "error"
		}
		if m.Code != nil {
			q.Code = *m.Code
		}
		if m.Fix != nil && m.Fix.Safe == "safe" {
			for _, e := range m.Fix.Edits {
				q.Fix = append(q.Fix, Fix{e.At.Row - 1, e.At.Col - 1, e.End.Row - 1, e.End.Col - 1, e.Content})
			}
		}
		out = append(out, q)
	}
	return out, true
}

// Check lets the checkers of the project look at one file or at everything.
func (m *Module) Check(ctx context.Context, in CheckIn) (CheckOut, error) {
	out := CheckOut{Problems: []Problem{}, Ran: []string{}, Missing: []string{}, Failed: []Failed{}}
	rel := in.Path
	if rel == "" {
		rel = "x" // the root
	}
	if err := badFile(in.Dir, rel); err != nil {
		return out, err
	}
	p := newPlace(in.Dir, rel, in.Bins)
	limit := 90 * time.Second
	if in.Path != "" {
		limit = 20 * time.Second
	}
	var mu sync.Mutex
	var wg sync.WaitGroup
	gate := make(chan struct{}, 1) // one after the other: each may need much memory
	for _, c := range p.checkers(in.Path) {
		if c.program == "" {
			out.Missing = append(out.Missing, c.name)
			continue
		}
		wg.Go(func() {
			gate <- struct{}{}
			defer func() { <-gate }()
			q := p
			if c.dir != "" {
				q.root = c.dir
			}
			r, err := m.checkRun(ctx, p, q.root, c, limit)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				said := "It did not finish in time and was stopped."
				if !errors.Is(err, guest.ErrSlow) {
					said = fault.From(err).Message
				}
				out.Failed = append(out.Failed, Failed{c.name, said})
				return
			}
			l, ok := c.read(r)
			if r.State.Reason == unit.ByMemory {
				out.Failed = append(out.Failed, Failed{c.name, "It needed more memory than it may have and was stopped."})
				return
			}
			if !ok {
				out.Failed = append(out.Failed, Failed{c.name, tail(r.Said + "\n" + string(r.Out[:min(len(r.Out), 4000)]))})
				return
			}
			out.Ran = append(out.Ran, c.name)
			out.Problems = append(out.Problems, l...)
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if len(out.Problems) > problemsMax {
		out.Problems, out.Partial = out.Problems[:problemsMax], true
	}
	return out, nil
}

func (m *Module) checkRun(ctx context.Context, p place, dir string, c checker, limit time.Duration) (guest.Result, error) {
	// Checkers of a whole project need more than a formatter.
	return m.runIn(ctx, p, dir, c.name, append([]string{c.program}, c.args...), nil, limit, 32<<20, 2*toolMemory)
}

// Register adds the operations.
func Register(r *ops.Registry) { Default().Register(r) }

func (m *Module) Register(r *ops.Registry) {
	ops.Handle(r, "tool.format", func(c *ops.Call, in FormatIn) (FormatOut, error) { return m.Format(c, in) })
	ops.Handle(r, "tool.check", func(c *ops.Call, in CheckIn) (CheckOut, error) { return m.Check(c, in) })
}
