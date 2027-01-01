package ctl

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/modules"
	"github.com/nova-desktop/nova/internal/modules/upd"
	"github.com/nova-desktop/nova/internal/safemode"
)

func init() {
	add("safe-mode", Command{Help: "start NOVA only with its most important parts, or end that", Run: runSafe})
}

func codes(list string) (out []string, err error) {
	for _, c := range strings.FieldsFunc(strings.ToUpper(list), func(r rune) bool { return r == ',' || r == ' ' }) {
		if !modules.CanBeOff(c) {
			free := slices.DeleteFunc(modules.Codes(), func(x string) bool { return !modules.CanBeOff(x) })
			return nil, errors.New(c + " is not a part that can be switched. These can: " + strings.Join(free, " "))
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out, nil
}

func runSafe(e *Env, args []string) error {
	var on, without, allow, reason string
	var end, show, yes bool
	f := e.flags("safe-mode")
	f.BoolVar(&show, "status", false, "only show what is left out")
	f.StringVar(&on, "on", "", "switch these parts on again, one after the other, separated by commas")
	f.BoolVar(&end, "end", false, "return to normal")
	f.StringVar(&without, "without", "", "with --end: parts that were the cause and stay off")
	f.StringVar(&allow, "allow", "", "let parts that were switched off work again")
	f.StringVar(&reason, "reason", "", "text for the audit log")
	f.BoolVar(&yes, "yes", false, "do not ask")
	if err := parse(f, args); err != nil {
		return err
	}
	if err := e.needRoot(); err != nil {
		return err
	}
	if e.Dirs.Dev {
		return errors.New("in development there is no safe mode: nobody starts the parts again")
	}
	m := safemode.Load(e.Dirs)
	if show {
		return e.showSafe(m)
	}
	onList, err1 := codes(on)
	offList, err2 := codes(without)
	allowed, err3 := codes(allow)
	if err := errors.Join(err1, err2, err3); err != nil {
		return err
	}
	if (on != "" && end) || (without != "" && !end) {
		fmt.Fprintln(e.ErrOut, "--without belongs to --end, and --on does not.")
		return errUsage
	}
	if (on != "" || end) && !m.Active && allow == "" {
		return errors.New("NOVA is not in safe mode")
	}
	if len([]rune(reason)) > 300 {
		return errors.New("the reason is longer than 300 characters")
	}
	who := "root"
	if u := os.Getenv("SUDO_USER"); u != "" {
		who = u
	}
	for _, c := range allowed {
		m.TurnOn(c)
	}
	switch {
	case on != "":
		return e.switchOn(m, onList)
	case end:
		m = ended(m, offList, who, reason, time.Now())
		if err := e.restartWith(m); err != nil {
			return err
		}
		fmt.Fprintln(e.Out, "NOVA works normally again."+stays(m))
		return nil
	case allow != "":
		if err := e.restartWith(m); err != nil {
			return err
		}
		fmt.Fprintln(e.Out, "Done."+stays(m))
		return nil
	case m.Active:
		return e.showSafe(m)
	}
	fmt.Fprintln(e.Out, "NOVA starts again with sign-in, files, terminal, settings and repair, and can only be reached through the tunnel.\nShells, containers and projects keep running. Schedules and everything else pause.")
	if !yes && e.ask("Type safe to go on: ") != "safe" {
		fmt.Fprintln(e.Out, "Nothing was changed.")
		return nil
	}
	m.Active, m.On, m.Now = true, nil, safemode.Span{Since: time.Now().UTC(), By: who, Reason: reason}
	if err := e.restartWith(m); err != nil {
		return err
	}
	return e.showSafe(m)
}

// ended makes the mark of normal operation from the one of safe mode.
func ended(m safemode.Mark, off []string, who, reason string, now time.Time) safemode.Mark {
	last := m.Now
	last.Until = now.UTC()
	note := reason
	if note == "" {
		note = "It was switched off at the end of safe mode by " + who + "."
	}
	for _, c := range off {
		m.TurnOff(c, note, now)
	}
	m.Active, m.Now, m.On = false, safemode.Span{}, nil
	m.Last = &last
	return m
}

func stays(m safemode.Mark) string {
	if len(m.Off) == 0 {
		return ""
	}
	return " These parts stay off: " + strings.Join(m.Without(), " ") + ". They come back with: sudo nova safe-mode --allow " + strings.Join(m.Without(), ",")
}

// restartWith stores the mark and starts Core anew. If it does not answer,
// the person gets the other ways out as text (UPD-06-E1).
func (e *Env) restartWith(m safemode.Mark) error {
	if err := safemode.Save(e.Dirs, m); err != nil {
		return err
	}
	_, err := install.Systemctl(e, append([]string{"restart", "--"}, install.Parts...)...)
	if err == nil {
		err = install.WaitHealthy(e, e.Dirs, e.Version, 20*time.Second)
	}
	if err == nil {
		return nil
	}
	if !m.Active {
		return fmt.Errorf("NOVA does not start normally: %w\nReturn to safe mode with: sudo nova safe-mode", err)
	}
	f := fault.Spec("UPD-06-E1")
	f.Next = "Two ways are left:\n  sudo nova repair --records   compares the files and the records and puts them right\n  sudo nova update --back      returns to the version before"
	return e.explain(f.WithDetail(err.Error()))
}

// switchOn adds one part after the other and stops at the one that fails.
func (e *Env) switchOn(m safemode.Mark, list []string) error {
	for _, c := range list {
		if slices.Contains(m.On, c) {
			continue
		}
		before := slices.Clone(m.On)
		m.On = append(m.On, c)
		err := e.restartWith(m)
		var s upd.SafeState
		if err == nil {
			err = e.Local("upd.console-safe-mode", struct{}{}, &s)
		}
		why := ""
		for _, b := range s.Broken {
			if b.Module == c {
				why = b.Reason
			}
		}
		if err == nil && why == "" {
			fmt.Fprintln(e.Out, "  "+c+" works.")
			continue
		}
		if err != nil {
			why = err.Error()
		}
		fmt.Fprintln(e.ErrOut, "  "+c+" does not work: "+why)
		m.On = before
		if err := e.restartWith(m); err != nil {
			return err
		}
		return errors.New(c + " is the cause, or one of them. Return to normal without it: sudo nova safe-mode --end --without " + c)
	}
	return nil
}

func (e *Env) showSafe(m safemode.Mark) error {
	if !m.Active {
		fmt.Fprintln(e.Out, "NOVA works normally."+stays(m))
		return nil
	}
	fmt.Fprintf(e.Out, "NOVA is in safe mode since %s. %s\n", m.Now.Since.Local().Format(time.DateTime), m.Now.Reason)
	var s upd.SafeState
	if err := e.Local("upd.console-safe-mode", struct{}{}, &s); err != nil {
		return err
	}
	fmt.Fprintln(e.Out, "Left out: "+strings.Join(s.Left, " "))
	for _, b := range s.Broken {
		fmt.Fprintf(e.Out, "Does not start: %s (%s)\n", b.Module, b.Reason)
	}
	fmt.Fprintln(e.Out, "\nSwitch parts on one after another:  sudo nova safe-mode --on CTR,PRJ\nReturn to normal:                   sudo nova safe-mode --end")
	return nil
}
