package setmod

import (
	"bytes"
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nova-desktop/nova/internal/catalog"
	"github.com/nova-desktop/nova/internal/core"
	"github.com/nova-desktop/nova/internal/fault"
	"github.com/nova-desktop/nova/internal/modules/dsk"
)

// States of a module (SET-06).
const (
	stateOn   = "on"
	stateView = "view"
	stateOff  = "off"
)

// What a module does in the background while it is off.
const (
	stops   = "stops"   // its background work ends
	goesOn  = "goes-on" // what exists keeps running, and NOVA looks after it
	nothing = "nothing" // it has no background work
)

type switchable struct {
	needs []string // people cannot use it without these
	back  string
}

// modules are those that a person can switch off. Sign-in, rights, settings,
// the record, security, alerts, copies and updates are missing on purpose:
// nobody shall lose the way back or a warning with one click.
var modules = map[string]switchable{
	"FIL": {nil, goesOn},
	"TRM": {nil, goesOn},
	"EDT": {[]string{"FIL"}, nothing},
	"GIT": {[]string{"FIL"}, nothing},
	"PRJ": {[]string{"FIL"}, goesOn},
	"SCR": {[]string{"PRJ"}, goesOn},
	"RUN": {[]string{"PRJ"}, stops},
	"CTR": {nil, goesOn},
	"PRV": {[]string{"PRJ"}, goesOn},
	"DOM": {nil, goesOn},
	"DEP": {[]string{"PRJ", "DOM", "SCR"}, goesOn},
	"DBS": {[]string{"SCR"}, goesOn},
	"MON": {nil, goesOn},
	"SVC": {nil, goesOn},
	"LOG": {nil, stops},
	"STO": {nil, goesOn},
	"PKG": {nil, stops},
	"AUT": {nil, stops},
	"RBK": {[]string{"TRM"}, stops},
	"CLD": {nil, stops},
	"APP": {[]string{"PRJ", "CTR", "DOM", "SCR", "DBS"}, goesOn},
	"NET": {nil, nothing},
}

// Switchable tells whether a person can switch this module off.
func Switchable(code string) bool { return modules[code].back != "" }

// programs are the processes that work for one module only.
var programs = map[string]string{"broker": "CTR", "data": "DBS", "names": "DOM", "builder": "DEP", "preview": "PRV"}

type Switch struct {
	Code    string   `json:"code"`
	State   string   `json:"state"`
	Needs   []string `json:"needs"`
	Back    string   `json:"background"`
	Uses    int      `json:"uses"`             // recorded actions of the last 30 days
	Last    string   `json:"last,omitempty"`   // the last one of them
	Memory  uint64   `json:"memory,omitempty"` // of programs of its own that run now
	LeftOut bool     `json:"leftOut"`          // not started at all, because of safe mode
}

type SwitchesOut struct {
	Modules []Switch `json:"modules"`
}

type SwitchIn struct {
	States map[string]string `json:"states"`
	Reason string            `json:"reason,omitempty"`
}

func (in SwitchIn) Object() core.Object {
	o := core.Object{Kind: "module"}
	if len(in.States) == 1 {
		for c := range in.States {
			o.ID, o.Name = c, c
		}
	}
	return o
}

type SwitchOut struct {
	Before map[string]string `json:"before"`
}

// Missing says that one module needs another one.
type Missing struct {
	Module string `json:"module"`
	Needs  string `json:"needs"`
}

func (m *module) states() map[string]string {
	if p := m.switched.Load(); p != nil {
		return *p
	}
	return nil
}

func stateOf(s map[string]string, code string) string {
	if x := s[code]; x != "" {
		return x
	}
	return stateOn
}

// allows is asked before every wish.
func (m *module) allows(a *core.Action) error {
	s := m.states()
	if len(s) == 0 {
		return nil
	}
	code := a.Feature
	if f, ok := catalog.Features[code]; ok {
		code = f.Module
	}
	switch s[code] {
	case stateOff:
		return errOff(code)
	case stateView:
		if a.Risk > core.View {
			return fault.New(403, "MODULE-VIEW", "On this server, this part of NOVA only shows things.", "An administrator can change that in the settings, under Modules.").With("module", code)
		}
	}
	return nil
}

func errOff(code string) error {
	return fault.New(403, "MODULE-OFF", "This part of NOVA is switched off on this server.", "An administrator can switch it on in the settings, under Modules.").With("module", code)
}

func (m *module) loadSwitches(ctx context.Context) error {
	s := map[string]string{}
	if _, err := m.fact(ctx, "modules", &s); err != nil {
		return err
	}
	// Only what this version knows: a module may have become necessary.
	maps.DeleteFunc(s, func(c, v string) bool { return modules[c].back == "" || v != stateOff && v != stateView })
	m.switched.Store(&s)
	return nil
}

func (m *module) pause(s map[string]string) {
	for c, x := range modules {
		if x.back == stops {
			m.k.Pause(c, s[c] == stateOff)
		}
	}
}

