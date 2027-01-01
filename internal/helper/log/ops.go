// Package logs holds the action "Read a log file that belongs to a service" of
// the closed list of the Privileged Helper (chapter 3.5 of the specification).
//
// The caller names a service, the kernel, one file by an identity from a fixed
// table (files.go), or a file that was added by hand, whose path has to pass
// the rules in added.go. All operations belong to this one action and only
// read: the list of what can be read, following, searching, the surroundings of
// a hit, and the facts about a file before it is added.
package logs

import (
	"regexp"
	"strings"

	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/log/logapi"
	"github.com/nova-desktop/nova/internal/logline/scan"
	"github.com/nova-desktop/nova/internal/ops"
	"github.com/nova-desktop/nova/internal/rpc"
)

// Register adds the operations.
func Register(r *ops.Registry) {
	ops.Handle(r, logapi.OpSources, func(c *ops.Call, _ struct{}) ([]logapi.Source, error) { return sources(c) })
	ops.Stream(r, logapi.OpFollow, func(c *ops.Call, in logapi.FollowIn, s *rpc.Stream) error {
		if err := check(in); err != nil {
			return err
		}
		return follow(c, in, s)
	})
	ops.Stream(r, logapi.OpSearch, func(c *ops.Call, in logapi.SearchIn, s *rpc.Stream) error {
		if len(in.Targets) == 0 || len(in.Targets) > 100 || in.Seconds < 1 || in.Seconds > 900 {
			return fault.Invalid("targets", "Choose 1 to 100 sources.")
		}
		if err := in.Query.Check(); err != nil {
			return err
		}
		for _, t := range in.Targets {
			if err := checkTarget(t); err != nil {
				return err
			}
		}
		return search(c, in, func(p scan.Part) error { return s.Send(p) })
	})
	ops.Handle(r, logapi.OpAround, func(c *ops.Call, in logapi.AroundIn) (logapi.AroundOut, error) {
		if err := checkTarget(in.Target); err != nil {
			return logapi.AroundOut{}, err
		}
		if in.Before < 0 || in.Before > 100 || in.Behind < 0 || in.Behind > 100 || len(in.Pos) > 1000 {
			return logapi.AroundOut{}, fault.Invalid("before", "Choose 0 to 100 entries.")
		}
		return around(c, in)
	})
	ops.Handle(r, logapi.OpLook, func(c *ops.Call, in logapi.LookIn) (logapi.Look, error) {
		if _, _, err := place(in.Name); err != nil {
			return logapi.Look{}, err
		}
		return look(c, in)
	})
}

var cursor = regexp.MustCompile(`^[A-Za-z0-9=;_-]{1,300}$`)

func checkTarget(t logapi.Target) error {
	if t.Path != "" || t.Kind == logapi.Path || t.Kind == logapi.Program {
		return fault.NotFound()
	}
	if err := check(logapi.FollowIn{Kind: t.Kind, Name: t.Name, Place: logapi.Place{Zone: t.Zone, Age: t.Age}}); err != nil {
		return err
	}
	if t.Kind == logapi.File || t.Kind == logapi.Added {
		if t.After != "" && !fileMark.MatchString(t.After) {
			return fault.Invalid("after", "This place in the log is not known.")
		}
	} else if t.After != "" && !cursor.MatchString(t.After) {
		return fault.Invalid("after", "This place in the log is not known.")
	}
	_, err := logapi.Reader(t)
	return err
}

var fileMark = regexp.MustCompile(`^[0-9]{1,20}:[0-9]{1,20}$`)

// unit is stricter than systemd: no patterns (* ? [), which the reader of the
// journal would expand, and nothing that looks like an option.
var unit = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9:_.\\@-]{0,250}\.(service|socket|timer|mount|automount|swap|path|target|scope|slice)$`)

func check(in logapi.FollowIn) error {
	if in.Lines < 0 || in.Lines > 50_000 || in.Since < 0 || in.Limit < 0 || in.At < 0 || in.Age < 0 || in.Age > 4000 {
		return fault.Invalid("lines", "Choose a number of lines from 1 to 50,000.")
	}
	if _, err := scan.ZoneBy(in.Zone); err != nil {
		return err
	}
	switch in.Kind {
	case logapi.Added:
		_, _, err := place(in.Name)
		return err
	case logapi.Service:
		if !unit.MatchString(in.Name) || strings.Contains(in.Name, "..") {
			return fault.Invalid("name", "This is not the name of a service.")
		}
		return nil
	case logapi.Kernel, logapi.Journal:
		if in.Name == "" {
			return nil
		}
	case logapi.File:
		if _, _, ok := find(in.Name); ok {
			return nil
		}
	}
	return fault.NotFound()
}
