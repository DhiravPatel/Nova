// Package codes reads the error numbers of NOVA out of its own code. It is used
// while building and testing, never on a server.
package codes

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// File is where the collected numbers lie, below the repository.
const File = "internal/modules/hlp/data/codes.json"

// Code is one error number with the words that stand in the code. A part that
// is only known while NOVA runs is written as "…".
type Code struct {
	Code   string `json:"code"`
	Status int    `json:"status,omitempty"`
	Says   string `json:"says,omitempty"`
	Next   string `json:"next,omitempty"`
}

// All is the content of the file.
type All struct {
	// Own are numbers that the specification does not name.
	Own []Code `json:"own"`
	// Used are numbers of the specification that stand in the code.
	Used []string `json:"used"`
}

var (
	spec  = regexp.MustCompile(`^[A-Z]{3}-\d{2}-E\d$`)
	shape = regexp.MustCompile(`^[A-Z][A-Z0-9]*(-[A-Z0-9]+)*$`)
)

var status = map[string]int{"StatusConflict": 409, "StatusServiceUnavailable": 503, "StatusNotFound": 404, "StatusForbidden": 403, "StatusBadRequest": 400, "StatusUnprocessableEntity": 422,
	"StatusTooManyRequests": 429, "StatusInternalServerError": 500, "StatusGone": 410, "StatusLocked": 423, "StatusBadGateway": 502, "StatusGatewayTimeout": 504, "StatusRequestEntityTooLarge": 413, "StatusInsufficientStorage": 507}

type reader struct {
	consts map[string]string // package.Name
	own    map[string]Code
	used   map[string]bool
}

// Collect gives the content of File for the code below root.
func Collect(root string) ([]byte, error) {
	r := &reader{map[string]string{}, map[string]Code{}, map[string]bool{}}
	var files []*ast.File
	set := token.NewFileSet()
	for _, d := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, d), func(p string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if e.IsDir() && (e.Name() == "testdata" || e.Name() == "templates" || p == filepath.Join(root, "internal/modules/hlp")) {
				return filepath.SkipDir
			}
			if e.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(set, p, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			files = append(files, f)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	for _, f := range files {
		r.constants(f)
	}
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool { r.look(f.Name.Name, n); return true })
	}
	out := All{Own: []Code{}, Used: slices.Sorted(maps.Keys(r.used))}
	for _, k := range slices.Sorted(maps.Keys(r.own)) {
		out.Own = append(out.Own, r.own[k])
	}
	b, err := json.MarshalIndent(out, "", " ")
	return append(b, '\n'), err
}

func (r *reader) constants(f *ast.File) {
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, s := range g.Specs {
			v := s.(*ast.ValueSpec)
			for i, n := range v.Names {
				if i < len(v.Values) {
					if t, sure := r.text(f.Name.Name, v.Values[i]); sure {
						r.consts[f.Name.Name+"."+n.Name] = t
					}
				}
			}
		}
	}
}

func (r *reader) look(pkg string, n ast.Node) {
	switch n := n.(type) {
	case *ast.BasicLit:
		if n.Kind == token.STRING {
			if s, err := strconv.Unquote(n.Value); err == nil && spec.MatchString(s) {
				r.used[s] = true
			}
		}
	case *ast.CallExpr:
		// fault.New, and the small helpers around it that take the same.
		for i := 0; i+2 < len(n.Args); i++ {
			code, ok := r.text(pkg, n.Args[i+1])
			st := r.number(n.Args[i])
			if !ok || st == 0 || !shape.MatchString(code) {
				continue
			}
			c := Code{Code: code, Status: st}
			c.Says, _ = r.text(pkg, n.Args[i+2])
			if i+3 < len(n.Args) {
				c.Next, _ = r.text(pkg, n.Args[i+3])
			}
			r.add(c)
			break
		}
	case *ast.CompositeLit:
		c := Code{}
		for _, e := range n.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			k, _ := kv.Key.(*ast.Ident)
			if k == nil {
				continue
			}
			switch k.Name {
			case "Code":
				c.Code, _ = r.text(pkg, kv.Value)
			case "Status":
				c.Status = r.number(kv.Value)
			case "Message":
				c.Says, _ = r.text(pkg, kv.Value)
			case "Next":
				c.Next, _ = r.text(pkg, kv.Value)
			}
		}
		if shape.MatchString(c.Code) && c.Says != "" {
			r.add(c)
		}
	}
}

func (r *reader) add(c Code) {
	if spec.MatchString(c.Code) || strings.Trim(c.Says, "…") == "" {
		return
	}
	// The most exact words win, whatever the order of the files.
	old, ok := r.own[c.Code]
	if ok && (strings.Count(old.Says, "…") < strings.Count(c.Says, "…") || strings.Count(old.Says, "…") == strings.Count(c.Says, "…") && old.Says <= c.Says) {
		return
	}
	r.own[c.Code] = c
}

func (r *reader) number(e ast.Expr) int {
	switch e := e.(type) {
	case *ast.BasicLit:
		if n, err := strconv.Atoi(e.Value); err == nil && n >= 400 && n < 600 {
			return n
		}
	case *ast.SelectorExpr:
		return status[e.Sel.Name]
	}
	return 0
}

// text reads a text. False if a part of it is only known later.
func (r *reader) text(pkg string, e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			s, err := strconv.Unquote(e.Value)
			return s, err == nil
		}
	case *ast.ParenExpr:
		return r.text(pkg, e.X)
	case *ast.BinaryExpr:
		if e.Op == token.ADD {
			a, x := r.text(pkg, e.X)
			b, y := r.text(pkg, e.Y)
			return strings.ReplaceAll(a+b, "……", "…"), x && y
		}
	case *ast.Ident:
		if s, ok := r.consts[pkg+"."+e.Name]; ok {
			return s, true
		}
	case *ast.SelectorExpr:
		if p, ok := e.X.(*ast.Ident); ok {
			if s, ok := r.consts[p.Name+"."+e.Sel.Name]; ok {
				return s, true
			}
		}
	case *ast.CallExpr:
		if s, ok := e.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "Sprintf" && len(e.Args) > 0 {
			t, _ := r.text(pkg, e.Args[0])
			return verbs.ReplaceAllString(t, "…"), false
		}
	}
	return "…", false
}

var verbs = regexp.MustCompile(`%[-+ #0-9.]*[a-zA-Z]`)
