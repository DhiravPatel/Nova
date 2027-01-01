package ctl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/updater"
)

// The commands for checking, updating and removing (INS-01, INS-16, UPD-02).
func init() {
	add("check", Command{Help: "check this server and the parts of NOVA, without changing anything", Run: runCheck})
	add("update", Command{Help: "look for a new version and install it, or go back to the one before", Run: runUpdate})
	add("remove", Command{Help: "take NOVA off this server; your projects stay", Run: runRemove})
}

var errBlocked = errors.New("something above is blocking")

// explain shows the technical reason before the sentence for people.
func (e *Env) explain(err error) error {
	if f := (*fault.Fault)(nil); errors.As(err, &f) && f.Detail != "" {
		fmt.Fprintln(e.ErrOut, "  "+strings.ReplaceAll(f.Detail, "\n", "\n  "))
	}
	return err
}

func runCheck(e *Env, args []string) error {
	var strictness, skip, source string
	var asJSON, low bool
	f := e.flags("check")
	f.StringVar(&strictness, "strictness", "normal", "normal, or strict: every warning stops")
	f.StringVar(&skip, "skip", "none", "none, network or performance")
	f.StringVar(&source, "time-source", "", "web address whose clock is compared with this one")
	f.BoolVar(&low, "low-memory", false, "accept a server that is a little too small")
	f.BoolVar(&asJSON, "json", false, "answer for programs")
	if err := parse(f, args); err != nil {
		return err
	}
	o, err := install.ParseChoices(strictness, skip)
	if err != nil {
		return e.explain(err)
	}
	o.LowMemory, o.TimeSource = low, source
	rec, _ := install.LoadRecord(e.Dirs)
	o.Installed = rec != nil
	if source == "" {
		if rel, err := install.LoadRelease(e.Dirs); err == nil {
			o.TimeSource = rel.Repository
		}
	}
	r := install.Check(e, o)
	if rec != nil && len(rec.Left("package")) > 0 {
		f := install.Finding{ID: "health", Level: install.Fine, Text: "All parts of NOVA answer."}
		if os.Getuid() != 0 {
			f = install.Finding{ID: "health", Level: install.Note, Text: "The parts of NOVA were not asked.", Fix: "Run it with root rights: sudo nova check"}
		} else if err := install.Health(e, e.Dirs, e.Version); err != nil {
			f = install.Finding{ID: "health", Level: install.Blocking, Text: "NOVA does not work: " + err.Error() + ".", Fix: "Look at the last messages: sudo journalctl -u 'nova-*' -n 50. The version before comes back with: sudo nova update --back"}
			r.Verdict = "no"
		}
		r.Findings = append(r.Findings, f)
		if f.Level == install.Fine {
			r.Findings = append(r.Findings, e.selfFindings()...)
		}
	}
	if asJSON {
		j := json.NewEncoder(e.Out)
		j.SetIndent("", " ")
		if err := j.Encode(r); err != nil {
			return err
		}
	} else {
		r.Print(e.Out)
	}
	if r.Verdict == "no" {
		return errBlocked
	}
	return nil
}

func runRemove(e *Env, args []string) error {
	o := install.RemoveOptions{}
	f := e.flags("remove")
	f.StringVar(&o.Data, "data", install.KeepData, "NOVA's own records: keep, export (then delete) or delete")
	f.IntVar(&o.KeepDays, "keep-days", 30, "days until kept records are deleted")
	f.StringVar(&o.ExportTo, "to", "", "file for the export")
	f.BoolVar(&o.Yes, "yes", false, "do not ask")
	if err := parse(f, args); err != nil {
		return err
	}
	// A closed SSH session must not end the removal halfway.
	return e.explain(install.Remove(context.WithoutCancel(e), e.Dirs, o, e.In, e.Out))
}

