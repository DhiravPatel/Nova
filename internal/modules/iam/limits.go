package iam

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
)

// The life of a session (IAM-08): one clock starts again with each activity,
// the other never.

const limitsByRole = "iam.session-limits-by-role"

const (
	leastIdle, mostIdle         = 5, 30 * 24 * 60 // minutes
	leastAbsolute, mostAbsolute = 1, 90 * 24      // hours
)

var errTooLong = fault.Spec("IAM-08-E2").WithStatus(422)

// Limit is a pair of limits: minutes without activity, and hours in all.
type Limit struct {
	Idle     int `json:"idle"`
	Absolute int `json:"absolute"`
}

type RoleLimit struct {
	Role string `json:"role"`
	Limit
}

var lengthRule = regexp.MustCompile(`^([0-9]{1,5})(min|h|d)$`)

func minutesOf(s string) (int, bool) {
	x := lengthRule.FindStringSubmatch(s)
	if x == nil {
		return 0, false
	}
	n, _ := strconv.Atoi(x[1])
	return n * map[string]int{"min": 1, "h": 60, "d": 24 * 60}[x[2]], true
}

// parseRoleLimits reads “Viewer 7d 90d; Administrator 30min 12h”.
func parseRoleLimits(s string) ([]RoleLimit, error) {
	out := []RoleLimit{}
	for part := range strings.SplitSeq(s, ";") {
		f := strings.Fields(part)
		if len(f) == 0 {
			continue
		}
		bad := fault.Invalid(limitsByRole, "Write a role, the time without activity and the latest end, for example “Viewer 7d 90d”.")
		if len(f) != 3 {
			return nil, bad
		}
		idle, ok1 := minutesOf(f[1])
		absolute, ok2 := minutesOf(f[2])
		x := RoleLimit{f[0], Limit{idle, absolute / 60}}
		if !ok1 || !ok2 || !slices.Contains(catalog.Roles, x.Role) || slices.ContainsFunc(out, func(y RoleLimit) bool { return y.Role == x.Role }) {
			return nil, bad
		}
		if err := x.check("roles"); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, nil
}

func (l Limit) check(field string) error {
	switch {
	case l.Absolute > mostAbsolute:
		return errTooLong.With("field", field)
	case l.Absolute < leastAbsolute:
		return fault.Invalid(field, "A session lasts at least one hour.")
	case l.Idle < leastIdle || l.Idle > mostIdle:
		return fault.Invalid(field, "A session can be without activity for five minutes to thirty days.")
	case l.Idle > l.Absolute*60:
		return fault.Spec("SET-02-E1").With("field", field).With("idleMin", l.Idle).With("absoluteHours", l.Absolute)
	}
	return nil
}

func short(minutes int) string {
	switch {
	case minutes%(24*60) == 0:
		return strconv.Itoa(minutes/24/60) + "d"
	case minutes%60 == 0:
		return strconv.Itoa(minutes/60) + "h"
	}
	return strconv.Itoa(minutes) + "min"
}

func roleText(l []RoleLimit) string {
	var out []string
	for _, x := range l {
		out = append(out, x.Role+" "+short(x.Idle)+" "+short(x.Absolute*60))
	}
	return strings.Join(out, "; ")
}

// exception is the limit of the strongest role, if it has one of its own.
func (m *Module) exception(roles []string) *RoleLimit {
	s := m.k.Settings.String(limitsByRole)
	if s == "" {
		return nil
	}
	l, err := parseRoleLimits(s)
	if err != nil {
		return nil
	}
	return exceptionIn(l, roles)
}

func exceptionIn(l []RoleLimit, roles []string) *RoleLimit {
	for _, r := range catalog.Roles { // the strongest comes first
		if !slices.Contains(roles, r) {
			continue
		}
		if i := slices.IndexFunc(l, func(x RoleLimit) bool { return x.Role == r }); i >= 0 {
			return &l[i]
		}
		return nil
	}
	return nil
}

// endOf is when a session ends without further activity, on the steady clock.
func (m *Module) endOf(r *row) int64 {
	idle, absolute := m.limits(r.mode, r.stay, r.display, r.roles)
	return min(r.active+idle.Milliseconds(), r.born+absolute.Milliseconds())
}

// Left tells a page how long its session lives, in seconds.
type Left struct {
	Idle  int `json:"idle"`  // without activity from now on
	Limit int `json:"limit"` // in any case
	Lock  int `json:"lock"`  // without activity until the screen is locked; 0 is never
}

func (m *Module) left(c *core.Ctx) (out Left, err error) {
	var r row
	var created, seen string
	var born, active int64
	err = m.k.DB().QueryRowContext(c, `SELECT s.mode, s.stay, s.created_at, s.seen_at, s.born, s.active, s.display, coalesce((SELECT never_lock FROM iam_device d WHERE d.id = s.mark), 0)
	  FROM iam_session s WHERE s.id = ?`, c.Session.ID).Scan(&r.mode, &r.stay, &created, &seen, &born, &active, &r.display, &r.neverLock)
	if err != nil {
		return out, err
	}
	r.times(born, active, created, seen)
	r.person = c.Person.ID
	r.roles = c.Person.Roles
	now := m.steady()
	idle, absolute := m.limits(r.mode, r.stay, r.display, r.roles)
	out.Idle = int((r.active + idle.Milliseconds() - now) / 1000)
	out.Limit = int((r.born + absolute.Milliseconds() - now) / 1000)
	if t := m.lockTime(r.person, r.neverLock); t > 0 && !r.display {
		out.Lock = int(t.Seconds())
	}
	return out, nil
}

// Limits are all rules together, as the page shows and sends them.
type Limits struct {
	Tunnel Limit       `json:"tunnel"`
	Public Limit       `json:"public"`
	Roles  []RoleLimit `json:"roles"`
	// Display is the life of a browser that only shows things, in days.
	Display int `json:"display"`
	// Lock is the longest time until the screen is locked, in minutes; 0
	// leaves it to each person.
	Lock int `json:"lock"`
}

type LimitsOut struct {
	Now         Limits `json:"now"`
	Recommended Limits `json:"recommended"`
	Mode        string `json:"mode"` // of this browser
}

type LimitsIn struct {
	Limits
	// Anyway accepts that this signs the asking person out soon.
	Anyway bool   `json:"anyway,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// LimitsLook says what a choice means before it is made.
type LimitsLook struct {
	// SignsOut is true if the session of the asking person ends within an
	// hour; Minutes is how soon.
	SignsOut bool `json:"signsOut"`
	Minutes  int  `json:"minutes"`
	// Ends counts the other sessions that end within a minute.
	Ends int `json:"ends"`
}

var limitKeys = []struct {
	key string
	of  func(*Limits) *int
}{
	{"iam.idle-limit-in-a-tunnel", func(l *Limits) *int { return &l.Tunnel.Idle }},
	{"iam.absolute-limit-in-a-tunnel", func(l *Limits) *int { return &l.Tunnel.Absolute }},
	{"iam.idle-limit-on-a-public-address", func(l *Limits) *int { return &l.Public.Idle }},
	{"iam.absolute-limit-on-a-public-address", func(l *Limits) *int { return &l.Public.Absolute }},
	{displayDays, func(l *Limits) *int { return &l.Display }},
	{lockMost, func(l *Limits) *int { return &l.Lock }},
}

func (m *Module) registerLimits() {
	a := core.Action{Feature: "IAM-08", Permission: policy, Risk: core.View}
	act := func(name string) core.Action { x := a; x.Name = name; return x }
	core.Handle(m.k, act("iam.limits.get"), func(c *core.Ctx, _ empty) (LimitsOut, error) {
		out := LimitsOut{Now: m.limitsNow(), Mode: mode(c.Meta)}
		out.Recommended = Limits{Roles: []RoleLimit{}}
		for _, x := range limitKeys {
			d, _ := m.k.Settings.Def(x.key)
			*x.of(&out.Recommended) = d.Default.(int)
		}
		return out, nil
	})
	core.Handle(m.k, act("iam.limits.look"), func(c *core.Ctx, in LimitsIn) (LimitsLook, error) {
		if err := in.check(); err != nil {
			return LimitsLook{}, err
		}
		return m.look(c, in.Limits)
	})
	set := act("iam.limits.set")
	set.Risk = core.Change
	core.Handle(m.k, set, m.setLimits)
}

func (m *Module) limitsNow() (out Limits) {
	for _, x := range limitKeys {
		*x.of(&out) = m.k.Settings.Int(x.key)
	}
	out.Roles, _ = parseRoleLimits(m.k.Settings.String(limitsByRole))
	if out.Roles == nil {
		out.Roles = []RoleLimit{}
	}
	return out
}

func (l Limits) check() error {
	if err := l.Tunnel.check("tunnel"); err != nil {
		return err
	}
	if err := l.Public.check("public"); err != nil {
		return err
	}
	if l.Public.Idle > 7*24*60 || l.Public.Absolute > 30*24 {
		return fault.Invalid("public", "On a public address a session lasts at most thirty days, and seven days without activity.")
	}
	if l.Display > 90 {
		return errTooLong.With("field", "display")
	}
	if l.Display < 1 {
		return fault.Invalid("display", "A display lasts for 1 to 90 days.")
	}
	if l.Lock < 0 || l.Lock > 480 {
		return fault.Invalid("lock", "Choose at most eight hours.")
	}
	_, err := parseRoleLimits(roleText(l.Roles))
	if err != nil {
		return fault.From(err).With("field", "roles")
	}
	return nil
}

// of is what limits() would answer with these values.
func (l Limits) of(r *row) (idle, absolute time.Duration) {
	if r.display {
		d := time.Duration(l.Display) * 24 * time.Hour
		return d, d
	}
	x := l.Tunnel
	if r.mode == "public" {
		x = l.Public
	}
	if e := exceptionIn(l.Roles, r.roles); e != nil {
		x = e.Limit
	}
	idle, absolute = time.Duration(x.Idle)*time.Minute, time.Duration(x.Absolute)*time.Hour
	if r.stay || idle > absolute {
		idle = absolute
	}
	return idle, absolute
}

func (m *Module) look(c *core.Ctx, l Limits) (out LimitsLook, err error) {
	rows, err := m.k.DB().QueryContext(c, `SELECT s.id, s.mode, s.stay, s.created_at, s.seen_at, s.born, s.active, s.display,
	    coalesce((SELECT group_concat(role) FROM iam_right WHERE person = s.person AND role <> '' AND session = '' AND ended_at = ''), '') FROM iam_session s WHERE s.state <> 'ended'`)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	now := m.steady()
	for rows.Next() {
		var r row
		var created, seen, roles string
		var born, active int64
		if err := rows.Scan(&r.id, &r.mode, &r.stay, &created, &seen, &born, &active, &r.display, &roles); err != nil {
			return out, err
		}
		r.times(born, active, created, seen)
		r.roles = strings.Split(roles, ",")
		idle, absolute := l.of(&r)
		if c.Session.ID == r.id {
			// Its person is active at this moment.
			if left := r.born + absolute.Milliseconds() - now; left < time.Hour.Milliseconds() {
				out.SignsOut, out.Minutes = true, int(max(0, left)/60_000)
			}
			continue
		}
		if m.over(&r, now) == "" && (now-r.born >= absolute.Milliseconds() || now-r.active >= idle.Milliseconds()) {
			out.Ends++
		}
	}
	return out, rows.Err()
}

func (m *Module) setLimits(c *core.Ctx, in LimitsIn) (out LimitsOut, err error) {
	if err := in.check(); err != nil {
		return out, err
	}
	if r := []rune(strings.TrimSpace(in.Reason)); len(r) > 500 || !printable(string(r)) {
		return out, fault.Invalid("reason", "Enter at most 500 characters.")
	}
	look, err := m.look(c, in.Limits)
	if err != nil {
		return out, err
	}
	if look.SignsOut && !in.Anyway {
		f := fault.Spec("IAM-08-E1").WithStatus(409).With("minutes", look.Minutes)
		when := "in " + minutes(time.Duration(look.Minutes)*time.Minute)
		if look.Minutes == 0 {
			when = "at once"
		}
		f.Message = strings.Replace(f.Message, "in four minutes", when, 1)
		return out, f
	}
	before := m.limitsNow()
	m.together.Lock()
	defer m.together.Unlock()
	m.batch.Store(true)
	set := func(key string, v any) error {
		_, err := m.k.Settings.Change(c, core.SettingWish{By: c.Person.ID, Key: key, Value: v, Reason: strings.TrimSpace(in.Reason)})
		return err
	}
	for _, x := range limitKeys {
		if v := *x.of(&in.Limits); v != *x.of(&before) {
			if err = set(x.key, v); err != nil {
				break
			}
		}
	}
	if text := roleText(in.Roles); err == nil && text != roleText(before.Roles) {
		err = set(limitsByRole, text)
	}
	m.batch.Store(false)
	now := m.limitsNow()
	c.Note("old", before)
	c.Note("new", now)
	m.limitsChanged(c)
	return LimitsOut{Now: now, Mode: mode(c.Meta)}, err
}

// limitsChanged tells the other modules. The sessions follow by themselves:
// each request compares them, and sweep every thirty seconds.
func (m *Module) limitsChanged(context.Context) {
	if m.batch.Load() {
		return
	}
	now := m.limitsNow()
	roles := make([]string, 0, len(now.Roles))
	for _, r := range now.Roles {
		roles = append(roles, r.Role)
	}
	m.k.Emit("access.policy-changed", core.Object{Kind: "policy", ID: "sessions", Name: "Life of a session"}, core.Data{"limits": now, "roles": roles,
		"text": fmt.Sprintf("tunnel %s/%s, public %s/%s", short(now.Tunnel.Idle), short(now.Tunnel.Absolute*60), short(now.Public.Idle), short(now.Public.Absolute*60))})
}
