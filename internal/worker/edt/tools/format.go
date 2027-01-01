package tools

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/edt/guest"
	"github.com/nova-desktop/nova/internal/worker/edt/tasks"
	"github.com/nova-desktop/nova/internal/worker/edt/trouble"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

const (
	textMax    = 2 << 20
	formatTime = 5 * time.Second
	toolMemory = 512 << 20
)

type FormatIn struct {
	Dir  safefs.Name `json:"dir"`  // of the project
	Path string      `json:"path"` // of the file in it
	Text string      `json:"text"`
	// Tool is the answer of the person if a project has two.
	Tool string `json:"tool,omitempty"`
	// Range: auto, all or changed.
	Range string   `json:"range,omitempty"`
	Bins  []string `json:"bins,omitempty"`
}

type FormatOut struct {
	// Tool is empty if the project defines no style for this file.
	Tool string `json:"tool"`
	Text string `json:"text"`
	// Range says what was formatted: all, changed, or none if the changed
	// lines cannot be formatted alone.
	Range string `json:"range"`
	// Choices: the project has several tools, and none was used.
	Choices []string `json:"choices"`
}

func badFile(dir safefs.Name, rel string) error {
	if dir.CheckPath() != nil || safefs.Name(rel).CheckRelative() != nil || rel == "" || strings.HasPrefix(path.Base(rel), "-") || strings.ContainsAny(rel, "\r\n") {
		return fault.Invalid("path", "This path is not valid.")
	}
	return nil
}

func isMissing(tool string) error {
	return fault.Spec("EDT-07-E1").WithStatus(409).With("tool", tool)
}

// Format returns the text in the style of the project.
func (m *Module) Format(ctx context.Context, in FormatIn) (FormatOut, error) {
	out := FormatOut{Text: in.Text, Range: "none", Choices: []string{}}
	if err := badFile(in.Dir, in.Path); err != nil {
		return out, err
	}
	if len(in.Text) > textMax {
		return out, fault.New(413, "TOO-LARGE", "This text is too large to be formatted.", "Format it with a task of the project.")
	}
	if !slices.Contains([]string{"", "auto", "all", "changed"}, in.Range) {
		return out, fault.Invalid("range", "Choose the whole file or the changed lines.")
	}
	p := newPlace(in.Dir, in.Path, in.Bins)
	all := p.formatters(in.Path)
	if in.Tool != "" {
		i := slices.IndexFunc(all, func(t Tool) bool { return t.Name == in.Tool })
		if i < 0 {
			return out, fault.Invalid("tool", "This project has no such tool for this file.")
		}
		all = all[i : i+1]
	}
	if len(all) == 0 {
		return out, nil
	}
	if len(all) > 1 && all[0].Chosen == all[1].Chosen {
		for _, t := range all {
			out.Choices = append(out.Choices, t.Name)
		}
		return out, nil
	}
	t := all[0]
	out.Tool = t.Name
	if t.Missing {
		return out, isMissing(t.Name)
	}
	ctx, cancel := context.WithTimeoutCause(ctx, formatTime, guest.ErrSlow)
	defer cancel()
	whole, err := m.format(ctx, p, t, in.Path, in.Text)
	if err != nil {
		return out, err
	}
	if in.Range != "all" {
		if old, ok := m.committed(ctx, in.Dir, in.Path); ok {
			if part := onlyChanged(old, in.Text, whole); part != whole {
				// The rest of the file must mean the same as before: formatting the
				// result must give the same text as formatting the original.
				again, err := m.format(ctx, p, t, in.Path, part)
				if err == nil && again == whole {
					out.Text, out.Range = part, "changed"
				}
				return out, nil
			}
		}
	}
	out.Text, out.Range = whole, "all"
	return out, nil
}

var lineNo = []*regexp.Regexp{
	regexp.MustCompile(`\((\d+):\d+\)`),                          // prettier
	regexp.MustCompile(`(?m)(?:^|[\s:])[^\s:]+:(\d+):\d+`),       // gofmt, biome, rustc, ruff
	regexp.MustCompile(`(?i)cannot (?:format|parse).*?: (\d+):`), // black
	regexp.MustCompile(`(?i)\bline (\d+)`),
}

