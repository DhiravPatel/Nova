package logs

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline/fields"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/modules/iam"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Unread is a source that is not shown, with the reason.
type Unread struct {
	Source int          `json:"source"` // -1 if it was not found for this person
	Key    string       `json:"key"`
	Fault  *fault.Fault `json:"fault"`
}

// ViewIn is all logs in one view (LOG-01).
type ViewIn struct {
	Sources []string `json:"sources"`
	// Last is the period in seconds; 0 begins with the last lines, whatever
	// their age.
	Last    int      `json:"last,omitempty"`
	Columns []string `json:"columns,omitempty"`
	Ask
}

const (
	mostViewed  = 20
	mostColumns = 8
	longestBack = 3660 * 24 * time.Hour
)

func checkColumns(l []string) error {
	if len(l) > mostColumns {
		return fault.Invalid("columns", "Choose at most 8 columns.")
	}
	for _, n := range l {
		if n == "" || len(n) > 100 {
			return fault.Invalid("columns", "Choose one of the fields.")
		}
	}
	return nil
}

// notFound is LOG-01-E1 for sources that the person may not read, or that are
// gone. Both look the same.
func notFound(missing []string, of int) (out []Unread) {
	for _, k := range missing {
		out = append(out, Unread{Source: -1, Key: k, Fault: unreadable(len(missing), of)})
	}
	return out
}

func unreadable(n, of int) *fault.Fault {
	f := fault.Spec("LOG-01-E1").With("count", n).With("of", of)
	f.Message = fmt.Sprintf("%s of %d sources cannot be read: missing right, or it is gone.", number(n), of)
	return f
}

func number(n int) string {
	if n == 1 {
		return "One"
	}
	return strconv.Itoa(n)
}

func (m *Module) view(c *core.Ctx, in ViewIn, s *rpc.Stream) error {
	if err := checkColumns(in.Columns); err != nil {
		return err
	}
	if in.Last < 0 || time.Duration(in.Last)*time.Second > longestBack {
		return fault.Invalid("last", "Choose a period.")
	}
	found, missing, err := m.find(c, in.Sources, true)
	if err != nil {
		return err
	}
	if len(found) == 0 {
		return unreadable(len(missing), len(missing)).With("unread", missing)
	}
	if len(found) > mostViewed {
		return fault.New(422, "LOG-MANY-SOURCES", "These are more than 20 sources.", "Choose fewer of them for the live view, or search them.")
	}
	var src []Source
	var names []string
	unread := notFound(missing, len(found)+len(missing))
	for _, x := range found {
		one, err := x.source(c, in.Columns)
		if err != nil {
			unread = append(unread, Unread{Source: -1, Key: x.Key, Fault: fault.From(err)})
			continue
		}
		src, names = append(src, one), append(names, x.Name)
	}
	if len(src) == 0 {
		return unread[0].Fault
	}
	if err := m.opened(c, names); err != nil {
		return err
	}
	if in.Last > 0 && in.Since == "" {
		in.Since = time.Now().Add(-time.Duration(in.Last) * time.Second).UTC().Format(time.RFC3339Nano)
		if in.Lines == 0 {
			in.Lines = 2000
		}
	}
	if len(unread) > 0 {
		if err := s.Send(Message{Seq: 0, Entries: []Entry{}, Unread: unread}); err != nil {
			return err
		}
	}
	return m.Follow(c, s, in.Ask, src)
}

// opened records that somebody has read the logs of a production server.
func (m *Module) opened(c *core.Ctx, names []string) error {
	i, ok := core.Use[*iam.Module](m.k, "iam")
	if !ok || !i.Server(core.Meta{}).Production {
		return nil
	}
	return c.Record("done", core.Data{"sources": names[:min(len(names), 20)], "count": len(names)})
}

// ---- one entry ---------------------------------------------------------------

type EntryIn struct {
	Source string `json:"source"`
	Pos    string `json:"pos"`
	Before int    `json:"before"`
	After  int    `json:"after"`
	// Full opens one long entry, up to 4 MB.
	Full bool `json:"full,omitempty"`
}

// Detail is an entry with everything that is known about it (LOG-04).
type Detail struct {
	Entry
	Format  string         `json:"format"`
	Message string         `json:"message"`
	Details []fields.Field `json:"details"`
	// Spot is the place in the code that an error names.
	Spot *fields.Spot `json:"spot,omitempty"`
}

type EntryOut struct {
	Entries []Detail `json:"entries"`
	At      int      `json:"at"` // index of the asked one
}

