package scan

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/logline"
	"github.com/nova-desktop/nova/internal/logline/fields"
	"github.com/nova-desktop/nova/internal/logline/tail"
)

// Lister returns the files of one source as they are now.
type Lister func() ([]File, error)

// mostFiles of one pattern are read, the newest ones (LOG-07).
const mostFiles = 50

// Base takes the ending of a file away that the rotation has put there.
func Base(name string) string {
	if i := aside.FindStringIndex(name); i != nil && i[0] == 0 {
		return name
	}
	for i := len(name) - 1; i > 0; i-- {
		if (name[i] == '.' || name[i] == '-') && aside.MatchString(name[i:]) {
			// the shortest ending may be a part of a longer one: .1.gz
			for j := i - 1; j > 0 && i-j < 30; j-- {
				if (name[j] == '.' || name[j] == '-') && aside.MatchString(name[j:]) {
					i = j
				}
			}
			return name[:i]
		}
	}
	return name
}

// Pick chooses the files of a source: one log with its older parts, or all
// that fit to a pattern.
func Pick(all []File, pattern string, days int) []File {
	out := choose(all, pattern, days)
	slices.SortStableFunc(out, func(a, b File) int { return cmp.Or(b.Mod.Compare(a.Mod), cmp.Compare(b.Name, a.Name)) })
	if strings.Contains(pattern, "*") {
		out = out[:min(len(out), mostFiles)]
	}
	return out
}

func choose(all []File, pattern string, days int) []File {
	star := strings.Contains(pattern, "*")
	return slices.DeleteFunc(slices.Clone(all), func(f File) bool {
		if days > 0 && time.Since(f.Mod) > time.Duration(days)*24*time.Hour {
			return true
		}
		if !star {
			return !Belongs(f.Name, pattern)
		}
		ok, _ := path.Match(pattern, f.Name)
		if !ok {
			ok, _ = path.Match(pattern, Base(f.Name))
		}
		return !ok || strings.HasPrefix(f.Name, ".")
	})
}

// present is the file that is written now.
func present(l []File, pattern string) (File, bool) {
	for _, f := range l {
		if f.Name == pattern || strings.Contains(pattern, "*") && !f.packed() && !f.foreign() {
			return f, true
		}
	}
	return File{}, false
}

// ZoneBy reads a zone that a person has chosen: Europe/Berlin or +02:00.
func ZoneBy(s string) (*time.Location, error) {
	if s == "" {
		return nil, nil
	}
	if t, err := time.Parse("-07:00", s); err == nil {
		_, off := t.Zone()
		return time.FixedZone(s, off), nil
	}
	if len(s) > 60 || strings.Contains(s, "..") || strings.HasPrefix(s, "/") || s == "Local" {
		return nil, fault.Invalid("zone", "Choose a time zone.")
	}
	l, err := time.LoadLocation(s)
	if err != nil {
		return nil, fault.Invalid("zone", "Choose a time zone.")
	}
	return l, nil
}

func mark(f File, at int64) string {
	return strconv.FormatUint(f.Ino, 10) + ":" + strconv.FormatInt(at, 10)
}

// Run searches the files of a source and says at the end where the next run
// goes on. It must have a goroutine of its own, like Files.
func (s *Search) Run(ctx context.Context, list Lister, pattern string, zone *time.Location, after string) error {
	l, err := list()
	if err != nil {
		return s.End(err, after)
	}
	now, ok := present(l, pattern)
	next := after
	if ok {
		if h, err := now.Open(); err == nil {
			now.Size = wholeLines(h, now.Size)
			h.Close()
		}
		next = mark(now, now.Size)
		for i := range l {
			if l[i].Name == now.Name {
				l[i] = now
			}
		}
	}
	a, b, _ := strings.Cut(after, ":")
	ino, e1 := strconv.ParseUint(a, 10, 64)
	at, e2 := strconv.ParseInt(b, 10, 64)
	if after == "" || e1 != nil || e2 != nil {
		return s.End(s.Files(ctx, l, zone), next)
	}
	// Only what was written since the last run: the rest of the file of that
	// time, which may have another name now, and the present one.
	i := slices.IndexFunc(l, func(f File) bool { return f.Ino == ino && !f.packed() })
	var todo []File
	if i >= 0 && l[i].Size >= at {
		todo = append(todo, l[i])
	} else {
		at = 0
	}
	if ok && (i < 0 || l[i].Name != now.Name || at == 0) {
		todo = append(todo, now)
	}
	for _, f := range todo {
		h, err := f.Open()
		if err != nil {
			return s.End(err, after)
		}
		loc := zone
		if loc == nil {
			loc, _ = s.zoneOf(h, f)
		}
		end := at
		err = s.Stream(ctx, io.NewSectionReader(h, at, f.Size-at), f.Name, at, loc, f.Mod, func(n int64) { end = n })
		h.Close()
		if err != nil {
			return s.End(err, mark(f, end))
		}
		at = 0
	}
	return s.End(nil, next)
}

