package aut

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/aut/when"
	"github.com/nova-desktop/nova/internal/redact"
	worker "github.com/nova-desktop/nova/internal/worker/aut"
	"github.com/nova-desktop/nova/internal/worker/run/unit"
)

// Kinds of work.
const (
	Command = "command"
	Request = "request"
	Snippet = "snippet"
	Task    = "task"
)

// Var is a variable of a schedule. One with Ask may have another value for a
// single run; all others are fixed, because they decide what the work does.
type Var struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	Ask   bool   `json:"ask,omitempty"`
}

// What is the work itself. The text of a snippet or a task is copied here when
// it is scheduled: a later change of the source never runs unseen.
type What struct {
	Kind    string          `json:"kind"`
	Command string          `json:"command,omitempty"`
	Input   string          `json:"input,omitempty"`
	Shell   string          `json:"shell,omitempty"`
	Request *worker.Request `json:"request,omitempty"`
	Dir     string          `json:"dir,omitempty"` // the folder of the project, or the home folder
	Vars    []Var           `json:"vars"`
	// Env names the values of the project that it receives.
	Env string `json:"env,omitempty"`
	// Source is the identity of the snippet or task.
	Source string `json:"source,omitempty"`
}

// Limits of AUT-07.
type Limits struct {
	Seconds int `json:"seconds"`
	// Retries after the first attempt; none if it is not Repeatable.
	Retries    int    `json:"retries"`
	Repeatable bool   `json:"repeatable"`
	Overlap    string `json:"overlap"`  // skip, wait, end
	Priority   string `json:"priority"` // low, normal, high
	// Must and MustNot are words of the output that decide about the result.
	Must     string `json:"must,omitempty"`
	MustNot  string `json:"mustNot,omitempty"`
	KeepDays int    `json:"keepDays"`
	KeepMB   int    `json:"keepMb"`
}

// Origin is the line of a table from which a schedule came (AUT-02).
type Origin struct {
	Path string `json:"path"`
	Text string `json:"-"`
	// Where: taken (NOVA runs it), given (back in the table).
	Where string `json:"where"`
	At    string `json:"at"`
}

// Draft is what a person decides about a schedule.
type Draft struct {
	ID      string `json:"id,omitempty"` // empty for a new one
	Name    string `json:"name"`
	Project string `json:"project,omitempty"`
	What    What   `json:"what"`
	When    string `json:"when"` // words or the classic form
	Zone    string `json:"zone"`
	Spread  int    `json:"spread"` // seconds of chance
	Missed  string `json:"missed"` // never, once, all
	Limits  Limits `json:"limits"`
}

// Schedule is the stored form.
type Schedule struct {
	Draft
	Owner   string  `json:"owner"`
	Paused  bool    `json:"paused"`
	Why     string  `json:"why,omitempty"` // of a pause that NOVA made
	Origin  *Origin `json:"origin,omitempty"`
	Created string  `json:"created"`
	Changed string  `json:"changed"`
	Removed string  `json:"removed,omitempty"`
}

// stored is Schedule with what is never shown.
type stored struct {
	Schedule
	Line string `json:"line,omitempty"` // Origin.Text
}

func (s *Schedule) object() core.Object {
	return core.Object{Kind: "schedule", ID: s.ID, Name: s.Name, Project: s.Project}
}

// Reasons for a pause, and for a schedule that is held without one.
const (
	WhyTaking     = "taking"      // its line is still being exchanged
	WhyHanded     = "handed"      // it has a new owner, who should look at it first
	WhyEmergency  = "emergency"   // everybody was signed out
	WhyGiven      = "given"       // its table runs it again
	HeldOwner     = "owner"       // the owner is suspended or gone
	HeldRights    = "rights"      // the owner may not do this any more
	heldUnknown   = "unknown"     // the records did not answer
	HeldProject   = "project"     // the project rests or is gone
	missedAll     = "all"         //
	missedOnce    = "once"        //
	missedNever   = "never"       //
	overlapSkip   = "skip"        //
	overlapWait   = "wait"        //
	overlapEnd    = "end"         //
	mostSchedules = 2000          // twice the promise
	mostSpread    = 6 * 60 * 60   // seconds
	weekSeconds   = 7 * 24 * 3600 //
)

