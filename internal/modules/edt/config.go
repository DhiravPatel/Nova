package edt

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/helper/fil/protapi"
	"github.com/nova-desktop/nova/internal/modules/run/follow"
	"github.com/nova-desktop/nova/internal/worker/edt"
)

// Settings files of the system are read, checked and saved by the actions of
// the File Manager for protected files (files.elevated.*). This file adds what
// comes after saving: the service takes the new version over, is watched for a
// minute, and gets its old settings back if it no longer answers (EDT-12).

type TakeIn struct {
	Path string `json:"path"`
	// Service is the one that the save has named.
	Service string `json:"service"`
	// Kept is the version from before the change.
	Kept string `json:"kept"`
	// Version is what was saved. Nothing newer is ever put back.
	Version string `json:"version"`
	// Watch goes on for a minute and reverses a change that does harm.
	Watch bool `json:"watch"`
}

func (in TakeIn) Object() core.Object {
	return core.Object{Kind: "service", ID: in.Service, Name: strings.TrimSuffix(in.Service, ".service")}
}

// Taken is the result of the job.
type Taken struct {
	Path    string `json:"path"`
	Service string `json:"service"`
	Watched int    `json:"watched"` // seconds
}

var unitRule = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9:_.\\@-]{0,200}\.service$`)

// How long and how often a service is watched after its settings changed.
// Tests shorten it.
var watchFor, watchSteps = time.Minute, 3 * time.Second

// names finds the addresses in a settings file of a web server, so that the
// watching asks for the sites that are described in it.
var names = []*regexp.Regexp{
	regexp.MustCompile(`(?m)^\s*server_name\s+([^;{}]+);`),
	regexp.MustCompile(`(?mi)^\s*Server(?:Name|Alias)\s+(.+)$`),
	regexp.MustCompile(`(?m)^((?:[a-z0-9-]+\.)+[a-z]{2,}(?:\s*,\s*(?:[a-z0-9-]+\.)+[a-z]{2,})*)\s*\{`),
}

var hostRule = regexp.MustCompile(`^(?:[a-z0-9](?:[a-z0-9-]*[a-z0-9])?\.)*[a-z0-9](?:[a-z0-9-]*[a-z0-9])?$`)

func hosts(text string) []string {
	out := []string{}
	for _, r := range names {
		for _, m := range r.FindAllStringSubmatch(text, 20) {
			for _, n := range strings.FieldsFunc(strings.ToLower(m[1]), func(r rune) bool { return r == ' ' || r == ',' || r == '\t' }) {
				if n, _, _ = strings.Cut(n, ":"); len(out) < 5 && len(n) < 254 && hostRule.MatchString(n) && !slices.Contains(out, n) {
					out = append(out, n)
				}
			}
		}
	}
	return out
}

func (m *module) take(c *core.Ctx, in TakeIn) (core.JobInfo, error) {
	if !unitRule.MatchString(in.Service) {
		return core.JobInfo{}, fault.Invalid("service", "This service does not exist.")
	}
	f, err := core.Call[protapi.File](c, c.Helper(), protapi.OpRead, protapi.ReadIn{Path: in.Path})
	if err != nil {
		return core.JobInfo{}, err
	}
	switch {
	case f.Service != in.Service:
		return core.JobInfo{}, fault.Invalid("service", "This file does not belong to this service.")
	case f.Special != "":
		// A mistake could lock everybody out; the safety timer of Services is
		// made for that.
		return core.JobInfo{}, fault.New(409, "EDT-VITAL", "A mistake in this service could lock everybody out.", "Restart it in Services. There the old state returns by itself if you do not confirm.").With("service", in.Service)
	case f.Version != in.Version:
		return core.JobInfo{}, fault.New(409, "EDT-CONFIG-CHANGED", "The file was changed again in the meantime.", "Open it again.")
	}
	c.Note("path", in.Path)
	c.Note("service", in.Service)
	c.Note("watch", in.Watch)
	short := in.Object().Name
	return m.k.Jobs.Start(c, core.JobSpec{Kind: "editor.config.take", Title: "Apply the settings of " + short, Object: in.Object(), CanStop: in.Watch, StopEffect: "The new settings stay, but nobody watches the service any more.", Locks: []string{"service:" + in.Service}}, func(j *core.Job) (any, error) {
		return m.takeOver(j, in, hosts(string(f.Content)))
	})
}

func (m *module) takeOver(j *core.Job, in TakeIn, hosts []string) (any, error) {
	look := func(c *core.Ctx) (edt.Health, error) {
		return core.Call[edt.Health](c, c.Worker(), "edit.health", edt.HealthIn{Service: in.Service, Hosts: hosts})
	}
	o := in.Object()
	tell := func(result string) {
		follow.Tell(j.Ctx, "config.changed", o, core.Data{"path": in.Path, "service": in.Service, "result": result})
	}
	reload := func(c *core.Ctx) error {
		_, err := core.Call[map[string]any](c, c.Helper(), "svc.control", map[string]any{"unit": in.Service, "action": "reload"})
		if err != nil && fault.From(err).Code == "SVC-NO-RELOAD" {
			_, err = core.Call[map[string]any](c, c.Helper(), "svc.control", map[string]any{"unit": in.Service, "action": "restart"})
		}
		return err
	}
	j.Step("Looking at the service")
	before, err := look(j.Ctx)
	if err != nil {
		return nil, err
	}
	j.Step("The service reads its new settings")
	err = reload(j.Ctx)
	if err != nil && before.Active != "active" {
		tell("failed")
		return nil, err // it did not run before either, so nothing was lost
	}
	why := ""
	if err != nil {
		why = fault.From(err).Message
	}
	out := Taken{Path: in.Path, Service: in.Service}
	if in.Watch && why == "" {
		j.Step("Watching for one minute")
		began, bad := time.Now(), 0
		for passed := time.Duration(0); passed < watchFor; passed = time.Since(began) {
			j.Progress(int64(passed/time.Second), int64(watchFor/time.Second), "seconds")
			select {
			case <-j.Done():
				tell("taken")
				return out, nil // stopped by a person: the change stays
			case <-time.After(watchSteps):
			}
			now, err := look(j.Ctx)
			if err != nil {
				continue // the look failed, not the service
			}
			if w := before.Worse(now); w == "" {
				bad = 0
			} else if bad++; bad == 2 { // one look may fall into the change itself
				why = w
				break
			}
		}
		out.Watched = int(time.Since(began) / time.Second)
	}
	if why == "" {
		tell("taken")
		return out, nil
	}
	// The way back must not depend on anybody watching the job.
	c := j.With(context.WithoutCancel(j.Ctx))
	j.Step("Putting the old version back")
	w, err := core.Call[protapi.Written](c, c.Helper(), protapi.OpRestore, protapi.RestoreIn{Path: in.Path, ID: in.Kept, Version: in.Version, Reason: "The service stopped answering after the change.", By: "NOVA", Keep: m.k.Settings.Int("fil.versions-kept")})
	if err != nil {
		tell("harmful")
		f := fault.From(err)
		return nil, fault.New(500, "EDT-NOT-BACK", "The service does not answer after the change, and the old version could not be put back.", "Open the file and choose the earlier version yourself.").WithDetail(why + "\n" + f.Message + "\n" + f.Detail)
	}
	err = reload(c)
	tell("returned")
	f := fault.Spec("EDT-12-E2").WithStatus(409).With("path", in.Path).With("service", in.Service).With("failed", w.Kept).With("why", why)
	detail := why
	if err != nil {
		detail += "\n" + fmt.Sprint("After that the service reported: ", fault.From(err).Message)
	}
	return nil, f.WithDetail(detail)
}

func (m *module) registerConfig() {
	core.Handle(m.k, core.Action{Name: "editor.config.take", Feature: "EDT-12", Permission: "files.elevated", Risk: core.Critical, Fresh: core.Yes, Timeout: time.Minute}, m.take)
}
