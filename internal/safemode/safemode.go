// Package safemode keeps the mark that makes Core start with the smallest set
// of modules (UPD-06). Root sets it from the console. Core sets one of its own
// after three failed starts, because then nobody reaches it in the browser.
package safemode

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/nova-desktop/nova/internal/install"
	"github.com/nova-desktop/nova/internal/paths"
)

// Starts is how many failed starts in a row lead to safe mode.
const Starts = 3

// Steady is how long Core has to run until its start counts as good.
const Steady = 20 * time.Second

// Off is a module that stays off in normal operation, because it was the
// cause.
type Off struct {
	Module string    `json:"module"`
	Note   string    `json:"note"`
	At     time.Time `json:"at"`
}

// Span is one time in safe mode.
type Span struct {
	Since  time.Time `json:"since"`
	Until  time.Time `json:"until,omitzero"`
	By     string    `json:"by"` // a name, or "" if Core did it
	Reason string    `json:"reason"`
}

type Mark struct {
	Active bool     `json:"active"`
	Now    Span     `json:"now,omitzero"`
	On     []string `json:"on,omitempty"`  // modules that were switched on again
	Off    []Off    `json:"off,omitempty"` // also outside of safe mode
	Last   *Span    `json:"last,omitempty"`
}

// Path is the mark of root.
func Path(d paths.Dirs) string { return filepath.Join(d.State, "safe-mode.json") }

// Own is the mark of Core itself.
func Own(d paths.Dirs) string { return filepath.Join(d.Core(), "safe-mode.json") }

func startsPath(d paths.Dirs) string { return filepath.Join(d.Core(), "starts.json") }

func read(path string, v any) error {
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// Load reads both marks; the one of root comes first. A mark that cannot be
// read counts as none, because it must not prevent a start.
func Load(d paths.Dirs) Mark {
	var root, own Mark
	if read(Path(d), &root) != nil {
		root = Mark{}
	}
	if !root.Active && read(Own(d), &own) == nil && own.Active {
		root.Active, root.Now, root.On = true, own.Now, nil
	}
	return root
}

// Save stores the mark of root and takes back the one of Core.
func Save(d paths.Dirs, m Mark) error {
	if err := install.WriteJSON(Path(d), m, 0o644); err != nil {
		return err
	}
	return errors.Join(gone(Own(d)), gone(startsPath(d)))
}

func gone(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// Without tells which modules a person has switched off for good.
func (m Mark) Without() []string {
	out := []string{}
	for _, o := range m.Off {
		out = append(out, o.Module)
	}
	return out
}

// TurnOff notes a module as the cause, once.
func (m *Mark) TurnOff(module, note string, now time.Time) {
	m.TurnOn(module)
	m.Off = append(m.Off, Off{module, note, now.UTC()})
}

func (m *Mark) TurnOn(module string) {
	m.Off = slices.DeleteFunc(m.Off, func(o Off) bool { return o.Module == module })
}

type starts struct {
	Failed int    `json:"failed"`
	Why    string `json:"why,omitempty"`
}

// Begin counts a start of Core as failed until Good says otherwise. may is
// false while an update is being watched: then the version before comes back.
func Begin(d paths.Dirs, may bool, now time.Time) Mark {
	var s starts
	if read(startsPath(d), &s) != nil {
		s = starts{}
	}
	m := Load(d)
	if s.Failed >= Starts && may && !m.Active {
		reason := "NOVA did not start three times in a row."
		if s.Why != "" {
			reason += " " + s.Why
		}
		own := Mark{Active: true, Now: Span{Since: now.UTC(), Reason: reason}}
		if install.WriteJSON(Own(d), own, 0o600) == nil {
			m = Load(d)
		}
	}
	s.Failed++
	_ = install.WriteJSON(startsPath(d), s, 0o600) // on a full disk nothing is counted
	return m
}

// Bad keeps why the start failed.
func Bad(d paths.Dirs, why error) {
	var s starts
	_ = read(startsPath(d), &s)
	s.Why = why.Error()
	if r := []rune(s.Why); len(r) > 300 {
		s.Why = string(r[:300])
	}
	_ = install.WriteJSON(startsPath(d), s, 0o600)
}

// Good ends the counting: Core runs, or was asked to stop.
func Good(d paths.Dirs) { _ = gone(startsPath(d)) }
