package edt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"

	"golang.org/x/sys/unix"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/worker/safefs"
)

// Chosen is a file of the preview.
type Chosen struct {
	Path    Name   `json:"path"` // relative to the folder
	Version string `json:"version"`
	// Hits is how many hits the preview had, Skip the numbers of those that
	// were left out, from 0.
	Hits int   `json:"hits"`
	Skip []int `json:"skip,omitempty"`
}

type ReplaceIn struct {
	Path Name `json:"path"`
	Pattern
	With  string   `json:"with"`
	Files []Chosen `json:"files"`
}

// Edit changes one place. Lines and columns count from 0, as in the browser.
type Edit struct {
	Line    int    `json:"line"`
	Col     int    `json:"col"`
	EndLine int    `json:"endLine"`
	EndCol  int    `json:"endCol"`
	Text    string `json:"text"`
}

type EditFile struct {
	Path    Name   `json:"path"` // relative to the folder
	Version string `json:"version"`
	Edits   []Edit `json:"edits"`
}

// ApplyIn changes many files at once, for example for a new name.
type ApplyIn struct {
	Path  Name       `json:"path"`
	Title string     `json:"title"` // for the list of safety points
	Files []EditFile `json:"files"`
}

// Kept is a file that was left as it is, with the reason: changed, gone,
// protected, encoding, full or error.
type Kept struct {
	Path Name   `json:"path"`
	Why  string `json:"why"`
}

type NewVersion struct {
	Path    Name   `json:"path"`
	Version string `json:"version"`
}

type Replaced struct {
	// Point is the safety point with the old content, for the way back.
	Point string       `json:"point,omitempty"`
	Files []NewVersion `json:"files"`
	Hits  int          `json:"hits"`
	Kept  []Kept       `json:"kept"`
}

// plan is the new content of a file, ready to be written.
type plan struct {
	path     Name
	old, new []byte
	hits     int
}

func clean(root Name, paths func(func(Name) error) error) error {
	if err := root.CheckPath(); err != nil {
		return fault.Invalid("path", "This path is not valid.")
	}
	seen := map[Name]bool{}
	n := 0
	return paths(func(p Name) error {
		if err := p.CheckRelative(); err != nil || p == "" || seen[p] {
			return fault.Invalid("files", "A file of this list is not valid.")
		}
		seen[p] = true
		if n++; n > hitsMax {
			return fault.Invalid("files", "Too many files at once.")
		}
		return nil
	})
}

// prepare reads a file and lets make compute the new content. nil means that
// nothing changes.
func prepare(root *safefs.Dir, rel Name, want string, make func(t []byte, form Form) ([]byte, int, error)) (*plan, string) {
	d, err := root.Walk(rel.Parent(), nil)
	if err != nil {
		return nil, "gone"
	}
	defer d.Close()
	b, _, large, err := small(d, rel.Base(), 4*searchFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, "gone"
	case errors.Is(err, fs.ErrPermission):
		return nil, "protected"
	case err != nil:
		return nil, "error"
	case large || version(b) != want:
		return nil, "changed"
	case !d.Access(rel.Base(), unix.W_OK):
		return nil, "protected"
	}
	form, text, _ := guess(b)
	t, exact := decode(b, form)
	if !text || !exact {
		return nil, "encoding"
	}
	form.LineEnds = lineEnds(t)
	out, hits, err := make(t, form)
	if err != nil {
		return nil, "changed"
	}
	if out, err = encode(out, form); err != nil {
		return nil, "encoding"
	}
	if bytes.Equal(out, b) {
		return nil, ""
	}
	return &plan{rel, b, out, hits}, ""
}

func lineEnd(f Form) string {
	switch f.LineEnds {
	case "crlf":
		return "\r\n"
	case "cr":
		return "\r"
	}
	return "\n"
}