// syntax makes EDT-08-E1 of what a formatter says.
func syntax(said string) error {
	f := fault.Spec("EDT-08-E1").WithStatus(422).WithDetail(tail(said)).WithWork("The text stays as it is.")
	f.Message = "The file cannot be formatted, because a line in it is incomplete."
	for _, r := range lineNo {
		if m := r.FindStringSubmatch(said); m != nil {
			n, _ := strconv.Atoi(m[1])
			f.Message = "The file cannot be formatted, because line " + m[1] + " is incomplete."
			return f.With("line", n)
		}
	}
	return f
}

func tail(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	for i := range l {
		l[i] = trouble.Strip(l[i])
	}
	return strings.Join(l[max(0, len(l)-30):], "\n")
}

func (m *Module) format(ctx context.Context, p place, t Tool, rel, text string) (string, error) {
	r, err := m.run(ctx, p, t.Name, append([]string{t.program}, t.args(filepath.Join(p.root, rel))...), []byte(text), formatTime, 4*textMax)
	if errors.Is(err, guest.ErrSlow) {
		return "", fault.New(504, "EDT-FORMAT-SLOW", "The formatter needed more than five seconds and was stopped.", "Format the file with a task of the project.").WithWork("The text stays as it is.")
	}
	if err != nil {
		return "", err
	}
	if r.Code != 0 || r.State.Reason != unit.ByExit {
		return "", syntax(r.Said)
	}
	out := strings.ReplaceAll(string(r.Out), "\r\n", "\n")
	if r.Cut || strings.TrimSpace(out) == "" && strings.TrimSpace(text) != "" {
		return "", fault.New(502, "EDT-FORMAT-EMPTY", "The formatter gave back no usable text.", "Look at its settings in the project.").WithDetail(tail(r.Said)).WithWork("The text stays as it is.")
	}
	return out, nil
}