func runUpdate(e *Env, args []string) error {
	var check, back, yes, status bool
	var list, want string
	var watch int
	var way wayBack
	f := e.flags("update")
	f.BoolVar(&check, "check", false, "only look for a new version")
	f.BoolVar(&back, "back", false, "go back to the version before, or with --version to one of the last three")
	f.StringVar(&way.records, "records", "", "with --back: translated, or of-then for the records of that time")
	f.StringVar(&way.why, "reason", "", "with --back: text for the audit log")
	f.BoolVar(&way.hole, "accept-hole", false, "with --back: also to a version with a hole that is being attacked")
	f.BoolVar(&status, "status", false, "show the last update")
	f.BoolVar(&yes, "yes", false, "do not ask")
	f.StringVar(&list, "list", "", "use this signed list instead of fetching it")
	f.StringVar(&want, "version", "", "an exact version from the signed list")
	f.IntVar(&watch, "watch", 5, "minutes until the old version is archived, 2 to 60")
	if err := parse(f, args); err != nil {
		return err
	}
	if status {
		s, err := updater.LoadState(e.Dirs)
		if err != nil {
			return e.explain(err)
		}
		if s.ID == "" {
			fmt.Fprintln(e.Out, "NOVA has not been updated by its Updater yet.")
			return nil
		}
		fmt.Fprintf(e.Out, "%s to %s: %s (%s)\n", s.From, s.To, s.Phase, s.Changed.Local().Format(time.DateTime))
		if s.Reason != "" {
			fmt.Fprintln(e.Out, s.Reason)
		}
		return nil
	}
	if os.Getuid() != 0 {
		return e.explain(fault.Spec("INS-03-E1").WithDetail("sudo nova update"))
	}
	t := updater.Task{Do: "install", Version: want, WatchMin: watch}
	if !back {
		rel, err := install.LoadRelease(e.Dirs)
		if err != nil {
			return e.explain(err)
		}
		if list != "" {
			b, err := os.ReadFile(list)
			if err == nil {
				err = updater.Accept(e.Dirs, rel, updater.Versions, b)
			}
			if err != nil {
				return e.explain(err)
			}
		} else if err := updater.StartCheck(e, updater.Versions); err != nil {
			fmt.Fprintln(e.ErrOut, "The list of versions could not be fetched.")
		}
		st, err := updater.LoadStatus(e.Dirs)
		if err != nil {
			return e.explain(err)
		}
		if st.VersionsError != "" {
			fmt.Fprintln(e.ErrOut, "The list of versions was not renewed: "+st.VersionsError)
		}
		offer := st.Offer(e.Version, e.channel(rel))
		if want != "" {
			offer = st.List.Find(want)
		}
		if offer == nil {
			if st.VersionsError != "" {
				return errors.New(st.VersionsError)
			}
			fmt.Fprintln(e.Out, "You have the newest version, "+e.Version+".")
			return nil
		}
		t.Version = offer.Version
		fmt.Fprintf(e.Out, "NOVA %s is available; this is %s.\n", offer.Version, e.Version)
		for _, kind := range [][2]string{{"changed", "Behaves differently"}, {"security", "Closes a hole"}, {"fixed", "Corrected"}, {"new", "New"}} {
			for _, n := range offer.Notes {
				if n.Kind == kind[0] {
					fmt.Fprintln(e.Out, "  "+kind[1]+": "+n.Text)
				}
			}
		}
		if check {
			return nil
		}
	} else {
		st, err := updater.LoadStatus(e.Dirs)
		if err != nil {
			return e.explain(err)
		}
		if t, err = e.goingBack(st, want, way, watch); err != nil {
			return e.explain(err)
		}
	}
	if s, err := updater.LoadState(e.Dirs); err != nil || !s.Over() {
		return e.explain(errors.Join(err, errors.New("NOVA is being updated right now. Look at it with: nova update --status")))
	}
	if !yes {
		fmt.Fprintf(e.Out, "\nShells, containers and projects keep running. If something is wrong, NOVA returns to %s by itself.\nType %s to begin: ", e.Version, t.Version)
		var s string
		_, _ = fmt.Fscanln(e.In, &s)
		if s != t.Version {
			fmt.Fprintln(e.Out, fault.Spec("INS-03-E3").Message)
			return nil
		}
	}
	begin := time.Now().UTC()
	if err := updater.Start(e, e.Dirs, t); err != nil {
		return e.explain(err)
	}
	fmt.Fprintln(e.Out, "This goes on by itself if you close the window.")
	last := ""
	for e.Err() == nil {
		s, err := updater.LoadState(e.Dirs)
		if err == nil && !s.Started.Before(begin.Add(-time.Second)) && s.Phase != last {
			last = s.Phase
			fmt.Fprintln(e.Out, "  "+time.Now().Format(time.TimeOnly)+"  "+s.Phase)
			switch s.Phase {
			case updater.Watched:
				fmt.Fprintf(e.Out, "Version %s answers. The interface was away for %.1f seconds. It is watched until %s.\n",
					s.To, float64(s.DownMs)/1000, s.WatchEnds.Local().Format(time.TimeOnly))
				return nil
			case updater.Failed, updater.Returned:
				if s.Code != "" {
					return e.explain(fault.Spec(s.Code).WithDetail(s.Reason))
				}
				return e.explain(errors.New("NOVA was not updated, and nothing was changed.\n  " + s.Reason))
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	return nil
}
