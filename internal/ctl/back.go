package ctl

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/modules/upd"
	"github.com/nova-desktop/nova/internal/updater"
)

// channel asks Core, where people choose it (UPD-03). Without an answer the
// one of the installed release counts.
func (e *Env) channel(rel install.Release) string {
	var c string
	if e.Local("upd.console-channel", struct{}{}, &c) == nil && c != "" {
		return c
	}
	return rel.Channel
}

type wayBack struct {
	records, why string
	hole         bool
}

// goingBack tries the earlier version with copies, says what would be lost
// and makes the task (UPD-07). It works without Core.
func (e *Env) goingBack(st updater.Status, want string, w wayBack, watch int) (t updater.Task, err error) {
	now := time.Now()
	names := []string{}
	for _, p := range st.All() {
		if now.Before(p.Until) {
			names = append(names, p.Version)
		}
	}
	if len(names) == 0 {
		return t, errors.New("there is no stored version to go back to")
	}
	if want == "" {
		want = names[0]
	}
	p := st.Stored(now, want)
	if p == nil {
		return t, errors.New("version " + want + " is not stored. These are: " + strings.Join(names, ", "))
	}
	t = updater.Task{Do: updater.DoBack, Version: want, WatchMin: watch, Records: w.records, Why: strings.TrimSpace(w.why)}
	if err := t.Check(); err != nil {
		return t, err
	}
	if s, err := updater.LoadState(e.Dirs); err != nil || !s.Over() {
		return t, errors.Join(err, errors.New("NOVA is being updated right now. Look at it with: nova update --status"))
	}
	attacked := false
	for _, h := range upd.Holes(st, want) {
		fmt.Fprintf(e.Out, "Version %s has a known hole (%s): %s\n", want, h.Severity, h.Title)
		attacked = attacked || h.Severity == "critical"
	}
	if attacked {
		if !w.hole {
			f := fault.Spec("UPD-07-E2")
			f.Next = "If you want it all the same, add --accept-hole. NOVA is then limited to the tunnel."
			return t, f
		}
		switch err := e.Local("upd.console-tunnel-only", struct{}{}, nil); {
		case errors.Is(err, errAway):
			fmt.Fprintln(e.ErrOut, "NOVA's core does not answer. The Updater limits NOVA to the tunnel before the earlier version starts.")
		case err != nil:
			return t, err
		}
		t.Tunnel = true
	}
	fmt.Fprintf(e.Out, "Trying version %s with a copy of the records …\n", want)
	begun := now.Add(-time.Second)
	if err := updater.Start(e, e.Dirs, updater.Task{Do: updater.DoLook, Version: want}); err != nil {
		return t, err
	}
	var l updater.Look
	for end := now.Add(3 * time.Minute); ; {
		if l, err = updater.LoadLook(e.Dirs); err == nil && l.Version == want && l.At.After(begun) {
			break
		}
		if time.Now().After(end) {
			return t, errors.New("the Updater does not answer. Look at it with: sudo journalctl -u nova-updater -n 30")
		}
		select {
		case <-e.Done():
			return t, e.Err()
		case <-time.After(300 * time.Millisecond):
		}
	}
	if l.Error != "" {
		return t, errors.New(l.Error)
	}
	if !l.Translated && w.records == updater.Translated {
		return t, fault.Spec("UPD-07-E1").WithDetail(l.Reason)
	}
	e.tellLoss(l, w.records == updater.OfThen || !l.Translated)
	return t, nil
}

func many(n int, one, more string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, more)
}

func (e *Env) tellLoss(l updater.Look, then bool) {
	if !then {
		fmt.Fprintln(e.Out, "It can read the present records. People, settings and projects stay.")
		if len(l.Unknown) > 0 {
			fmt.Fprintln(e.Out, "It knows less about these parts, and ignores what is new in them: "+strings.Join(slices.Clone(l.Unknown), ", "))
		}
	} else if l.Lost != nil {
		if !l.Translated {
			fmt.Fprintln(e.Out, fault.Spec("UPD-07-E1").Message)
		}
		fmt.Fprintf(e.Out, "The records of that time are used. They are from %s. Lost are: %s, %s, %s and %s in the audit log.\n", l.Lost.Since.Local().Format("2006-01-02 15:04"),
			many(l.Lost.Days, "day", "days"), many(l.Lost.People, "person", "people"), many(l.Lost.Projects, "project", "projects"), many(l.Lost.Entries, "entry", "entries"))
	}
	fmt.Fprintln(e.Out, "Updates by themselves pause until somebody decides. Your system's package manager could still update NOVA together with everything else.")
}

// selfFindings adds to `nova check` what NOVA knows about itself (UPD-05).
func (e *Env) selfFindings() []install.Finding {
	var s upd.Self
	if err := e.Local("upd.console-self", upd.SelfIn{Details: true}, &s); err != nil {
		return []install.Finding{{ID: "self", Level: install.Note, Text: "NOVA could not be asked about its own state: " + err.Error() + "."}}
	}
	return selfFindings(s, time.Now())
}

func selfFindings(s upd.Self, now time.Time) []install.Finding {
	out := []install.Finding{}
	add := func(level, text, fix string) {
		out = append(out, install.Finding{ID: "self", Level: level, Text: text, Fix: fix})
	}
	for _, p := range s.Parts {
		if p.Message != "" {
			add(install.Note, p.Message+" "+p.Detail, "sudo systemctl restart nova-"+map[bool]string{true: "core", false: p.ID}[p.ID == "records"])
		}
	}
	if m := s.Memory; m.Over {
		cause := map[string]string{"history": "a large history", "shells": "many shells"}[m.Cause]
		if cause == "" {
			cause = "the part " + m.Cause
		}
		add(install.Note, fmt.Sprintf("NOVA uses %d MB of memory, and %d MB were promised. The cause is %s.", m.Used>>20, m.Promised>>20, cause), "")
	}
	switch {
	case s.Records.TooOld && s.Records.Copy == nil:
		add(install.Note, "There is no copy of NOVA's records yet.", "sudo nova records copy")
	case s.Records.TooOld:
		add(install.Note, fmt.Sprintf("The last copy of NOVA's records is %s old.", many(int(now.Sub(*s.Records.Copy).Hours()/24), "day", "days")), "sudo nova records copy")
	}
	if s.Waiting > 5 {
		add(install.Note, fmt.Sprintf("%d jobs are waiting.", s.Waiting), "")
	}
	if len(out) == 0 {
		add(install.Fine, fmt.Sprintf("NOVA is healthy and uses %d MB of memory.", s.Memory.Used>>20), "")
	}
	return out
}