// system is what programs of the system need for reading.
var system = []string{"/usr", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/etc", "/opt", "/proc", "/sys"}

// Around are the folders that a guest of a project may read.
func Around(root string, bins []string) []string {
	out := append(slices.Clone(system), root)
	for _, b := range bins {
		out = append(out, filepath.Dir(b))
		if real, err := filepath.EvalSymlinks(b); err == nil {
			out = append(out, filepath.Dir(real))
		}
	}
	return out
}

func (m *Module) run(ctx context.Context, p place, title string, command []string, in []byte, limit time.Duration, most int64) (guest.Result, error) {
	return m.runIn(ctx, p, p.root, title, command, in, limit, most, toolMemory)
}

func (m *Module) runIn(ctx context.Context, p place, dir, title string, command []string, in []byte, limit time.Duration, most, memory int64) (guest.Result, error) {
	tmp, err := os.MkdirTemp("", "nova-tool-")
	if err != nil {
		return guest.Result{}, err
	}
	defer os.RemoveAll(tmp)
	env := tasks.Env(tmp, append([]string{filepath.Dir(command[0])}, p.bins...))
	env["TMPDIR"], env["NO_COLOR"], env["CI"] = tmp, "1", "1"
	s := guest.Spec{ID: guest.NewID("tool"), Title: title, Dir: dir, Command: command, Env: env, Memory: memory, Limit: limit}
	if unit.CanConfine() {
		s.Sandbox = &unit.Sandbox{Must: true, Read: append(Around(p.root, p.bins), filepath.Dir(command[0])), Write: []string{tmp, "/dev"}}
	}
	return m.House.Run(ctx, s, in, most)
}

// committed is the last committed text of a file.
func (m *Module) committed(ctx context.Context, dir safefs.Name, rel string) (string, bool) {
	if m.Git == "" {
		return "", false
	}
	c := exec.CommandContext(ctx, m.Git, "--no-pager", "-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "safe.bareRepository=explicit",
		"cat-file", "blob", "HEAD:./"+rel)
	c.Dir = string(dir)
	c.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "LC_ALL=C.UTF-8", "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "HOME=" + os.Getenv("HOME")}
	b, err := c.Output()
	if err != nil || len(b) > textMax {
		return "", false
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n"), true
}

// onlyChanged takes from the formatted text only what touches lines that
// differ from the old text.
func onlyChanged(old, now, formatted string) string {
	a, b, c := lines(old), lines(now), lines(formatted)
	mine := map[int]bool{} // lines of now that are new or changed
	for _, h := range differences(a, b) {
		for i := h.b0; i < h.b1; i++ {
			mine[i] = true
		}
	}
	out := []string{}
	at := 0
	for _, h := range finer(b, c, differences(b, c)) {
		out = append(out, b[at:h.a0]...)
		touched := false
		for i := h.a0; i < h.a1; i++ {
			touched = touched || mine[i]
		}
		if h.a0 == h.a1 { // only new lines: they belong to their neighbours
			touched = mine[h.a0-1] || mine[h.a0]
		}
		if touched {
			out = append(out, c[h.b0:h.b1]...)
		} else {
			out = append(out, b[h.a0:h.a1]...)
		}
		at = h.a1
	}
	return strings.Join(append(out, b[at:]...), "")
}

// finer takes differences apart where lines differ only in their spaces, so
// that neighbours of a changed line stay as they are.
func finer(a, b []string, l []hunk) (out []hunk) {
	bare := func(l []string) []string {
		out := make([]string, len(l))
		for i, s := range l {
			out[i] = strings.Join(strings.Fields(s), "")
		}
		return out
	}
	for _, h := range l {
		i, j := h.a0, h.b0
		pairs := func(to int) {
			for ; i < to; i, j = i+1, j+1 {
				if a[i] != b[j] {
					out = append(out, hunk{i, i + 1, j, j + 1})
				}
			}
		}
		for _, x := range differences(bare(a[h.a0:h.a1]), bare(b[h.b0:h.b1])) {
			pairs(h.a0 + x.a0)
			out = append(out, hunk{h.a0 + x.a0, h.a0 + x.a1, h.b0 + x.b0, h.b0 + x.b1})
			i, j = h.a0+x.a1, h.b0+x.b1
		}
		pairs(h.a1)
	}
	return out
}

func lines(s string) []string {
	l := strings.SplitAfter(s, "\n")
	if l[len(l)-1] == "" {
		l = l[:len(l)-1]
	}
	return l
}

// hunk: lines a0 to a1 of the first text became b0 to b1 of the second.
type hunk struct{ a0, a1, b0, b1 int }

// differences compares two texts by lines with the method of Myers. Texts
// that have almost nothing in common are one difference.
func differences(a, b []string) (out []hunk) {
	lo := 0
	for lo < len(a) && lo < len(b) && a[lo] == b[lo] {
		lo++
	}
	ea, eb := len(a), len(b)
	for ea > lo && eb > lo && a[ea-1] == b[eb-1] {
		ea, eb = ea-1, eb-1
	}
	x, y := a[lo:ea], b[lo:eb]
	if len(x) == 0 && len(y) == 0 {
		return nil
	}
	const most = 1500
	n, k := len(x), len(y)
	v := map[int]int{1: 0}
	var trace []map[int]int
	found := false
	for d := 0; d <= min(n+k, most) && !found; d++ {
		now := make(map[int]int, d+1)
		for q := -d; q <= d; q += 2 {
			i := 0
			if q == -d || q != d && v[q-1] < v[q+1] {
				i = v[q+1]
			} else {
				i = v[q-1] + 1
			}
			for j := i - q; i < n && j < k && j >= 0 && x[i] == y[j]; j++ {
				i++
			}
			now[q] = i
			if i >= n && i-q >= k {
				found = true
				break
			}
		}
		trace = append(trace, now)
		for q, i := range now {
			v[q] = i
		}
	}
	if !found {
		return []hunk{{lo, ea, lo, eb}}
	}
	// Back from the end: every step that is not a common line is a change.
	i, j := n, k
	add := func(a0, a1, b0, b1 int) {
		if l := len(out); l > 0 && out[l-1].a0 == a1 && out[l-1].b0 == b1 {
			out[l-1].a0, out[l-1].b0 = a0, b0
			return
		}
		out = append(out, hunk{a0, a1, b0, b1})
	}
	for d := len(trace) - 1; d > 0; d-- {
		q := i - j
		p := trace[d-1]
		left, okL := p[q-1]
		right, okR := p[q+1]
		down := q == -d || q != d && okR && (!okL || left < right)
		if down {
			pi := right
			pj := pi - (q + 1)
			add(lo+pi, lo+pi, lo+pj, lo+pj+1)
			i, j = pi, pj
		} else {
			pi := left
			pj := pi - (q - 1)
			add(lo+pi, lo+pi+1, lo+pj, lo+pj)
			i, j = pi, pj
		}
	}
	slices.Reverse(out)
	return out
}
