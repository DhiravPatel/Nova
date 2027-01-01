// Package unit runs the programs of projects so that they outlive the Session
// Worker, Core and the browser, and end completely, with everything that they
// started.
//
// Every program has a keeper, a small process of the same account
// (`nova-keeper part <folder>`). It starts the program, writes its output to a
// limited log without secrets, watches ports and health, starts it again after
// a crash, and ends it with all its descendants. The keeper runs as a
// transient unit of the person's own systemd, which adds limits for memory and
// a control group; without one it runs in a session of its own. Reasons:
// docs/decisions/projects-run.md.
//
// All that is known lies in one folder for each program: spec.json, state.json
// and the log. A lock that the keeper holds tells whether it lives, so no
// process number is ever trusted.
package unit

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"
)

// Spec says what to run.
type Spec struct {
	ID      string            `json:"id"`
	Title   string            `json:"title"`
	Dir     string            `json:"dir"`
	Command []string          `json:"command"`
	Env     map[string]string `json:"env"`
	// EnvFile is read by the keeper at every start; its values never get into
	// this file, and they are hidden in the log.
	EnvFile string `json:"envFile,omitempty"`
	Port    int    `json:"port,omitempty"`
	Health  string `json:"health,omitempty"` // path, for example /health
	// Once: a task that ends by itself. Everything else is started again
	// after a crash, at most three times in a minute.
	Once    bool     `json:"once,omitempty"`
	Memory  int64    `json:"memory,omitempty"` // bytes, only with systemd
	Tasks   int64    `json:"tasks,omitempty"`
	Low     bool     `json:"low,omitempty"` // less processor than others
	Sandbox *Sandbox `json:"sandbox,omitempty"`
	// Limit ends the program after a time, also when nobody watches it any more.
	Limit time.Duration `json:"limit,omitempty"`
	// Weight is the share of processor and disk compared with others (100 is
	// usual), Nice the politeness from 0 to 19. Both only with systemd.
	Weight int `json:"weight,omitempty"`
	Nice   int `json:"nice,omitempty"`
	// Watch are words whose appearance in the output is noted in State.Seen,
	// also if the lines themselves are no longer kept.
	Watch []string `json:"watch,omitempty"`
	// Handed: the program receives values that are not in this file.
	Handed bool `json:"handed,omitempty"`
	// Memory folder for files of a hand, chosen by Start.
	Hidden string `json:"hidden,omitempty"`
	Hand   *Hand  `json:"-"`
}

// Sandbox limits what a program can reach in the file system (Landlock).
// Without support in the kernel Start fails if Must is set.
type Sandbox struct {
	Read  []string `json:"read"`
	Write []string `json:"write"`
	Must  bool     `json:"must"`
}

// Phases of a unit.
const (
	Starting = "starting" // the program runs and does not answer yet
	Ready    = "ready"
	Waiting  = "waiting" // crashed, is started again in a moment
	Ended    = "ended"
)

// Reasons for the end.
const (
	ByStop   = "stop"
	ByExit   = "exit"   // by itself, without an error
	ByCrash  = "crash"  // with an error; three times in a minute for servers
	ByMemory = "memory" // the system stopped it
	ByLoss   = "lost"   // the keeper is gone, for example after a restart of the server
	ByStart  = "start"  // could not be started
	ByTime   = "time"   // longer than Spec.Limit
)

type Listen struct {
	Port int  `json:"port"`
	Open bool `json:"open"` // listens on more than the server itself
}

type State struct {
	ID        string     `json:"id"`
	Phase     string     `json:"phase"`
	Reason    string     `json:"reason,omitempty"`
	Code      int        `json:"code"` // of the last end, -1 for a signal
	Restarts  int        `json:"restarts"`
	Port      int        `json:"port,omitempty"` // the real one
	Listen    []Listen   `json:"listen,omitempty"`
	StartedAt time.Time  `json:"startedAt"`
	ReadyAt   *time.Time `json:"readyAt,omitempty"`
	EndedAt   *time.Time `json:"endedAt,omitempty"`
	Detail    string     `json:"detail,omitempty"`
	Keeper    int        `json:"keeper"`
	Pid       int        `json:"pid,omitempty"`
	Unit      string     `json:"unit,omitempty"` // of systemd
	// Of a task (Spec.Once) that is over: processor time and the largest
	// program of it in memory.
	CPU  time.Duration `json:"cpu,omitempty"`
	Peak int64         `json:"peak,omitempty"`
	// Left counts the programs that were still there when the first one had
	// ended by itself: it has put itself into the background.
	Left int      `json:"left,omitempty"`
	Seen []string `json:"seen,omitempty"` // of Spec.Watch
}

func (s State) Running() bool { return s.Phase != "" && s.Phase != Ended }

var idRule = regexp.MustCompile(`^[a-z0-9]{1,40}(-[a-z0-9]{1,40}){0,3}$`)

// Root is the folder of all units of this account.
func Root() string {
	if d := os.Getenv("NOVA_DEV_ROOT"); d != "" {
		return filepath.Join(d, "state", "units")
	}
	if d := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "nova", "units")
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".local", "state", "nova", "units")
}

// Units manages the programs below one folder.
type Units struct {
	Root string
	// Program is the command that runs a keeper; the folder is added.
	Program []string
	// Memory replaces the folder of the account in memory, for tests.
	Memory string
	// Plain leaves systemd out, for tests.
	Plain bool
}

func (u *Units) dir(id string) (string, error) {
	if !idRule.MatchString(id) {
		return "", errors.New("unit: name")
	}
	return filepath.Join(u.Root, id), nil
}

func writeJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// hold takes the lock of a folder. The system gives it back when the holder
// ends, however that happens.
func hold(dir string) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func held(dir string) bool {
	f, err := hold(dir)
	if err == nil {
		f.Close()
		return false
	}
	return errors.Is(err, syscall.EWOULDBLOCK)
}