func (m *module) registerSwitches() {
	m.k.Switched = m.allows
	core.Handle(m.k, core.Action{Name: "settings.modules.get", Feature: "SET-06", Risk: core.View}, m.switches)
	core.Handle(m.k, core.Action{Name: "settings.modules.set", Feature: "SET-06"}, m.turn)
}

func (m *module) switches(c *core.Ctx, _ struct{}) (SwitchesOut, error) {
	out := SwitchesOut{Modules: []Switch{}}
	type use struct {
		n    int
		last string
	}
	uses := map[string]use{}
	rows, err := m.k.DB().QueryContext(c, `SELECT substr(feature,1,3), count(*), max(at) FROM audit WHERE at>=? AND phase='done' AND person<>'' GROUP BY 1`, core.FormatTime(time.Now().Add(-30*24*time.Hour)))
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var u use
		if err := rows.Scan(&code, &u.n, &u.last); err != nil {
			return out, err
		}
		uses[code] = u
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	here := map[string]bool{}
	for _, a := range m.k.Actions() {
		here[catalog.Features[a.Feature].Module] = true
	}
	memory, now := m.programs(), m.states()
	for _, code := range slices.Sorted(maps.Keys(modules)) {
		x := modules[code]
		out.Modules = append(out.Modules, Switch{Code: code, State: stateOf(now, code), Needs: append([]string{}, x.needs...), Back: x.back,
			Uses: uses[code].n, Last: uses[code].last, Memory: memory[code], LeftOut: !here[code]})
	}
	return out, nil
}

func (m *module) turn(c *core.Ctx, in SwitchIn) (SwitchOut, error) {
	out := SwitchOut{Before: map[string]string{}}
	reason, err := reasonOf(in.Reason)
	if err != nil {
		return out, err
	}
	if len(in.States) == 0 {
		return out, fault.Invalid("states", "Choose at least one module.")
	}
	for code, s := range in.States {
		if modules[code].back == "" {
			return out, fault.New(409, "SET-NEEDED", "This part of NOVA cannot be switched off.", "Sign-in, rights, settings, the audit log and security always stay on.").With("module", code)
		}
		if s != stateOn && s != stateView && s != stateOff {
			return out, fault.Invalid("states", "Choose on, off or view only.")
		}
	}
	m.switching.Lock()
	defer m.switching.Unlock()
	old := m.states()
	next := maps.Clone(old)
	if next == nil {
		next = map[string]string{}
	}
	changed := []string{}
	for code, s := range in.States {
		if stateOf(old, code) == s {
			continue
		}
		out.Before[code] = stateOf(old, code)
		changed = append(changed, code)
		if next[code] = s; s == stateOn {
			delete(next, code)
		}
	}
	slices.Sort(changed)
	missing := []Missing{}
	for _, code := range slices.Sorted(maps.Keys(modules)) {
		if next[code] == stateOff {
			continue
		}
		for _, n := range modules[code].needs {
			// Only what this wish breaks, so that an old state can be left.
			if next[n] == stateOff && (slices.Contains(changed, n) || slices.Contains(changed, code)) {
				missing = append(missing, Missing{code, n})
			}
		}
	}
	if len(missing) > 0 {
		return out, fault.New(409, "SET-06-E1", "Another module needs this one.", "Switch both.").With("missing", missing)
	}
	if len(changed) == 0 {
		return out, nil
	}
	if err := m.keep(c, "modules", next); err != nil {
		return out, err
	}
	m.switched.Store(&next)
	m.pause(next)
	m.k.EndStreams(func(a *core.Action) bool { return m.allows(a) != nil }, errOff(strings.Join(changed, ", ")))
	was, is := []string{}, []string{}
	for _, code := range changed {
		was, is = append(was, code+" "+out.Before[code]), append(is, code+" "+in.States[code])
	}
	c.Note("old", strings.Join(was, ", "))
	c.Note("new", strings.Join(is, ", "))
	if reason != "" {
		c.Note("reason", reason)
	}
	// Everybody's launcher changes, so everybody hears of it.
	l, err := dsk.People(c, m.k)
	if err != nil {
		m.k.Log.Warn("nobody was told about a module", "err", err)
	}
	for _, code := range changed {
		for _, p := range l {
			m.k.EmitTo(p.ID, "module.switched", core.Object{Kind: "module", ID: code, Name: code}, core.Data{"module": code, "state": stateOf(next, code)})
		}
	}
	return out, nil
}

// programMemory reads what the programs of NOVA hold that work for one module.
// Where nothing can be read, nothing is claimed.
func programMemory() map[string]uint64 {
	out := map[string]uint64{}
	l, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, f := range l {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		args := bytes.Split(b, []byte{0})
		if len(args) < 2 || filepath.Base(string(args[0])) != "nova" || programs[string(args[1])] == "" {
			continue
		}
		s, err := os.ReadFile(filepath.Join(filepath.Dir(f), "statm"))
		if err != nil {
			continue
		}
		if x := strings.Fields(string(s)); len(x) > 1 {
			if n, err := strconv.ParseUint(x[1], 10, 64); err == nil {
				out[programs[string(args[1])]] += n * uint64(os.Getpagesize())
			}
		}
	}
	return out
}
