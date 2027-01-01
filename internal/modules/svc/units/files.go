package units

import (
	"context"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// Enable has units start with the server. changed is false for those that
// have no place for it: only others start them.
func (b *Bus) Enable(ctx context.Context, name string) (possible bool, err error) {
	var l [][]any
	err = b.call(ctx, manager, mgr+"EnableUnitFiles", []string{name}, false, false).Store(&possible, &l)
	return possible, err
}

func (b *Bus) Disable(ctx context.Context, name string) error {
	return b.call(ctx, manager, mgr+"DisableUnitFiles", []string{name}, false).Err
}

// Mask makes a start impossible, also for others. Unmask takes it back.
func (b *Bus) Mask(ctx context.Context, name string) error {
	return b.call(ctx, manager, mgr+"MaskUnitFiles", []string{name}, false, false).Err
}

func (b *Bus) Unmask(ctx context.Context, name string) error {
	return b.call(ctx, manager, mgr+"UnmaskUnitFiles", []string{name}, false).Err
}

// Reload has systemd read all definitions again. It starts and stops nothing.
func (b *Bus) Reload(ctx context.Context) error {
	return b.call(ctx, manager, mgr+"Reload").Err
}

// Version is the number of systemd, or 0.
func (b *Bus) Version(ctx context.Context) int {
	var v dbus.Variant
	if b.call(ctx, manager, props+"Get", dest+".Manager", "Version").Store(&v) != nil {
		return 0
	}
	s, _ := v.Value().(string)
	n := 0
	for _, c := range []byte(s) {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// Clock is what a timer knows beyond a unit.
type Clock struct {
	Calendar []string // the rules, in systemd's own notation
	// Every and After have the name of the setting and its time.
	After      []After
	Next       time.Time // zero if it waits for nothing
	Last       time.Time
	Persistent bool
	Spread     time.Duration
	Exact      time.Duration
	Result     string
}

type After struct {
	Base string
	Time time.Duration
}

// Timer reads the times of a timer.
func (b *Bus) Timer(ctx context.Context, name string) (Clock, error) {
	var c Clock
	var p dbus.ObjectPath
	if err := b.call(ctx, manager, mgr+"LoadUnit", name).Store(&p); err != nil {
		if noUnit(err) {
			return c, ErrNoUnit
		}
		return c, Silent(err)
	}
	m, err := b.all(ctx, p, "Timer")
	if err != nil {
		if noUnit(err) {
			return c, ErrNoUnit
		}
		return c, Silent(err)
	}
	for _, x := range get[[][]any](m, "TimersCalendar") {
		if len(x) > 1 {
			if s, ok := x[1].(string); ok {
				c.Calendar = append(c.Calendar, s)
			}
		}
	}
	for _, x := range get[[][]any](m, "TimersMonotonic") {
		if len(x) > 1 {
			s, _ := x[0].(string)
			n, _ := x[1].(uint64)
			c.After = append(c.After, After{s, time.Duration(n) * time.Microsecond}) //nolint:gosec // a time of a timer
		}
	}
	c.Next, c.Last = moment(get[uint64](m, "NextElapseUSecRealtime")), moment(get[uint64](m, "LastTriggerUSec"))
	if n := get[uint64](m, "NextElapseUSecMonotonic"); n != 0 && n != 1<<64-1 {
		if t := monotonic(n); !t.IsZero() && (c.Next.IsZero() || t.Before(c.Next)) {
			c.Next = t
		}
	}
	c.Persistent, c.Result = get[bool](m, "Persistent"), get[string](m, "Result")
	c.Spread = time.Duration(get[uint64](m, "RandomizedDelayUSec")) * time.Microsecond //nolint:gosec // as above
	c.Exact = time.Duration(get[uint64](m, "AccuracyUSec")) * time.Microsecond         //nolint:gosec // as above
	return c, nil
}

// monotonic turns a moment of the clock that begins with the start of the
// server into one of the wall.
func monotonic(usec uint64) time.Time {
	b, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return time.Time{}
	}
	up, err := strconv.ParseFloat(strings.Fields(string(b) + " x")[0], 64)
	if err != nil {
		return time.Time{}
	}
	return time.Now().Add(time.Duration(usec)*time.Microsecond - time.Duration(up*float64(time.Second))).UTC() //nolint:gosec // microseconds since the start
}
