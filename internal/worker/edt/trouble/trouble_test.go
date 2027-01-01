package trouble

import (
	"fmt"
	"strings"
	"testing"
)

func TestEDT07_ToolsAndTheirForms(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"tsc":       {"src/a.ts(3,7): error TS2322: Type 'string' is not assignable.", "src/a.ts:3:7 error TS2322 Type 'string' is not assignable. [typescript]"},
		"tsc nice":  {"\x1b[96msrc/a.ts\x1b[0m:\x1b[93m3\x1b[0m:\x1b[93m7\x1b[0m - \x1b[91merror\x1b[0m\x1b[90m TS1005: \x1b[0m';' expected.", "src/a.ts:3:7 error TS1005 ';' expected. [typescript]"},
		"eslint":    {"\n/p/src/a.js\n  1:10  error    'x' is defined but never used  no-unused-vars\n  2:1   warning  Unexpected console statement   no-console\n\n✖ 2 problems", "src/a.js:1:10 error no-unused-vars 'x' is defined but never used [eslint]; src/a.js:2:1 warning no-console Unexpected console statement [eslint]"},
		"go build":  {"# example.com/x\n./main.go:5:2: undefined: foo\nvet: ./b.go:9:1: expected declaration", "main.go:5:2 error  undefined: foo [go]; b.go:9:1 error  expected declaration [go]"},
		"go test":   {"--- FAIL: TestA (0.00s)\n    a_test.go:12: got 1, want 2\nFAIL", "a_test.go:12:0 error  got 1, want 2 [go test]"},
		"gcc":       {"lib/a.c:4:3: warning: unused variable 'x'\nlib/a.c:9: error: boom", "lib/a.c:4:3 warning  unused variable 'x' [x]; lib/a.c:9:0 error  boom [x]"},
		"rust":      {"error[E0425]: cannot find value `x` in this scope\n --> src/main.rs:2:5\n  |\n", "src/main.rs:2:5 error E0425 cannot find value `x` in this scope [rust]"},
		"python":    {"Traceback (most recent call last):\n  File \"/p/app.py\", line 9, in <module>\n    run()\n  File \"/p/lib/b.py\", line 3, in run\n    raise ValueError(\"no\")\n  File \"/p/.venv/lib/x.py\", line 1, in z\nValueError: no", "lib/b.py:3:0 error ValueError ValueError: no [python]"},
		"py syntax": {"  File \"/p/app.py\", line 2\n    def (\n        ^\nSyntaxError: invalid syntax", "app.py:2:0 error SyntaxError SyntaxError: invalid syntax [python]"},
		"ruff":      {"app.py:1:8: F401 [*] `os` imported but unused", "app.py:1:8 warning F401 `os` imported but unused [ruff]"},
		"php":       {"PHP Parse error:  syntax error, unexpected '}' in /p/i.php on line 7", "i.php:7:0 error  syntax error, unexpected '}' [php]"},
		"node":      {"TypeError: x is not a function\n    at Object.<anonymous> (/p/node_modules/y/i.js:1:1)\n    at run (/p/src/a.js:10:3)\n    at b (/p/src/b.js:1:1)", "src/a.js:10:3 error  TypeError: x is not a function [x]"},
		"vitest":    {" FAIL  src/a.test.ts > adds\nAssertionError: expected 3 to be 4\n ❯ src/a.test.ts:5:13\n", "src/a.test.ts:5:13 error  AssertionError: expected 3 to be 4 [x]"},
		"esbuild":   {"✘ [ERROR] Expected \")\" but found \"}\"\n\n    src/a.ts:3:4:\n      3 │ }", "src/a.ts:3:4 error  Expected \")\" but found \"}\" [x]"},
		"outside":   {"/etc/passwd:1:1: error: no\n../q/a.c:1:1: error: no", ""},
		"nothing":   {"listening on http://localhost:3000\n12:30:01: started\nDone in 3.2s: ok", ""},
		"twice":     {"a.go:1:1: x\na.go:1:1: x", "a.go:1:1 error  x [go]"},
	} {
		r := Reader{Root: "/p", Source: "x"}
		var got []string
		for l := range strings.SplitSeq(c.in, "\n") {
			for _, p := range r.Line(l) {
				got = append(got, fmt.Sprintf("%s:%d:%d %s %s %s [%s]", p.Path, p.Line, p.Col, p.Severity, p.Code, p.Message, p.Source))
			}
		}
		if s := strings.Join(got, "; "); s != c.want {
			t.Errorf("%s:\n got %s\nwant %s", name, s, c.want)
		}
	}
}

func FuzzLine(f *testing.F) {
	f.Add("a.go:1:1: x")
	f.Fuzz(func(t *testing.T, s string) {
		r := Reader{Root: "/p"}
		for l := range strings.SplitSeq(s, "\n") {
			for _, p := range r.Line(l) {
				if strings.HasPrefix(p.Path, "/") || strings.HasPrefix(p.Path, "../") {
					t.Fatal(p)
				}
			}
		}
	})
}
