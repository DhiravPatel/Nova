package logs

import (
	"cmp"
	"context"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline/scan"
)

// LOG-08 shows how much every source holds and writes, what it writes most, and
// the fitting rule. NOVA does not change the rules of the system by itself:
// the closed list of the Privileged Helper has no action for it.

// floodTime: a source that fills its limit faster than this is a flood.
const floodTime = 4

// flow notes how much a source has written, and reports a flood once a day.
func (m *Module) flow(c *core.Ctx, s gathered, hour time.Time) {
	if s.first { // the past is no growth
		return
	}
	key := s.x.Key
	if _, err := m.k.Volatile.Exec(c, `INSERT INTO log_flow VALUES (?,?,?,?) ON CONFLICT DO UPDATE SET bytes=bytes+excluded.bytes, entries=entries+excluded.entries`, key, core.FormatTime(hour), s.read, s.looked); err != nil {
		m.k.Log.Error("the growth of a log was not stored", "err", err)
		return
	}
	var n int64
	if err := m.k.Volatile.Read().QueryRowContext(c, `SELECT coalesce(sum(bytes),0) FROM log_flow WHERE key=? AND hour>=?`, key, core.FormatTime(hour)).Scan(&n); err != nil {
		return
	}
	limit := m.limit()
	if n < limit/floodTime {
		return
	}
	res, err := m.k.Volatile.Exec(c, `INSERT INTO log_flood VALUES (?1,?2) ON CONFLICT (key) DO UPDATE SET at=excluded.at WHERE at<?3`, key, core.Now(), core.FormatTime(time.Now().Add(-24*time.Hour)))
	if err != nil {
		return
	}
	if k, _ := res.RowsAffected(); k > 0 {
		m.k.Emit("log.source-flooding", s.x.at, core.Data{"source": s.x.Name, "key": key, "bytesPerHour": n})
	}
}

// Stored is one source with its size and its growth.
type Stored struct {
	Key         string `json:"key"`
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Path        string `json:"path,omitempty"`
	ProjectName string `json:"projectName,omitempty"`
	// Size is -1 if only the engine knows it.
	Size int64 `json:"size"`
	// Hour and Day are bytes written in the last full hour and the last day.
	Hour    int64 `json:"hour"`
	Day     int64 `json:"day"`
	Entries int64 `json:"entries"` // in the last day
	Kept    bool  `json:"kept"`
	// Above: larger than the limit. Flood: it fills the limit within hours.
	Above bool `json:"above"`
	Flood bool `json:"flood"`
	// Rule: NOVA can write a proposal for it.
	Rule bool `json:"rule"`
}

type StorageOut struct {
	Sources []Stored `json:"sources"`
	Limit   int64    `json:"limit"` // bytes for each source
	Days    int      `json:"days"`
	// Since is how long the growth is known.
	Since   string       `json:"since,omitempty"`
	Missing *fault.Fault `json:"missing,omitempty"`
}

func (m *Module) storage(c *core.Ctx, _ struct{}) (out StorageOut, err error) {
	out.Sources, out.Limit, out.Days = []Stored{}, m.limit(), int(m.k.Settings.Int(setKeep))
	l, err := m.list(c, listIn{})
	if err != nil {
		return out, err
	}
	out.Missing = l.Missing
	hour := time.Now().UTC().Truncate(time.Hour)
	type sum struct{ hour, day, entries int64 }
	sums := map[string]*sum{}
	rows, err := m.k.Volatile.Read().QueryContext(c, `SELECT key,hour,bytes,entries FROM log_flow WHERE hour>?`, core.FormatTime(hour.Add(-24*time.Hour)))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, h string
		var b, n int64
		if err := rows.Scan(&k, &h, &b, &n); err != nil {
			return out, err
		}
		s := sums[k]
		if s == nil {
			s = &sum{}
			sums[k] = s
		}
		s.day += b
		s.entries += n
		if h >= core.FormatTime(hour.Add(-time.Hour)) {
			s.hour = max(s.hour, b)
		}
		if out.Since == "" || h < out.Since {
			out.Since = h
		}
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	for _, x := range l.Sources {
		if x.Kind == logapi.Kernel || x.Kind == logapi.Service { // parts of the journal
			continue
		}
		f, err := m.known(c, x.Key)
		if err != nil || !c.MayAt("logs.manage", f.at) {
			continue
		}
		s := Stored{Key: x.Key, Kind: x.Kind, Name: x.Name, Path: x.Path, ProjectName: x.ProjectName, Size: x.Size, Kept: x.Kept}
		switch x.Kind {
		case logapi.Added:
			s.Size = -1
			if a, err := m.addedOne(c, f.id); err == nil && (a.Helper || a.Account == c.Person.Account) {
				if k, err := m.inspect(c, a.Path, a.Helper); err == nil {
					s.Size = k.Size
				}
			}
		case "container", "program", "release":
			s.Size = -1
		}
		if n := sums[x.Key]; n != nil {
			s.Hour, s.Day, s.Entries = n.hour, n.day, n.entries
		}
		s.Above, s.Flood = s.Size > out.Limit, s.Hour >= out.Limit/floodTime
		s.Rule = !s.Kept && (x.Kind == keyJournal || x.Kind == logapi.File || x.Kind == logapi.Added)
		out.Sources = append(out.Sources, s)
	}
	slices.SortStableFunc(out.Sources, func(a, b Stored) int {
		return cmp.Or(cmp.Compare(b.Day, a.Day), cmp.Compare(b.Size, a.Size), cmp.Compare(a.Name, b.Name))
	})
	return out, nil
}