var (
	shellName = regexp.MustCompile(`^(PATH|HOME|USER|LOGNAME|SHELL|IFS|ENV|BASH_ENV|BASHOPTS|SHELLOPTS|PS4|PROMPT_COMMAND|LD_.*|DYLD_.*|GCONV_PATH|NODE_OPTIONS|PYTHONPATH|PYTHONSTARTUP|PYTHONHOME|PERL5LIB|PERL5OPT|PERLLIB|RUBYOPT|RUBYLIB|JAVA_TOOL_OPTIONS|GIT_.*|EDITOR|VISUAL|PAGER|NOVA_.*)$`)
	finder    = redact.New(nil)
	// reference is how a request takes the value of a variable.
	reference = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*\}`)
	carriers  = []string{"authorization", "proxy-authorization", "cookie", "x-api-key", "x-auth-token", "private-token"}
)

func line(field, s string, least, most int) (string, error) {
	s = strings.TrimSpace(s)
	if n := utf8.RuneCountInString(s); n < least || n > most || !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl) {
		if least == 0 {
			return s, fault.Invalid(field, "Write at most "+count(most, "character")+" in one line.")
		}
		return s, fault.Invalid(field, "Write 1 to "+count(most, "character")+" in one line.")
	}
	return s, nil
}

func secret(field string) *fault.Fault {
	return fault.New(422, "AUT-SECRET", "This looks like it contains a password or a key.", "Store it as a secret of the project, give it to this schedule, and write its name with a $ sign instead.").With("field", field)
}

// open tells whether a text contains something that must not stand in a
// schedule, which many people can read.
func open(s string) bool { return s != "" && finder.Text(s) != s }

// times reads the rule with the error of the specification.
func times(rule, zone string) (*when.Expr, *time.Location, error) {
	e, err := when.Parse(rule)
	if err != nil {
		f := fault.New(422, "AUT-TIME", err.Error(), "")
		if w, ok := err.(*when.Wrong); ok && w.Example != "" { //nolint:errorlint // Parse returns it as it is
			f.Next = "Write it like this: " + w.Example + "."
		} else {
			f.Next = "Write it like this: every day at 03:00."
		}
		return nil, nil, f.With("field", "when")
	}
	z, err := when.Zone(zone)
	if err != nil {
		return nil, nil, fault.Invalid("zone", "This time zone is not known. Choose one from the list, such as Europe/Berlin.")
	}
	return e, z, nil
}

// check brings a draft into its exact form or says what does not fit.
func (d *Draft) check() (err error) {
	if d.Name, err = line("name", d.Name, 1, 80); err != nil {
		return err
	}
	e, _, err := times(d.When, d.Zone)
	if err != nil {
		return err
	}
	d.When = e.String()
	if d.Spread < 0 || d.Spread > mostSpread {
		return fault.Invalid("spread", "Choose a delay of at most 6 hours.")
	}
	if !slices.Contains([]string{missedNever, missedOnce, missedAll}, d.Missed) {
		return fault.Invalid("missed", "Choose never, once or all.")
	}
	if err := d.Limits.check(); err != nil {
		return err
	}
	return d.What.check(d.Project)
}

func (l *Limits) check() (err error) {
	switch {
	case l.Seconds < 1 || l.Seconds > weekSeconds:
		return fault.Invalid("seconds", "Choose a time limit from 1 second to 7 days.")
	case l.Retries < 0 || l.Retries > 10:
		return fault.Invalid("retries", "Choose 0 to 10 more attempts.")
	case !slices.Contains([]string{overlapSkip, overlapWait, overlapEnd}, l.Overlap):
		return fault.Invalid("overlap", "Choose skip, wait or end.")
	case !slices.Contains([]string{"low", "normal", "high"}, l.Priority):
		return fault.Invalid("priority", "Choose low, normal or high.")
	case l.KeepDays < 1 || l.KeepDays > 730:
		return fault.Invalid("keepDays", "Choose 1 to 730 days.")
	case l.KeepMB < 1 || l.KeepMB > 5000:
		return fault.Invalid("keepMb", "Choose 1 to 5000 MB.")
	}
	if !l.Repeatable && l.Retries > 0 {
		return fault.Invalid("retries", "Work that must not happen twice is never tried again by itself.")
	}
	if l.Must, err = line("must", l.Must, 0, 200); err != nil {
		return err
	}
	l.MustNot, err = line("mustNot", l.MustNot, 0, 200)
	return err
}

func (w *What) check(project string) error {
	if w.Vars == nil {
		w.Vars = []Var{}
	}
	if w.Kind == Nova {
		if len(w.Vars) > 0 || w.Source == "" || len(w.Input) > 4000 {
			return fault.Invalid("what", "This work cannot be scheduled.")
		}
		w.Request, w.Shell, w.Dir, w.Env = nil, "", "", ""
		return nil
	}
	if !slices.Contains([]string{Command, Request, Snippet, Task}, w.Kind) {
		return fault.Invalid("kind", "Choose a command, a snippet, a task or a request.")
	}
	if (w.Kind == Snippet || w.Kind == Task) != (w.Source != "") {
		return fault.Invalid("source", "Choose which one.")
	}
	if w.Kind == Request {
		w.Command, w.Input, w.Shell, w.Dir = "", "", "", ""
	} else {
		w.Request = nil
	}
	if project == "" {
		w.Env = ""
	} else if w.Env == "" {
		w.Env = "development"
	}
	if w.Env != "" && !slices.Contains([]string{"development", "test", "production"}, w.Env) {
		return fault.Invalid("env", "Choose development, test or production.")
	}
	if w.Dir != "" && (!filepath.IsAbs(w.Dir) || filepath.Clean(w.Dir) != w.Dir || strings.ContainsRune(w.Dir, 0)) {
		return fault.Invalid("dir", "Write the complete path of the folder.")
	}
	seen := map[string]bool{}
	for i := range w.Vars {
		v := &w.Vars[i]
		if !unit.EnvName(v.Name) || seen[v.Name] || strings.HasPrefix(v.Name, "LD_") || strings.HasPrefix(v.Name, "NOVA_") {
			return fault.Invalid("vars", "This variable cannot be set here: "+v.Name+".")
		}
		if v.Ask && shellName.MatchString(v.Name) {
			return fault.Invalid("vars", "“"+v.Name+"” decides which programs run, so it cannot be an input.")
		}
		seen[v.Name] = true
		if redact.SecretName(v.Name) && v.Value != "" || open(v.Value) {
			return secret("vars")
		}
	}
	if open(w.Command) {
		return secret("command")
	}
	if open(w.Input) {
		return secret("input")
	}
	if r := w.Request; r != nil {
		r.Method = strings.ToUpper(r.Method)
		for n, v := range r.Headers {
			if slices.Contains(carriers, strings.ToLower(n)) && !reference.MatchString(v) || open(n+": "+reference.ReplaceAllString(v, "")) {
				return secret("headers")
			}
		}
		if open(r.Body) {
			return secret("body")
		}
		if open(r.URL) {
			return secret("url")
		}
	}
	return w.work(nil).Check()
}

// work is the order for the worker without its identity, secrets and limits.
func (w *What) work(other map[string]string) *worker.Work {
	env := map[string]string{}
	for _, v := range w.Vars {
		env[v.Name] = v.Value
		if x, ok := other[v.Name]; ok {
			env[v.Name] = x
		}
	}
	return &worker.Work{Title: "Work of NOVA", Command: w.Command, Input: w.Input, Shell: w.Shell, Request: w.Request, Dir: w.Dir, Env: env, LimitMs: 1000, Priority: "normal"}
}

// inputs checks the values for one run against what the schedule asks for.
func (w *What) inputs(in map[string]string) error {
	for n, v := range in {
		i := slices.IndexFunc(w.Vars, func(x Var) bool { return x.Name == n && x.Ask })
		if i < 0 {
			return fault.Invalid("inputs", "“"+n+"” cannot be changed for one run. Change the schedule instead.")
		}
		if len(v) > 4000 || strings.ContainsRune(v, 0) || !utf8.ValidString(v) {
			return fault.Invalid("inputs", "This value is too long: "+n+".")
		}
		if open(v) {
			return secret("inputs")
		}
	}
	return nil
}

// same tells whether two kinds of work do the same with the same rights.
func (d *Draft) same(o *Draft) bool {
	return d.Project == o.Project && text(d.What) == text(o.What)
}
