package ctl

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/bkp/copies"
	"github.com/nova-desktop/nova/internal/repair"
)

func init() {
	add("repair", Command{Help: "compare NOVA's files with the install record and put back what is wrong", Run: runRepair})
}

var problems = map[string]string{
	"file/missing": "is missing", "file/damaged": "is damaged", "file/edited": "was edited by hand",
	"rights/rights": "has another owner or other rights", "folder/missing": "is missing", "account/missing": "is missing (account)",
	"unit/off": "is switched off", "unit/masked": "was blocked by hand", "key/missing": "is missing (key)", "override/added": "is an addition of this server and stays",
}

func (e *Env) ask(format string, a ...any) string {
	fmt.Fprintf(e.Out, format, a...)
	var s string
	_, _ = fmt.Fscanln(e.In, &s)
	return s
}

func runRepair(e *Env, args []string) error {
	var files, records, yes, asJSON bool
	var put, from string
	f := e.flags("repair")
	f.BoolVar(&files, "files", false, "put back files, accounts, folders and units")
	f.BoolVar(&records, "records", false, "the same, and replace damaged records by the last good copy")
	f.StringVar(&put, "put-back", "", "edited files that are put back as well, separated by commas")
	f.StringVar(&from, "from", "", "take the files out of this package")
	f.BoolVar(&yes, "yes", false, "do not ask; edited files stay as they are")
	f.BoolVar(&asJSON, "json", false, "only check, answer for programs")
	if err := parse(f, args); err != nil {
		return err
	}
	if err := e.needRoot(); err != nil {
		return err
	}
	if e.Dirs.Dev {
		return errors.New("there is nothing to repair in development: nothing is installed")
	}
	s := repair.New(e.Dirs, e.Version)
	r, err := s.Check(e)
	if err != nil {
		return e.explain(err)
	}
	if asJSON {
		j := json.NewEncoder(e.Out)
		j.SetIndent("", " ")
		return j.Encode(r)
	}
	state := e.printRepair(r)
	wrong := r.Wrong()
	if r.Disk != "" {
		return e.explain(fault.Spec("INS-15-E3").WithDetail(r.Disk))
	}
	if !files && !records {
		if len(wrong) > 0 || state != "" {
			return errors.New("something is wrong; put it back with: sudo nova repair --files (or --records)")
		}
		return nil
	}
	o := repair.Options{From: from, Say: e.Out}
	if put != "" {
		o.Put = strings.Split(put, ",")
	}
	todo := 0
	for _, w := range wrong {
		switch {
		case w.Kind == repair.Key:
		case !w.Choice || slices.Contains(o.Put, w.Name):
			todo++
		case !yes:
			if a := e.ask("\n%s %s\nThe edited version is kept for seven days. Put the original back? Type yes or no: ", w.Name, problems[w.Kind+"/"+w.Problem]); a == "yes" {
				o.Put = append(o.Put, w.Name)
				todo++
			}
		}
	}
	if todo > 0 {
		if !yes && e.ask("\nThe parts of NOVA that changed are restarted. Shells, containers and projects keep running.\nType repair to go on: ") != "repair" {
			fmt.Fprintln(e.Out, "Nothing was changed.")
			return nil
		}
		d, err := s.Files(e, o)
		if err != nil {
			return e.explain(err)
		}
		fmt.Fprintf(e.Out, "\n%d things were put back, and NOVA works.\n", len(d.PutBack))
		if d.Kept != "" {
			fmt.Fprintln(e.Out, "The replaced files are kept for seven days in "+d.Kept)
		}
	}
	if records && state != "" {
		return e.repairRecords(state, yes)
	}
	if todo == 0 {
		fmt.Fprintln(e.Out, "Nothing was changed, and nothing was restarted.")
	}
	return nil
}

// printRepair shows a report and returns what is wrong with the records.
func (e *Env) printRepair(r repair.Report) string {
	for _, f := range r.Findings {
		fmt.Fprintf(e.Out, "  %s %s\n", f.Name, problems[f.Kind+"/"+f.Problem])
	}
	if len(r.Wrong()) == 0 {
		fmt.Fprintf(e.Out, "All %d files, the accounts, folders and units are as they were installed.\n", r.Files)
	}
	for _, f := range r.Findings {
		if f.Kind == repair.Key {
			fmt.Fprintln(e.Out, "A key cannot be made again. Copy it back from your own copy to "+f.Name)
		}
	}
	p, err := work[copies.Present](e, nil, "look", core.Now())
	if err != nil {
		fmt.Fprintln(e.ErrOut, "The records could not be checked: "+err.Error())
		return ""
	}
	if p.Problem == "" {
		fmt.Fprintln(e.Out, "NOVA's records are sound.")
	}
	return p.Problem
}

// damaged is INS-15-E1, with the time of the last good copy.
func damaged(at string, now time.Time) *fault.Fault {
	f := fault.Spec("INS-15-E1")
	head, _, _ := strings.Cut(f.Message, " The last good copy")
	t := core.ParseTime(at).Local()
	day := "from " + t.Format("2 January")
	switch y, d := now.Year(), now.YearDay(); {
	case at == "":
		f.Message = head + " There is no good copy on this server."
		return f
	case t.Year() == y && t.YearDay() == d:
		day = "from today"
	case t.AddDate(0, 0, 1).Year() == y && t.AddDate(0, 0, 1).YearDay() == d:
		day = "from yesterday"
	}
	f.Message = head + " The last good copy is " + day + " at " + t.Format("15:04") + "."
	return f
}

func (e *Env) repairRecords(problem string, yes bool) error {
	x, err := choose(e, "")
	if err != nil {
		return e.explain(damaged("", time.Now()).WithDetail(problem + "\n" + err.Error()))
	}
	fmt.Fprintln(e.Out, "\n"+damaged(x.at, time.Now()).Message)
	args := []string{"--copy", x.note.Copy}
	if yes {
		args = append(args, "--yes")
	}
	// It tells what would be lost, asks, keeps the damaged file and restarts.
	if err := restoreRecords(e, args); err != nil {
		return err
	}
	p, err := work[copies.Present](e, nil, "look", core.Now())
	if err != nil || p.Problem != "" {
		return err // it was not wanted, and that was said
	}
	now := time.Now().UTC()
	d := repair.Done{ID: now.Format("20060102T150405Z") + "-records", At: now, Version: e.Version, Records: x.at, Found: []repair.Finding{}, PutBack: []repair.Finding{}, Left: []repair.Finding{}, Restart: []string{"all"}}
	if last, err := repair.Last(e.Dirs); err == nil && now.Sub(last.At) < 10*time.Minute {
		d.Found, d.PutBack, d.Left, d.Kept = last.Found, last.PutBack, last.Left, last.Kept
	}
	return repair.Note(e.Dirs, d)
}
