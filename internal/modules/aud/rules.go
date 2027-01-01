package aud

import (
	"context"
	"errors"
	"fmt"
	"syscall"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

const (
	keyAddresses = "aud.addresses-of-people"
	manage       = "audit.manage"

	AddressesFull      = "full"
	AddressesShortened = "shortened" // after fullFor
	AddressesNone      = "none"

	fullFor = 30 * day // the value of an address for an investigation has mostly passed
)

// Minimum is offered as "audit.minimum" by whoever holds a policy about the
// keeping of records. why is its name.
type Minimum func(ctx context.Context) (days int, why string)

type Rules struct {
	KeepDays  int    `json:"keepDays"`
	Addresses string `json:"addresses"`
}

// RulesOut explains the rules with what they mean for this server.
type RulesOut struct {
	Rules
	MinDays int    `json:"minDays"`
	MaxDays int    `json:"maxDays"`
	MinWhy  string `json:"minWhy,omitempty"`
	// Entries of the last 30 days, and the bytes that one takes, tell how large
	// the log becomes.
	PerDay  float64 `json:"perDay"`
	Bytes   int64   `json:"bytes"` // for one entry, about
	Free    int64   `json:"free"`  // on the file system of the records
	Entries int64   `json:"entries"`
	FirstAt string  `json:"firstAt"`
	// Gone is how many entries the present rule removes tonight.
	Gone int64 `json:"gone"`
}

type RulesIn struct {
	KeepDays  int    `json:"keepDays"`
	Addresses string `json:"addresses"`
	Server    string `json:"server"` // its name, as the question shows it
}

func (i RulesIn) Object() core.Object {
	return core.Object{Kind: "server", ID: "server", Name: i.Server}
}

// freeBytes is the free space for the records, or 0 if nobody can tell.
func freeBytes(path string) int64 {
	var s syscall.Statfs_t
	if syscall.Statfs(path, &s) != nil {
		return 0
	}
	return int64(s.Bavail) * int64(s.Bsize) //nolint:gosec,unconvert // the types differ between systems
}

func (m *module) minimum(ctx context.Context) (int, string) {
	if fn, ok := core.Use[Minimum](m.k, "audit.minimum"); ok {
		if n, why := fn(ctx); n > 30 {
			return min(n, 3650), why
		}
	}
	return 30, ""
}

// keepable refuses a kept time below the one of a policy (AUD-06-E1). It is
// asked for every way to change the setting.
func (m *module) keepable(v any) error {
	n, ok := v.(int)
	if !ok {
		return nil
	}
	if least, why := m.minimum(context.Background()); n < least && why != "" {
		f := fault.Spec("AUD-06-E1").With("days", least).With("policy", why)
		f.Message = fmt.Sprintf("A policy demands at least %d days.", least)
		return f
	}
	return nil
}

func (m *module) rules(c *core.Ctx, _ struct{}) (RulesOut, error) {
	s := m.k.Settings
	out := RulesOut{Rules: Rules{KeepDays: s.Int(keyKeep), Addresses: s.String(keyAddresses)}, MaxDays: 3650}
	out.MinDays, out.MinWhy = m.minimum(c)
	var recent int64
	month := core.FormatTime(m.now().Add(-30 * day))
	err := errors.Join(
		m.k.DB().QueryRowContext(c, `SELECT coalesce(max(seq)-min(seq)+1,0), coalesce((SELECT at FROM audit ORDER BY seq LIMIT 1),'') FROM audit`).Scan(&out.Entries, &out.FirstAt),
		m.k.DB().QueryRowContext(c, `SELECT coalesce((SELECT max(seq) FROM audit)-(SELECT seq FROM audit WHERE at >= ? ORDER BY at LIMIT 1)+1,0)`, month).Scan(&recent),
		// The text of the newest rows and, for the indexes and the page, as much again.
		m.k.DB().QueryRowContext(c, `SELECT coalesce(cast(avg(2*(length(detail)+length(object_id)*2+length(object_name)+length(person_name)+length(id)*2+length(action)+length(prev)+length(hash)+120)) AS INTEGER),0) FROM (SELECT * FROM audit ORDER BY seq DESC LIMIT 1000)`).Scan(&out.Bytes),
		m.k.DB().QueryRowContext(c, `SELECT coalesce((SELECT min(seq) FROM audit WHERE at >= ?)-(SELECT min(seq) FROM audit),0)`, core.FormatTime(m.now().Add(-time.Duration(out.KeepDays)*day))).Scan(&out.Gone))
	if err != nil {
		return out, err
	}
	span := 30.0
	if out.FirstAt > month {
		span = max(1, m.now().Sub(core.ParseTime(out.FirstAt)).Hours()/24)
	}
	out.PerDay = float64(recent) / span
	out.Free = freeBytes(m.k.Dirs.Records())
	return out, nil
}

func (m *module) setRules(c *core.Ctx, in RulesIn) (RulesOut, error) {
	s := m.k.Settings
	was := Rules{KeepDays: s.Int(keyKeep), Addresses: s.String(keyAddresses)}
	// Both values are checked before one of them is stored.
	if in.KeepDays < 30 || in.KeepDays > 3650 {
		return RulesOut{}, fault.Invalid("keepDays", "Choose between 30 days and 10 years.")
	}
	if !oneOf(in.Addresses, AddressesFull, AddressesShortened, AddressesNone) {
		return RulesOut{}, fault.Invalid("addresses", "Choose full, shortened or none.")
	}
	if err := m.keepable(in.KeepDays); err != nil {
		return RulesOut{}, err
	}
	c.Note("old", was)
	c.Note("new", Rules{KeepDays: in.KeepDays, Addresses: in.Addresses})
	for key, v := range map[string]any{keyKeep: in.KeepDays, keyAddresses: in.Addresses} {
		if _, err := s.Set(c, c.Person.ID, "", key, v); err != nil {
			return RulesOut{}, err
		}
	}
	return m.rules(c, struct{}{})
}

// ruled follows every change of the rules, whichever page it came from. A
// shorter time is told to all Owners, because it could hide something.
func (m *module) ruled(ctx context.Context) {
	now := Rules{KeepDays: m.k.Settings.Int(keyKeep), Addresses: m.k.Settings.String(keyAddresses)}
	m.k.Audit.Silent(now.Addresses == AddressesNone)
	m.ruleMu.Lock()
	defer m.ruleMu.Unlock()
	was := m.rule
	m.rule = now
	if was.KeepDays == 0 || was.KeepDays <= now.KeepDays {
		return
	}
	by := ""
	if h, err := m.k.Settings.History(ctx, `WHERE key=? ORDER BY id DESC LIMIT 1`, keyKeep); err == nil && len(h) == 1 && h[0].By != "" {
		_ = m.k.DB().QueryRowContext(ctx, `SELECT person_name FROM audit WHERE person=? ORDER BY seq DESC LIMIT 1`, h[0].By).Scan(&by)
	}
	o := core.Object{Kind: "server", ID: "server"}
	d, ok := core.Use[*dsk.Desk](m.k, "desk")
	if !ok {
		return
	}
	body := fmt.Sprintf("Entries stay for %d days instead of %d. Older ones are removed in the next night. ", now.KeepDays, was.KeepDays)
	if by != "" {
		body += "Changed by " + by + "."
	}
	if err := d.TellAll(ctx, dsk.Note{Kind: dsk.KindNews, Module: "AUD", Severity: dsk.Warning, Need: manage, Object: o, Title: "The audit log is kept for a shorter time.", Body: body}); err != nil {
		m.k.Log.Warn("the shorter time was not told", "err", err)
	}
}

// shorten applies the rule about network addresses to old entries.
func (m *module) shorten(ctx context.Context) error {
	m.care.Lock()
	defer m.care.Unlock()
	level, before := core.AddressShort, m.now().Add(-fullFor)
	switch m.k.Settings.String(keyAddresses) {
	case AddressesFull:
		return nil
	case AddressesNone:
		level, before = core.AddressNone, m.now().Add(time.Second)
	}
	n, err := m.k.Audit.Shorten(ctx, core.FormatTime(before), level)
	if n > 0 {
		m.k.Log.Info("network addresses in old audit entries were shortened", "rows", n)
	}
	return err
}

func (m *module) registerRules() {
	k := m.k
	core.Handle(k, core.Action{Name: "audit.rules", Feature: "AUD-06", Risk: core.View, Fresh: core.No}, m.rules)
	core.Handle(k, core.Action{Name: "audit.rules.set", Feature: "AUD-06"}, m.setRules)
	core.Handle(k, core.Action{Name: "audit.mine", Feature: "AUD-06", Permission: core.SignedIn, Risk: core.View, Fresh: core.No}, func(c *core.Ctx, in ListIn) (ListOut, error) {
		in.Person = c.Person.ID
		return m.about(c, in)
	})
	core.Handle(k, core.Action{Name: "audit.about", Feature: "AUD-06", Permission: core.SignedIn, Risk: core.View, Fresh: core.No}, m.report)
}

// about lists the own entries of a person, with everything that is stored.
func (m *module) about(c *core.Ctx, in ListIn) (ListOut, error) {
	r := &reader{c: c, whole: true}
	return m.find(c, in, r, func(core.Object) bool { return true })
}

type AboutIn struct {
	Person string `json:"person"` // empty for oneself
}

func (i AboutIn) Object() core.Object { return core.Object{Kind: "person", ID: i.Person} }

// Report is what NOVA's audit log stores about a person.
type Report struct {
	Person    string    `json:"person"`
	Name      string    `json:"name"`
	At        string    `json:"at"`
	Actions   int64     `json:"actions"` // rows in the log that they caused
	About     int64     `json:"about"`   // rows about them that others caused
	FirstAt   string    `json:"firstAt"`
	LastAt    string    `json:"lastAt"`
	Sessions  int64     `json:"sessions"`
	Addresses []Address `json:"addresses"`
	Rule      Rules     `json:"rule"`
}

// Address is a network address that is still stored.
type Address struct {
	IP     string `json:"ip"`
	Count  int64  `json:"count"`
	LastAt string `json:"lastAt"`
}

func (m *module) report(c *core.Ctx, in AboutIn) (Report, error) {
	if in.Person == "" {
		in.Person = c.Person.ID
	}
	out := Report{Person: in.Person, At: core.FormatTime(m.now()), Addresses: []Address{}, Rule: Rules{KeepDays: m.k.Settings.Int(keyKeep), Addresses: m.k.Settings.String(keyAddresses)}}
	if in.Person != c.Person.ID && !c.MayAll(read) {
		return out, fault.NotFound()
	}
	db := m.k.DB()
	err := errors.Join(
		db.QueryRowContext(c, `SELECT count(*), coalesce(min(at),''), coalesce(max(at),''), count(DISTINCT nullif(session,'')) FROM audit WHERE person=?`, in.Person).Scan(&out.Actions, &out.FirstAt, &out.LastAt, &out.Sessions),
		db.QueryRowContext(c, `SELECT count(*) FROM audit WHERE object_kind='person' AND object_id=? AND person<>?`, in.Person, in.Person).Scan(&out.About),
		db.QueryRowContext(c, `SELECT coalesce((SELECT person_name FROM audit WHERE person=? ORDER BY seq DESC LIMIT 1),'')`, in.Person).Scan(&out.Name))
	if err != nil {
		return out, err
	}
	if out.Actions+out.About == 0 && in.Person != c.Person.ID {
		return out, fault.NotFound()
	}
	rows, err := db.QueryContext(c, `SELECT ip, count(*), max(at) FROM audit WHERE person=? AND ip<>'' GROUP BY ip ORDER BY max(at) DESC LIMIT 200`, in.Person)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var a Address
		if err := rows.Scan(&a.IP, &a.Count, &a.LastAt); err != nil {
			return out, err
		}
		out.Addresses = append(out.Addresses, a)
	}
	return out, rows.Err()
}