func (m *Module) entry(c *core.Ctx, in EntryIn) (out EntryOut, err error) {
	if in.Before < 0 || in.Before > 100 || in.After < 0 || in.After > 100 || in.Pos == "" || len(in.Pos) > 1000 {
		return out, fault.Invalid("before", "Choose 0 to 100 entries.")
	}
	found, _, err := m.find(c, []string{in.Source}, false)
	if err != nil {
		return out, err
	}
	if len(found) != 1 {
		return out, gone
	}
	x := found[0]
	a, err := x.around(c, m, logapi.AroundIn{Pos: in.Pos, Before: in.Before, Behind: in.After, Full: in.Full})
	if err != nil {
		if fault.From(err).Code == "NOT-FOUND" {
			return out, fault.New(410, "LOG-ENTRY-GONE", "This entry is not in the log any more.", "It was removed by the rotation, or its file has another name now. Search for it again.")
		}
		return out, err
	}
	out.Entries, out.At = []Detail{}, a.At
	r := &refiner{m: m, src: &Source{Object: x.at, Name: x.Name, Key: x.Key, Read: x.reader}}
	r.reset()
	last := int64(0)
	for _, l := range a.Lines {
		if l.At == 0 {
			zone, _ := scan.ZoneBy(x.Zone)
			if t, ok := fields.Time(l.Text, zone, time.Now()); ok {
				l.At = t.T.UnixNano()
			} else {
				l.At = last
			}
		}
		last = l.At
		e := r.refine(l)
		line, _ := x.reader.Read(e.Text)
		d := Detail{Entry: e, Format: line.Format, Message: line.Message, Details: line.Fields}
		d.Level, d.Fields = cmp.Or(e.Level, line.Level), nil
		if e.From != "" {
			d.Details = append([]fields.Field{{Name: "program", Value: e.From}}, d.Details...)
		}
		for t := range strings.SplitSeq(e.Text, "\n") {
			if s, ok := fields.Place(t); ok {
				d.Spot = &s
				break
			}
		}
		out.Entries = append(out.Entries, d)
	}
	return out, nil
}

// ---- formats (LOG-04) --------------------------------------------------------

type FormatIn struct {
	Source string `json:"source"`
	// Format or Own is tried; without both the format is found.
	Format string `json:"format,omitempty"`
	Own    string `json:"own,omitempty"`
}

type FormatOut struct {
	Format string `json:"format"`
	Fits   int    `json:"fits"`
	Of     int    `json:"of"`
	// Not are lines that do not fit, Example is one that does.
	Not     []string     `json:"not"`
	Example *fields.Line `json:"example,omitempty"`
	Text    string       `json:"text,omitempty"`
	// Warning is LOG-04-E1.
	Warning *fault.Fault `json:"warning,omitempty"`
	// Before is another format that this source had the last time.
	Before string `json:"before,omitempty"`
}

func (m *Module) format(c *core.Ctx, in FormatIn) (out FormatOut, err error) {
	out.Not = []string{}
	if in.Own != "" {
		if err := ownPattern(in.Own); err != nil {
			return out, err
		}
	}
	r, err := logapi.Reader(logapi.Target{Format: in.Format, Own: in.Own})
	if err != nil {
		return out, err
	}
	found, _, err := m.find(c, []string{in.Source}, false)
	if err != nil {
		return out, err
	}
	if len(found) != 1 {
		return out, gone
	}
	x := found[0]
	lines, err := m.sample(c, x)
	if err != nil {
		return out, err
	}
	if len(lines) == 0 {
		return out, fault.New(409, "LOG-NO-LINES", "This source has no entries yet.", "Try it again when something was written.")
	}
	var f fields.Found
	if in.Format == "" && in.Own == "" {
		f = fields.Detect(lines)
		r.Format = f.Format
		if x.Seen != "" && x.Seen != f.Format && x.Format == "" {
			out.Before = x.Seen
		}
	} else {
		var not []string
		f, not = r.Fits(lines)
		out.Not = append(out.Not, not...)
	}
	out.Format, out.Fits, out.Of = cmp.Or(f.Format, r.Format), f.Fits, f.Of
	for _, t := range slices.Backward(lines) {
		if l, ok := r.Read(t); ok {
			out.Example, out.Text = &l, t
			break
		}
	}
	if (in.Format != "" || in.Own != "") && f.Fits < f.Of {
		w := fault.Spec("LOG-04-E1").With("fits", f.Fits).With("of", f.Of)
		w.Message = fmt.Sprintf("This pattern fits %d of %d lines.", f.Fits, f.Of)
		out.Warning = w
	}
	return out, nil
}

// sample reads the last lines of a source, without secrets.
func (m *Module) sample(c *core.Ctx, x *from) ([]string, error) {
	src, err := x.source(c, nil)
	if err != nil {
		return nil, err
	}
	l, err := m.Tail(c, src, logapi.Place{Lines: fields.DetectFrom, Limit: fields.DetectFrom})
	if err != nil {
		return nil, err
	}
	var out []string
	var j fields.Joiner
	for _, e := range l {
		if t := strings.TrimRight(e.Text, "\r"); t != "" && !j.Continues(t) {
			out = append(out, t)
		}
	}
	return out, nil
}