func replace(ctx context.Context, in ReplaceIn) (Replaced, error) {
	out := Replaced{Files: []NewVersion{}, Kept: []Kept{}}
	f, err := compile(in.Pattern)
	if err != nil {
		return out, err
	}
	if len(in.With) > 10_000 {
		return out, fault.Invalid("with", "The new text can have at most 10,000 characters.")
	}
	if err := clean(in.Path, func(fn func(Name) error) error {
		for _, x := range in.Files {
			if err := fn(x.Path); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return out, err
	}
	root, err := safefs.Open(in.Path)
	if err != nil {
		return out, safefs.Fault(err, in.Path.Base())
	}
	defer root.Close()
	var plans []*plan
	size := 0
	for _, x := range in.Files {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		p, why := prepare(root, x.Path, x.Version, func(t []byte, form Form) ([]byte, int, error) {
			return f.exchange(t, in.With, lineEnd(form), x)
		})
		if why != "" {
			out.Kept = append(out.Kept, Kept{x.Path, why})
		}
		if p != nil {
			plans = append(plans, p)
			if size += len(p.old) + len(p.new); size > pointsBytes/2 {
				return out, fault.New(413, "EDT-TOO-MUCH", "This replacement changes too much text at once.", "Choose a smaller part of the project.").WithWork("No file was changed.")
			}
		}
	}
	return write(ctx, root, in.Path, in.Text, in.With, plans, out)
}

// exchange writes the new text for the chosen hits. Everything else, also the
// line ends, stays byte for byte.
func (f *finder) exchange(t []byte, with, end string, x Chosen) ([]byte, int, error) {
	skip := map[int]bool{}
	for _, i := range x.Skip {
		skip[i] = true
	}
	var b bytes.Buffer
	b.Grow(len(t) + 64)
	last, i, hits := 0, 0, 0
	err := f.each(t, func(_ int, line []byte, m []int) bool {
		if i == x.Hits {
			return false
		}
		if !skip[i] {
			at := cap(t) - cap(line) // line is a part of t
			b.Write(t[last : at+m[0]])
			b.Write(expand(with, f.groups, line, m, end))
			last = at + m[1]
			hits++
		}
		i++
		return true
	})
	if err != nil {
		return nil, 0, err
	}
	b.Write(t[last:])
	return b.Bytes(), hits, nil
}

func apply(ctx context.Context, in ApplyIn) (Replaced, error) {
	out := Replaced{Files: []NewVersion{}, Kept: []Kept{}}
	if len(in.Title) > 500 {
		return out, fault.Invalid("title", "This title is too long.")
	}
	if err := clean(in.Path, func(fn func(Name) error) error {
		for _, x := range in.Files {
			if err := fn(x.Path); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return out, err
	}
	root, err := safefs.Open(in.Path)
	if err != nil {
		return out, safefs.Fault(err, in.Path.Base())
	}
	defer root.Close()
	var plans []*plan
	for _, x := range in.Files {
		p, why := prepare(root, x.Path, x.Version, func(t []byte, form Form) ([]byte, int, error) {
			b, err := edited(t, x.Edits, lineEnd(form))
			return b, len(x.Edits), err
		})
		if why != "" {
			out.Kept = append(out.Kept, Kept{x.Path, why})
		}
		if p != nil {
			plans = append(plans, p)
		}
	}
	return write(ctx, root, in.Path, in.Title, "", plans, out)
}

var errPlace = errors.New("no such place")

// edited applies edits that do not overlap.
func edited(t []byte, edits []Edit, end string) ([]byte, error) {
	lines := split(t)
	starts := make([]int, len(lines)+1)
	for i, l := range lines {
		starts[i+1] = starts[i] + len(l.text) + len(l.end)
	}
	place := func(l, c int) (int, error) {
		if l == len(lines) && c == 0 {
			return len(t), nil
		}
		if l < 0 || l >= len(lines) || c < 0 {
			return 0, errPlace
		}
		at := 0
		for _, r := range string(lines[l].text) {
			if c <= 0 {
				break
			}
			c--
			if r > 0xFFFF {
				c--
			}
			at += len(string(r))
		}
		if c != 0 {
			return 0, errPlace
		}
		return starts[l] + at, nil
	}
	type cut struct {
		a, b int
		s    string
	}
	cuts := make([]cut, 0, len(edits))
	for _, e := range edits {
		a, err := place(e.Line, e.Col)
		if err != nil {
			return nil, err
		}
		b, err := place(e.EndLine, e.EndCol)
		if err != nil || b < a {
			return nil, errPlace
		}
		s := string(plain([]byte(e.Text)))
		if end != "\n" {
			s = string(bytes.ReplaceAll([]byte(s), []byte{'\n'}, []byte(end)))
		}
		cuts = append(cuts, cut{a, b, s})
	}
	slices.SortStableFunc(cuts, func(x, y cut) int { return x.a - y.a })
	var out bytes.Buffer
	last := 0
	for _, c := range cuts {
		if c.a < last {
			return nil, errPlace
		}
		out.Write(t[last:c.a])
		out.WriteString(c.s)
		last = c.b
	}
	out.Write(t[last:])
	return out.Bytes(), nil
}

// ---- safety points ---------------------------------------------------------

const (
	pointsKept  = 20
	pointsBytes = 300 << 20
	pointsDays  = 30
)

// Point is a change of many files that can be reversed as a whole.
type Point struct {
	ID    string      `json:"id"`
	At    time.Time   `json:"at"`
	Root  Name        `json:"root"`
	Find  string      `json:"find"`
	With  string      `json:"with,omitempty"`
	Files []PointFile `json:"files"`
	// Back is when it was reversed.
	Back time.Time `json:"back,omitzero"`
}

type PointFile struct {
	Path Name   `json:"path"`
	Old  string `json:"old"`
	New  string `json:"new"`
	// Done: this file has been written.
	Done bool `json:"done"`
}

type PointsIn struct {
	Path Name `json:"path"`
}

type PointsOut struct {
	Points []Point `json:"points"`
}

type PointIn struct {
	Path Name   `json:"path"`
	ID   string `json:"id"`
}

var pointID = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{8}$`)

func pointsDir() string { return filepath.Join(filepath.Dir(string(copies())), "replacements") }

func readPoint(id string) (p Point, err error) {
	b, err := os.ReadFile(filepath.Join(pointsDir(), id, "list.json"))
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	p.ID = id
	return p, err
}

func (p Point) keep() error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	_, err = safefs.WriteFile(Name(filepath.Join(pointsDir(), p.ID, "list.json")), bytes.NewReader(b), safefs.WriteOptions{Mode: 0o600})
	return err
}

func pointIDs() (out []string) {
	l, _ := os.ReadDir(pointsDir())
	for _, e := range l {
		if e.IsDir() && pointID.MatchString(e.Name()) {
			out = append(out, e.Name())
		}
	}
	slices.Sort(out)
	slices.Reverse(out)
	return out
}

// tidyPoints removes what is too old or too much; the newest one stays.
func tidyPoints() {
	size := int64(0)
	for i, id := range pointIDs() {
		dir := filepath.Join(pointsDir(), id)
		at, _ := time.Parse("20060102-150405", id[:15])
		l, _ := os.ReadDir(dir)
		for _, e := range l {
			if st, err := e.Info(); err == nil {
				size += st.Size()
			}
		}
		if i > 0 && (i >= pointsKept || size > pointsBytes || time.Since(at) > pointsDays*24*time.Hour) {
			_ = os.RemoveAll(dir)
		}
	}
}

// write keeps every old content first and then writes the files, each one
// completely or not at all.
func write(ctx context.Context, root *safefs.Dir, path Name, find, with string, plans []*plan, out Replaced) (Replaced, error) {
	if len(plans) == 0 {
		return out, nil
	}
	now := time.Now().UTC()
	p := Point{ID: fmt.Sprintf("%s-%s", now.Format("20060102-150405"), version([]byte(now.String() + string(path)))[:8]), At: now, Root: path, Find: find, With: with}
	dir := filepath.Join(pointsDir(), p.ID)
	fail := func(err error) (Replaced, error) {
		_ = os.RemoveAll(dir)
		if safefs.Full(err) {
			return out, fault.Spec("EDT-02-E3").WithStatus(507).WithWork("No file was changed.")
		}
		return out, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fail(err)
	}
	for i, x := range plans {
		if ctx.Err() != nil {
			return fail(ctx.Err())
		}
		if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(i)), x.old, 0o600); err != nil {
			return fail(err)
		}
		p.Files = append(p.Files, PointFile{Path: x.path, Old: version(x.old), New: version(x.new)})
	}
	if err := p.keep(); err != nil {
		return fail(err)
	}
	for i, x := range plans {
		// From here on it is finished also if the browser is gone.
		if why := put1(root, x.path, p.Files[i].Old, x.new); why != "" {
			out.Kept = append(out.Kept, Kept{x.path, why})
			continue
		}
		p.Files[i].Done = true
		out.Files = append(out.Files, NewVersion{x.path, p.Files[i].New})
		out.Hits += x.hits
	}
	if len(out.Files) == 0 {
		_ = os.RemoveAll(dir)
		return out, nil
	}
	// A lost list of what was written does no harm: the way back compares
	// every file with the new version anyway.
	_ = p.keep()
	out.Point = p.ID
	tidyPoints()
	return out, nil
}

// put1 writes a file if it still has a version, and otherwise tells why not.
func put1(root *safefs.Dir, rel Name, want string, b []byte) string {
	d, err := root.Walk(rel.Parent(), nil)
	if err != nil {
		return "gone"
	}
	defer d.Close()
	old, st, large, err := small(d, rel.Base(), 4*searchFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "gone"
	case err != nil:
		return "error"
	case large || version(old) != want:
		return "changed"
	}
	_, err = d.WriteFile(rel.Base(), bytes.NewReader(b), safefs.WriteOptions{IfVersion: st.Version()})
	switch {
	case err == nil:
		return ""
	case errors.Is(err, safefs.ErrChanged):
		return "changed"
	case safefs.Full(err):
		return "full"
	case errors.Is(err, fs.ErrPermission), errors.Is(err, unix.EROFS):
		return "protected"
	}
	return "error"
}

func points(in PointsIn) (PointsOut, error) {
	out := PointsOut{Points: []Point{}}
	for _, id := range pointIDs() {
		if p, err := readPoint(id); err == nil && p.Root == in.Path {
			out.Points = append(out.Points, p)
		}
	}
	return out, nil
}

// back gives every file of a point its old content, if nobody has changed it
// since.
func back(_ context.Context, in PointIn) (Replaced, error) {
	out := Replaced{Files: []NewVersion{}, Kept: []Kept{}}
	if !pointID.MatchString(in.ID) {
		return out, fault.Invalid("id", "This safety point does not exist.")
	}
	p, err := readPoint(in.ID)
	if err != nil || p.Root != in.Path {
		return out, fault.New(404, "EDT-NO-POINT", "This safety point no longer exists.", "Old points are removed after 30 days.")
	}
	root, err := safefs.Open(p.Root)
	if err != nil {
		return out, safefs.Fault(err, p.Root.Base())
	}
	defer root.Close()
	for i, f := range p.Files {
		old, err := os.ReadFile(filepath.Join(pointsDir(), p.ID, strconv.Itoa(i)))
		if err != nil || version(old) != f.Old {
			out.Kept = append(out.Kept, Kept{f.Path, "error"})
			continue
		}
		switch why := put1(root, f.Path, f.New, old); {
		case why == "":
			out.Files = append(out.Files, NewVersion{f.Path, f.Old})
		case why == "changed" && put1(root, f.Path, f.Old, old) == "":
			// It has the old content already.
		default:
			out.Kept = append(out.Kept, Kept{f.Path, why})
		}
	}
	p.Back = time.Now().UTC()
	_ = p.keep()
	return out, nil
}
