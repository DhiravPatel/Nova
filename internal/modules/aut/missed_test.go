package aut

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/nova-desktop/nova/internal/core"
)

// Updates shows after safe mode which schedules did not run in it (UPD-06).
func TestUPD06_SchedulesThatDidNotRun(t *testing.T) {
	b := start(t)
	dev := b.As("Developer")
	zone, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	// Three days ago at 03:00, when all of these were planned.
	y, mo, d := b.m.now().In(zone).AddDate(0, 0, -3).Date()
	planned := time.Date(y, mo, d, 3, 0, 0, 0, zone)
	plan := func(name, missed, when string, more M) string {
		x := with(draft(name, "true"), M{"missed": missed, "when": when})
		return b.save(t, dev, with(x, more)).ID
	}
	away := func(id string, next time.Time) {
		b.m.mu.Lock()
		b.m.all[id].next = next
		b.m.mu.Unlock()
		b.m.poke()
	}
	const at3 = "every day at 03:00"
	never, once, all := plan("Never", "never", at3, nil), plan("Once", "once", at3, nil), plan("All", "all", at3, nil)
	away(never, planned)
	away(once, planned)
	away(all, planned)
	b.over(t, never, 1)
	b.over(t, once, 1)
	b.over(t, all, 3)
	// Planned at another time of the day, and only missed later on.
	later := plan("Later", "never", "every day at 15:00", nil)
	away(later, planned.Add(12*time.Hour))
	b.over(t, later, 1)
	// Ran at its time because Automation was switched on in safe mode, and
	// missed the days after that.
	ran := plan("Ran", "never", at3, nil)
	if err := b.m.saveRun(t.Context(), &Run{ID: core.NewID(), Schedule: ran, State: Succeeded, Planned: at(planned), Began: at(planned), Ended: at(planned.Add(time.Second)), Counts: true, Attempts: []Attempt{}, Last: []string{}}); err != nil {
		t.Fatal(err)
	}
	away(ran, planned.Add(24*time.Hour))
	b.over(t, ran, 2)
	// Started by hand in the meantime: the planned time is still missed.
	hand := plan("Hand", "never", at3, nil)
	if err := b.m.saveRun(t.Context(), &Run{ID: core.NewID(), Schedule: hand, State: Succeeded, Planned: at(planned.Add(-time.Minute)), Began: at(planned.Add(-time.Minute)), Ended: at(planned), Attempts: []Attempt{}, Last: []string{}}); err != nil {
		t.Fatal(err)
	}
	away(hand, planned)
	b.over(t, hand, 2)
	paused := plan("Paused", "never", at3, nil)
	dev.Do("automation.pause", M{"id": paused, "paused": true}, "", nil)

	// As Updates calls it.
	missed, ok := core.Use[func(context.Context, time.Time, time.Time) ([]string, error)](b.Kernel, "aut.missed")
	if !ok {
		t.Fatal("Automation does not offer it in the form that Updates uses")
	}
	got, err := missed(t.Context(), planned.Add(-30*time.Minute), planned.Add(30*time.Minute))
	if err != nil || !slices.Equal(got, []string{"All", "Hand", "Never", "Once"}) {
		t.Errorf("%v %v", got, err)
	}
	got, err = missed(t.Context(), planned.Add(30*time.Minute), planned.Add(time.Hour))
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("nothing was planned then: %#v %v", got, err)
	}
}