// wholeLines is the size without a line that is still being written.
func wholeLines(h io.ReaderAt, size int64) int64 {
	b := make([]byte, min(size, probe))
	n, _ := h.ReadAt(b, size-int64(len(b)))
	if i := bytes.LastIndexByte(b[:n], '\n'); i >= 0 {
		return size - int64(len(b)) + int64(i) + 1
	}
	return size
}

// Place says where Follow begins. At is a moment, Since a position.
type Place struct {
	Lines, Limit int
	Since, At    int64
	Zone         *time.Location
	// Named writes positions like a search does: the file, and where the line
	// begins in it.
	Named bool
}

// Follow reads the lines of a growing log with their times. Its positions are
// those behind a line.
func Follow(ctx context.Context, list Lister, pattern string, p Place) (next func() (logline.Raw, error), stop func(), err error) {
	l, err := list()
	if err != nil {
		return nil, nil, err
	}
	now, ok := present(l, pattern)
	if !ok {
		return nil, nil, os.ErrNotExist
	}
	h, err := now.Open()
	if err != nil {
		return nil, nil, err
	}
	loc, sure := p.Zone, p.Zone != nil
	if loc == nil {
		loc, sure = ZoneOf(h, now.Size, now.Mod)
	}
	if p.At > 0 && p.Since == 0 {
		p.Since = Find(h, now.Size, p.At, loc, now.Mod)
		if p.Lines > 0 { // not more than so many
			if at, err := linesBack(h, now.Size, p.Lines); err == nil {
				p.Since = max(p.Since, at)
			}
		}
		if p.Since == 0 { // the whole file
			p.Lines = 1 << 30
		} else if p.Since >= now.Size {
			p.Since, p.Lines = 0, 0
		}
	}
	h.Close()
	open := func() (*os.File, error) {
		if strings.Contains(pattern, "*") {
			// A newer file of a pattern has a later name, such as a date. Two
			// files that grow side by side must not take turns.
			if l, err := list(); err == nil {
				if f, ok := present(l, pattern); ok && f.Name > now.Name {
					now = f
				}
			}
		}
		return now.Open()
	}
	t, err := tail.New(ctx, open, p.Lines, p.Since, p.Limit)
	if err != nil {
		return nil, nil, err
	}
	last := int64(0)
	return func() (logline.Raw, error) {
		r, err := t.Next()
		if err != nil {
			return r, err
		}
		if m, ok := fields.Time(r.Text, loc, time.Now()); ok {
			r.At, r.Local = m.T.UnixNano(), !m.Zoned && !sure
			last = r.At
		} else if r.At == 0 {
			r.At = last
		}
		if p.Named {
			r.Pos = now.Name + ":" + strconv.FormatInt(t.Begin(), 10)
		}
		return r, nil
	}, func() { t.Close() }, nil
}