// Noise is a message that a source writes often.
type Noise struct {
	Title string `json:"title"`
	From  string `json:"from,omitempty"`
	Level string `json:"level,omitempty"`
	Count int64  `json:"count"`
	// Share of all entries that were looked at.
	Share float64 `json:"share"`
}

type NoisyOut struct {
	Messages []Noise `json:"messages"`
	Looked   int64   `json:"looked"`
	Hours    int     `json:"hours"`
	Short    bool    `json:"short"` // only a part was read
}

type keyIn struct {
	Key string `json:"key"`
}

func (m *Module) stored1(c *core.Ctx, key string) (*from, error) {
	x, err := m.known(c, key)
	if err != nil || !x.may(c, false) || !c.MayAt("logs.manage", x.at) {
		return nil, gone
	}
	return x, nil
}

func (m *Module) noisy(c *core.Ctx, in keyIn) (out NoisyOut, err error) {
	out.Messages, out.Hours = []Noise{}, 1
	x, err := m.stored1(c, in.Key)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(c, time.Minute)
	defer cancel()
	q := scan.Query{Group: true, Bytes: perRun, From: time.Now().Add(-time.Hour).UnixNano()}
	var groups []scan.Group
	var failed *fault.Fault
	m.each(c.With(ctx), []*from{x}, q, func(int) string { return "" }, func(_ int, p scan.Part) {
		groups = append(groups, p.Groups...)
		out.Looked += p.Looked
		out.Short = out.Short || p.Short != ""
		if p.Fault != nil {
			failed = p.Fault
		}
	}, 30)
	if failed != nil {
		return out, failed
	}
	var all int64
	for _, g := range groups {
		all += g.Count
	}
	slices.SortFunc(groups, func(a, b scan.Group) int { return cmp.Or(cmp.Compare(b.Count, a.Count), cmp.Compare(a.Key, b.Key)) })
	h := m.hide.Load()
	for _, g := range groups[:min(len(groups), 20)] {
		out.Messages = append(out.Messages, Noise{Title: h.Text(g.Title), From: g.Unit, Level: g.Level, Count: g.Count, Share: float64(g.Count) / float64(max(all, 1))})
	}
	return out, nil
}

// RuleOut is a proposal in the own way of the place (LOG-08): a rule for
// logrotate, or the settings of the journal. A person looks at it and saves it.
type RuleOut struct {
	Path string `json:"path"`
	Text string `json:"text"`
	// Then is what has to be done so that it counts.
	Then string `json:"then"` // rotate, journal
}

var notPlain = regexp.MustCompile(`[^a-z0-9-]+`)

// rule writes a proposal. NOVA's own rule has a file of its own, so that the
// rules of the distribution stay untouched.
func (m *Module) rule(c *core.Ctx, in keyIn) (out RuleOut, err error) {
	x, err := m.stored1(c, in.Key)
	if err != nil {
		return out, err
	}
	if x.Kept {
		return out, fault.New(409, "LOG-KEPT", "This source is marked as one that is never shortened.", "Take the mark away first, if no rule forbids it.")
	}
	days, mb := m.k.Settings.Int(setKeep), m.k.Settings.Int(setSize)
	if x.Kind == keyJournal {
		return RuleOut{Path: "/etc/systemd/journald.conf.d/50-nova.conf", Then: "journal", Text: fmt.Sprintf("# Proposed by NOVA.\n[Journal]\nSystemMaxUse=%dM\nMaxRetentionSec=%dday\nCompress=yes\n", mb, days)}, nil
	}
	p := x.Path
	if x.Kind == logapi.File {
		l, err := core.Call[[]logapi.Source](c, c.Helper(), logapi.OpSources, struct{}{})
		if err != nil {
			return out, err
		}
		for _, s := range l {
			if s.Kind == logapi.File && s.Name == x.id {
				p = s.Path
			}
		}
	}
	if x.Kind != logapi.File && x.Kind != logapi.Added || p == "" || strings.ContainsAny(p, "\"\\\n{}") {
		return out, fault.New(409, "LOG-NO-RULE", "This source has no file that the system could rotate.", "Containers have their own limit under Containers.")
	}
	name := strings.Trim(notPlain.ReplaceAllString(strings.ToLower(strings.TrimSuffix(path.Base(p), path.Ext(p))), "-"), "-")
	// copytruncate works for every program: nothing has to reopen its file.
	return RuleOut{Path: "/etc/logrotate.d/nova-" + cmp.Or(name, "log"), Then: "rotate", Text: fmt.Sprintf("# Proposed by NOVA.\n\"%s\" {\n    daily\n    maxsize %dM\n    rotate %d\n    maxage %d\n    compress\n    delaycompress\n    missingok\n    notifempty\n    copytruncate\n}\n", p, max(mb/4, 1), days, days)}, nil
}

// limit of each source in bytes.
func (m *Module) limit() int64 { return int64(m.k.Settings.Int(setSize)) << 20 }