// Beside returns the entries around a hit. index is that of the hit, or -1.
func Beside(list Lister, pos string, before, after int, full bool) (out []logline.Raw, index int, err error) {
	i := strings.LastIndexByte(pos, ':')
	if i < 1 {
		return nil, -1, fault.NotFound()
	}
	at, err := strconv.ParseInt(pos[i+1:], 10, 64)
	if err != nil || at < 0 || before < 0 || after < 0 || before > 100 || after > 100 {
		return nil, -1, fault.Invalid("before", "Choose 0 to 100 entries.")
	}
	l, err := list()
	if err != nil {
		return nil, -1, err
	}
	n := slices.IndexFunc(l, func(f File) bool { return f.Name == pos[:i] })
	if n < 0 {
		return nil, -1, fault.NotFound()
	}
	if out, err = Around(l[n], at, before, after, full); err != nil {
		return nil, -1, err
	}
	index = slices.IndexFunc(out, func(r logline.Raw) bool { return r.Pos == pos })
	return out, index, nil
}

// Clear hides the secrets in lines that follow each other.
func Clear(h Hide, l []logline.Raw) []logline.Raw {
	st := h.Redactor().Stream()
	for i := range l {
		l[i].Text, _ = st.Line(logline.Clean(l[i].Text))
		l[i].From = logline.Clean(l[i].From)
	}
	return l
}

// Facts are what people see before they add a file.
type Facts struct {
	Files  int
	Size   int64
	Mod    time.Time
	Newest string
	Found  fields.Found
	Zoned  bool
	Sample []string
}

var errNoText = fault.New(422, "LOG-NO-TEXT", "This file is not a text log.", "Choose a file that a program writes line by line.")

// Plain refuses files that are no text, such as a database or a key.
func Plain(h io.ReaderAt) error {
	b := make([]byte, 4096)
	n, _ := h.ReadAt(b, 0)
	if b = b[:n]; bytes.IndexByte(b, 0) >= 0 || bytes.Contains(b, []byte("PRIVATE KEY-----")) {
		return errNoText
	}
	return nil
}

// Inspect reads the last lines of a file.
func Inspect(list Lister, pattern string, hide Hide) (out Facts, err error) {
	l, err := list()
	if err != nil {
		return out, err
	}
	for _, f := range l {
		out.Files++
		out.Size += f.Size
	}
	f, ok := present(l, pattern)
	if !ok {
		return out, os.ErrNotExist
	}
	h, err := f.Open()
	if err != nil {
		return out, err
	}
	defer h.Close()
	if err := Plain(h); err != nil {
		return out, err
	}
	out.Mod, out.Newest = f.Mod, f.Name
	_, out.Zoned = ZoneOf(h, f.Size, f.Mod)
	b := make([]byte, min(f.Size, 256<<10))
	n, _ := h.ReadAt(b, f.Size-int64(len(b)))
	var raw []logline.Raw
	lines := strings.Split(strings.TrimRight(string(b[:n]), "\n"), "\n")
	if f.Size > int64(len(b)) && len(lines) > 1 {
		lines = lines[1:]
	}
	lines = lines[max(0, len(lines)-fields.DetectFrom):]
	for _, t := range lines {
		t, _ = logline.Shorten(t)
		raw = append(raw, logline.Raw{Text: t})
	}
	out.Sample = []string{}
	for _, r := range Clear(hide, raw) {
		if r.Text != "" {
			out.Sample = append(out.Sample, r.Text)
		}
	}
	out.Found = fields.Detect(out.Sample)
	return out, nil
}

// Gather finds the files of a source in a folder that was opened safely. open
// judges every single file again.
func Gather(d *os.File, open func(name string) (*os.File, error), pattern string, days int) ([]File, error) {
	names, err := d.Readdirnames(20_000) // a program may write thousands of files
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("folder of a log: %w", err)
	}
	var out []File
	for _, n := range names {
		out = append(out, File{Name: n, Mod: time.Now(), Open: func() (*os.File, error) { return open(n) }})
	}
	out = fill(choose(out, pattern, 0))
	return Pick(out, pattern, days), nil
}

// fill learns the size and the age of files, and leaves out what is no
// ordinary file.
func fill(l []File) []File {
	out := l[:0]
	for _, f := range l {
		h, err := f.Open()
		if err != nil {
			continue
		}
		st, err := h.Stat()
		h.Close()
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		f.Size, f.Mod, f.Ino = st.Size(), st.ModTime(), inode(st)
		out = append(out, f)
	}
	return out
}
